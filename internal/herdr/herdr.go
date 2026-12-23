// Package herdr opens taw-fleet's terminals as tabs of Herdr (a terminal
// multiplexer and session manager) when taw-fleet runs inside one, instead
// of new terminal windows. Everything goes through Herdr's own commands
// (herdr-app, hc) with argument lists; when they don't answer, the caller
// falls back to a window.
package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Relmaur/taw-fleet/internal/exec"
	"github.com/Relmaur/taw-fleet/internal/paths"
)

// ErrNotHere means taw-fleet isn't running inside Herdr, or Herdr didn't
// answer: open a window as before.
var ErrNotHere = errors.New("not inside Herdr")

// Kinds are what a tab taw-fleet opens is for (its role label is
// fleet-<kind>). Never "fleet" alone: Herdr's desk uses role=fleet for the
// dashboard itself.
var Kinds = []string{"chat", "handoff", "update", "work", "run"}

// Tab is a terminal to open.
type Tab struct {
	Name   string   // short, for Herdr's sidebar: "chat", "update acme", "vite acme"
	Folder string   // its working folder
	Argv   []string // what it runs
	Kind   string   // one of Kinds
	Site   string   // the site's folder; "" for the whole fleet
	Fleet  string   // the fleet's name
	Focus  bool     // switch to it
}

// Client talks to Herdr.
type Client struct {
	Paths paths.Paths
	Exec  exec.Runner
	Wait  func(time.Duration) // between looks for a new tab's terminal; nil = time.Sleep
}

// Inside reports whether taw-fleet runs in a Herdr terminal (its
// environment says so; Open still asks Herdr).
func (c Client) Inside() bool {
	return c.Paths.Getenv("HERDR_ENV") == "1" || c.Paths.Getenv("HC_TERMINAL_ID") != ""
}

// tool finds one of Herdr's commands: on PATH, else in ~/.local/bin.
func (c Client) tool(name string) (string, bool) {
	if p, err := c.Paths.LookPath(name); err == nil {
		return p, true
	}
	// A notification's click runs with a short PATH: look where installers
	// put it too.
	for _, p := range []string{filepath.Join(c.Paths.Home, ".local", "bin", name), "/opt/homebrew/bin/" + name, "/usr/local/bin/" + name} {
		if c.Paths.LookPath != nil {
			if _, err := c.Paths.LookPath(p); err == nil {
				return p, true
			}
		}
	}
	return "", false
}

// Running reports whether Herdr answers from outside it (a notification's
// click): herdr-app is there and its status succeeds.
func (c Client) Running(ctx context.Context) bool {
	app, ok := c.tool("herdr-app")
	if !ok {
		return false
	}
	res, err := c.run(ctx, app, "status")
	return err == nil && res.Code == 0
}

// RouterPrefix starts the name of the mod's router tab: a short-lived tab
// that finds the one dashboard tab (main.js ROUTER, routeTo).
const RouterPrefix = "TAW Fleet ·"

// ShowSite shows a site in Herdr's one TAW Fleet tab, then brings Herdr to
// the front. Outside Herdr, taw-fleet can't see its tabs, so it opens the
// mod's router tab (a unique name, props route/tab/fleet/site/space: the
// fleet's herdr_space, by name): the router hands the site to the dashboard
// tab already open and closes, or becomes the dashboard in the fleet's
// space. ErrNotHere: the mod isn't installed, or Herdr didn't answer.
func (c Client) ShowSite(ctx context.Context, fleet, site, space string) error {
	if _, err := os.Stat(filepath.Join(ModDir(c.Paths), "install.json")); err != nil {
		return fmt.Errorf("%w: the Herdr Integration isn't installed", ErrNotHere)
	}
	app, ok := c.tool("herdr-app")
	if !ok {
		return ErrNotHere
	}
	name := RouterPrefix + "mac-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	props := map[string]any{"route": true, "tab": name, "fleet": fleet, "site": site, "space": space}
	body, err := json.Marshal(map[string]any{"mod": ModName, "name": name, "props": props})
	if err != nil {
		return err
	}
	res, err := c.run(ctx, app, "do", "tab.new", string(body))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotHere, err)
	}
	if res.Code != 0 {
		return fmt.Errorf("%w: herdr-app do tab.new: %s", ErrNotHere, strings.TrimSpace(string(res.Stderr)+string(res.Stdout)))
	}
	_, _ = c.run(ctx, "/usr/bin/open", "-a", "Herdr")
	return nil
}

// Available reports whether Herdr answers here: inside one, and herdr-app
// status succeeds.
func (c Client) Available(ctx context.Context) bool {
	if !c.Inside() {
		return false
	}
	app, ok := c.tool("herdr-app")
	if !ok {
		return false
	}
	res, err := c.run(ctx, app, "status")
	return err == nil && res.Code == 0
}

// Open opens the tab in the space of the terminal taw-fleet runs in, labels
// it, and returns its terminal's id ("" when it couldn't be told apart, and
// then nothing is labelled). ErrNotHere:
// not inside Herdr, or Herdr didn't answer.
func (c Client) Open(ctx context.Context, t Tab) (string, error) {
	if !slices.Contains(Kinds, t.Kind) {
		return "", fmt.Errorf("herdr: tab kind %q isn't one of %s", t.Kind, strings.Join(Kinds, ", "))
	}
	if len(t.Argv) == 0 {
		return "", errors.New("herdr: a tab needs something to run")
	}
	if !c.Available(ctx) {
		return "", ErrNotHere
	}
	app, _ := c.tool("herdr-app")
	req := map[string]any{"name": t.Name, "folder": t.Folder, "argv": t.Argv, "focus": t.Focus}
	if space := c.space(ctx); space != "" {
		req["space"] = space
	}
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	before, listed := c.terminals(ctx)
	res, err := c.run(ctx, app, "do", "tab.new", string(body))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotHere, err)
	}
	if res.Code != 0 {
		return "", fmt.Errorf("%w: herdr-app do tab.new: %s", ErrNotHere, strings.TrimSpace(string(res.Stderr)+string(res.Stdout)))
	}
	id := terminalID(res.Stdout)
	if id == "" && listed {
		id = c.newTerminal(ctx, before, t)
	}
	if id != "" {
		c.label(ctx, id, t)
	}
	return id, nil
}

// terminal is one terminal in `hc ls --json`; other keys are ignored.
type terminal struct {
	Address string   `json:"address"`
	State   string   `json:"state"`
	Argv    []string `json:"argv"`
	Cwd     string   `json:"cwd"`
}

// terminals lists Herdr's terminals by address; false when hc didn't answer.
func (c Client) terminals(ctx context.Context) (map[string]terminal, bool) {
	hc, ok := c.tool("hc")
	if !ok {
		return nil, false
	}
	res, err := c.run(ctx, hc, "ls", "--json")
	if err != nil || res.Code != 0 {
		return nil, false
	}
	var doc struct {
		Terminals []terminal `json:"terminals"`
	}
	if json.Unmarshal(res.Stdout, &doc) != nil {
		return nil, false
	}
	out := make(map[string]terminal, len(doc.Terminals))
	for _, t := range doc.Terminals {
		if t.Address != "" {
			out[t.Address] = t
		}
	}
	return out, true
}

// newTerminal finds the tab's terminal: tab.new answers only {"ok":true},
// so it's the live terminal that wasn't there before. With several, the
// one running the tab's argv (else in its folder); none when that's still
// unclear, so no other terminal is ever labelled.
func (c Client) newTerminal(ctx context.Context, before map[string]terminal, t Tab) string {
	wait := c.Wait
	if wait == nil {
		wait = time.Sleep
	}
	for try := 0; try < 10; try++ {
		if try > 0 {
			wait(200 * time.Millisecond)
		}
		now, ok := c.terminals(ctx)
		if !ok {
			return ""
		}
		var fresh []terminal
		for addr, term := range now {
			if _, old := before[addr]; !old && term.State == "live" {
				fresh = append(fresh, term)
			}
		}
		if id := pick(fresh, t); id != "" {
			return id
		}
	}
	return ""
}

func pick(fresh []terminal, t Tab) string {
	if len(fresh) == 1 {
		return fresh[0].Address
	}
	for _, match := range []func(terminal) bool{
		func(x terminal) bool { return slices.Equal(x.Argv, t.Argv) },
		func(x terminal) bool { return t.Folder != "" && x.Cwd == t.Folder },
	} {
		var hits []string
		for _, x := range fresh {
			if match(x) {
				hits = append(hits, x.Address)
			}
		}
		if len(hits) == 1 {
			return hits[0]
		}
	}
	return ""
}

// space is the Herdr space of the terminal taw-fleet runs in ("" unknown:
// Herdr picks).
func (c Client) space(ctx context.Context) string {
	me := c.Paths.Getenv("HC_TERMINAL_ID")
	hc, ok := c.tool("hc")
	if me == "" || !ok {
		return ""
	}
	res, err := c.run(ctx, hc, "get", me, "--json")
	if err != nil || res.Code != 0 {
		return ""
	}
	var v any
	if json.Unmarshal(res.Stdout, &v) != nil {
		return ""
	}
	return find(v, "herdr.space")
}

// Labels are a tab's hc labels: role=fleet-<kind>, site=<site> (for a
// site), fleet=<fleet>.
func Labels(t Tab) []string {
	out := []string{"role=fleet-" + t.Kind}
	if t.Site != "" {
		out = append(out, "site="+t.Site)
	}
	if t.Fleet != "" {
		out = append(out, "fleet="+t.Fleet)
	}
	return out
}

// label puts the tab's labels on its terminal. A failure only loses the
// labels: the tab is open.
func (c Client) label(ctx context.Context, id string, t Tab) {
	hc, ok := c.tool("hc")
	if !ok {
		return
	}
	_, _ = c.run(ctx, hc, append([]string{"label", id}, Labels(t)...)...)
}

func (c Client) run(ctx context.Context, name string, args ...string) (exec.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.Exec.Run(ctx, exec.Spec{Name: name, Args: args})
}

// terminalID reads the new tab's terminal id from tab.new's answer: a JSON
// object with "terminal", "terminal_id" or "terminalId", should Herdr ever
// say it; today it answers {"ok":true}, and newTerminal finds it.
func terminalID(out []byte) string {
	var v any
	if json.Unmarshal(out, &v) != nil {
		return ""
	}
	for _, k := range []string{"terminal", "terminal_id", "terminalId"} {
		if id := find(v, k); id != "" {
			return id
		}
	}
	return ""
}

// find returns the first string (or number) value under key, searching
// objects breadth first.
func find(v any, key string) string {
	queue := []any{v}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		m, ok := cur.(map[string]any)
		if !ok {
			continue
		}
		switch x := m[key].(type) {
		case string:
			if x != "" {
				return x
			}
		case float64:
			return fmt.Sprint(x)
		case map[string]any:
			if id, ok := x["id"].(string); ok {
				return id
			}
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			queue = append(queue, m[k])
		}
	}
	return ""
}
