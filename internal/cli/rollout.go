package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/Relmaur/taw-fleet/internal/rollout"
	"github.com/Relmaur/taw-fleet/internal/style"
	"github.com/Relmaur/taw-fleet/internal/taw"
)

func newRolloutCmd(d Deps, g *globals) *cobra.Command {
	var plan, asJSON bool
	cmd := &cobra.Command{
		Use:   "rollout --plan",
		Short: "Plan bringing every client site to the newest taw/core",
		Long: "Sort every client TAW theme for a rollout: the ones that can go through on one approval\n" +
			"(a clean default branch, or an update's pull request that passed CI and changes only\n" +
			"composer.lock), and the ones someone should look at first, each with the reason. It also\n" +
			"names the weekly Framework Sync pull requests an update replaces.\n\n" +
			"It only reads: no update, merge or deploy runs. Needs a GitHub token (`gh auth login`).\n" +
			"To keep a site out of every rollout: rollout = false under [sites.<folder>] in the settings.",
		Example: "  taw-fleet rollout --plan\n  taw-fleet rollout --plan --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !plan {
				return errors.New("this version only plans: taw-fleet rollout --plan (then update --all, and merge each site)")
			}
			a, err := d.actions()
			if err != nil {
				return err
			}
			rep, err := d.scanner(g).Run(cmd.Context())
			if err != nil {
				return err
			}
			d.applyRepos(cmd, g, &rep)
			latest := ""
			if !g.offline { // a release may be newer than the scan's cache
				ctx, cancel := context.WithTimeout(cmd.Context(), 15*time.Second)
				latest, err = d.coreLatest(g)(ctx)
				cancel()
				if err != nil {
					latest = ""
				}
			}
			entries := rollout.Plan(rollout.Input{Sites: rep.Sites, Latest: latest, Policy: taw.ReadPolicy,
				Production: func(slug string) string { return a.Config.Site(slug).ProductionURL },
				Off: func(slug string) bool {
					on := a.Config.Site(slug).Rollout
					return on != nil && !*on
				}})
			if asJSON {
				return d.writeJSON(cmd.OutOrStdout(), map[string]any{"themes": entries})
			}
			_, err = lipgloss.Fprint(cmd.OutOrStdout(), rolloutPlan(d.palette(), entries))
			return err
		},
	}
	cmd.Flags().BoolVar(&plan, "plan", false, "show the plan; change nothing")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

// rolloutPlan is the plan in words, a section per lane.
func rolloutPlan(p style.Palette, entries []rollout.Entry) string {
	muted, bold := p.Fg(p.Muted), lipgloss.NewStyle().Bold(true)
	var b strings.Builder
	for _, l := range []struct {
		lane  rollout.Lane
		title string
		mark  string
	}{
		{rollout.Safe, "Safe: one approval takes them to production", p.Fg(p.OK).Render("✓")},
		{rollout.Attention, "Look first", p.Fg(p.Warn).Render("▲")},
		{rollout.Current, "Nothing to roll out", muted.Render("–")},
		{rollout.Excluded, "Left out", muted.Render("–")},
	} {
		var rows []string
		for _, e := range entries {
			if e.Lane != l.lane {
				continue
			}
			row := "  " + l.mark + " " + e.Site
			switch e.Action {
			case rollout.Merge:
				row += fmt.Sprintf("  merge #%d", e.PR)
			case rollout.Update:
				row += fmt.Sprintf("  update taw/core %s → %s", strings.TrimPrefix(e.Core, "v"), strings.TrimPrefix(e.Latest, "v"))
			}
			if e.Action != "" {
				row += muted.Render("  → " + strings.TrimPrefix(e.Production, "https://"))
			}
			rows = append(rows, row)
			for _, r := range e.Reasons {
				rows = append(rows, "      "+r)
			}
			for _, n := range e.Superseded {
				rows = append(rows, "      "+muted.Render(fmt.Sprintf("the weekly #%d is a duplicate: close it once the update is merged", n)))
			}
			for _, n := range e.Notes {
				rows = append(rows, "      "+muted.Render(n))
			}
		}
		if len(rows) > 0 {
			b.WriteString(bold.Render(l.title) + "\n" + strings.Join(rows, "\n") + "\n\n")
		}
	}
	if b.Len() == 0 {
		return "No client TAW theme here.\n"
	}
	b.WriteString(muted.Render("Only a plan: nothing changed.") + "\n")
	return b.String()
}
