package paths

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultFleetKeepsClassicPaths(t *testing.T) {
	home := t.TempDir()
	p := ForHome(home, nil)
	got, err := p.WithFleet("")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Fleet.Default || got.Fleet.Name != DefaultFleetName || got.Fleet.File != p.SettingsFile() {
		t.Errorf("fleet = %+v", got.Fleet)
	}
	if got.CacheDir != p.CacheDir || got.DataDir != p.DataDir || got.ConfigDir != p.ConfigDir || got.FleetDir != filepath.Join(home, "TAW Fleet") {
		t.Errorf("default fleet moved a folder: %+v", got)
	}
	if got.Env() != nil || got.Args() != nil {
		t.Errorf("default fleet needs no env/args: %v %v", got.Env(), got.Args())
	}

	// Its [fleet] table names it, moves its folder and leaves a site out, but
	// its state stays where it was (no migration).
	writeFile(t, p.SettingsFile(), "editor = \"code\"\n[fleet]\nname = \"personal\"\nmark = \"🌑\"\nherdr_space = \"🌑 Personal\"\ndir = \"~/Fleet\"\nexclude = [\"acme-site\"]\n")
	got, err = p.WithFleet("")
	if err != nil {
		t.Fatal(err)
	}
	if got.Fleet.Name != "personal" || got.Fleet.Mark != "🌑" || got.Fleet.HerdrSpace != "🌑 Personal" || got.FleetDir != filepath.Join(home, "Fleet") || got.DataDir != p.DataDir {
		t.Errorf("named default = %+v", got)
	}
	if got.Fleet.Has("acme-site") || !got.Fleet.Has("acme") {
		t.Error("exclude")
	}
}

func TestNamedFleetHasItsOwnState(t *testing.T) {
	home := t.TempDir()
	p := ForHome(home, nil)
	file := p.NamedFleetFile("acme-studio")
	writeFile(t, file, "[fleet]\nname = \"acme-studio\"\nmark = \"🟢\"\ndir = \"~/Work/Acme/Fleet\"\ninclude = [\"acme-site\"]\n")
	got, err := p.WithFleet(file)
	if err != nil {
		t.Fatal(err)
	}
	if got.Fleet.Default || got.Fleet.Name != "acme-studio" || got.FleetDir != filepath.Join(home, "Work", "Acme", "Fleet") {
		t.Errorf("fleet = %+v, dir %s", got.Fleet, got.FleetDir)
	}
	for name, pair := range map[string][2]string{
		"cache":  {got.CacheDir, filepath.Join(p.CacheDir, "fleets", "acme-studio")},
		"data":   {got.DataDir, filepath.Join(p.DataDir, "fleets", "acme-studio")},
		"config": {got.ConfigDir, filepath.Join(p.SettingsDir, "fleets", "acme-studio")},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s = %s, want %s", name, pair[0], pair[1])
		}
	}
	if !got.Fleet.Has("acme-site") || got.Fleet.Has("acme") {
		t.Error("include")
	}
	if a := got.Args(); !slices.Equal(a, []string{"--config", file}) {
		t.Errorf("args = %v", a)
	}
	if e := got.Env(); !slices.Equal(e, []string{ConfigEnv + "=" + file}) {
		t.Errorf("env = %v", e)
	}
	if n := p.FleetNames(); !slices.Equal(n, []string{"acme-studio"}) {
		t.Errorf("names = %v", n)
	}
}

func TestNamedFleetRefusals(t *testing.T) {
	home := t.TempDir()
	p := ForHome(home, nil)
	writeFile(t, p.SettingsFile(), "[fleet]\nname = \"personal\"\n")
	cases := map[string]string{
		"[fleet]\ndir = \"~/X\"\n":                                                 "need [fleet] name",
		"[fleet]\nname = \"x\"\n":                                                  "need [fleet] dir",
		"[fleet]\nname = \"x\"\ndir = \"~/TAW Fleet/x\"\n":                         "overlaps taw-fleet's own folder",
		"[fleet]\nname = \"x\"\ndir = \"~\"\n":                                     "overlaps taw-fleet's own folder",
		"[fleet]\nname = \"x\"\ndir = \"rel\"\n":                                   "must be a full path",
		"[fleet]\nname = \"X Y\"\ndir = \"~/X\"\n":                                 "fleet name",
		"[fleet]\nname = \"x\"\ndir = \"~/X\"\ninclude=[\"a\"]\nexclude=[\"b\"]\n": "not both",
		"[fleet]\nname = \"x\"\ndir = \"~/X\"\ninclude=[\"../a\"]\n":               "isn't a Local site folder",
		"[fleet]\nname = \"x\"\ndir = \"~/X\"\nherdr_space = \"a\\tb\"\n":          "herdr_space",
	}
	for body, want := range cases {
		file := filepath.Join(home, "f.toml")
		writeFile(t, file, body)
		if _, err := p.WithFleet(file); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", body, err, want)
		}
	}
	if _, err := p.WithFleet(filepath.Join(home, "missing.toml")); err == nil {
		t.Error("a missing fleet file must fail")
	}
	// In fleets/, the name is the file's.
	writeFile(t, p.NamedFleetFile("y"), "[fleet]\nname = \"x\"\ndir = \"~/X\"\n")
	if _, err := p.WithFleet(p.NamedFleetFile("y")); err == nil || !strings.Contains(err.Error(), "must match the file's name") {
		t.Errorf("name vs file: %v", err)
	}
}

func TestFleetByFolder(t *testing.T) {
	home := t.TempDir()
	p := ForHome(home, nil)
	kept := filepath.Join(home, "Work", "Acme Studio", "Fleet", "fleet.toml")
	writeFile(t, kept, "[fleet]\nname = \"acme-studio\"\ndir = \"~/Work/Acme Studio/Fleet\"\n")
	if err := os.MkdirAll(p.FleetsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(kept, p.NamedFleetFile("acme-studio")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, p.NamedFleetFile("plain"), "[fleet]\nname = \"plain\"\ndir = \"~/Work/Plain\"\n")
	// Neither file is read to find the folder.
	for _, f := range []string{kept, p.NamedFleetFile("plain")} {
		if err := os.Chmod(f, 0); err != nil {
			t.Fatal(err)
		}
	}
	if got := p.FleetByFolder(filepath.Join(home, "Work", "Acme Studio", "Fleet", "sites")); got != p.NamedFleetFile("acme-studio") {
		t.Errorf("linked fleet: %q", got)
	}
	if got := p.FleetByFolder(filepath.Join(home, "Work", "Plain")); got != "" {
		t.Errorf("a plain file is found only by --fleet: %q", got)
	}
	if got := p.FleetByFolder(home); got != "" {
		t.Errorf("home: %q", got)
	}
	if d := p.LinkedFleetDir("acme-studio"); d != filepath.Dir(kept) {
		t.Errorf("linked dir = %q", d)
	}
}

func TestWithin(t *testing.T) {
	for _, c := range []struct {
		path, dir string
		want      bool
	}{
		{"/a/b", "/a/b", true}, {"/a/b/c", "/a/b", true}, {"/a/bc", "/a/b", false}, {"/a", "/a/b", false},
	} {
		if got := Within(c.path, c.dir); got != c.want {
			t.Errorf("Within(%q, %q) = %v", c.path, c.dir, got)
		}
	}
}
