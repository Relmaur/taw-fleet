package actions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Relmaur/taw-fleet/internal/github"
	"github.com/Relmaur/taw-fleet/internal/live"
	"github.com/Relmaur/taw-fleet/internal/notes"
	"github.com/Relmaur/taw-fleet/internal/restore"
	"github.com/Relmaur/taw-fleet/internal/rollout"
	"github.com/Relmaur/taw-fleet/internal/site"
	"github.com/Relmaur/taw-fleet/internal/taw"
)

// World is what a rollout looks at between its steps, always as it is now,
// never from a cache.
type World interface {
	Repos(ctx context.Context, repos []string) map[string]site.RepoState
	Local(ctx context.Context, slug, theme string) (site.Site, site.Theme, error)
	Live(ctx context.Context, slug, url string) site.Production
	Home(ctx context.Context, url string) (Page, error)
	Purge(ctx context.Context, slug, url string) (live.Purged, error)
}

// Page is how a site's home page answers a visitor.
type Page struct {
	Status int
	Cached bool // it came from a page cache
}

// The steps a rollout adds around an update's.
var (
	stepBefore = taw.Step{Key: "live-before", Label: "Live site answers"}
	stepCI     = taw.Step{Key: "ci", Label: "CI on the pull request"}
	stepMerge  = taw.Step{Key: "merge", Label: "Merge"}
	stepDeploy = taw.Step{Key: "deploy", Label: "Deploy to production"}
	stepVerify = taw.Step{Key: "verify", Label: "Check the live version"}
	stepCache  = taw.Step{Key: "cache", Label: "Clear the page cache"}
)

// How long a rollout waits, looking again every RolloutPoll.
const (
	waitCI     = 30 * time.Minute
	waitDeploy = 30 * time.Minute
	waitLive   = 3 * time.Minute
	graceCI    = 3 * time.Minute // for CI to start, and GitHub to settle its answer
)

// RolloutJob is one theme a rollout will take to production.
type RolloutJob struct {
	Site  site.Site
	Theme site.Theme
	Entry rollout.Entry
	Merge *rollout.Item // an earlier rollout merged it: only the deploy and the check are left
}

// RolloutPlan is every client theme's lane, and the ones that would go.
type RolloutPlan struct {
	Entries []rollout.Entry
	Jobs    []RolloutJob
}

// PlanRollout reads GitHub now and sorts the themes. only (site folders)
// narrows it; empty = every client site.
func (a *Actions) PlanRollout(ctx context.Context, sites []site.Site, only []string) (RolloutPlan, error) {
	if a.World == nil {
		return RolloutPlan{}, errors.New("a rollout needs GitHub and the live sites (not --offline)")
	}
	var mine []site.Site
	for _, s := range sites {
		if len(only) > 0 && !slices.Contains(only, s.Slug) {
			continue
		}
		s.Themes = slices.Clone(s.Themes) // the caller's stay as they are
		mine = append(mine, s)
	}
	github.ApplyRepos(mine, a.World.Repos(ctx, github.RepoNames(mine)))
	latest := ""
	if a.CoreLatest != nil {
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		if v, err := a.CoreLatest(c); err == nil {
			latest = v
		}
		cancel()
	}
	for _, s := range mine {
		for i := range s.Themes { // what's newest now, not when the list was read
			if latest != "" {
				s.Themes[i].Core.Latest = latest
			}
		}
	}
	plan := RolloutPlan{Entries: rollout.Plan(rollout.Input{Sites: mine, Latest: latest, Policy: taw.ReadPolicy,
		Production: func(slug string) string { return a.Config.Site(slug).ProductionURL },
		Off: func(slug string) bool {
			on := a.Config.Site(slug).Rollout
			return on != nil && !*on
		}})}
	find := func(slug, dir string) (site.Site, site.Theme, bool) {
		for _, s := range mine {
			for _, t := range s.Themes {
				if s.Slug == slug && t.Dir == dir {
					return s, t, true
				}
			}
		}
		return site.Site{}, site.Theme{}, false
	}
	carried := map[string]bool{}
	for _, it := range rollout.Unconfirmed(a.RolloutDir(), a.now()) {
		s, t, ok := find(it.Site, it.Theme)
		i := slices.IndexFunc(plan.Entries, func(e rollout.Entry) bool { return e.Site == it.Site && e.Theme == it.Theme })
		if !ok || i < 0 || plan.Entries[i].Lane == rollout.Excluded {
			continue
		}
		carried[it.Site+"/"+it.Theme] = true
		plan.Jobs = append(plan.Jobs, RolloutJob{Site: s, Theme: t, Entry: plan.Entries[i], Merge: &it})
	}
	for _, e := range plan.Entries {
		if s, t, ok := find(e.Site, e.Theme); ok && e.Lane == rollout.Safe && !carried[e.Site+"/"+e.Theme] {
			plan.Jobs = append(plan.Jobs, RolloutJob{Site: s, Theme: t, Entry: e})
		}
	}
	return plan, nil
}

// RolloutDir is where rollouts keep their records.
func (a *Actions) RolloutDir() string { return filepath.Join(a.Paths.FleetDir, "rollouts") }

// RolloutOutcome is a rollout's Summary.Report.
type RolloutOutcome struct {
	Run     *rollout.Run
	Updates []UpdateOutcome // the updates that stopped part-way, to finish
}

func (j RolloutJob) steps(pol taw.Policy) []taw.Step {
	if j.Merge != nil {
		return []taw.Step{stepDeploy, stepVerify, stepCache}
	}
	steps := []taw.Step{stepBefore}
	if j.Entry.Action == rollout.Update {
		steps = append(steps, taw.UpdatePlan(j.Theme, pol, taw.NeedsBridge(j.Theme))...)
	}
	return append(steps, stepCI, stepMerge, stepDeploy, stepVerify, stepCache)
}

func (j RolloutJob) words() string {
	host := bareHost(j.Entry.Production)
	switch {
	case j.Merge != nil:
		return fmt.Sprintf("%s (#%d is merged: check it's live)", host, j.Merge.PR)
	case j.Entry.Action == rollout.Merge:
		return fmt.Sprintf("%s (merge #%d)", host, j.Entry.PR)
	}
	return fmt.Sprintf("%s (update to %s)", host, bareVersion(j.Entry.Latest))
}

// RolloutTask takes the plan's themes to production, one after another, on
// one approval. A theme that stops before its merge doesn't stop the others;
// one that fails after it does.
func (a *Actions) RolloutTask(plan RolloutPlan) (Task, error) {
	n := len(plan.Jobs)
	if n == 0 {
		return Task{}, errors.New("no site is ready for a rollout (taw-fleet rollout --plan says why)")
	}
	var items []BatchItem
	var words []string
	dupes := 0
	for _, j := range plan.Jobs {
		pol, err := taw.ReadPolicy(j.Theme.RealPath)
		if err != nil {
			return Task{}, fmt.Errorf("%s: %w", j.Theme.Dir, err)
		}
		items = append(items, BatchItem{Target: j.Site.ID + "/" + j.Theme.Dir, Label: j.Site.Slug + " · " + j.Theme.Dir, Steps: j.steps(pol),
			Info: []string{j.words()}})
		words = append(words, j.words())
		dupes += len(j.Entry.Superseded)
	}
	ask := fmt.Sprintf("Take %d %s to production, one after another?\n  %s", n, plural(n, "site", "sites"), strings.Join(words, "\n  "))
	if dupes > 0 {
		ask += fmt.Sprintf("\nCloses %d weekly %s an update replaces.", dupes, plural(dupes, "pull request", "pull requests"))
	}
	var left []string
	for _, e := range plan.Entries {
		if e.Lane == rollout.Attention {
			left = append(left, e.Site)
		}
	}
	info := []string{"one site at a time  ·  a site that stops before its merge doesn't stop the others; one that fails after it does"}
	if len(left) > 0 {
		ask += "\nLeaves out " + strings.Join(left, ", ") + "."
		info = append(info, "left out: "+strings.Join(left, ", ")+" (taw-fleet rollout --plan says why)")
	}
	return Task{Title: fmt.Sprintf("Rollout · %d %s", n, plural(n, "site", "sites")), Writes: true, Ask: ask, Info: info, Batch: items,
		Run: func(ctx context.Context, out io.Writer) (Summary, error) {
			release, err := rollout.Lock(a.RolloutDir())
			if err != nil {
				return Summary{}, err
			}
			defer release()
			r := &roller{a: a, out: out, run: rollout.NewRun(a.RolloutDir(), a.now())}
			for _, j := range plan.Jobs {
				it := &rollout.Item{Site: j.Site.Slug, Theme: j.Theme.Dir, Production: j.Entry.Production, Action: j.Entry.Action,
					PR: j.Entry.PR, HeadSHA: j.Entry.HeadSHA, Superseded: j.Entry.Superseded, State: rollout.Waiting}
				if j.Merge != nil {
					c := *j.Merge
					c.State, c.Reason, c.Notes = rollout.Waiting, "", nil
					it = &c
				} else if j.Theme.GitHub != nil {
					it.Repo = j.Theme.GitHub.Repo
				}
				r.run.Items = append(r.run.Items, it)
			}
			if err := r.run.Save(); err != nil {
				return Summary{}, fmt.Errorf("the rollout's record can't be written, so nothing ran: %w", err)
			}
			blocked := ""
			for i, j := range plan.Jobs {
				if ctx.Err() != nil {
					break
				}
				it := r.run.Items[i]
				_, _ = fmt.Fprintln(out, BatchStart+items[i].Target)
				if blocked != "" && it.MergeSHA == "" {
					it.State, it.Reason = rollout.NotRun, blocked+" failed after its merge"
				} else {
					it.State = rollout.Running
					err := r.one(ctx, j, it)
					switch {
					case ctx.Err() != nil:
						it.State, it.Reason = rollout.Stopped, "the rollout was stopped"
						if it.MergeSHA != "" {
							it.State = rollout.Failed
						}
					case err != nil && it.MergeSHA != "":
						it.State, it.Reason, blocked = rollout.Failed, err.Error(), it.Site
						_, _ = fmt.Fprintln(out, "  ✗ "+err.Error())
					case err != nil:
						it.State, it.Reason = rollout.Stopped, err.Error()
						_, _ = fmt.Fprintln(out, "  ✗ "+err.Error())
					case it.State == rollout.Running:
						it.State, it.Step = rollout.Live, ""
					}
					r.note(it)
				}
				_, _ = fmt.Fprintln(out, BatchEnd+items[i].Target+" "+it.State+" "+it.Words())
				if err := r.run.Save(); err != nil {
					return Summary{}, fmt.Errorf("the rollout stopped: its record can't be written: %w", err)
				}
			}
			r.run.Ended = a.now()
			if err := r.run.Save(); err != nil {
				return Summary{}, err
			}
			return summarizeRollout(r), nil
		}}, nil
}

// roller runs one rollout.
type roller struct {
	a       *Actions
	out     io.Writer
	run     *rollout.Run
	updates []UpdateOutcome
}

func (r *roller) say(format string, args ...any) { _, _ = fmt.Fprintf(r.out, format+"\n", args...) }

// step records where the theme is before the step does anything.
func (r *roller) step(it *rollout.Item, s taw.Step) error {
	it.Step = s.Key
	r.say("%s%s", taw.StepLine, s.Key)
	return r.run.Save()
}

// one takes one theme through. An error with it.MergeSHA set happened after
// the merge.
func (r *roller) one(ctx context.Context, j RolloutJob, it *rollout.Item) error {
	if it.MergeSHA == "" {
		if err := r.toMerge(ctx, j, it); err != nil || it.State != rollout.Running {
			return err
		}
	}
	if err := r.step(it, stepDeploy); err != nil {
		return err
	}
	if err := r.deployed(ctx, it); err != nil {
		return err
	}
	r.say("  ✓ production has %s", short(it.MergeSHA))
	if err := r.step(it, stepVerify); err != nil {
		return err
	}
	if err := r.verified(ctx, it); err != nil {
		return err
	}
	r.say("  ✓ taw/core %s", bareVersion(it.Core))
	if err := r.step(it, stepCache); err != nil {
		return err
	}
	// Before the home page's check, which then sees the new code. Not being
	// able to clear it is only something left to do by hand.
	_, it.CacheByHand = r.a.clearCache(ctx, it.Site, it.Production)
	it.CacheCleared = it.CacheByHand == ""
	if err := r.homeAnswers(ctx, it); err != nil {
		return err
	}
	if it.CacheCleared {
		r.say("  ✓ cache cleared, home page 200")
	} else {
		r.say("  – not run here (%s)", it.CacheByHand)
	}
	r.closeWeekly(ctx, it)
	return nil
}

// toMerge is everything before production changes, and the merge.
func (r *roller) toMerge(ctx context.Context, j RolloutJob, it *rollout.Item) error {
	a := r.a
	if err := r.step(it, stepBefore); err != nil {
		return err
	}
	if p := a.World.Live(ctx, it.Site, it.Production); !p.Reachable || !p.Verified {
		return fmt.Errorf("the live site's companion doesn't answer with a verified signature, so the result couldn't be checked: %s", orBlank(p.Error, "no reason given"))
	}
	r.say("  ✓ it answers")
	if it.PR == 0 {
		if err := r.update(ctx, j, it); err != nil || it.State != rollout.Running {
			return err
		}
	}
	if err := r.step(it, stepCI); err != nil {
		return err
	}
	st, pr, err := r.settled(ctx, it)
	if err != nil {
		return err
	}
	s, t, err := a.World.Local(ctx, it.Site, it.Theme)
	if err != nil {
		return err
	}
	t.GitHub = &st
	if why := rollout.Recheck(t, pr); len(why) > 0 {
		return errors.New(strings.Join(why, "; "))
	}
	r.say("  ✓ CI passed, only composer.lock changed")
	if err := r.step(it, stepMerge); err != nil {
		return err
	}
	task, err := a.MergeTask(s, t, pr)
	if err != nil {
		return err
	}
	sum, err := task.Run(ctx, r.out)
	if err != nil {
		return err
	}
	res, _ := sum.Report.(MergeResult)
	it.MergeSHA, it.MergedAt = res.SHA, a.now()
	for _, l := range sum.Lines {
		if l != CacheAfterDeploy && !strings.HasPrefix(l, "merged #") {
			it.Notes = append(it.Notes, l)
		}
	}
	return r.run.Save()
}

// update runs the theme's own update, which opens the pull request.
func (r *roller) update(ctx context.Context, j RolloutJob, it *rollout.Item) error {
	a := r.a
	if err := a.checkpoint(ctx, j.Site, j.Theme, restore.BeforeUpdate, "before updating "+j.Theme.Dir, r.out); err != nil {
		return err
	}
	it.Step = "update"
	rep, err := a.taw(j.Site).Update(ctx, j.Theme, r.out)
	a.noteUpdate(ctx, j.Site, j.Theme, rep, err)
	if err != nil {
		return err
	}
	switch rep.Status {
	case "updated":
	case "up-to-date":
		it.State = rollout.Nothing
		return nil
	default:
		if rep.Status == "failed" {
			r.updates = append(r.updates, UpdateOutcome{Site: j.Site, Theme: j.Theme, Report: rep})
		}
		why := "its update was " + rep.Status
		if rep.Failure != nil {
			why = "its update stopped at " + rep.Failure.Step
			if rep.Failure.Reason != "" {
				why += ": " + rep.Failure.Reason
			}
		}
		return errors.New(why)
	}
	if rep.Delivered == nil || rep.Delivered.URL == "" {
		return errors.New("its update opened no pull request: see " + taw.ReportFile)
	}
	u := rep.Delivered.URL
	if it.PR, err = strconv.Atoi(u[strings.LastIndex(u, "/")+1:]); err != nil {
		return fmt.Errorf("its pull request has no number: %s", u)
	}
	if err := r.run.Save(); err != nil {
		return err
	}
	if len(rep.Manual) > 0 {
		return fmt.Errorf("#%d is open, but its update leaves %d %s for a person: see %s, then M", it.PR, len(rep.Manual), plural(len(rep.Manual), "step", "steps"), taw.ReportFile)
	}
	if len(rep.Migrations) > 0 {
		return fmt.Errorf("#%d is open, but its update ran migrations (%s): look at it, then M", it.PR, strings.Join(rep.Migrations, ", "))
	}
	return nil
}

func (r *roller) every() time.Duration {
	if r.a.RolloutPoll > 0 {
		return r.a.RolloutPoll
	}
	return 10 * time.Second
}

// tries is how many looks fit in d at the normal pace.
func tries(d time.Duration) int { return int(d / (10 * time.Second)) }

// wait looks until check is done, at most tries(limit) times. check says
// what it's still waiting for.
func (r *roller) wait(ctx context.Context, limit time.Duration, check func(look int) (done bool, waiting string, err error)) error {
	last := ""
	for i := range tries(limit) {
		done, waiting, err := check(i)
		if err != nil || done {
			return err
		}
		if waiting != last {
			r.say("  %s", waiting)
			last = waiting
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(r.every()):
		}
	}
	return fmt.Errorf("not done after %s: %s", limit, last)
}

func (r *roller) repo(ctx context.Context, it *rollout.Item) site.RepoState {
	return r.a.World.Repos(ctx, []string{it.Repo})[it.Repo]
}

// settled waits until the pull request's CI has ended and GitHub's answer
// about merging it has settled. What it means is the gate's to say.
func (r *roller) settled(ctx context.Context, it *rollout.Item) (site.RepoState, site.PullRequest, error) {
	var st site.RepoState
	var pr site.PullRequest
	passed := 0
	err := r.wait(ctx, waitCI, func(look int) (bool, string, error) {
		st = r.repo(ctx, it)
		if st.Error != "" {
			return false, "GitHub: " + st.Error, nil
		}
		i := slices.IndexFunc(st.PRs, func(p site.PullRequest) bool { return p.Number == it.PR })
		if i < 0 {
			if look < 6 { // just opened
				return false, fmt.Sprintf("waiting for #%d to show", it.PR), nil
			}
			return false, "", fmt.Errorf("#%d isn't open any more: see it on GitHub", it.PR)
		}
		pr = st.PRs[i]
		if it.HeadSHA == "" { // the update just made it
			it.HeadSHA = pr.HeadSHA
		}
		if pr.HeadSHA != it.HeadSHA {
			return false, "", fmt.Errorf("#%d has new commits since it was checked: look at them first", it.PR)
		}
		switch {
		case pr.Draft, pr.Conflicted, pr.Checks == site.ChecksFailing:
			return true, "", nil
		case pr.Checks == site.ChecksPending:
			passed = 0
			return false, "CI is running", nil
		case pr.Checks == site.ChecksNone:
			return look >= tries(graceCI), "waiting for CI to start", nil
		}
		// Passed: twice in a row, since a later job may only show once an
		// earlier one is done.
		passed++
		if pr.MergeState == "clean" {
			return passed >= 2, "CI passed; looking once more", nil
		}
		return passed >= 6, "waiting for GitHub to call it ready", nil
	})
	return st, pr, err
}

// deployed waits until production has the merge, or something that includes it.
func (r *roller) deployed(ctx context.Context, it *rollout.Item) error {
	return r.wait(ctx, waitDeploy, func(int) (bool, string, error) {
		st := r.repo(ctx, it)
		d := st.Deploy
		switch {
		case st.Error != "":
			return false, "GitHub: " + st.Error, nil
		case d == nil:
			return false, "", errors.New("the repository has no deploy workflow any more")
		case d.Deployed == it.MergeSHA:
			return true, "", nil
		case d.Deployed == st.Head && d.DeployedAt.After(it.MergedAt): // someone merged more, and that's live
			return true, "", nil
		case d.Failed != nil && d.Failed.SHA == it.MergeSHA && d.Running == nil:
			return false, "", fmt.Errorf("the deploy failed: %s", d.Failed.URL)
		case st.Head == it.MergeSHA && st.HeadCI == site.ChecksFailing:
			return false, "", fmt.Errorf("CI failed on %s after the merge, so it wasn't deployed", st.Default)
		case d.Running != nil:
			return false, "deploying", nil
		}
		return false, "CI runs on " + st.Default + ", then the deploy", nil
	})
}

// verified checks that the live site runs the version it should.
func (r *roller) verified(ctx context.Context, it *rollout.Item) error {
	if it.Core == "" {
		_, t, err := r.a.World.Local(ctx, it.Site, it.Theme)
		if err != nil {
			return err
		}
		if t.Git == nil || t.Git.Branch != t.Git.DefaultBranch || t.Core.Locked == "" {
			return errors.New("it's deployed, but this Mac's theme isn't on the merged branch, so the expected version isn't known: D brings it back, then run the rollout again")
		}
		it.Core = t.Core.Locked
	}
	return r.wait(ctx, waitLive, func(int) (bool, string, error) {
		p := r.a.World.Live(ctx, it.Site, it.Production)
		switch {
		case !p.Reachable || !p.Verified:
			return false, "the live site's companion: " + orBlank(p.Error, "no verified answer"), nil
		case bareVersion(p.TawCore) != bareVersion(it.Core):
			return false, fmt.Sprintf("the live site says taw/core %s, not %s", bareVersion(p.TawCore), bareVersion(it.Core)), nil
		}
		return true, "", nil
	})
}

// homeAnswers checks what a visitor gets.
func (r *roller) homeAnswers(ctx context.Context, it *rollout.Item) error {
	return r.wait(ctx, waitLive, func(int) (bool, string, error) {
		page, err := r.a.World.Home(ctx, it.Production)
		if err != nil {
			return false, "the home page: " + err.Error(), nil
		}
		return page.Status == 200, fmt.Sprintf("the home page answers %d", page.Status), nil
	})
}

// closeWeekly closes the weekly pull requests the update replaced, each
// looked at again first. A failure here is only a note.
func (r *roller) closeWeekly(ctx context.Context, it *rollout.Item) {
	if len(it.Superseded) == 0 {
		return
	}
	for _, pr := range r.repo(ctx, it).PRs {
		if !slices.Contains(it.Superseded, pr.Number) || !pr.SameRepo || pr.Branch != rollout.WeeklyBranch || !pr.LockOnly() {
			continue
		}
		if err := r.a.Merger.ClosePR(ctx, it.Repo, pr.Number, fmt.Sprintf("Superseded by #%d, which brought the same update and is live.", it.PR)); err != nil {
			it.Notes = append(it.Notes, fmt.Sprintf("the weekly #%d wasn't closed: %s", pr.Number, err))
			continue
		}
		r.say("Closed the weekly #%d", pr.Number)
	}
}

// note writes how it ended to the site's notes. Its update and its merge
// have their own.
func (r *roller) note(it *rollout.Item) {
	text := ""
	switch it.State {
	case rollout.Live:
		text = fmt.Sprintf("Rollout: taw/core %s is live and checked (#%d)", bareVersion(it.Core), it.PR)
	case rollout.Failed:
		text = fmt.Sprintf("Rollout: #%d is merged, but %s", it.PR, it.Reason)
	case rollout.Stopped:
		text = "Rollout stopped before merging: " + it.Reason
	default:
		return
	}
	_ = r.a.AddNote(it.Site, notes.TawFleet, text)
}

func summarizeRollout(r *roller) Summary {
	var live, before, after, notRun, nothing int
	var lines, caches []string
	for _, it := range r.run.Items {
		mark := "✗"
		switch it.State {
		case rollout.Live:
			live++
			mark = "✓"
			if !it.CacheCleared {
				caches = append(caches, bareHost(it.Production))
			}
		case rollout.Nothing:
			nothing++
			mark = "–"
		case rollout.Failed:
			after++
		case rollout.Stopped:
			before++
		default:
			notRun++
			mark = "–"
		}
		lines = append(lines, mark+" "+it.Site+": "+it.Words())
		if it.State == rollout.Live && it.CacheByHand != "" {
			lines = append(lines, "    "+it.CacheByHand)
		}
		for _, n := range it.Notes {
			lines = append(lines, "    "+n)
		}
	}
	if len(caches) > 0 {
		lines = append(lines, "Clear the page cache now (Hummingbird, WP Rocket, the host's): "+strings.Join(caches, ", "))
	}
	if after > 0 {
		lines = append(lines, "Production needs a look where it failed after the merge. To undo one: revert its merge on GitHub, which deploys the version before. Once it's fixed, the next rollout checks it first.")
	}
	var parts []string
	for _, c := range []struct {
		n    int
		word string
	}{{live, "live"}, {before, "stopped before merging"}, {after, "failed after merging"}, {notRun, "not started"}, {nothing, "had nothing to update"}} {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c.n, c.word))
		}
	}
	return Summary{Headline: "Rollout: " + strings.Join(parts, ", "), Lines: lines, Failed: before+after+notRun > 0, Unnoted: true,
		Report: RolloutOutcome{Run: r.run, Updates: r.updates}}
}

func bareHost(u string) string {
	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://"), "/")
}

func bareVersion(v string) string { return strings.TrimPrefix(v, "v") }
