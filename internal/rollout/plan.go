// Package rollout plans bringing every client site to the newest taw/core in
// one go: which sites can go through on one approval (the safe lane), which
// need someone to look first, and why. Planning only reads.
package rollout

import (
	"fmt"
	"strings"

	"github.com/Relmaur/taw-fleet/internal/composer"
	"github.com/Relmaur/taw-fleet/internal/handoff"
	"github.com/Relmaur/taw-fleet/internal/site"
	"github.com/Relmaur/taw-fleet/internal/taw"
	"github.com/Relmaur/taw-fleet/internal/watch"
)

// WeeklyBranch is the branch of taw/core's weekly Framework Sync workflow:
// its pull request brings the same update as `taw update`'s.
const WeeklyBranch = "framework-sync/auto"

// Lane is where a theme goes in a rollout.
type Lane string

// The lanes.
const (
	Safe      Lane = "safe"      // goes through on the one approval
	Attention Lane = "attention" // someone looks first: Reasons say at what
	Current   Lane = "current"   // nothing to roll out
	Excluded  Lane = "excluded"  // never part of a rollout: Reasons say why
)

// What a rollout does first for a safe theme.
const (
	Update = "update" // run its update, which opens the pull request
	Merge  = "merge"  // its update's pull request is open and passed: merge it
)

// Entry is one theme in the plan.
type Entry struct {
	Site       string   `json:"site"`
	Theme      string   `json:"theme"`
	Lane       Lane     `json:"lane"`
	Action     string   `json:"action,omitempty"`       // update | merge (safe lane)
	PR         int      `json:"pull_request,omitempty"` // the update's open pull request
	HeadSHA    string   `json:"head_sha,omitempty"`     // its commit when the plan was made
	Core       string   `json:"core,omitempty"`         // taw/core locked on this Mac
	Latest     string   `json:"latest,omitempty"`
	Production string   `json:"production,omitempty"` // what a merge deploys to
	Superseded []int    `json:"superseded"`           // weekly pull requests the update replaces
	Reasons    []string `json:"reasons"`
	Notes      []string `json:"notes"`
}

// Input is what a plan is made from. The sites carry their GitHub state.
type Input struct {
	Sites      []site.Site
	Latest     string                               // the newest taw/core ("" = each theme's own)
	Production func(slug string) string             // the production URL, "" when not configured
	Off        func(slug string) bool               // rollout = false in the settings
	Policy     func(dir string) (taw.Policy, error) // taw.json
}

// Plan is every TAW theme with its lane, in the sites' order.
func Plan(in Input) []Entry {
	out := []Entry{}
	for _, s := range in.Sites {
		for _, t := range s.TAWThemes() {
			if handoff.IsUmbrella(t) {
				continue
			}
			out = append(out, classify(in, s, t))
		}
	}
	return out
}

func classify(in Input, s site.Site, t site.Theme) Entry {
	e := Entry{Site: s.Slug, Theme: t.Dir, Core: t.Core.Locked, Latest: in.Latest,
		Production: in.Production(s.Slug), Superseded: []int{}, Reasons: []string{}, Notes: []string{}}
	if e.Latest == "" {
		e.Latest = t.Core.Latest
	}
	switch {
	case s.Moved != nil:
		return e.end(Excluded, "it left WordPress: "+s.Moved.To)
	case in.Off(s.Slug):
		return e.end(Excluded, "rollout = false in the settings")
	}

	behind := t.Core.Behind
	if e.Latest != "" && t.Core.Locked != "" {
		behind = composer.Older(t.Core.Locked, e.Latest)
	}
	var updates []site.PullRequest
	var weekly []site.PullRequest
	if st := t.GitHub; st != nil && st.Error == "" {
		for _, pr := range st.PRs {
			switch {
			case !pr.SameRepo: // a fork can name its branch anything
			case strings.HasPrefix(pr.Branch, watch.UpdateBranch):
				updates = append(updates, pr)
			case pr.Branch == WeeklyBranch:
				weekly = append(weekly, pr)
			}
		}
	}
	for _, pr := range weekly {
		if pr.LockOnly() {
			e.Superseded = append(e.Superseded, pr.Number)
		} else {
			e.Notes = append(e.Notes, fmt.Sprintf("the weekly #%d changes more than composer.lock: look at it before closing it", pr.Number))
		}
	}
	if !behind && len(updates) == 0 {
		if t.Core.Locked == "" {
			return e.end(Attention, "its taw/core version can't be read (composer.lock)")
		}
		return e.end(Current)
	}

	var why []string
	add := func(format string, args ...any) { why = append(why, fmt.Sprintf(format, args...)) }
	e.repository(t, add)
	if e.Production == "" {
		add("no production URL in the settings, so the live site can't be checked afterwards")
	}
	switch len(updates) {
	case 0:
		e.Action = Update
		e.checkUpdate(in, t, add)
	case 1:
		e.Action, e.PR, e.HeadSHA = Merge, updates[0].Number, updates[0].HeadSHA
		e.checkMerge(t, updates[0], add)
		if behind && t.Git != nil && t.Git.Branch == updates[0].Branch {
			e.Notes = append(e.Notes, fmt.Sprintf("#%d brings %s; %s is out since, so it needs another update after", updates[0].Number, t.Core.Locked, e.Latest))
		}
	default:
		var nums []string
		for _, pr := range updates {
			nums = append(nums, fmt.Sprintf("#%d", pr.Number))
		}
		add("several update pull requests are open (%s): close all but one", strings.Join(nums, ", "))
	}
	if len(why) > 0 {
		e.Action = ""
		return e.end(Attention, why...)
	}
	if e.Action == Update {
		e.Notes = append(e.Notes, "if its update changes more than composer.lock, it stops at its pull request")
	}
	return e.end(Safe)
}

func (e Entry) end(l Lane, reasons ...string) Entry {
	e.Lane = l
	e.Reasons = append(e.Reasons, reasons...)
	return e
}

// repository checks what every rollout needs of the theme's repository: a
// deploy to follow, and a default branch that's already in production (a
// merge would ship whatever else waits there).
func (e *Entry) repository(t site.Theme, add func(string, ...any)) {
	st := t.GitHub
	switch {
	case t.Git == nil:
		add("not a git repository")
		return
	case st == nil:
		add("no GitHub repository")
		return
	case st.Error != "":
		add("GitHub: %s", st.Error)
		return
	}
	if st.HeadCI == site.ChecksFailing {
		add("CI fails on %s", st.Default)
	}
	switch d := st.Deploy; {
	case d == nil:
		add("no deploy workflow, so a merge doesn't reach production")
	case d.Running != nil:
		add("a deploy is running")
	case d.Failed != nil:
		add("its last deploy failed: %s", d.Failed.URL)
	case d.Deployed == "":
		add("it has never deployed")
	case d.Deployed != st.Head:
		add("%s has other work not in production yet, which this would deploy too", st.Default)
	}
}

// checkUpdate is a theme whose update hasn't run: what `taw update` itself
// needs (a clean default branch), and a taw.json that ends in a pull request
// the rollout can look at before merging.
func (e *Entry) checkUpdate(in Input, t site.Theme, add func(string, ...any)) {
	if g := t.Git; g != nil {
		if reason := handoff.Skip(t); reason != "" {
			add("%s", reason)
		} else if g.DefaultBranch != "" && g.Branch != g.DefaultBranch { // Skip lets chore/ branches pass
			add("on %s, not %s", g.Branch, g.DefaultBranch)
		}
		if g.Ahead > 0 {
			add("%s has %d commit(s) not pushed", g.Branch, g.Ahead)
		}
		if g.Behind > 0 {
			add("%s is %d commit(s) behind its remote: pull first", g.Branch, g.Behind)
		}
	}
	pol, err := in.Policy(t.RealPath)
	switch {
	case err != nil:
		add("%s", err)
	case pol.Deliver != "pr":
		add("taw.json delivers with %q: a rollout needs \"pr\", so it can check the result before merging", pol.Deliver)
	case pol.Core != "minor":
		add("taw.json holds taw/core to %q", pol.Core)
	}
	if t.Kind == site.KindClassic && t.Drift != nil && len(t.Drift.Tier1) > 0 {
		add("its framework files differ from taw-theme's (%d), so the update changes more than composer.lock", len(t.Drift.Tier1))
	}
}

// checkMerge is a theme whose update's pull request is already open. A
// rollout is stricter than M: CI must have run and passed.
func (e *Entry) checkMerge(t site.Theme, pr site.PullRequest, add func(string, ...any)) {
	n := pr.Number
	switch {
	case pr.Draft:
		add("#%d is a draft", n)
	case pr.Conflicted:
		add("#%d conflicts with the default branch", n)
	case pr.Checks == site.ChecksFailing:
		add("#%d: CI failed", n)
	case pr.Checks == site.ChecksPending:
		add("#%d: CI is still running", n)
	case pr.Checks != site.ChecksPassing:
		add("#%d: no CI ran on it", n)
	case pr.MergeState != "clean":
		add("#%d: GitHub doesn't call it ready to merge (%s)", n, orUnknown(pr.MergeState))
	}
	if !pr.LockOnly() {
		add("#%d changes more than composer.lock (%d files)", n, pr.ChangedFiles)
	}
	if g := t.Git; g != nil {
		if g.Dirty > 0 {
			add("%d uncommitted change(s) on this Mac", g.Dirty)
		}
		if g.Branch != pr.Branch && g.Branch != g.DefaultBranch {
			add("this Mac is on %s, neither the update's branch nor the default one", orUnknown(g.Branch))
		}
		if g.Ahead > 0 {
			add("%s has %d commit(s) not pushed", g.Branch, g.Ahead)
		}
	}
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
