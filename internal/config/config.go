// Package config reads the fleet's optional settings file
// (~/.config/taw-fleet/config.toml for the default fleet; paths.Fleet.File).
// Nothing in it is required: taw-fleet works with no file at all.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/Relmaur/taw-fleet/internal/paths"
)

// Config is the user's preferences.
type Config struct {
	Editor   string `toml:"editor"`   // e.g. "Cursor", "code", "PhpStorm"; "" = first installed
	Terminal string `toml:"terminal"` // e.g. "Ghostty", "iTerm2"; "" = first installed
	Window   *bool  `toml:"window"`   // the dashboard in its own window; nil = true
	// OpenAtLogin opens the dashboard in its own window when the owner logs
	// in to the Mac (a launchd agent; taw-fleet config open-at-login).
	OpenAtLogin bool   `toml:"open_at_login"`
	Icons       string `toml:"icons"` // "symbols" (default) or "nerd" (a Nerd Font in the terminal)
	// RestoreKeep is how many restore points taw-fleet keeps per site; nil
	// = 5, 0 = none are made.
	RestoreKeep *int `toml:"restore_keep"`
	// ReportFrom is who the monthly reports say prepared them ("" = no
	// name); ReportLanguage is their language ("en", "es"; "" = en).
	ReportFrom     string          `toml:"report_from"`
	ReportLanguage string          `toml:"report_language"`
	Umbrella       string          `toml:"umbrella"` // unused since v1.12.0 (X runs in the theme folder); kept so configs that set it still load
	Create         Create          `toml:"create"`   // defaults for taw-fleet create
	Sites          map[string]Site `toml:"sites"`    // keyed by site folder name
	// GroupBy is how the dashboard groups the list: "" (none), "tag",
	// "kind", "production", or "prefix:<p>" (by the tags that start "<p>:").
	GroupBy string `toml:"group_by"`

	// GitHubOwners are the owner's GitHub accounts and organizations: a
	// theme whose repository belongs to another one is marked @owner.
	GitHubOwners []string `toml:"github_owners"`

	// Fleet names the fleet and says which sites it holds (paths.WithFleet
	// reads it before anything else; here so the file still loads).
	Fleet paths.FleetSettings `toml:"fleet"`
}

// Create holds the defaults for new sites. Empty = ask, or Local's choice.
type Create struct {
	Kind       string `toml:"kind"`        // "classic" or "block"
	AdminUser  string `toml:"admin_user"`  // WordPress admin username
	AdminEmail string `toml:"admin_email"` // WordPress admin email
	PHP        string `toml:"php"`         // e.g. "8.2.30"; "" = Local's preferred
	WebServer  string `toml:"web_server"`  // e.g. "nginx"; "" = Local's preferred
}

// Site holds what taw-fleet can't learn from Local.
type Site struct {
	ProductionURL string `toml:"production_url"`
	Notes         string `toml:"notes"`
	GitHubAccount string `toml:"github_account"` // the GitHub account the site's theme belongs to, when it isn't the owner's (before it has a remote)

	// ReportLanguage is the monthly report's language for this site ("en",
	// "es"; "" = the top-level report_language).
	ReportLanguage string `toml:"report_language"`

	// BugSmashProject is the id of the site's project in BugSmash, where
	// reviewers leave comments on the live site (FB column, doctor).
	BugSmashProject string `toml:"bugsmash_project"`

	// Tags organise the fleet: shown on the card, filtered (tag:x) and
	// grouped by. Lower case letters, digits, ":", "_" and "-".
	Tags []string `toml:"tags"`

	// Rollout = false keeps the site out of `taw-fleet rollout`, always (a
	// client's own repository, say). Unset = it takes part.
	Rollout *bool `toml:"rollout"`

	// MovedTo says the site left WordPress, and what it is now ("Laravel on
	// Forge"). taw-fleet then treats it as having no WordPress production:
	// Load moves production_url to MovedURL, so live checks, watch, reports,
	// publish, deploy and wp-remote leave it alone. The Local site and the
	// theme stay listed until the owner removes them.
	MovedTo string `toml:"moved_to"`
	// MovedURL is where the moved site answers now: production_url as the
	// file has it. Never in the file itself.
	MovedURL string `toml:"-"`
}

// MaxMovedTo is how long moved_to can be.
const MaxMovedTo = 60

// MaxTags is how many tags a site can have.
const MaxTags = 12

// tagRE is one tag: "retainer", "es", "client:parallel".
var tagRE = regexp.MustCompile(`^[a-z0-9][a-z0-9:_-]{0,31}$`)

// CheckTag says what's wrong with a tag, or nil.
func CheckTag(t string) error {
	if !tagRE.MatchString(t) {
		return fmt.Errorf("tag %q: use lower case letters, digits, \":\", \"_\" or \"-\" (up to 32)", t)
	}
	return nil
}

// CheckMovedTo says what's wrong with a moved_to value, or nil ("" = not
// moved).
func CheckMovedTo(v string) error {
	switch {
	case v == "":
		return nil
	case strings.TrimSpace(v) != v:
		return fmt.Errorf("moved_to %q: no spaces at the start or end", v)
	case strings.ContainsAny(v, "\n\r\t"):
		return fmt.Errorf("moved_to: one line, no tabs")
	case utf8.RuneCountInString(v) > MaxMovedTo:
		return fmt.Errorf("moved_to: %d characters at most", MaxMovedTo)
	}
	return nil
}

// Moved reports whether the site left WordPress (moved_to is set).
func (s Site) Moved() bool { return s.MovedTo != "" }

// CheckGroupBy says what's wrong with a group_by value, or nil.
func CheckGroupBy(g string) error {
	switch g {
	case "", "none", "tag", "kind", "production":
		return nil
	}
	if p, ok := strings.CutPrefix(g, "prefix:"); ok && p != "" && !strings.Contains(p, ":") && tagRE.MatchString(p) {
		return nil
	}
	return fmt.Errorf("group_by %q: use \"tag\", \"kind\", \"production\", \"prefix:<name>\" or \"none\"", g)
}

// File is the fleet's settings file.
func File(p paths.Paths) string {
	if p.Fleet.File != "" {
		return p.Fleet.File
	}
	return filepath.Join(p.SettingsDir, "config.toml")
}

// Load reads the config. A missing file is an empty Config, not an error.
func Load(p paths.Paths) (Config, error) {
	var c Config
	data, err := os.ReadFile(File(p))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	meta, err := toml.Decode(string(data), &c)
	if err != nil {
		return c, fmt.Errorf("%s: %w", File(p), err)
	}
	if undec := meta.Undecoded(); len(undec) > 0 {
		var keys []string
		for _, k := range undec {
			keys = append(keys, k.String())
		}
		if Replaced() {
			return c, fmt.Errorf("%s has settings from a newer taw-fleet (%s): taw-fleet was updated since this one started, so restart it (an MCP server: /mcp, then reconnect taw-fleet)",
				File(p), strings.Join(keys, ", "))
		}
		return c, fmt.Errorf("%s: unknown keys: %s", File(p), strings.Join(keys, ", "))
	}
	switch c.Icons {
	case "", "symbols", "nerd":
	default:
		return c, fmt.Errorf("%s: icons must be \"symbols\" or \"nerd\"", File(p))
	}
	if c.RestoreKeep != nil && (*c.RestoreKeep < 0 || *c.RestoreKeep > 50) {
		return c, fmt.Errorf("%s: restore_keep must be 0 (none) to 50", File(p))
	}
	for _, l := range []string{c.ReportLanguage} {
		if l != "" && l != "en" && l != "es" {
			return c, fmt.Errorf("%s: report_language must be \"en\" or \"es\"", File(p))
		}
	}
	switch c.Create.Kind {
	case "", "classic", "block":
	default:
		return c, fmt.Errorf("%s: create.kind must be \"classic\" or \"block\"", File(p))
	}
	for slug, s := range c.Sites {
		if s.ProductionURL != "" && !strings.HasPrefix(s.ProductionURL, "https://") && !strings.HasPrefix(s.ProductionURL, "http://") {
			return c, fmt.Errorf("%s: sites.%s.production_url must start with https:// (or http://)", File(p), slug)
		}
		if s.ReportLanguage != "" && s.ReportLanguage != "en" && s.ReportLanguage != "es" {
			return c, fmt.Errorf("%s: sites.%s.report_language must be \"en\" or \"es\"", File(p), slug)
		}
		if s.BugSmashProject != "" && !uuid.MatchString(s.BugSmashProject) {
			return c, fmt.Errorf("%s: sites.%s.bugsmash_project must be the project's id (a UUID like a15552c8-a3d9-4bce-9a06-7859fbb7f27c)", File(p), slug)
		}
		if len(s.Tags) > MaxTags {
			return c, fmt.Errorf("%s: sites.%s.tags: %d at most", File(p), slug, MaxTags)
		}
		for _, t := range s.Tags {
			if err := CheckTag(t); err != nil {
				return c, fmt.Errorf("%s: sites.%s.%w", File(p), slug, err)
			}
		}
		if err := CheckMovedTo(s.MovedTo); err != nil {
			return c, fmt.Errorf("%s: sites.%s.%w", File(p), slug, err)
		}
		if s.MovedTo != "" {
			s.MovedURL, s.ProductionURL = s.ProductionURL, ""
			c.Sites[slug] = s
		}
	}
	if err := CheckGroupBy(c.GroupBy); err != nil {
		return c, fmt.Errorf("%s: %w", File(p), err)
	}
	if err := c.Fleet.Check(); err != nil {
		return c, fmt.Errorf("%s: %w", File(p), err)
	}
	// A site of another fleet is invisible: its settings aren't read either.
	for slug := range c.Sites {
		if !p.Fleet.Has(slug) {
			delete(c.Sites, slug)
		}
	}
	return c, nil
}

// uuid is a BugSmash project id.
var uuid = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// DefaultRestoreKeep is how many restore points a site keeps by default.
const DefaultRestoreKeep = 5

// Restores is how many restore points to keep per site (0 = none are made).
func (c Config) Restores() int {
	if c.RestoreKeep == nil {
		return DefaultRestoreKeep
	}
	return *c.RestoreKeep
}

// OpensWindow reports whether the dashboard opens in its own window.
func (c Config) OpensWindow() bool { return c.Window == nil || *c.Window }

// ReportLang is a site's report language: its own, the top-level one, or en.
func (c Config) ReportLang(slug string) string {
	if l := c.Sites[slug].ReportLanguage; l != "" {
		return l
	}
	if c.ReportLanguage != "" {
		return c.ReportLanguage
	}
	return "en"
}

// Site returns the settings for a site folder (zero value when none).
func (c Config) Site(slug string) Site { return c.Sites[slug] }

// Template is what `config init` writes: every key, commented, with examples.
const Template = `# taw-fleet settings. Everything here is optional.
# https://github.com/Relmaur/taw-fleet

# The editor for "open in editor" (e, or taw-fleet open --editor).
# Empty: the first one installed of Cursor, Visual Studio Code, PhpStorm, Zed,
# Sublime Text, Nova.
# editor = "Cursor"

# The terminal for "open a terminal here" (t) and Claude Code (A, X, a).
# Empty: the first one installed of Ghostty, iTerm2, Warp, kitty, Terminal.
# terminal = "Ghostty"

# taw-fleet alone opens the dashboard in a new window of that terminal and
# gives the current one back. false keeps it in the current terminal (the
# same as taw-fleet --window=false).
# window = false

# Open the dashboard in its own window when you log in to this Mac (a login
# agent in ~/Library/LaunchAgents). taw-fleet config open-at-login on (or off)
# sets it and adds or removes the agent.
# open_at_login = true

# The icons: "symbols" (plain Unicode, any font: the default) or "nerd" (Nerd
# Font icons, for a terminal set to a Nerd Font, such as one installed with
# brew install --cask font-jetbrains-mono-nerd-font). taw-fleet config icons nerd
# icons = "nerd"

# How the dashboard groups the list (= cycles it, and saves it here): "tag",
# "kind", "production", "prefix:client" (by the client:… tags), or "none".
# group_by = "tag"

# Restore points: before an update (u, U), a merge (M) and a content import
# (C), taw-fleet saves the Local site's database and the theme's commit, in
# ~/Library/Application Support/taw-fleet/restore/ (never in a site or a
# repository). It keeps this many per site; 0 makes none.
# restore_keep = 5

# Monthly reports (taw-fleet report, m in the dashboard): who prepared them,
# and their language, "en" or "es" (also per site, under [sites.<folder>]).
# report_from = "EmeLambda"
# report_language = "es"

# Your GitHub accounts and organizations: a theme whose repository belongs to
# another account is marked @account in the dashboard (/other filters them).
# github_owners = ["Relmaur", "EmeLambda"]

# Defaults for taw-fleet create (n in the dashboard). Empty: asked, or
# Local's preferred PHP and web server. The admin password is always
# generated and shown once; it's never stored here.
# [create]
# kind = "classic"            # or "block"
# admin_user = "marco"
# admin_email = "me@example.com"
# php = "8.2.30"
# web_server = "nginx"

# What Local doesn't know about a site, keyed by its folder in ~/Local Sites.
# [sites.ls-mxico]
# production_url = "https://lsmexico.mx"
# notes = "Client: LS México. Deploys from main."
# The site's BugSmash project (its id is in the project's URL, or
# "taw-fleet comments projects"): open review comments show in the FB column
# and in doctor. The API key goes in the Keychain: taw-fleet comments key import
# bugsmash_project = "a2f16102-91d0-4968-a010-fca3146f4596"
# The monthly report's language for this site ("en" or "es"):
# report_language = "es"
# The GitHub account the theme belongs to, while it has no origin remote yet
# (for the @account mark):
# github_account = "EmeLambda"
# Tags organise the fleet: shown on the card, filtered with tag:retainer (or
# #retainer) and grouped by (= in the dashboard). taw-fleet tag <site> sets them.
# tags = ["retainer", "es", "client:ls"]
# A site that left WordPress (rebuilt on another stack): what it is now. taw-fleet
# stops checking, reporting on, publishing to and updating it, and the card says
# where it went; production_url is where it answers now. taw-fleet moved <site>
# sets it.
# moved_to = "Laravel on Forge"
`

// SetTop sets a top-level key (one before any [table]) to a string value in
// the settings file, keeping everything else, comments included: the key's
// line is replaced, or its commented example, or it's added above the first
// table. A missing file is created from the template first.
func SetTop(p paths.Paths, key, value string) (string, error) {
	return setTop(p, key, fmt.Sprintf("%s = %q", key, value))
}

// SetTopBool is SetTop for a true/false key.
func SetTopBool(p paths.Paths, key string, value bool) (string, error) {
	return setTop(p, key, fmt.Sprintf("%s = %t", key, value))
}

func setTop(p paths.Paths, key, line string) (string, error) {
	f := File(p)
	if _, err := os.Stat(f); errors.Is(err, os.ErrNotExist) {
		if _, err := Init(p); err != nil {
			return f, err
		}
	}
	data, err := os.ReadFile(f)
	if err != nil {
		return f, err
	}
	lines := strings.Split(string(data), "\n")
	set, firstTable := regexp.MustCompile(`^\s*`+regexp.QuoteMeta(key)+`\s*=`), -1
	example := regexp.MustCompile(`^#\s*` + regexp.QuoteMeta(key) + `\s*=`)
	exampleAt := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "[") && firstTable < 0 {
			firstTable = i
		}
		if firstTable >= 0 {
			break
		}
		if set.MatchString(l) {
			lines[i] = line
			return f, os.WriteFile(f, []byte(strings.Join(lines, "\n")), 0o644)
		}
		if example.MatchString(l) {
			exampleAt = i
		}
	}
	switch {
	case exampleAt >= 0:
		lines = append(lines[:exampleAt+1], append([]string{line}, lines[exampleAt+1:]...)...)
	case firstTable >= 0:
		lines = append(lines[:firstTable], append([]string{line, ""}, lines[firstTable:]...)...)
	default:
		lines = append(lines, line)
	}
	return f, os.WriteFile(f, []byte(strings.Join(lines, "\n")), 0o644)
}

// SetSite sets a key of a site's table ([sites.<slug>]) to a string value in
// the settings file, keeping everything else, comments included: the key's
// line in that table is replaced, or added under its header; a missing table
// is added at the end. The file must still load afterwards, or it's put back.
func SetSite(p paths.Paths, slug, key, value string) (string, error) {
	return setSiteLine(p, slug, key, fmt.Sprintf("%s = %q", key, value))
}

// SetSiteList sets a key of a site's table to a list of strings
// (tags = ["a", "b"]); an empty list removes the key's line. Like SetSite, the
// file must still load afterwards, or it's put back.
func SetSiteList(p paths.Paths, slug, key string, values []string) (string, error) {
	if len(values) == 0 {
		return setSiteLine(p, slug, key, "")
	}
	q := make([]string, len(values))
	for i, v := range values {
		q[i] = fmt.Sprintf("%q", v)
	}
	return setSiteLine(p, slug, key, fmt.Sprintf("%s = [%s]", key, strings.Join(q, ", ")))
}

// setSiteLine writes line as key's line in the site's table ("" removes it).
func setSiteLine(p paths.Paths, slug, key, line string) (string, error) {
	f := File(p)
	if _, err := os.Stat(f); errors.Is(err, os.ErrNotExist) {
		if _, err := Init(p); err != nil {
			return f, err
		}
	}
	old, err := os.ReadFile(f)
	if err != nil {
		return f, err
	}
	lines := strings.Split(string(old), "\n")
	header := regexp.MustCompile(`^\s*\[sites\.("` + regexp.QuoteMeta(slug) + `"|` + regexp.QuoteMeta(slug) + `)\]\s*(#.*)?$`)
	set := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(key) + `\s*=`)
	at := -1
	for i, l := range lines {
		if header.MatchString(l) {
			at = i
			break
		}
	}
	switch {
	case at < 0 && line == "":
		return f, nil // nothing to remove
	case at < 0:
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		lines = append(lines, "", fmt.Sprintf("[sites.%s]", slug), line, "")
	default:
		done := false
		for i := at + 1; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "["); i++ {
			if set.MatchString(lines[i]) {
				if line == "" {
					lines = append(lines[:i], lines[i+1:]...)
				} else {
					lines[i] = line
				}
				done = true
				break
			}
		}
		if !done && line != "" {
			lines = append(lines[:at+1], append([]string{line}, lines[at+1:]...)...)
		}
	}
	if err := os.WriteFile(f, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		return f, err
	}
	if _, err := Load(p); err != nil {
		_ = os.WriteFile(f, old, 0o644)
		return f, fmt.Errorf("the settings wouldn't load with that change, so they're unchanged: %w", err)
	}
	return f, nil
}

// Init writes the template. It refuses to overwrite an existing file.
func Init(p paths.Paths) (string, error) {
	f := File(p)
	if _, err := os.Stat(f); err == nil {
		return f, fmt.Errorf("%s already exists", f)
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return f, err
	}
	return f, os.WriteFile(f, []byte(Template), 0o644)
}
