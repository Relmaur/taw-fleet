package cli

import (
	"errors"
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/Relmaur/taw-fleet/internal/rollout"
	"github.com/Relmaur/taw-fleet/internal/style"
)

func newRolloutCmd(d Deps, g *globals) *cobra.Command {
	var plan, asJSON, yes bool
	var only []string
	cmd := &cobra.Command{
		Use:   "rollout",
		Short: "Take every client site that's ready to the newest taw/core, in production",
		Long: "Sorts every client TAW theme, asks once, then takes the safe ones to production one after\n" +
			"another: update, CI, merge, deploy, a check of the live site (its taw/core version,\n" +
			"signed), its page cache cleared, and its home page. Safe is a clean default branch, or an update's pull request\n" +
			"that passed CI and changes only composer.lock. Right before each merge it all is checked\n" +
			"again. The others stay as they are, each with its reason.\n\n" +
			"A site that stops before its merge doesn't stop the others; one that fails after its\n" +
			"merge does. Nothing is rolled back on its own. Interrupted, or fixed a failed one? Run it\n" +
			"again: it looks at what's there, and first checks what was merged but never seen live.\n" +
			"Where a page cache couldn't be cleared, it says so at the end.\n\n" +
			"--plan only shows it. Needs a GitHub token (`gh auth login`). To keep a site out of every\n" +
			"rollout: rollout = false under [sites.<folder>] in the settings.",
		Example: "  taw-fleet rollout --plan\n  taw-fleet rollout\n  taw-fleet rollout --only ls-mxico",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if asJSON && !plan {
				return errors.New("--json goes with --plan")
			}
			if g.offline && !plan {
				return errors.New("a rollout needs GitHub and the live sites: run it without --offline")
			}
			a, err := d.actions()
			if err != nil {
				return err
			}
			if a.CoreLatest = d.coreLatest(g); g.offline {
				a.CoreLatest, a.World = nil, world{d: d, offline: true}
			}
			rep, err := d.scanner(g).Run(cmd.Context())
			if err != nil {
				return err
			}
			for i, q := range only {
				s, err := rep.Resolve(q)
				if err != nil {
					return err
				}
				only[i] = s.Slug
			}
			pl, err := a.PlanRollout(cmd.Context(), rep.Sites, only)
			if err != nil {
				return err
			}
			if asJSON {
				return d.writeJSON(cmd.OutOrStdout(), map[string]any{"themes": pl.Entries})
			}
			words := rolloutPlan(d.palette(), pl.Entries)
			if plan {
				words += d.palette().Fg(d.palette().Muted).Render("Only a plan: nothing changed.") + "\n"
			}
			if _, err := lipgloss.Fprint(cmd.OutOrStdout(), words); err != nil || plan || len(pl.Jobs) == 0 {
				return err
			}
			task, err := a.RolloutTask(pl)
			if err != nil {
				return err
			}
			sum, err := runTask(cmd, d, task, yes, task.Ask)
			if errors.Is(err, errCancelled) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := printSummary(cmd, d, sum); err != nil {
				return err
			}
			if sum.Failed {
				return exitCode(1) // the summary said why
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&plan, "plan", false, "show the plan; change nothing")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the plan as JSON (with --plan)")
	cmd.Flags().StringArrayVar(&only, "only", nil, "only this site (repeatable)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask")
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
	return b.String()
}
