package watch

import (
	"bytes"
	"context"
	"os"
	"slices"
	"testing"

	"github.com/Relmaur/taw-fleet/internal/exec"
)

func TestIconOnTheNotification(t *testing.T) {
	dir := t.TempDir()
	path, err := IconFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if !bytes.HasPrefix(got, []byte("\x89PNG")) || !bytes.Equal(got, icon) {
		t.Fatalf("%s isn't the mark", path)
	}
	if again, err := IconFile(dir); err != nil || again != path {
		t.Errorf("again: %q %v", again, err)
	}

	r := &exec.FakeRunner{}
	n := Notifier{Runner: r, Image: path, LookPath: func(string) (string, error) { return "/opt/homebrew/bin/terminal-notifier", nil }}
	if err := n.Send(context.Background(), Event{Kind: CommentsNew, Site: "acme", Title: "New comments", Body: "2 new"}); err != nil {
		t.Fatal(err)
	}
	args := r.Calls()[0].Args
	if i := slices.Index(args, "-contentImage"); i < 0 || args[i+1] != path {
		t.Errorf("args = %v", args)
	}
}
