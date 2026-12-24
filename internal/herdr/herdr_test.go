package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Relmaur/taw-fleet/internal/exec"
	"github.com/Relmaur/taw-fleet/internal/paths"
)

// fakeHerdr answers like Herdr: status ok, the dashboard's terminal t1 in
// space s1; tab.new answers {"ok":true} and the terminal list then has the
// new tab's terminal t9 (live, running /bin/sh …), plus t2 that finished.
func fakeHerdr(statusCode int) *exec.FakeRunner {
	return fakeHerdrWith(statusCode, 0, `{"address":"t9","state":"live","argv":["/bin/sh","/C/x.command"],"cwd":"/T/acme","labels":{}}`)
}

// fakeHerdrWith: the new terminals (JSON objects) show up in the list only
// after `late` more looks.
func fakeHerdrWith(statusCode, late int, fresh ...string) *exec.FakeRunner {
	opened, looks := false, 0
	return &exec.FakeRunner{Script: func(s exec.Spec) (exec.Result, error) {
		switch {
		case strings.HasSuffix(s.Name, "/app-cli") && s.Args[0] == "status":
			return exec.Result{Code: statusCode}, nil
		case strings.HasSuffix(s.Name, "/term-cli") && s.Args[0] == "get":
			return exec.Result{Stdout: []byte(`{"address":"t1","labels":{"herdr.space":"s1","herdr.tab":"tab1","role":"fleet"},"state":"live"}`)}, nil
		case strings.HasSuffix(s.Name, "/term-cli") && s.Args[0] == "ls":
			list := []string{`{"address":"t1","state":"live","argv":["taw-fleet"],"cols":80}`}
			if opened {
				list = append(list, `{"address":"t2","state":"finished","argv":["/bin/sh","/C/x.command"]}`)
				if looks++; looks > late {
					list = append(list, fresh...)
				}
			}
			return exec.Result{Stdout: []byte(`{"terminals":[` + strings.Join(list, ",") + `]}`)}, nil
		case strings.HasSuffix(s.Name, "/app-cli") && s.Args[0] == "do":
			opened = true
			return exec.Result{Stdout: []byte(`{"ok":true}`)}, nil
		}
		return exec.Result{}, nil
	}}
}

// TestNewTerminalFromTheList: Herdr doesn't say the new terminal's id; it's
// the live one that wasn't listed before, found after a few looks if need be.
func TestNewTerminalFromTheList(t *testing.T) {
	env := map[string]string{"HERDR_ENV": "1", "HC_TERMINAL_ID": "t1"}
	tab := Tab{Name: "chat", Folder: "/T/acme", Argv: []string{"/bin/sh", "/C/x.command"}, Kind: "chat"}
	for _, c := range []struct {
		name  string
		late  int
		fresh []string
		want  string
	}{
		{"late", 3, []string{`{"address":"t9","state":"live","argv":["/bin/sh","/C/x.command"]}`}, "t9"},
		{"argv picks", 0, []string{`{"address":"t8","state":"live","argv":["zsh"]}`, `{"address":"t9","state":"live","argv":["/bin/sh","/C/x.command"]}`}, "t9"},
		{"folder picks", 0, []string{`{"address":"t8","state":"live","cwd":"/elsewhere"}`, `{"address":"t9","state":"live","cwd":"/T/acme"}`}, "t9"},
		{"unclear", 0, []string{`{"address":"t8","state":"live"}`, `{"address":"t9","state":"live"}`}, ""},
		{"never", 99, nil, ""},
	} {
		r := fakeHerdrWith(0, c.late, c.fresh...)
		cl := client(env, r)
		waits := 0
		cl.Wait = func(time.Duration) { waits++ }
		id, err := cl.Open(context.Background(), tab)
		if err != nil || id != c.want {
			t.Errorf("%s: id %q, err %v", c.name, id, err)
		}
		labelled := slices.ContainsFunc(r.Calls(), func(s exec.Spec) bool { return s.Args[0] == "label" })
		if labelled != (c.want != "") {
			t.Errorf("%s: labelled = %v", c.name, labelled)
		}
		if c.name == "never" && waits != 9 {
			t.Errorf("never: %d waits", waits)
		}
	}
}

func client(env map[string]string, r exec.Runner) Client {
	p := paths.ForHome("/h", func(k string) string { return env[k] })
	// The two commands, under stand-in names so the test reads plainly.
	p.LookPath = func(name string) (string, error) {
		switch name {
		case "herdr-app":
			return "/bin/app-cli", nil
		case "hc":
			return "/bin/term-cli", nil
		}
		return "", errors.New("not found")
	}
	return Client{Paths: p, Exec: r}
}

func TestOpenOutsideHerdr(t *testing.T) {
	r := fakeHerdr(0)
	c := client(nil, r)
	if c.Inside() {
		t.Fatal("no Herdr environment")
	}
	if _, err := c.Open(context.Background(), Tab{Name: "x", Kind: "run", Argv: []string{"/bin/sh"}}); !errors.Is(err, ErrNotHere) {
		t.Errorf("err = %v", err)
	}
	if len(r.Calls()) != 0 {
		t.Errorf("nothing runs outside Herdr: %v", r.Calls())
	}
}

func TestOpenWhenHerdrDoesntAnswer(t *testing.T) {
	c := client(map[string]string{"HERDR_ENV": "1"}, fakeHerdr(1))
	if _, err := c.Open(context.Background(), Tab{Name: "x", Kind: "run", Argv: []string{"/bin/sh"}}); !errors.Is(err, ErrNotHere) {
		t.Errorf("err = %v", err)
	}
}

func TestOpenTabAndLabel(t *testing.T) {
	r := fakeHerdr(0)
	c := client(map[string]string{"HERDR_ENV": "1", "HC_TERMINAL_ID": "t1"}, r)
	id, err := c.Open(context.Background(), Tab{Name: "update acme", Folder: "/T/acme", Argv: []string{"/bin/sh", "/C/x.command"},
		Kind: "update", Site: "acme", Fleet: "personal", Focus: true})
	if err != nil || id != "t9" {
		t.Fatalf("id %q, err %v", id, err)
	}
	calls := r.Calls()
	var tabNew, label []string
	for _, call := range calls {
		switch call.Args[0] {
		case "do":
			tabNew = call.Args
		case "label":
			label = call.Args
		}
	}
	if len(tabNew) != 3 || tabNew[1] != "tab.new" {
		t.Fatalf("tab.new = %v", tabNew)
	}
	var req map[string]any
	if err := json.Unmarshal([]byte(tabNew[2]), &req); err != nil {
		t.Fatal(err)
	}
	if req["space"] != "s1" || req["name"] != "update acme" || req["folder"] != "/T/acme" || req["focus"] != true {
		t.Errorf("request = %v", req)
	}
	if argv, _ := req["argv"].([]any); len(argv) != 2 || argv[0] != "/bin/sh" {
		t.Errorf("argv = %v", req["argv"])
	}
	if want := []string{"label", "t9", "role=fleet-update", "site=acme", "fleet=personal"}; !slices.Equal(label, want) {
		t.Errorf("label = %v, want %v", label, want)
	}
}

func TestKindsNeverPlainFleet(t *testing.T) {
	c := client(map[string]string{"HERDR_ENV": "1"}, fakeHerdr(0))
	if _, err := c.Open(context.Background(), Tab{Name: "x", Kind: "fleet", Argv: []string{"/bin/sh"}}); err == nil || errors.Is(err, ErrNotHere) {
		t.Errorf("kind fleet: %v", err)
	}
	for _, k := range Kinds {
		if l := Labels(Tab{Kind: k}); l[0] == "role=fleet" {
			t.Errorf("%s labels role=fleet", k)
		}
	}
	if l := Labels(Tab{Kind: "chat", Fleet: "personal"}); !slices.Equal(l, []string{"role=fleet-chat", "fleet=personal"}) {
		t.Errorf("chat labels = %v", l)
	}
}

func TestTerminalID(t *testing.T) {
	for out, want := range map[string]string{
		`{"terminal":"t9"}`:              "t9",
		`{"tab":{"terminal_id":"t3"}}`:   "t3",
		`{"terminal":{"id":"t4","x":1}}`: "t4",
		`{"ok":true}`:                    "",
		`{"id":"tab2"}`:                  "",
		"t5\n":                           "",
		"something went wrong":           "",
	} {
		if got := terminalID([]byte(out)); got != want {
			t.Errorf("%q → %q, want %q", out, got, want)
		}
	}
}
