package scan

import (
	"os"
	"path/filepath"

	"github.com/Relmaur/taw-fleet/internal/local"
	"github.com/Relmaur/taw-fleet/internal/paths"
)

// FleetByFolder is the settings file of the named fleet whose folder holds
// cwd, or that includes the Local site (or a theme linked into it) that
// holds cwd; "" when none does.
func FleetByFolder(p paths.Paths, cwd string) string {
	var raws []local.RawSite
	loaded := false
	for _, name := range p.FleetNames() {
		file := p.NamedFleetFile(name)
		fp, err := p.WithFleet(file)
		if err != nil {
			continue
		}
		if paths.Within(cwd, fp.FleetDir) {
			return file
		}
		if len(fp.Fleet.Include) == 0 {
			continue
		}
		if !loaded {
			raws, _ = local.LoadRegistry(p)
			loaded = true
		}
		for _, r := range raws {
			if r.Path == "" || !fp.Fleet.Has(filepath.Base(r.Path)) {
				continue
			}
			if paths.Within(cwd, r.Path) || inLinkedTheme(cwd, r.Path) {
				return file
			}
		}
	}
	return ""
}

// inLinkedTheme reports whether cwd is inside a theme linked into the site.
func inLinkedTheme(cwd, sitePath string) bool {
	dir := filepath.Join(sitePath, "app", "public", "wp-content", "themes")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Type()&os.ModeSymlink == 0 {
			continue
		}
		if target, err := filepath.EvalSymlinks(filepath.Join(dir, e.Name())); err == nil && paths.Within(cwd, target) {
			return true
		}
	}
	return false
}
