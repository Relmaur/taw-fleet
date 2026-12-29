package mcp

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// connect runs the server against a client in-process.
func connect(t *testing.T, d Deps) *sdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := sdk.NewInMemoryTransports()
	if _, err := NewServer(d).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

type calls struct{ fleet, taw, ask, do [][]string }

func fake(c *calls) Deps {
	return Deps{
		Version: "v1.18.0",
		Fleet: func(_ context.Context, args []string) (string, error) {
			c.fleet = append(c.fleet, args)
			switch args[0] {
			case "doctor":
				return `[{"code":"core.behind"}]`, errors.New("exit status 1") // JSON, then a failing exit
			case "show":
				if args[1] == "nope" {
					return "", errors.New(`no site matches "nope"`)
				}
			case "handoff":
				return "Use the update-theme skill on " + args[1] + ".", nil
			}
			return `{"sites":[]}`, nil
		},
		Ask: func(_ context.Context, args []string) (string, string, error) {
			c.ask = append(c.ask, args)
			if args[0] == "branch" {
				return "", "", errors.New("already on master")
			}
			return "Merge #12 “Update taw/core” into main? This deploys https://lsmexico.mx (production).", "", nil
		},
		Do: func(_ context.Context, args []string, progress func(string)) (string, error) {
			c.do = append(c.do, args)
			progress("Merged #12")
			return "✓ Merged #12 into main; deploying lsmexico.mx", nil
		},
		Taw: func(_ context.Context, theme string, args []string) (string, error) {
			c.taw = append(c.taw, append([]string{theme}, args...))
			return "TAW CLI v1.93.1", nil
		},
	}
}

func text(t *testing.T, r *sdk.CallToolResult) string {
	t.Helper()
	var b strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func call(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any) (*sdk.CallToolResult, string) {
	t.Helper()
	r, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return r, text(t, r)
}

func TestToolsNameTheirCommandAndWritesAreMarked(t *testing.T) {
	cs := connect(t, fake(&calls{}))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != len(Tools)+len(WriteTools) {
		t.Fatalf("%d tools, want %d", len(res.Tools), len(Tools)+len(WriteTools))
	}
	writes := map[string]bool{"taw": true}
	for _, w := range WriteTools {
		writes[w.Name] = true
	}
	for _, tl := range res.Tools {
		a := tl.Annotations
		if !strings.Contains(tl.Description, "Same as `") {
			t.Errorf("%s: its description doesn't name the command a person runs", tl.Name)
		}
		switch {
		case tl.Name == notesWrite && (a == nil || a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint || !strings.Contains(tl.Description, "doesn't ask")):
			t.Errorf("%s only adds a note: not read-only, not destructive, says it doesn't ask: %+v", tl.Name, a)
		case tl.Name == notesWrite:
		case writes[tl.Name] && (a == nil || a.ReadOnlyHint || !strings.Contains(tl.Description, "confirm")):
			t.Errorf("%s writes: it must not be read-only, and must say it asks: %+v", tl.Name, a)
		case !writes[tl.Name] && (a == nil || !a.ReadOnlyHint):
			t.Errorf("%s: not marked read-only: %+v", tl.Name, a)
		}
	}
	for _, tl := range res.Tools {
		if (tl.Name == "merge_pr" || tl.Name == "restore_site") && (tl.Annotations.DestructiveHint == nil || !*tl.Annotations.DestructiveHint) {
			t.Errorf("%s reaches production or replaces a database: destructiveHint", tl.Name)
		}
	}
}

func TestToolsRunTheCommands(t *testing.T) {
	c := &calls{}
	cs := connect(t, fake(c))
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"list_sites", map[string]any{"all": true, "offline": true}, "list --json --all --offline"},
		{"show_site", map[string]any{"site": "chcapital"}, "show chcapital --json"},
		{"doctor", map[string]any{}, "doctor --json"},
		{"doctor", map[string]any{"site": "ls-mxico"}, "doctor ls-mxico --json"},
		{"pull_requests", map[string]any{}, "prs --json"},
		{"comments", map[string]any{"site": "fsspx-taw", "offline": true}, "comments fsspx-taw --json --offline"},
		{"production", map[string]any{}, "live --json"},
		{"restore_points", map[string]any{"site": "ls-mxico"}, "restore ls-mxico --json"},
		{"monthly_report", map[string]any{"site": "ls-mxico", "month": "2026-09", "language": "es"}, "report ls-mxico --print --json --month 2026-09 --language es --no-speed"},
		{"monthly_report", map[string]any{"site": "ls-mxico", "speed": true}, "report ls-mxico --print --json"},
		{"launch_report", map[string]any{"site": "acme-bakery"}, "launch-report acme-bakery --json"},
		{"launch_report", map[string]any{"site": "acme-bakery", "theme": "acme", "no_speed": true}, "launch-report acme-bakery --json --theme acme --no-speed"},
		{"bugsmash_projects", map[string]any{}, "comments projects --json"},
		{"publish_history", map[string]any{"site": "acme-bakery"}, "publish history acme-bakery --json"},
		{"site_notes", map[string]any{"site": "acme-bakery"}, "notes acme-bakery --json"},
		{"site_notes", map[string]any{"site": "acme-bakery", "last": 3}, "notes acme-bakery --json --last 3"},
		{"add_note", map[string]any{"site": "acme-bakery", "text": " -n Client OK'd the new hero. "}, "notes acme-bakery --by claude --json -- -n Client OK'd the new hero."},
	} {
		c.fleet = nil
		r, out := call(t, cs, tc.tool, tc.args)
		if r.IsError || len(c.fleet) != 1 || strings.Join(c.fleet[0], " ") != tc.want {
			t.Errorf("%s: ran %v (error %v: %s), want %q", tc.tool, c.fleet, r.IsError, out, tc.want)
		}
	}

	// doctor's JSON comes through even though the command exits 1.
	_, out := call(t, cs, "doctor", map[string]any{})
	if out != `[{"code":"core.behind"}]` {
		t.Errorf("doctor = %q", out)
	}
	// A command that fails without JSON is a tool error, with the reason.
	r, out := call(t, cs, "show_site", map[string]any{"site": "nope"})
	if !r.IsError || !strings.Contains(out, "no site matches") {
		t.Errorf("show nope: error=%v %q", r.IsError, out)
	}
}

func TestTawAsksBeforeACommandThatWrites(t *testing.T) {
	c := &calls{}
	cs := connect(t, fake(c))
	r, out := call(t, cs, "taw", map[string]any{"theme": "chcapital", "args": []string{"--version"}})
	if r.IsError || out != "TAW CLI v1.93.1" || strings.Join(c.taw[0], " ") != "chcapital --version" {
		t.Errorf("taw --version runs at once: %v %q %v", r.IsError, out, c.taw)
	}
	for _, args := range [][]string{{"update"}, {"sync", "--apply"}, {"make:block", "Hero"}} {
		c.taw = nil
		r, out := call(t, cs, "taw", map[string]any{"theme": "chcapital", "args": args})
		if r.IsError || len(c.taw) != 0 || !strings.Contains(out, "Question: Run `taw @chcapital "+strings.Join(args, " ")+"`?") {
			t.Fatalf("%v asks first: error=%v ran=%v %q", args, r.IsError, c.taw, out)
		}
		tok := token(t, out)
		r, _ = call(t, cs, "taw", map[string]any{"theme": "chcapital", "args": args, "confirm": tok})
		if r.IsError || len(c.taw) != 1 {
			t.Errorf("%v with its token runs: %v %v", args, r.IsError, c.taw)
		}
	}
}

// token is the confirm token a question carries.
func token(t *testing.T, out string) string {
	t.Helper()
	_, after, ok := strings.Cut(out, `confirm: "`)
	tok, _, ok2 := strings.Cut(after, `"`)
	if !ok || !ok2 || tok == "" {
		t.Fatalf("no token in %q", out)
	}
	return tok
}

func TestWritesAskFirst(t *testing.T) {
	c := &calls{}
	cs := connect(t, fake(c))
	args := map[string]any{"site": "ls-mxico", "pr": 12}

	r, out := call(t, cs, "merge_pr", args)
	if r.IsError || len(c.do) != 0 || strings.Join(c.ask[0], " ") != "merge ls-mxico --pr 12" ||
		!strings.Contains(out, "Question: Merge #12") || !strings.Contains(out, "Nothing has changed yet") {
		t.Fatalf("the first call only asks: do=%v ask=%v %q", c.do, c.ask, out)
	}
	tok := token(t, out)

	// A token is for the same arguments only.
	r, out = call(t, cs, "merge_pr", map[string]any{"site": "ls-mxico", "pr": 13, "confirm": tok})
	if !r.IsError || len(c.do) != 0 || !strings.Contains(out, "isn't valid") {
		t.Errorf("another PR with the token: error=%v do=%v %q", r.IsError, c.do, out)
	}
	// That spent it: ask again, then confirm.
	_, out = call(t, cs, "merge_pr", args)
	tok = token(t, out)
	args["confirm"] = tok
	r, out = call(t, cs, "merge_pr", args)
	if r.IsError || len(c.do) != 1 || strings.Join(c.do[0], " ") != "merge ls-mxico --pr 12 --yes" || !strings.Contains(out, "Merged #12") {
		t.Errorf("confirmed: error=%v do=%v %q", r.IsError, c.do, out)
	}
	// Once only.
	r, _ = call(t, cs, "merge_pr", args)
	if !r.IsError || len(c.do) != 1 {
		t.Errorf("a token works once: do=%v", c.do)
	}

	// A command that refuses before asking says why, with no token.
	r, out = call(t, cs, "site_branch", map[string]any{"site": "chcapital"})
	if !r.IsError || !strings.Contains(out, "already on master") || strings.Contains(out, "confirm") {
		t.Errorf("site_branch: error=%v %q", r.IsError, out)
	}

	// Each tool runs its own command.
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"update_site", map[string]any{"site": "taw", "theme": "taw-theme"}, "update taw --theme taw-theme"},
		{"update_all", map[string]any{}, "update --all"},
		{"start_site", map[string]any{"site": "chcapital"}, "start chcapital"},
		{"stop_site", map[string]any{"site": "chcapital"}, "stop chcapital"},
		{"sync_apply", map[string]any{"site": "chcapital"}, "sync chcapital --apply"},
		{"pull_content", map[string]any{"site": "chcapital"}, "pull chcapital"},
		{"restore_site", map[string]any{"site": "ls-mxico"}, "restore ls-mxico latest"},
		{"create_site", map[string]any{"name": "Acme Bakery", "kind": "classic"}, "create Acme Bakery --classic --no-password"},
		{"create_repo", map[string]any{"site": "acme-bakery"}, "repo acme-bakery"},
		{"deploy_key", map[string]any{"site": "acme-bakery"}, "deploy key acme-bakery"},
		{"deploy_apply", map[string]any{"site": "acme-bakery", "profile": "kinsta", "host": "1.2.3.4", "port": "40123", "user": "acme",
			"path": "/www/acme_1/public/wp-content/themes/acme", "url": "https://acme.mx"},
			"deploy apply acme-bakery --profile kinsta --host 1.2.3.4 --port 40123 --user acme --path /www/acme_1/public/wp-content/themes/acme --url https://acme.mx"},
		{"create_repo", map[string]any{"site": "acme-bakery", "owner": "EmeLambda", "name": "bakery--theme"}, "repo acme-bakery --owner EmeLambda --name bakery--theme"},
		{"create_site", map[string]any{"name": "Acme Bakery", "kind": "block", "domain": "bakery.local", "admin_email": "a@b.co"}, "create Acme Bakery --block --domain bakery.local --admin-email a@b.co --no-password"},
		{"restore_site", map[string]any{"site": "ls-mxico", "point": "20261012-180000-update"}, "restore ls-mxico 20261012-180000-update"},
		{"purge_cache", map[string]any{"site": "acme-bakery"}, "purge acme-bakery"},
		{"trust_production", map[string]any{"site": "acme-bakery"}, "live trust acme-bakery"},
		{"publish_content", map[string]any{"site": "acme-bakery"}, "publish acme-bakery --no-review"},
		{"publish_undo", map[string]any{"site": "acme-bakery"}, "publish undo acme-bakery"},
		{"link_bugsmash", map[string]any{"site": "acme-bakery", "project": " a15552c8-a3d9-4bce-9a06-7859fbb7f27c "}, "comments link acme-bakery a15552c8-a3d9-4bce-9a06-7859fbb7f27c"},
		{"set_tags", map[string]any{"site": "acme-bakery", "tags": []string{"retainer", "client:acme"}}, "tag acme-bakery retainer client:acme"},
		{"set_tags", map[string]any{"site": "acme-bakery", "tags": []string{}}, "tag acme-bakery --clear"},
	} {
		c.ask = nil
		call(t, cs, tc.tool, tc.args)
		if len(c.ask) != 1 || strings.Join(c.ask[0], " ") != tc.want {
			t.Errorf("%s asked with %v, want %q", tc.tool, c.ask, tc.want)
		}
	}
}

func TestTokensExpire(t *testing.T) {
	now := time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC)
	tk := newTokens(func() time.Time { return now })
	tok := tk.issue("k")
	now = now.Add(tokenTTL + time.Second)
	if tk.take(tok, "k") {
		t.Error("an expired token must not work")
	}
}

func TestUpdatePrompt(t *testing.T) {
	c := &calls{}
	cs := connect(t, fake(c))
	res, err := cs.GetPrompt(context.Background(), &sdk.GetPromptParams{Name: "update_theme", Arguments: map[string]string{"site": "ls-mxico"}})
	if err != nil {
		t.Fatal(err)
	}
	tc, ok := res.Messages[0].Content.(*sdk.TextContent)
	if !ok || tc.Text != "Use the update-theme skill on ls-mxico." || strings.Join(c.fleet[0], " ") != "handoff ls-mxico" {
		t.Errorf("prompt: %+v %v", res.Messages[0], c.fleet)
	}
}

func TestResolvePrompt(t *testing.T) {
	c := &calls{}
	cs := connect(t, fake(c))
	if _, err := cs.GetPrompt(context.Background(), &sdk.GetPromptParams{Name: "resolve_comments", Arguments: map[string]string{"site": "fsspx-taw"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(c.fleet[0], " ") != "comments fsspx-taw --prompt" {
		t.Errorf("ran %v", c.fleet)
	}
}

func TestAConfirmedWriteSendsItsProgress(t *testing.T) {
	ctx := context.Background()
	st, ct := sdk.NewInMemoryTransports()
	if _, err := NewServer(fake(&calls{})).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 4)
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, &sdk.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, r *sdk.ProgressNotificationClientRequest) {
			got <- r.Params.Message
		},
	}).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	_, out := call(t, cs, "merge_pr", map[string]any{"site": "ls-mxico"})
	p := &sdk.CallToolParams{Name: "merge_pr", Arguments: map[string]any{"site": "ls-mxico", "confirm": token(t, out)}}
	p.SetProgressToken("pt-1")
	if _, err := cs.CallTool(ctx, p); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-got:
		if msg != "Merged #12" {
			t.Errorf("progress = %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Error("no progress notification")
	}
}

func TestPublishDecisionsBindTheToken(t *testing.T) {
	c := &calls{}
	cs := connect(t, fake(c))
	decisions := map[string]any{"include": []string{"post:page:about"}, "sides": map[string]any{"post:page:about": map[string]any{"fields.hero": "take"}}}
	c.ask = nil
	r, out := call(t, cs, "publish_content", map[string]any{"site": "acme-bakery", "decisions": decisions})
	if r.IsError || len(c.ask) != 1 {
		t.Fatalf("first call: %v %s", c.ask, out)
	}
	args := strings.Join(c.ask[0], " ")
	if !strings.HasPrefix(args, "publish acme-bakery --no-review --decisions ") {
		t.Fatalf("args %q", args)
	}
	file := c.ask[0][len(c.ask[0])-1]
	data, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(data), `"fields.hero":"take"`) {
		t.Fatalf("decisions file %s: %v %s", file, err, data)
	}
	if _, out := call(t, cs, "publish_content", map[string]any{"site": "acme-bakery", "decisions": map[string]any{"include": []string{"post:page:about"}, "sides": map[string]any{"post:page:about": map[string]any{"fields.hero": "maybe"}}}}); !strings.Contains(out, "keep") {
		t.Errorf("a side that isn't keep or take: %s", out)
	}
}
