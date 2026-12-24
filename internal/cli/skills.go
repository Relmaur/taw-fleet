package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Relmaur/taw-fleet/internal/actions"
	"github.com/Relmaur/taw-fleet/internal/doctor"
	"github.com/Relmaur/taw-fleet/internal/scan"
	"github.com/Relmaur/taw-fleet/internal/site"
)

// skillJSON is one skill in `skills --json`.
type skillJSON struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Owner: taw (taw/core's), site (the site's own), taw-fleet (a fleet
	// skill: it runs in the fleet folder, not the theme's), or "".
	Owner string `json:"owner,omitempty"`
}

func newSkillsCmd(d Deps, g *globals) *cobra.Command {
	var theme string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "skills <site> [skill]",
		Short: "A theme's Claude Code skills, and the first message that starts one (a in the dashboard)",
		Long: "With the site only, lists the theme's Claude Code skills (.claude/skills/), then the\n" +
			"fleet's (they run in the fleet folder). With a skill, prints the first message the\n" +
			"dashboard's a gives Claude Code in the theme folder: use the skill, with what\n" +
			"taw-fleet knows about the site. A fleet skill's message is just \"Use the <skill> skill.\"",
		Example: "  taw-fleet skills ls-mxico\n  taw-fleet skills ls-mxico --json\n  taw-fleet skills ls-mxico resolve-comments",
		Args:    cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			rep, err := d.scanner(g).Run(cmd.Context())
			if err != nil {
				return err
			}
			s, t, err := rep.ResolveTheme(args[0], theme)
			if err != nil {
				return err
			}
			list := append(actions.Skills(t), fleetSkills("")...)
			w := cmd.OutOrStdout()
			if len(args) == 2 {
				for _, sk := range list {
					if sk.Name != args[1] {
						continue
					}
					if sk.Owner == actions.FleetOwner {
						_, err := fmt.Fprintf(w, "Use the %s skill.\n", sk.Name)
						return err
					}
					a, err := d.actions()
					if err != nil {
						return err
					}
					findings := doctor.Run(scan.Report{Sites: []site.Site{*s}}, d.doctorOptions())
					_, err = fmt.Fprint(w, a.SkillPrompt(*s, t, sk, findings).Text)
					return err
				}
				return fmt.Errorf("%s has no skill %q (taw-fleet skills %s lists them)", t.Dir, args[1], s.Slug)
			}
			if asJSON {
				out := []skillJSON{}
				for _, sk := range list {
					out = append(out, skillJSON{Name: sk.Name, Description: sk.Description, Owner: sk.Owner})
				}
				return d.writeJSON(w, map[string]any{"site": s.Slug, "theme": t.Dir, "skills": out})
			}
			var b strings.Builder
			for _, sk := range list {
				fmt.Fprintf(&b, "%-22s %s\n", sk.Name, sk.Description)
			}
			_, err = fmt.Fprint(w, b.String())
			return err
		},
	}
	cmd.Flags().StringVar(&theme, "theme", "", "the theme (when the site has several)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}
