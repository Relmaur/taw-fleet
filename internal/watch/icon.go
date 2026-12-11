package watch

import (
	"bytes"
	_ "embed"
	"os"
	"path/filepath"
)

// icon is taw-fleet's mark (the Herdr mod's icon.svg, drawn at 256 px): the
// picture on a notification's right.
//
//go:embed icon.png
var icon []byte

// IconFile writes the mark into dir (once, or again when it changed) and
// returns its path, for terminal-notifier's -contentImage.
func IconFile(dir string) (string, error) {
	path := filepath.Join(dir, "taw-fleet.png")
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, icon) {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".icon-*.png")
	if err != nil {
		return "", err
	}
	if _, err := tmp.Write(icon); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	return path, os.Rename(tmp.Name(), path)
}
