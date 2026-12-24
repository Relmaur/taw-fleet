package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Relmaur/taw-fleet/internal/config"
	"github.com/Relmaur/taw-fleet/internal/paths"
	"github.com/Relmaur/taw-fleet/internal/scan"
)

// twoFleets: the fixture plus a second TAW site, bravo, that the default
// fleet leaves out and the "other" fleet holds.
func twoFleets(t *testing.T) (def, other paths.Paths) {
	t.Helper()
	p := fixture(t)
	themes := filepath.Join(p.Home, "Local Sites", "bravo", "app", "public", "wp-content", "themes")
	write(t, filepath.Join(themes, "bravo-theme", "composer.json"), `{"name":"taw/theme","require":{"taw/core":"^1.0"}}`)
	write(t, filepath.Join(p.LocalSupport, "sites.json"), `{
	  "a1": {"id":"a1","name":"Acme","path":"~/Local Sites/acme","domain":"acme.local"},
	  "b1": {"id":"b1","name":"Bravo Co","path":"~/Local Sites/bravo","domain":"bravo.local"},
	  "p1": {"id":"p1","name":"Plain","path":"~/Local Sites/plain","domain":"plain.local"}
	}`)
	write(t, p.SettingsFile(), "[fleet]\nname = \"personal\"\nexclude = [\"bravo\"]\n\n"+
		"[sites.acme]\nproduction_url = \"https://acme.mx\"\n\n[sites.bravo]\nproduction_url = \"https://bravo.example\"\nnotes = \"bravo's own\"\n")
	// The other fleet's settings are kept in its own folder; fleets/other.toml
	// links to them.
	kept := filepath.Join(p.Home, "Work", "Other", "Fleet", "fleet.toml")
	write(t, kept, "[fleet]\nname = \"other\"\nmark = \"🟢\"\nherdr_space = \"🟢 Other\"\ndir = \"~/Work/Other/Fleet\"\ninclude = [\"bravo\"]\n\n"+
		"[sites.bravo]\nproduction_url = \"https://bravo.example\"\n")
	if err := os.MkdirAll(p.FleetsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(kept, p.NamedFleetFile("other")); err != nil {
		t.Fatal(err)
	}
	var err error
	if def, err = p.WithFleet(""); err != nil {
		t.Fatal(err)
	}
	if other, err = p.WithFleet(p.NamedFleetFile("other")); err != nil {
		t.Fatal(err)
	}
	return def, other
}

func TestFleetFlags(t *testing.T) {
	for _, c := range []struct {
		args       []string
		file, name string
		err        bool
	}{
		{[]string{"list", "--json"}, "", "", false},
		{[]string{"--config", "/x.toml", "list"}, "/x.toml", "", false},
		{[]string{"list", "--config=/x.toml"}, "/x.toml", "", false},
		{[]string{"--fleet", "ps", "doctor"}, "", "ps", false},
		{[]string{"wp", "acme", "--", "--config", "y"}, "", "", false},
		{[]string{"--fleet", "a", "--config", "b"}, "", "", true},
		{[]string{"list", "--fleet"}, "", "", true},
	} {
		file, name, err := fleetFlags(c.args)
		if (err != nil) != c.err || file != c.file || name != c.name {
			t.Errorf("%v: %q %q %v", c.args, file, name, err)
		}
	}
}

func TestSelectFleet(t *testing.T) {
	def, other := twoFleets(t)
	base := paths.ForHome(def.Home, nil)

	got, err := SelectFleet(base, []string{"--fleet", "other", "list"}, "")
	if err != nil || got.Fleet.Name != "other" || got.FleetDir != other.FleetDir {
		t.Errorf("--fleet other: %v %+v", err, got.Fleet)
	}
	got, err = SelectFleet(base, []string{"--fleet", "personal"}, "")
	if err != nil || !got.Fleet.Default {
		t.Errorf("--fleet personal: %v %+v", err, got.Fleet)
	}
	if _, err = SelectFleet(base, []string{"--fleet", "nope"}, ""); err == nil || !strings.Contains(err.Error(), "fleets: default, other") {
		t.Errorf("unknown fleet: %v", err)
	}

	got, err = SelectFleet(base, []string{"--fleet", "default"}, "")
	if err != nil || !got.Fleet.Default {
		t.Errorf("--fleet default: %v %+v", err, got.Fleet)
	}

	// No flag: the folder picks. The other fleet's folder…
	got, err = SelectFleet(base, nil, filepath.Join(other.FleetDir, "sites", "bravo"))
	if err != nil || got.Fleet.Name != "other" {
		t.Errorf("other's folder: %v %+v", err, got.Fleet)
	}
	// …anything else stays on the default fleet (a theme of another fleet's
	// site too: what taw-fleet starts there gets $TAW_FLEET_CONFIG).
	got, err = SelectFleet(base, nil, filepath.Join(def.Home, "Local Sites", "acme"))
	if err != nil || got.Fleet.File != base.Fleet.File {
		t.Errorf("acme cwd: %v %+v", err, got.Fleet)
	}
	// $TAW_FLEET_CONFIG (already applied by paths.Default) wins over the folder.
	envBase := paths.ForHome(def.Home, func(k string) string {
		if k == paths.ConfigEnv {
			return base.SettingsFile()
		}
		return ""
	})
	got, _ = SelectFleet(envBase, nil, other.FleetDir)
	if got.Fleet.Name == "other" {
		t.Error("the folder must not override $TAW_FLEET_CONFIG")
	}
}

func TestFleetsAreApart(t *testing.T) {
	def, other := twoFleets(t)

	// The default fleet doesn't see bravo: not listed, not checked, not addressable.
	out, err := run(t, def, "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Schema int    `json:"schema"`
		Fleet  string `json:"fleet"`
		Sites  []struct {
			Slug string `json:"slug"`
		} `json:"sites"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatal(err)
	}
	if list.Schema != Schema || list.Fleet != "personal" || len(list.Sites) != 1 || list.Sites[0].Slug != "acme" {
		t.Errorf("personal list = %+v", list)
	}
	if strings.Contains(out, "bravo") || strings.Contains(out, "Bravo") {
		t.Errorf("personal list mentions bravo:\n%s", out)
	}
	for _, q := range []string{"bravo", "Bravo Co", "bravo.local"} {
		if _, err := run(t, def, "show", q); err == nil || !errors.Is(err, scan.ErrOtherFleet) || err.Error() != q+": this site belongs to another fleet" {
			t.Errorf("show %s: %v", q, err)
		}
	}
	if _, err := run(t, def, "show", "nothing-here"); err == nil || errors.Is(err, scan.ErrOtherFleet) {
		t.Errorf("an unknown site isn't another fleet's: %v", err)
	}
	out, err = run(t, def, "doctor", "--json")
	if err != nil || strings.Contains(out, "bravo") {
		t.Errorf("personal doctor: %v\n%s", err, out)
	}
	cfg, err := config.Load(def)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Sites["bravo"]; ok || cfg.Sites["acme"].ProductionURL == "" {
		t.Errorf("personal settings = %+v", cfg.Sites)
	}

	// The other fleet sees only bravo, and writes into its own folder.
	out, err = run(t, other, "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	list.Sites = nil
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatal(err)
	}
	if list.Fleet != "other" || len(list.Sites) != 1 || list.Sites[0].Slug != "bravo" || strings.Contains(out, "acme") {
		t.Errorf("other list = %s", out)
	}
	if _, err := run(t, other, "show", "acme"); !errors.Is(err, scan.ErrOtherFleet) {
		t.Errorf("other show acme: %v", err)
	}
	if _, err := run(t, other, "notes", "bravo", "--by", "you", "--", "a note"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(other.FleetDir, "sites", "bravo", "notes.md")); err != nil {
		t.Errorf("the other fleet's note isn't in its folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(def.FleetDir, "sites", "bravo")); !os.IsNotExist(err) {
		t.Errorf("the other fleet wrote into the default fleet's folder: %v", err)
	}

	// init writes the other fleet's folder, its MCP server started for it.
	if _, err := run(t, other, "init"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(other.FleetDir, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mcp struct {
		Servers map[string]struct {
			Args []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &mcp); err != nil {
		t.Fatal(err)
	}
	if args := mcp.Servers["taw-fleet"].Args; !slices.Equal(args, []string{"--config", other.Fleet.File, "mcp"}) {
		t.Errorf(".mcp.json args = %v", args)
	}
	md, _ := os.ReadFile(filepath.Join(other.FleetDir, "CLAUDE.md"))
	if !strings.Contains(string(md), "**Fleet: other.**") || strings.Contains(string(md), "acme") {
		t.Errorf("CLAUDE.md:\n%s", md)
	}
}

func TestFleetsCommand(t *testing.T) {
	def, other := twoFleets(t)
	out, err := run(t, other, "fleets", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Fleet  string      `json:"fleet"`
		Fleets []FleetInfo `json:"fleets"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res.Fleet != "other" || len(res.Fleets) != 2 {
		t.Fatalf("fleets = %s", out)
	}
	// Run on the other fleet: the default fleet is listed by name only.
	p, o := res.Fleets[0], res.Fleets[1]
	if p.Name != "default" || !p.Default || p.Current || !slices.Equal(p.Args, []string{"--fleet", "default"}) || p.Folder != "" || p.Mark != "" {
		t.Errorf("default = %+v", p)
	}
	if o.Name != "other" || o.Mark != "🟢" || o.Space != "🟢 Other" || o.Default || !o.Current || len(o.Args) != 0 || o.Folder != other.FleetDir {
		t.Errorf("other = %+v", o)
	}

	// Run on the default fleet: the other is listed by name and its link.
	out, err = run(t, def, "fleets", "--json")
	if err != nil {
		t.Fatal(err)
	}
	res.Fleets = nil
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	p, o = res.Fleets[0], res.Fleets[1]
	if p.Name != "personal" || !p.Current || p.Folder != def.FleetDir {
		t.Errorf("personal = %+v", p)
	}
	if o.Name != "other" || o.Current || o.Mark != "" || o.Space != "" || !slices.Equal(o.Args, []string{"--fleet", "other"}) || o.Folder != other.FleetDir {
		t.Errorf("other from default = %+v", o)
	}
}

// TestNoOtherFleetsFile: a fleet's commands never open another fleet's
// settings. Each side runs with the other's file unreadable.
func TestNoOtherFleetsFile(t *testing.T) {
	def, other := twoFleets(t)
	lock := func(f string) func() {
		if err := os.Chmod(f, 0); err != nil {
			t.Fatal(err)
		}
		return func() { _ = os.Chmod(f, 0o644) }
	}
	unlock := lock(other.Fleet.File)
	base := paths.ForHome(def.Home, nil)
	if _, err := SelectFleet(base, nil, filepath.Join(def.Home, "Local Sites", "acme")); err != nil {
		t.Errorf("select default: %v", err)
	}
	for _, args := range [][]string{{"fleets", "--json"}, {"list", "--json"}} {
		if _, err := run(t, def, args...); err != nil {
			t.Errorf("default %v: %v", args, err)
		}
	}
	unlock()

	defer lock(def.Fleet.File)()
	if _, err := SelectFleet(base, []string{"--fleet", "other"}, ""); err != nil {
		t.Errorf("--fleet other: %v", err)
	}
	if _, err := SelectFleet(base, nil, filepath.Join(other.FleetDir, "x")); err != nil {
		t.Errorf("other's folder: %v", err)
	}
	for _, args := range [][]string{{"fleets", "--json"}, {"list", "--json"}} {
		if _, err := run(t, other, args...); err != nil {
			t.Errorf("other %v: %v", args, err)
		}
	}
}

func TestJSONEnvelope(t *testing.T) {
	var b bytes.Buffer
	d := Deps{Paths: paths.ForHome(t.TempDir(), nil)}
	if err := d.writeJSON(&b, struct {
		Z string `json:"z"`
		A string `json:"a"`
	}{"1", "<&>"}); err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"schema\": 1,\n  \"fleet\": \"default\",\n  \"z\": \"1\",\n  \"a\": \"<&>\"\n}\n"
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
	b.Reset()
	if err := d.writeJSON(&b, struct{}{}); err != nil || b.String() != "{\n  \"schema\": 1,\n  \"fleet\": \"default\"\n}\n" {
		t.Errorf("empty: %v %q", err, b.String())
	}
	if err := d.writeJSON(&b, []int{1}); err == nil {
		t.Error("a list must go through writeJSONAs")
	}
	if err := d.writeJSON(&b, map[string]int{"schema": 2}); err == nil {
		t.Error("an output can't bring its own schema")
	}
}
