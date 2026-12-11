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
	"path/filepath"
	"slices"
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
	p := filepath.Join(c.Paths.Home, ".local", "bin", name)
	if c.Paths.LookPath != nil {
		if _, err := c.Paths.LookPath(p); err == nil {
			return p, true
		}
	}
	return "", false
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
// it, and returns its terminal's id ("" when Herdr didn't say). ErrNotHere:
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
	res, err := c.run(ctx, app, "do", "tab.new", string(body))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotHere, err)
	}
	if res.Code != 0 {
		return "", fmt.Errorf("%w: herdr-app do tab.new: %s", ErrNotHere, strings.TrimSpace(string(res.Stderr)+string(res.Stdout)))
	}
	id := terminalID(res.Stdout)
	if id != "" {
		c.label(ctx, id, t)
	}
	return id, nil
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
// object with "terminal", "terminal_id" or "id" (at the top or one level
// down), or a bare id.
func terminalID(out []byte) string {
	out = []byte(strings.TrimSpace(string(out)))
	var v any
	if json.Unmarshal(out, &v) != nil {
		if s := string(out); s != "" && !strings.ContainsAny(s, " \n{}") {
			return s
		}
		return ""
	}
	for _, k := range []string{"terminal", "terminal_id", "terminalId", "id"} {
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
