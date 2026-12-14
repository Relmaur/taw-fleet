package herdr

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Relmaur/taw-fleet/internal/paths"
)

// The dashboard as a Herdr mod: mod/ ships inside taw-fleet and `taw-fleet
// herdr install` copies it into Herdr's mods folder. It reads only
// taw-fleet's --json (schema 1).
//
//go:embed mod/main.js mod/mod.json mod/*.svg
var modFiles embed.FS

// ModName is the mod's folder name in Herdr, and the prefix of its commands
// (taw-fleet.refresh).
const ModName = "taw-fleet"

// ModSchema is the --json schema the mod reads (cli.Schema).
const ModSchema = 1

// AppHome is Herdr's own folder: $HERDR_APP_HOME, else ~/.config/herdr-app.
func AppHome(p paths.Paths) string {
	if h := p.Getenv("HERDR_APP_HOME"); h != "" {
		return p.Expand(h)
	}
	return filepath.Join(p.Home, ".config", "herdr-app")
}

// ModDir is where the mod is installed.
func ModDir(p paths.Paths) string { return filepath.Join(AppHome(p), "mods", ModName) }

// Installed says what Install wrote.
type Installed struct {
	Dir     string
	Files   []string
	Backups []string // copies of the files it changed: <file>.bak-YYYYMMDD-HHMMSS
}

// Install writes the mod's files and install.json (which taw-fleet the mod
// runs: exe, a path that survives upgrades) into ModDir. Each file is
// written beside its place as a hidden file and renamed over it, so Herdr,
// which reloads a mod when a file of it changes, never loads half a file.
// A file it changes is first copied beside itself as
// <file>.bak-YYYYMMDD-HHMMSS (this Mac's rule for the files in Herdr's
// folder); one that is already the same is left alone. Nothing else in
// Herdr's folder is touched.
func Install(p paths.Paths, exe, version string) (Installed, error) {
	dir := ModDir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Installed{}, err
	}
	out := Installed{Dir: dir}
	stamp := time.Now().Format("20060102-150405")
	write := func(name string, data []byte) error {
		target := filepath.Join(dir, name)
		old, err := os.ReadFile(target)
		switch {
		case err == nil && string(old) == string(data):
			out.Files = append(out.Files, name) // already this one
			return nil
		case err == nil:
			bak, err := backupName(target, stamp)
			if err != nil {
				return err
			}
			if err := os.WriteFile(bak, old, 0o644); err != nil {
				return err
			}
			out.Backups = append(out.Backups, filepath.Base(bak))
		case !os.IsNotExist(err):
			return err
		}
		tmp := filepath.Join(dir, "."+name+".tmp")
		if err := os.WriteFile(tmp, data, 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, target); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		out.Files = append(out.Files, name)
		return nil
	}
	for _, name := range modNames() {
		data, err := modFiles.ReadFile("mod/" + name)
		if err != nil {
			return out, err
		}
		if err := write(name, data); err != nil {
			return out, err
		}
	}
	info, err := json.MarshalIndent(map[string]any{"exe": exe, "version": version, "schema": ModSchema}, "", "  ")
	if err != nil {
		return out, err
	}
	if err := write("install.json", append(info, '\n')); err != nil {
		return out, err
	}
	return out, nil
}

// backupName is <file>.bak-<stamp>, with -2, -3… after it when two installs
// change the file within the same second.
func backupName(file, stamp string) (string, error) {
	name := file + ".bak-" + stamp
	for n := 2; ; n++ {
		_, err := os.Lstat(name)
		if os.IsNotExist(err) {
			return name, nil
		}
		if err != nil {
			return "", err
		}
		name = fmt.Sprintf("%s.bak-%s-%d", file, stamp, n)
	}
}

// ModFiles lists the shipped files (what Install writes, besides
// install.json).
func ModFiles() []string { return modNames() }

// modNames lists the shipped files: mod.json, main.js, then every icon
// (the mark, the toolbar's) in name order.
func modNames() []string {
	names := []string{"mod.json", "main.js"}
	icons, _ := fs.Glob(modFiles, "mod/*.svg")
	for _, icon := range icons {
		names = append(names, path.Base(icon))
	}
	return names
}

// ModFile is one of the mod's shipped files, for tests and `herdr show`.
func ModFile(name string) ([]byte, error) {
	if strings.Contains(name, "/") {
		return nil, fmt.Errorf("no mod file %q", name)
	}
	return modFiles.ReadFile("mod/" + name)
}
