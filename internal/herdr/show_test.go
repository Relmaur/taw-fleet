package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Relmaur/taw-fleet/internal/exec"
)

// TestShowSite: a notification's click, outside Herdr, opens the mod in a
// tab on the site (only once the mod is installed), then brings Herdr up.
func TestShowSite(t *testing.T) {
	app := t.TempDir()
	env := map[string]string{"HERDR_APP_HOME": app} // not inside Herdr: a click
	r := fakeHerdr(0)
	cl := client(env, r)
	if !cl.Running(context.Background()) {
		t.Fatal("Herdr answers: Running = false")
	}
	if err := cl.ShowSite(context.Background(), "default", "acme", "🌑 Personal"); !errors.Is(err, ErrNotHere) {
		t.Fatalf("without the mod: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(app, "mods", ModName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "mods", ModName, "install.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cl.ShowSite(context.Background(), "default", "acme", "🌑 Personal"); err != nil {
		t.Fatal(err)
	}
	var do, open *exec.Spec
	for _, c := range r.Calls() {
		switch {
		case c.Name == "/bin/app-cli" && c.Args[0] == "do":
			do = &c
		case c.Name == "/usr/bin/open":
			open = &c
		}
	}
	if do == nil || len(do.Args) != 3 || do.Args[1] != "tab.new" {
		t.Fatalf("tab.new: %+v", do)
	}
	var req struct {
		Mod   string         `json:"mod"`
		Name  string         `json:"name"`
		Props map[string]any `json:"props"`
	}
	if err := json.Unmarshal([]byte(do.Args[2]), &req); err != nil {
		t.Fatal(err)
	}
	// A router tab: a unique name it finds itself by, and the site.
	if req.Mod != ModName || !strings.HasPrefix(req.Name, RouterPrefix) || req.Props["route"] != true || req.Props["tab"] != req.Name ||
		req.Props["fleet"] != "default" || req.Props["site"] != "acme" || req.Props["space"] != "🌑 Personal" {
		t.Errorf("tab.new %s", do.Args[2])
	}
	if open == nil || open.Args[1] != "Herdr" {
		t.Errorf("Herdr not brought up: %+v", open)
	}

	// Herdr not running: the caller opens a window.
	down := client(env, fakeHerdr(1))
	if down.Running(context.Background()) {
		t.Error("Running with a failing status")
	}
}
