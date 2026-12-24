package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/Relmaur/taw-fleet/internal/paths"
)

// fleetFlags reads --config <file> and --fleet <name> from the command line
// before the commands are built (they capture Deps, and with it the paths).
// Scanning stops at "--": what follows belongs to another program.
func fleetFlags(args []string) (file, name string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		for _, flag := range []string{"--config", "--fleet"} {
			var v string
			switch {
			case a == flag:
				if i+1 >= len(args) {
					return "", "", fmt.Errorf("%s needs a value", flag)
				}
				i++
				v = args[i]
			case strings.HasPrefix(a, flag+"="):
				v = strings.TrimPrefix(a, flag+"=")
			default:
				continue
			}
			if flag == "--config" {
				file = v
			} else {
				name = v
			}
		}
	}
	if file != "" && name != "" {
		return "", "", errors.New("give --config or --fleet, not both")
	}
	return file, name, nil
}

// SelectFleet returns the paths for the fleet the command line names
// (--config, --fleet), else the one $TAW_FLEET_CONFIG named, else the fleet
// whose folder holds cwd (a fleets/<name>.toml linked to a file in it), else
// the default fleet. The last keeps Claude in another fleet's folder on that
// fleet when it runs a plain `taw-fleet` in a shell; what taw-fleet starts
// itself gets $TAW_FLEET_CONFIG.
func SelectFleet(p paths.Paths, args []string, cwd string) (paths.Paths, error) {
	file, name, err := fleetFlags(args)
	if err != nil {
		return p, err
	}
	if name != "" {
		if file, err = fleetFile(p, name); err != nil {
			return p, err
		}
	}
	if file == "" && p.Getenv(paths.ConfigEnv) == "" && cwd != "" {
		file = p.FleetByFolder(cwd)
	}
	if file == "" {
		return p, nil
	}
	return p.WithFleet(file)
}

// fleetFile is the settings file of the fleet called name. A named fleet's
// file is found by its name alone; only a name no file has is checked
// against the default fleet's settings, so `--fleet <name>` opens no other
// fleet's file.
func fleetFile(p paths.Paths, name string) (string, error) {
	if name == paths.DefaultFleetName {
		return p.SettingsFile(), nil
	}
	if err := paths.CheckFleetName(name); err != nil {
		return "", err
	}
	if f := p.NamedFleetFile(name); exists(f) {
		return f, nil
	}
	if s, err := paths.ReadFleetSettings(p.SettingsFile()); err == nil && s.Name == name {
		return p.SettingsFile(), nil
	}
	known := append([]string{paths.DefaultFleetName}, p.FleetNames()...)
	return "", fmt.Errorf("no fleet %q (fleets: %s)", name, strings.Join(known, ", "))
}

func exists(f string) bool {
	_, err := os.Stat(f)
	return err == nil
}

// addFleetFlags declares --config and --fleet on the root. Execute has read
// them already (SelectFleet); they're here for --help and so cobra accepts them.
func addFleetFlags(root *cobra.Command) {
	var file, name string
	root.PersistentFlags().StringVar(&file, "config", "", "the fleet's settings file (or $"+paths.ConfigEnv+"); default ~/.config/taw-fleet/config.toml")
	root.PersistentFlags().StringVar(&name, "fleet", "", "the fleet called this (its settings: ~/.config/taw-fleet/fleets/<name>.toml)")
}

// fleetLine is the fleet in effect, for `config show`: its name and mark,
// its folder, and which sites it holds.
func fleetLine(p paths.Paths) string {
	f := p.Fleet
	line := f.Name
	if f.Mark != "" {
		line = f.Mark + " " + line
	}
	line += " · " + p.FleetDir
	switch {
	case len(f.Include) > 0:
		line += " · only " + strings.Join(f.Include, ", ")
	case len(f.Exclude) > 0:
		line += " · every site but " + strings.Join(f.Exclude, ", ")
	}
	return line
}

// FleetInfo is one fleet in `taw-fleet fleets --json`: what a reader needs
// to run taw-fleet on it (args) and to show it. Its sites aren't listed:
// each fleet's own `list --json` has them. Only the current fleet's settings
// are read; the others are listed by their file's name (the default fleet by
// "default"), and their own `--json` output names them.
type FleetInfo struct {
	Name     string   `json:"name"`
	Mark     string   `json:"mark,omitempty"`        // the current fleet's only
	Space    string   `json:"herdr_space,omitempty"` // the current fleet's only: the Herdr space its tabs open in
	Default  bool     `json:"default"`
	Current  bool     `json:"current"`          // the fleet this command ran on
	Settings string   `json:"settings"`         // its settings file
	Folder   string   `json:"folder,omitempty"` // its fleet folder: the current fleet's, or a linked fleet's
	Args     []string `json:"args"`             // what to put before a command to run it on this fleet (none for the current one)
}

// Fleets lists the default fleet and every fleet in SettingsDir/fleets,
// reading no settings but the current fleet's (already read).
func Fleets(p paths.Paths) []FleetInfo {
	cur := p.Fleet
	var out []FleetInfo
	add := func(file string, def bool, name string) {
		info := FleetInfo{Name: name, Default: def, Settings: file, Args: []string{"--fleet", name}}
		if file == cur.File || (def && cur.Default) {
			info = FleetInfo{Name: cur.Name, Mark: cur.Mark, Space: cur.HerdrSpace, Default: def, Current: true, Settings: cur.File, Folder: p.FleetDir, Args: []string{}}
		} else if !def {
			info.Folder = p.LinkedFleetDir(name)
		}
		out = append(out, info)
	}
	add(p.SettingsFile(), true, paths.DefaultFleetName)
	for _, n := range p.FleetNames() {
		add(p.NamedFleetFile(n), false, n)
	}
	return out
}

func newFleetsCmd(d Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "fleets",
		Short: "The fleets on this Mac: each one's settings, folder and how to run taw-fleet on it",
		Long: "A fleet is a settings file and the sites it holds. The default fleet's settings are\n" +
			"~/.config/taw-fleet/config.toml; every other fleet has ~/.config/taw-fleet/fleets/<name>.toml\n" +
			"(a file, or a link to one), with a [fleet] table: name, dir (its folder), include or exclude\n" +
			"(Local site folders), mark. Run a command on one with --fleet <name> or --config <file>.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			list := Fleets(d.Paths)
			if asJSON {
				return d.writeJSONAs(cmd.OutOrStdout(), "fleets", list)
			}
			p := d.palette()
			var b strings.Builder
			for _, f := range list {
				name := f.Name
				if f.Mark != "" {
					name = f.Mark + " " + name
				}
				if f.Current {
					name += p.Fg(p.Muted).Render("  (this one)")
				}
				b.WriteString(name + "\n")
				lines := "  settings " + f.Settings
				if f.Folder != "" {
					lines += "\n  folder   " + f.Folder
				}
				if !f.Current {
					lines += "\n  run      taw-fleet " + strings.Join(f.Args, " ") + " …"
				}
				b.WriteString(p.Fg(p.Muted).Render(lines) + "\n")
			}
			_, err := lipgloss.Fprint(cmd.OutOrStdout(), b.String())
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}
