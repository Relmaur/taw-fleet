package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Relmaur/taw-fleet/internal/herdr"
	"github.com/Relmaur/taw-fleet/internal/paths"
	"github.com/Relmaur/taw-fleet/internal/watch"
)

func TestHerdrInstall(t *testing.T) {
	p := fixture(t)
	app := filepath.Join(p.Home, ".config", "herdr-app")
	// Herdr's own files and another mod stay as they are.
	write(t, filepath.Join(app, "mods", "files", "main.js"), "// someone else's\n")
	write(t, filepath.Join(app, "settings.json"), "{}\n")

	out, err := run(t, p, "herdr", "install", "--where")
	if err != nil || strings.TrimSpace(out) != filepath.Join(app, "mods", "taw-fleet") {
		t.Fatalf("--where: %q %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(app, "mods", "taw-fleet")); !os.IsNotExist(err) {
		t.Fatal("--where must change nothing")
	}

	if out, err = run(t, p, "herdr", "install"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Installed the Herdr Integration") {
		t.Errorf("out = %q", out)
	}
	dir := filepath.Join(app, "mods", "taw-fleet")
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	want := append([]string{"install.json"}, herdr.ModFiles()...)
	slices.Sort(want)
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("files = %v, want %v (no temporary file may stay)", names, want)
	}
	// Every icon main.js draws ships with it.
	js, _ := herdr.ModFile("main.js")
	for _, m := range regexp.MustCompile(`"((?:tool|sec)-[a-z-]+)"`).FindAllStringSubmatch(string(js), -1) {
		if !slices.Contains(want, m[1]+".svg") {
			t.Errorf("main.js draws %s.svg, which isn't shipped", m[1])
		}
	}
	for _, name := range herdr.ModFiles() {
		got, _ := os.ReadFile(filepath.Join(dir, name))
		want, _ := herdr.ModFile(name)
		if string(got) != string(want) {
			t.Errorf("%s differs from the shipped one", name)
		}
	}
	var info struct {
		Exe     string `json:"exe"`
		Version string `json:"version"`
		Schema  int    `json:"schema"`
	}
	data, _ := os.ReadFile(filepath.Join(dir, "install.json"))
	if err := json.Unmarshal(data, &info); err != nil || info.Exe == "" || info.Version != "1.2.3" || info.Schema != Schema {
		t.Errorf("install.json = %s (%v)", data, err)
	}
	// --exe names a build being tried; it must be a program.
	tried := filepath.Join(p.Home, "build", "taw-fleet")
	write(t, tried, "#!/bin/sh\n")
	if err := os.Chmod(tried, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, p, "herdr", "install", "--exe", tried); err != nil {
		t.Fatal(err)
	}
	first := data
	data, _ = os.ReadFile(filepath.Join(dir, "install.json"))
	if err := json.Unmarshal(data, &info); err != nil || info.Exe != tried {
		t.Errorf("--exe: install.json = %s", data)
	}
	// Only install.json changed: it alone is backed up, holding what it held.
	baks, _ := filepath.Glob(filepath.Join(dir, "*.bak-*"))
	if len(baks) != 1 || !regexp.MustCompile(`/install\.json\.bak-\d{8}-\d{6}$`).MatchString(baks[0]) {
		t.Fatalf("backups = %v, want install.json's alone", baks)
	}
	if b, _ := os.ReadFile(baks[0]); string(b) != string(first) {
		t.Errorf("the backup holds %s, want the old %s", b, first)
	}
	// The same again changes nothing, so nothing more is backed up.
	if _, err := run(t, p, "herdr", "install", "--exe", tried); err != nil {
		t.Fatal(err)
	}
	if again, _ := filepath.Glob(filepath.Join(dir, "*.bak-*")); len(again) != 1 {
		t.Errorf("an unchanged install backed up %v", again)
	}
	if _, err := run(t, p, "herdr", "install", "--exe", filepath.Join(p.Home, "nope")); err == nil {
		t.Error("--exe must name a program")
	}
	if b, _ := os.ReadFile(filepath.Join(app, "mods", "files", "main.js")); string(b) != "// someone else's\n" {
		t.Error("another mod changed")
	}
	if b, _ := os.ReadFile(filepath.Join(app, "settings.json")); string(b) != "{}\n" {
		t.Error("Herdr's settings changed")
	}
}

func TestHerdrInstallAppHome(t *testing.T) {
	home := t.TempDir()
	p := paths.ForHome(home, func(k string) string {
		if k == "HERDR_APP_HOME" {
			return "~/elsewhere"
		}
		return ""
	})
	if got := herdr.ModDir(p); got != filepath.Join(home, "elsewhere", "mods", "taw-fleet") {
		t.Errorf("mod dir = %s", got)
	}
}

// TestModContract: what the mod promises (taw-fleet-herdr spec, part C).
func TestModContract(t *testing.T) {
	if herdr.ModSchema != Schema {
		t.Fatalf("the mod reads schema %d, taw-fleet prints %d", herdr.ModSchema, Schema)
	}
	js, err := herdr.ModFile("main.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	if m := regexp.MustCompile(`const SCHEMA = (\d+);`).FindStringSubmatch(src); m == nil || m[1] != "1" {
		t.Errorf("main.js SCHEMA = %v", m)
	}
	// Every taw-fleet it runs is a --json read with the fleet's args.
	for _, call := range regexp.MustCompile(`tf\(this\.exe, \[([^\]]*)\]`).FindAllStringSubmatch(src, -1) {
		if !strings.Contains(call[1], `"--json"`) {
			t.Errorf("a read without --json: %s", call[0])
		}
		if !strings.Contains(call[1], "args") && !strings.HasPrefix(call[1], `"fleets"`) {
			t.Errorf("a read without the fleet's args: %s", call[0])
		}
	}
	// The toasts' levels name watch's own event kinds, and what they read of
	// watch status --json is still there.
	known := []string{watch.DeployFailed, watch.CIFailed, watch.UpdateReady, watch.ProductionDown,
		watch.ProductionUp, watch.ProductionUnverified, watch.CommentsNew, watch.ReportReady}
	level := regexp.MustCompile(`(?s)const LEVEL = \{(.*?)\};`).FindStringSubmatch(src)
	if level == nil {
		t.Fatal("main.js has no LEVEL")
	}
	for _, k := range regexp.MustCompile(`"([a-z]+\.[a-z]+)":`).FindAllStringSubmatch(level[1], -1) {
		if !slices.Contains(known, k[1]) {
			t.Errorf("LEVEL names %q, not a watch event kind", k[1])
		}
	}
	if !strings.Contains(src, `"watch", "status", "--json"`) || !strings.Contains(src, "st.recent") || !strings.Contains(src, "st.log") {
		t.Error("main.js no longer reads watch status --json's recent and log")
	}
	// What the desk relies on (docs/json-contract.md, "Shared with the desk"):
	// the shared records' names, the show command, the icon every toast has.
	for _, want := range []string{`const ALERTS = "taw-fleet.alerts";`, `const SHOW = "taw-fleet.show";`, `c === "show"`,
		`const ICON = "mods/` + herdr.ModName + `/icon.svg";`, `notify({ icon: ICON, ...n })`,
		`const ROUTER = "` + herdr.RouterPrefix + `";`} {
		if !strings.Contains(src, want) {
			t.Errorf("main.js lost %s", want)
		}
	}
	// The palette's TAW Fleet opens a router tab: one dashboard tab, ever.
	mj, err := herdr.ModFile("mod.json")
	if err != nil {
		t.Fatal(err)
	}
	var routerMod struct {
		Palette []struct {
			Title string `json:"title"`
			Args  struct {
				Name  string         `json:"name"`
				Props map[string]any `json:"props"`
			} `json:"args"`
		} `json:"palette"`
	}
	if err := json.Unmarshal(mj, &routerMod); err != nil {
		t.Fatal(err)
	}
	for _, e := range routerMod.Palette {
		if e.Title == "TAW Fleet" && (!strings.HasPrefix(e.Args.Name, herdr.RouterPrefix) || e.Args.Props["route"] != true || e.Args.Props["tab"] != e.Args.Name) {
			t.Errorf("the palette's TAW Fleet isn't a router tab: %+v", e.Args)
		}
	}
	if regexp.MustCompile(`[^.\w]notify\(\{`).MatchString(strings.Replace(src, `notify({ icon: ICON, ...n })`, "", 1)) {
		t.Error("a notify() without the icon: use toast()")
	}
	// Colors from theme() only; timers through cx; never role=fleet alone.
	for _, bad := range []*regexp.Regexp{
		regexp.MustCompile(`["'` + "`" + `]#[0-9a-fA-F]{3,8}["'` + "`" + `]`),
		regexp.MustCompile(`rgba?\(`),
		regexp.MustCompile(`setTimeout|setInterval`),
		regexp.MustCompile(`role=fleet["'` + "`" + `]`),
	} {
		if loc := bad.FindString(src); loc != "" {
			t.Errorf("main.js has %q", loc)
		}
	}
	// Every tab is labelled role=fleet-<kind>, its kind one of herdr.Kinds.
	if !strings.Contains(src, "`role=fleet-${kind}`") {
		t.Error("tabs must be labelled role=fleet-<kind>")
	}
	var kinds []string
	if m := regexp.MustCompile(`const KINDS = \[([^\]]*)\];`).FindStringSubmatch(src); m != nil {
		for _, k := range strings.Split(m[1], ",") {
			kinds = append(kinds, strings.Trim(strings.TrimSpace(k), `"`))
		}
	}
	if !slices.Equal(kinds, herdr.Kinds) {
		t.Errorf("main.js KINDS = %v, herdr.Kinds = %v", kinds, herdr.Kinds)
	}
	for _, re := range []string{`cliTab\([^,]+, "([^"]*)"`, `site: [^,]+, kind: "([^"]*)"`, `\.claude\([^;]*?, "([^"]*)", (?:""|prompt)`} {
		for _, k := range regexp.MustCompile(re).FindAllStringSubmatch(src, -1) {
			if !slices.Contains(herdr.Kinds, k[1]) {
				t.Errorf("a tab of kind %q: %s", k[1], k[0])
			}
		}
	}
	if !strings.Contains(src, `claude(r.fleet, r.theme?.real_path ?? r.site.path, r.site.slug, "chat"`) {
		t.Error("Claude here must be a chat tab")
	}
	if !strings.Contains(src, `"handoff", prompt`) {
		t.Error("Claude with a prompt must be a handoff tab")
	}

	raw, err := herdr.ModFile("mod.json")
	if err != nil {
		t.Fatal(err)
	}
	var mod struct {
		Place   string `json:"place"`
		Palette []struct {
			Title   string         `json:"title"`
			Command string         `json:"command"`
			Args    map[string]any `json:"args"`
			Group   string         `json:"group"`
		} `json:"palette"`
	}
	if err := json.Unmarshal(raw, &mod); err != nil {
		t.Fatal(err)
	}
	if mod.Place != "none" || len(mod.Palette) == 0 {
		t.Errorf("mod.json = %s", raw)
	}
	for _, e := range mod.Palette {
		if e.Group != "TAW Fleet" {
			t.Errorf("%s: group %q", e.Title, e.Group)
		}
		if cmd, ok := strings.CutPrefix(e.Command, "taw-fleet."); ok {
			if !strings.Contains(src, `c === "`+cmd+`"`) {
				t.Errorf("%s: main.js doesn't listen for %q", e.Title, cmd)
			}
		} else if e.Command != "tab.new" || e.Args["mod"] != "taw-fleet" {
			t.Errorf("%s: %s %v", e.Title, e.Command, e.Args)
		}
	}
}
