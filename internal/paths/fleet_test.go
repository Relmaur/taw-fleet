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
	writeFile(t, p.SettingsFile(), "editor = \"code\"\n[fleet]\nname = \"personal\"\nmark = \"🌑\"\ndir = \"~/Fleet\"\nexclude = [\"parallel-plus\"]\n")
	got, err = p.WithFleet("")
	if err != nil {
		t.Fatal(err)
	}
	if got.Fleet.Name != "personal" || got.Fleet.Mark != "🌑" || got.FleetDir != filepath.Join(home, "Fleet") || got.DataDir != p.DataDir {
		t.Errorf("named default = %+v", got)
	}
	if got.Fleet.Has("parallel-plus") || !got.Fleet.Has("acme") {
		t.Error("exclude")
	}
}

func TestNamedFleetHasItsOwnState(t *testing.T) {
	home := t.TempDir()
	p := ForHome(home, nil)
	file := p.NamedFleetFile("parallelstaff")
	writeFile(t, file, "[fleet]\nname = \"parallelstaff\"\nmark = \"🟢\"\ndir = \"~/Work/PS/Fleet\"\ninclude = [\"parallel-plus\"]\n")
	got, err := p.WithFleet(file)
	if err != nil {
		t.Fatal(err)
	}
	if got.Fleet.Default || got.Fleet.Name != "parallelstaff" || got.FleetDir != filepath.Join(home, "Work", "PS", "Fleet") {
		t.Errorf("fleet = %+v, dir %s", got.Fleet, got.FleetDir)
	}
	for name, pair := range map[string][2]string{
		"cache":  {got.CacheDir, filepath.Join(p.CacheDir, "fleets", "parallelstaff")},
		"data":   {got.DataDir, filepath.Join(p.DataDir, "fleets", "parallelstaff")},
		"config": {got.ConfigDir, filepath.Join(p.SettingsDir, "fleets", "parallelstaff")},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s = %s, want %s", name, pair[0], pair[1])
		}
	}
	if !got.Fleet.Has("parallel-plus") || got.Fleet.Has("acme") {
		t.Error("include")
	}
	if a := got.Args(); !slices.Equal(a, []string{"--config", file}) {
		t.Errorf("args = %v", a)
	}
	if e := got.Env(); !slices.Equal(e, []string{ConfigEnv + "=" + file}) {
		t.Errorf("env = %v", e)
	}
	if n := p.FleetNames(); !slices.Equal(n, []string{"parallelstaff"}) {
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
		"[fleet]\nname = \"personal\"\ndir = \"~/X\"\n":                            "is the default fleet's",
		"[fleet]\nname = \"x\"\ndir = \"~/TAW Fleet/x\"\n":                         "inside the default fleet's folder",
		"[fleet]\nname = \"x\"\ndir = \"rel\"\n":                                   "must be a full path",
		"[fleet]\nname = \"X Y\"\ndir = \"~/X\"\n":                                 "fleet name",
		"[fleet]\nname = \"x\"\ndir = \"~/X\"\ninclude=[\"a\"]\nexclude=[\"b\"]\n": "not both",
		"[fleet]\nname = \"x\"\ndir = \"~/X\"\ninclude=[\"../a\"]\n":               "isn't a Local site folder",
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
