package cli

import (
	"context"
	"encoding/json"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Relmaur/taw-fleet/internal/bugsmash"
	"github.com/Relmaur/taw-fleet/internal/herdr"
	"github.com/Relmaur/taw-fleet/internal/live"
)

// TestModRefresh runs the Herdr Integration's own refresh code in Node, with
// Herdr and taw-fleet faked (testdata/herdrmod): what failed is said and its
// last answer kept, and a cache change is never missed.
func TestModRefresh(t *testing.T) {
	node, err := osexec.LookPath("node")
	if err != nil {
		t.Skip("needs node")
	}
	js, err := herdr.ModFile("main.js")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "main.mjs"), strings.NewReplacer(
		`from "gpui-kit"`, `from "./kit.mjs"`, `from "gpui-base"`, `from "./kit.mjs"`, `from "herdr"`, `from "./herdr.mjs"`).Replace(string(js)))
	for _, name := range []string{"herdr.mjs", "kit.mjs", "refresh.mjs"} {
		b, err := os.ReadFile(filepath.Join("testdata", "herdrmod", name))
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, name), string(b))
	}
	// What taw-fleet really says when nothing is set up.
	p := fixture(t)
	said := func(args ...string) string {
		_, err := run(t, p, args...)
		if err == nil {
			t.Fatalf("%v: no error without any site set up", args)
		}
		return err.Error()
	}
	notSetUp, err := json.Marshal([][2]string{
		{said("live", "--json"), said("comments", "--json")},
		{live.ErrNoKey.Error(), bugsmash.ErrNoKey.Error()},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	out, err := osexec.CommandContext(ctx, node, filepath.Join(dir, "refresh.mjs"), string(notSetUp)).CombinedOutput()
	if err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	t.Logf("%s", out)
}
