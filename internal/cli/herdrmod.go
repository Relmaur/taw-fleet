package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Relmaur/taw-fleet/internal/herdr"
)

func newHerdrCmd(info BuildInfo, d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "herdr",
		Short: "Herdr Integration: the dashboard inside Herdr",
		Long: "The Herdr Integration puts the dashboard inside Herdr (a terminal workspace app). It shows\n" +
			"every fleet on this Mac and reads only taw-fleet's --json, so it needs this taw-fleet.",
	}
	cmd.AddCommand(newHerdrInstallCmd(info, d))
	return cmd
}

func newHerdrInstallCmd(info BuildInfo, d Deps) *cobra.Command {
	var where bool
	var exe string
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install (or update) the Herdr Integration",
		Long: "Copy the Herdr Integration (a Herdr mod) into Herdr's mods folder (~/.config/herdr-app/mods/taw-fleet,\n" +
			"or $HERDR_APP_HOME/mods/taw-fleet), with install.json naming this taw-fleet. Herdr picks\n" +
			"it up at once: open it from the command palette (TAW Fleet), or place it in a layout.\n" +
			"Run it again after upgrading taw-fleet. A file it changes is first copied beside itself\n" +
			"as <file>.bak-YYYYMMDD-HHMMSS. Nothing else in Herdr's folder changes.",
		Example: "  taw-fleet herdr install\n  taw-fleet herdr install --where",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if where {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), herdr.ModDir(d.Paths))
				return err
			}
			run := modExe(d)
			if exe != "" {
				abs, err := filepath.Abs(d.Paths.Expand(exe))
				if err != nil {
					return err
				}
				if fi, err := os.Stat(abs); err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
					return fmt.Errorf("--exe %s: not a program", exe)
				}
				run = abs
			}
			res, err := herdr.Install(d.Paths, run, info.Version)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			msg := fmt.Sprintf("Installed the Herdr Integration in %s (%d files).\n", res.Dir, len(res.Files))
			if n := len(res.Backups); n > 0 {
				msg += fmt.Sprintf("%d changed; the old copies are beside them: %s\n", n, strings.Join(res.Backups, ", "))
			}
			_, err = fmt.Fprint(w, msg+"In Herdr: the command palette's TAW Fleet opens it in a tab.\n")
			return err
		},
	}
	cmd.Flags().BoolVar(&where, "where", false, "print the folder it installs into, and change nothing")
	cmd.Flags().StringVar(&exe, "exe", "", "the taw-fleet the mod runs (default: the one on PATH); for a build being tried")
	return cmd
}

// modExe is the taw-fleet the mod runs: the one on PATH when there is one
// (Homebrew's link survives upgrades; the binary behind it moves), else
// this binary.
func modExe(d Deps) string {
	if p, err := d.Paths.LookPath("taw-fleet"); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
	}
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return "taw-fleet"
}
