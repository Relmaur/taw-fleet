package rollout

import (
	"strings"
	"testing"

	"github.com/Relmaur/taw-fleet/internal/site"
	"github.com/Relmaur/taw-fleet/internal/taw"
)

// behind is a client theme one release behind, on a clean default branch
// that production has.
func behind() site.Site {
	return site.Site{Slug: "acme", Themes: []site.Theme{{Dir: "acme-theme", IsTAW: true, Kind: site.KindClassic,
		Core: site.CoreInfo{Installed: "v1.105.2", Locked: "v1.105.2", Behind: true},
		Git:  &site.GitInfo{Branch: "main", DefaultBranch: "main", Upstream: "origin/main"},
		GitHub: &site.RepoState{Repo: "Acme/theme", Default: "main", Head: "aaa", HeadCI: site.ChecksPassing,
			Deploy: &site.Deploy{Workflow: "Deploy", Deployed: "aaa"}}}}}
}

func updatePR() site.PullRequest {
	return site.PullRequest{Number: 41, Branch: "taw/update-1", HeadSHA: "h41", SameRepo: true, Checks: site.ChecksPassing,
		MergeState: "clean", Files: []string{"composer.lock"}, ChangedFiles: 1}
}

// open is the same theme once its update opened a pull request.
func open() site.Site {
	s := behind()
	t := &s.Themes[0]
	t.Core = site.CoreInfo{Installed: "v1.107.0", Locked: "v1.107.0"}
	t.Git.Branch = "taw/update-1"
	t.GitHub.PRs = []site.PullRequest{updatePR()}
	return s
}

func plan(s site.Site, pol taw.Policy) Entry {
	return Plan(Input{Sites: []site.Site{s}, Latest: "v1.107.0",
		Production: func(string) string { return "https://acme.test" },
		Off:        func(slug string) bool { return slug == "off" },
		Policy:     func(string) (taw.Policy, error) { return pol, nil }})[0]
}

func TestLanes(t *testing.T) {
	def := taw.Policy{Core: "minor", Scaffold: "auto", Deliver: "pr"}
	cases := []struct {
		name   string
		from   func() site.Site
		mutate func(*site.Site, *site.Theme, *taw.Policy)
		lane   Lane
		action string
		reason string // part of the reasons
	}{
		{"behind and clean", behind, nil, Safe, Update, ""},
		{"update open and green", open, nil, Safe, Merge, ""},
		{"current", behind, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.Core.Locked = "v1.107.0" }, Current, "", ""},
		{"moved", behind, func(s *site.Site, _ *site.Theme, _ *taw.Policy) { s.Moved = &site.Moved{To: "Laravel"} }, Excluded, "", "Laravel"},
		{"switched off", open, func(s *site.Site, _ *site.Theme, _ *taw.Policy) { s.Slug = "off" }, Excluded, "", "rollout = false"},

		{"dirty", behind, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.Git.Dirty = 2 }, Attention, "", "2 uncommitted"},
		{"feature branch", behind, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.Git.Branch = "feature/x" }, Attention, "", "on feature/x"},
		{"chore branch", behind, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.Git.Branch = "chore/x" }, Attention, "", "on chore/x"},
		{"unpushed", behind, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.Git.Ahead = 1 }, Attention, "", "not pushed"},
		{"stale", behind, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.Git.Behind = 1 }, Attention, "", "pull first"},
		{"no repository", behind, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.GitHub = nil }, Attention, "", "no GitHub"},
		{"GitHub unreadable", behind, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.GitHub = &site.RepoState{Error: "no token"} }, Attention, "", "no token"},
		{"no deploy", behind, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.GitHub.Deploy = nil }, Attention, "", "no deploy workflow"},
		{"other work waiting", behind, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.GitHub.Head = "bbb" }, Attention, "", "other work"},
		{"default branch red", behind, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.GitHub.HeadCI = site.ChecksFailing }, Attention, "", "CI fails"},
		{"merges itself", behind, func(_ *site.Site, _ *site.Theme, p *taw.Policy) { p.Deliver = "pr+merge" }, Attention, "", "pr+merge"},
		{"pinned", behind, func(_ *site.Site, _ *site.Theme, p *taw.Policy) { p.Core = "pinned:1.105.2" }, Attention, "", "pinned"},
		{"framework files differ", behind, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.Drift = &site.Drift{Tier1: []string{"a"}} }, Attention, "", "framework files"},

		{"CI running", open, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.GitHub.PRs[0].Checks = site.ChecksPending }, Attention, "", "still running"},
		{"no CI", open, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.GitHub.PRs[0].Checks = site.ChecksNone }, Attention, "", "no CI"},
		{"CI failed", open, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.GitHub.PRs[0].Checks = site.ChecksFailing }, Attention, "", "CI failed"},
		{"conflict", open, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.GitHub.PRs[0].Conflicted = true }, Attention, "", "conflicts"},
		{"blocked", open, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.GitHub.PRs[0].MergeState = "blocked" }, Attention, "", "blocked"},
		{"state unknown", open, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.GitHub.PRs[0].MergeState = "" }, Attention, "", "unknown"},
		{"more than the lock", open, func(_ *site.Site, h *site.Theme, _ *taw.Policy) {
			h.GitHub.PRs[0].Files, h.GitHub.PRs[0].ChangedFiles = []string{"composer.lock", "style.css"}, 2
		}, Attention, "", "more than composer.lock"},
		{"file list cut short", open, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.GitHub.PRs[0].ChangedFiles = 60 }, Attention, "", "60 files"},
		{"two updates", open, func(_ *site.Site, h *site.Theme, _ *taw.Policy) {
			p := updatePR()
			p.Number = 42
			h.GitHub.PRs = append(h.GitHub.PRs, p)
		}, Attention, "", "#41, #42"},
		{"on another branch", open, func(_ *site.Site, h *site.Theme, _ *taw.Policy) { h.Git.Branch = "feature/x" }, Attention, "", "feature/x"},
		{"a fork's lookalike", behind, func(_ *site.Site, h *site.Theme, _ *taw.Policy) {
			p := updatePR()
			p.SameRepo = false
			h.GitHub.PRs = []site.PullRequest{p}
		}, Safe, Update, ""},
	}
	for _, c := range cases {
		s, pol := c.from(), def
		if c.mutate != nil {
			c.mutate(&s, &s.Themes[0], &pol)
		}
		e := plan(s, pol)
		if e.Lane != c.lane || e.Action != c.action || !strings.Contains(strings.Join(e.Reasons, "; "), c.reason) {
			t.Errorf("%s: %s %q %v, want %s %q %q", c.name, e.Lane, e.Action, e.Reasons, c.lane, c.action, c.reason)
		}
		if (e.Lane == Safe || e.Lane == Current) && len(e.Reasons) > 0 {
			t.Errorf("%s: %s with reasons %v", c.name, e.Lane, e.Reasons)
		}
	}
}

func TestWeeklyDuplicates(t *testing.T) {
	s := open()
	weekly := site.PullRequest{Number: 40, Branch: WeeklyBranch, SameRepo: true, Checks: site.ChecksNone, MergeState: "blocked",
		Files: []string{"composer.lock"}, ChangedFiles: 1}
	s.Themes[0].GitHub.PRs = append(s.Themes[0].GitHub.PRs, weekly)
	pol := taw.Policy{Core: "minor", Deliver: "pr"}
	e := plan(s, pol)
	if e.Lane != Safe || e.PR != 41 || e.HeadSHA != "h41" || len(e.Superseded) != 1 || e.Superseded[0] != 40 {
		t.Errorf("a lock-only weekly pull request is a duplicate: %+v", e)
	}
	s.Themes[0].GitHub.PRs[1].Files, s.Themes[0].GitHub.PRs[1].ChangedFiles = []string{"composer.lock", "bin/taw"}, 2
	if e = plan(s, pol); len(e.Superseded) != 0 || len(e.Notes) != 1 {
		t.Errorf("one that changes more isn't: %+v", e)
	}
}
