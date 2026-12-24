package paths

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
)

// ConfigEnv names the settings file of the fleet taw-fleet works on. Unset,
// it's the default fleet (SettingsDir/config.toml). --config and --fleet set
// it for the process, so every taw-fleet it starts works on the same fleet.
const ConfigEnv = "TAW_FLEET_CONFIG"

// DefaultFleetName is the default fleet's name when its settings give none.
const DefaultFleetName = "default"

// Fleet is the fleet taw-fleet works on: a settings file and the sites it
// holds. Every other root in Paths follows it.
type Fleet struct {
	Name string // "default" unless the settings' [fleet] name says otherwise
	Mark string // shown beside the name (an emoji), optional
	// HerdrSpace is the Herdr space the fleet's tabs open in, by its name
	// (the dashboard mod looks it up); "" = the space shown.
	HerdrSpace string
	File       string // the settings file
	// Default is true for the settings at SettingsDir/config.toml: that fleet
	// keeps taw-fleet's classic folders, so nothing has to move.
	Default bool
	Include []string // only these Local site folders, when set
	Exclude []string // every site but these
}

// Has reports whether a Local site folder (a site's slug) belongs to the
// fleet. An excluded site is invisible to every command.
func (f Fleet) Has(slug string) bool {
	if len(f.Include) > 0 {
		return slices.Contains(f.Include, slug)
	}
	return !slices.Contains(f.Exclude, slug)
}

// Filtered reports whether the fleet leaves any site out.
func (f Fleet) Filtered() bool { return len(f.Include) > 0 || len(f.Exclude) > 0 }

// FleetSettings is the settings file's [fleet] table.
type FleetSettings struct {
	Name    string   `toml:"name"`
	Mark    string   `toml:"mark"`
	Space   string   `toml:"herdr_space"`
	Dir     string   `toml:"dir"`
	Include []string `toml:"include"`
	Exclude []string `toml:"exclude"`
}

var fleetName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// CheckFleetName says what's wrong with a fleet's name, or nil.
func CheckFleetName(n string) error {
	if !fleetName.MatchString(n) {
		return fmt.Errorf("fleet name %q: use lower case letters, digits and \"-\" (up to 32)", n)
	}
	return nil
}

// Check says what's wrong with the [fleet] table, or nil.
func (s FleetSettings) Check() error {
	if s.Name != "" {
		if err := CheckFleetName(s.Name); err != nil {
			return err
		}
	}
	if utf8.RuneCountInString(s.Mark) > 8 || strings.ContainsAny(s.Mark, "\n\r\t") {
		return errors.New("fleet mark: one line, 8 characters at most")
	}
	if utf8.RuneCountInString(s.Space) > 64 || strings.ContainsAny(s.Space, "\n\r\t") {
		return errors.New("fleet herdr_space: one line, 64 characters at most")
	}
	if len(s.Include) > 0 && len(s.Exclude) > 0 {
		return errors.New("fleet: use include or exclude, not both")
	}
	for _, list := range [][]string{s.Include, s.Exclude} {
		for _, slug := range list {
			if slug == "" || slug != filepath.Base(slug) || strings.HasPrefix(slug, ".") {
				return fmt.Errorf("fleet: %q isn't a Local site folder name", slug)
			}
		}
	}
	return nil
}

// SettingsFile is the default fleet's settings file.
func (p Paths) SettingsFile() string { return filepath.Join(p.SettingsDir, "config.toml") }

// FleetsDir holds the other fleets' settings, one <name>.toml each (a file
// or a link to one).
func (p Paths) FleetsDir() string { return filepath.Join(p.SettingsDir, "fleets") }

// NamedFleetFile is the settings file --fleet <name> opens.
func (p Paths) NamedFleetFile(name string) string {
	return filepath.Join(p.FleetsDir(), name+".toml")
}

// FleetNames lists the fleets in FleetsDir, sorted.
func (p Paths) FleetNames() []string {
	entries, err := os.ReadDir(p.FleetsDir())
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if n, ok := strings.CutSuffix(e.Name(), ".toml"); ok && CheckFleetName(n) == nil {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

// ReadFleetSettings reads only the [fleet] table of a settings file. A
// missing file is empty settings.
func ReadFleetSettings(file string) (FleetSettings, error) {
	var doc struct {
		Fleet FleetSettings `toml:"fleet"`
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return doc.Fleet, nil
	}
	if err != nil {
		return doc.Fleet, err
	}
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return doc.Fleet, fmt.Errorf("%s: %w", file, err)
	}
	if err := doc.Fleet.Check(); err != nil {
		return doc.Fleet, fmt.Errorf("%s: %w", file, err)
	}
	return doc.Fleet, nil
}

// WithFleet returns the paths for the fleet whose settings are in file (""
// = the default fleet).
//
// The default fleet keeps taw-fleet's classic folders; its [fleet] table can
// still name it, give its folder and leave sites out. Any other fleet needs
// a name and a folder, and its own state (settings next to the companion's
// key pins, caches, data) lives under fleets/<name> in taw-fleet's folders,
// so two fleets never share a file. Its folder can't overlap taw-fleet's own
// folder (~/TAW Fleet). In SettingsDir/fleets its name must be the file's.
//
// Only file is read: never the default fleet's settings, nor another
// fleet's, so one fleet's settings stay out of another's commands.
func (p Paths) WithFleet(file string) (Paths, error) {
	def := p.SettingsFile()
	if file == "" {
		file = def
	}
	file = p.Expand(file)
	if !filepath.IsAbs(file) {
		abs, err := filepath.Abs(file)
		if err != nil {
			return p, err
		}
		file = abs
	}
	isDefault := sameFile(file, def)
	if !isDefault {
		if _, err := os.Stat(file); err != nil {
			return p, fmt.Errorf("fleet settings %s: %w", file, err)
		}
	}
	s, err := ReadFleetSettings(file)
	if err != nil {
		return p, err
	}
	r := p.root
	if r == nil {
		r = &roots{cache: p.CacheDir, data: p.DataDir, config: p.ConfigDir, fleet: p.FleetDir}
	}
	out := p
	out.root = r
	out.CacheDir, out.DataDir, out.ConfigDir, out.FleetDir = r.cache, r.data, r.config, r.fleet
	out.Fleet = Fleet{Name: s.Name, Mark: s.Mark, HerdrSpace: s.Space, File: file, Default: isDefault, Include: s.Include, Exclude: s.Exclude}
	if isDefault {
		if out.Fleet.Name == "" {
			out.Fleet.Name = DefaultFleetName
		}
		if s.Dir != "" {
			out.FleetDir = p.Expand(s.Dir)
		}
		return out, nil
	}
	if s.Name == "" {
		return p, fmt.Errorf("%s: a fleet's settings need [fleet] name", file)
	}
	if s.Dir == "" {
		return p, fmt.Errorf("%s: a fleet's settings need [fleet] dir (its folder)", file)
	}
	if filepath.Dir(file) == p.FleetsDir() && strings.TrimSuffix(filepath.Base(file), ".toml") != s.Name {
		return p, fmt.Errorf("%s: [fleet] name %q must match the file's name", file, s.Name)
	}
	dir := p.Expand(s.Dir)
	if !filepath.IsAbs(dir) {
		return p, fmt.Errorf("%s: fleet dir %q must be a full path (or start with ~/)", file, s.Dir)
	}
	if Within(dir, r.fleet) || Within(r.fleet, dir) {
		return p, fmt.Errorf("%s: fleet dir %s overlaps taw-fleet's own folder %s", file, dir, r.fleet)
	}
	out.FleetDir = dir
	out.ConfigDir = filepath.Join(r.config, "fleets", s.Name)
	out.CacheDir = filepath.Join(r.cache, "fleets", s.Name)
	out.DataDir = filepath.Join(r.data, "fleets", s.Name)
	return out, nil
}

// Env is the environment a taw-fleet started by this one needs to work on
// the same fleet: nothing for the default fleet.
func (p Paths) Env() []string {
	if p.Fleet.Default || p.Fleet.File == "" {
		return nil
	}
	return []string{ConfigEnv + "=" + p.Fleet.File}
}

// Args are the flags a taw-fleet started by this one needs to work on the
// same fleet (for launchers that can't pass the environment).
func (p Paths) Args() []string {
	if p.Fleet.Default || p.Fleet.File == "" {
		return nil
	}
	return []string{"--config", p.Fleet.File}
}

func sameFile(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ia, err1 := os.Stat(a)
	ib, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ia, ib)
}

// Within reports whether path is dir or inside it.
func Within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// FleetByFolder is the settings file of the named fleet whose folder holds
// cwd, or "". Only links are followed, never read: a fleet whose
// fleets/<name>.toml links to a file kept in its own folder is found from
// anywhere in that folder; a plain file there is found only by --fleet.
func (p Paths) FleetByFolder(cwd string) string {
	actual := resolved(cwd)
	for _, name := range p.FleetNames() {
		if dir := p.LinkedFleetDir(name); dir != "" && (Within(cwd, dir) || Within(actual, resolved(dir))) {
			return p.NamedFleetFile(name)
		}
	}
	return ""
}

// resolved is path with its links followed, as far as it exists.
func resolved(path string) string {
	for dir, rest := filepath.Clean(path), ""; ; {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

// LinkedFleetDir is the folder holding the file fleets/<name>.toml links
// to, or "" when it isn't a link (or the link is broken).
func (p Paths) LinkedFleetDir(name string) string {
	f := p.NamedFleetFile(name)
	if fi, err := os.Lstat(f); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return ""
	}
	target, err := os.Readlink(f)
	if err != nil {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(f), target)
	}
	if _, err := os.Lstat(target); err != nil {
		return ""
	}
	return filepath.Dir(filepath.Clean(target))
}
