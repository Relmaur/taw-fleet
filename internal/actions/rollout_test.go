package actions

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Relmaur/taw-fleet/internal/config"
	"github.com/Relmaur/taw-fleet/internal/exec"
	"github.com/Relmaur/taw-fleet/internal/github"
	"github.com/Relmaur/taw-fleet/internal/live"
	"github.com/Relmaur/taw-fleet/internal/rollout"
	"github.com/Relmaur/taw-fleet/internal/site"
)

// fakeWorld is GitHub, this Mac and production for one or more sites. Each
// site's story is what its repository answers, look after look (the last
// one stays).
type fakeWorld struct {
	sites  map[string]*fakeSite // by slug
	merger *worldMerger
}

type fakeSite struct {
	site   site.Site
	theme  site.Theme
	before []site.RepoState // until its merge
	after  []site.RepoState // from its merge
	live   []site.Production
	home   int

	cached, stuck    bool // the home page comes from a cache; a purge doesn't change it
	purged           live.Purged
	purgeErr         error
	purges, visitors int
}

func next[T any](story *[]T) T {
	v := (*story)[0]
	if len(*story) > 1 {
		*story = (*story)[1:]
	}
	return v
}

func (w *fakeWorld) Repos(_ context.Context, repos []string) map[string]site.RepoState {
	out := map[string]site.RepoState{}
	for _, s := range w.sites {
		repo := s.theme.Git.Repo.FullName()
		if !slices.Contains(repos, repo) {
			continue
		}
		if w.merger.merged[repo] {
			out[repo] = next(&s.after)
		} else {
			out[repo] = next(&s.before)
		}
	}
	return out
}

func (w *fakeWorld) Local(_ context.Context, slug, _ string) (site.Site, site.Theme, error) {
	s := w.sites[slug]
	return s.site, s.theme, nil
}

func (w *fakeWorld) Live(_ context.Context, slug, _ string) site.Production {
	return next(&w.sites[slug].live)
}

func (w *fakeWorld) Home(_ context.Context, url string) (Page, error) {
	for _, s := range w.sites {
		if strings.Contains(url, s.site.Slug) {
			hit := s.cached
			if s.visitors > 0 { // someone got there right after the purge
				s.visitors--
				hit = true
			}
			return Page{Status: s.home, Cached: hit}, nil
		}
	}
	return Page{}, errors.New("no such site")
}

func (w *fakeWorld) Purge(_ context.Context, slug, _ string) (live.Purged, error) {
	s := w.sites[slug]
	s.purges++
	if s.purgeErr == nil && len(s.purged.Purged) > 0 && !s.stuck {
		s.cached = false
	}
	return s.purged, s.purgeErr
}

const repoOwner = "Acme/"

// rolloutSite is a theme whose update's pull request is open and passed,
// and whose merge deploys and answers.
func rolloutSite(t *testing.T, slug string) *fakeSite {
	t.Helper()
	s, th := fixture()
	s.ID, s.Slug = slug, slug
	th.Dir, th.RealPath = slug+"-theme", filepath.Join(t.TempDir(), slug)
	th.Core = site.CoreInfo{Installed: "v1.107.0", Locked: "v1.107.0"}
	th.Git = &site.GitInfo{Branch: "main", DefaultBranch: "main", Repo: &site.Repo{Host: "github.com", Owner: "Acme", Name: slug}}
	pr := site.PullRequest{Number: 41, Title: "Update taw/core", Branch: "taw/update-1", HeadSHA: "h1", SameRepo: true, Checks: site.ChecksPassing,
		MergeState: "clean", Files: []string{"composer.lock"}, ChangedFiles: 1}
	st := site.RepoState{Repo: repoOwner + slug, Default: "main", Head: "old", HeadCI: site.ChecksPassing, PRs: []site.PullRequest{pr},
		Deploy: &site.Deploy{Workflow: "Deploy", Deployed: "old"}}
	th.GitHub = &st
	s.Themes = []site.Theme{th}
	merged := st
	merged.PRs, merged.Head, merged.HeadCI = nil, "abcdef123", site.ChecksPending
	done := merged
	done.HeadCI, done.Deploy = site.ChecksPassing, &site.Deploy{Workflow: "Deploy", Deployed: "abcdef123"}
	return &fakeSite{site: s, theme: th, before: []site.RepoState{st}, after: []site.RepoState{merged, done}, home: 200,
		cached: true, purged: live.Purged{Purged: []string{"hummingbird"}},
		live: []site.Production{{Reachable: true, Verified: true, TawCore: "1.107.0"}}}
}

func (s *fakeSite) pr() *site.PullRequest {
	prs := slices.Clone(s.before[0].PRs)
	s.before[0].PRs = prs
	return &prs[0]
}

type worldMerger struct {
	fakeMerger
	merged map[string]bool
}

func (m *worldMerger) Merge(ctx context.Context, repo string, pr site.PullRequest) (github.Merged, error) {
	m.merged[repo] = true
	return m.fakeMerger.Merge(ctx, repo, pr)
}

func rolloutSetup(t *testing.T, sites ...*fakeSite) (*Actions, *exec.FakeRunner, *fakeWorld) {
	t.Helper()
	cfg := config.Config{Sites: map[string]config.Site{}}
	w := &fakeWorld{sites: map[string]*fakeSite{}}
	for _, s := range sites {
		cfg.Sites[s.site.Slug] = config.Site{ProductionURL: "https://" + s.site.Slug + ".test"}
		w.sites[s.site.Slug] = s
	}
	a, f := setup(t, cfg)
	w.merger = &worldMerger{merged: map[string]bool{}}
	a.World, a.Merger, a.RolloutPoll = w, w.merger, time.Microsecond
	return a, f, w
}

func (a *Actions) rolloutFor(t *testing.T, sites ...*fakeSite) (Summary, map[string]*rollout.Item, string) {
	t.Helper()
	var list []site.Site
	for _, s := range sites {
		list = append(list, s.site)
	}
	plan, err := a.PlanRollout(context.Background(), list, nil)
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.RolloutTask(plan)
	if err != nil {
		t.Fatalf("%v: %+v", err, plan.Entries)
	}
	var out strings.Builder
	sum, err := task.Run(context.Background(), &out)
	if err != nil {
		t.Fatal(err)
	}
	items := map[string]*rollout.Item{}
	for _, it := range sum.Report.(RolloutOutcome).Run.Items {
		items[it.Site] = it
	}
	return sum, items, out.String()
}

func TestRolloutTakesAnOpenUpdateLive(t *testing.T) {
	s := rolloutSite(t, "acme")
	weekly := site.PullRequest{Number: 40, Branch: rollout.WeeklyBranch, SameRepo: true, Files: []string{"composer.lock"}, ChangedFiles: 1}
	s.before[0].PRs = append(s.before[0].PRs, weekly)
	for i := range s.after {
		s.after[i].PRs = []site.PullRequest{weekly, {Number: 50, Branch: "someone", SameRepo: true}}
	}
	a, _, w := rolloutSetup(t, s)
	sum, items, out := a.rolloutFor(t, s)
	it := items["acme"]
	if it.State != rollout.Live || it.MergeSHA != "abcdef123" || it.Core != "v1.107.0" || sum.Failed {
		t.Errorf("item = %+v\n%s", it, out)
	}
	if !slices.Equal(w.merger.closed, []int{40}) {
		t.Errorf("closed %v, want only the weekly one", w.merger.closed)
	}
	for _, want := range []string{"» ci\n", "» merge\n", "» deploy\n", "» verify\n", "» cache\n", BatchEnd + "acme/acme-theme live live on taw/core 1.107.0  ·  page cache cleared\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(strings.Join(sum.Lines, "\n"), "Clear the page cache now") || s.purges != 1 {
		t.Errorf("%d purges, lines = %q", s.purges, sum.Lines)
	}
}

// A cache that can't be cleared never fails a rollout: it's left to the
// person, with the reason. "Cleared" is only said when it was seen.
func TestRolloutClearsThePageCache(t *testing.T) {
	cases := map[string]struct {
		site    func(s *fakeSite)
		cleared bool
		why     string
		purges  int
	}{
		"a visitor came first":    {func(s *fakeSite) { s.visitors = 1 }, true, "", 2},
		"no page cache at all":    {func(s *fakeSite) { s.cached, s.purged = false, live.Purged{} }, true, "", 1},
		"an old companion":        {func(s *fakeSite) { s.purgeErr = live.ErrNoPurge }, false, "0.5.1 can", 1},
		"a cache it doesn't know": {func(s *fakeSite) { s.purged = live.Purged{} }, false, "found no cache it knows", 1},
		"still from the cache":    {func(s *fakeSite) { s.stuck = true }, false, "still comes from the cache", 2},
		"a layer failed":          {func(s *fakeSite) { s.purged.Failed = map[string]string{"wp-rocket": "no disk"} }, false, "wp-rocket: no disk", 1},
	}
	for name, c := range cases {
		s := rolloutSite(t, "acme")
		c.site(s)
		a, _, _ := rolloutSetup(t, s)
		sum, items, _ := a.rolloutFor(t, s)
		it, lines := items["acme"], strings.Join(sum.Lines, "\n")
		if it.State != rollout.Live || sum.Failed || it.CacheCleared != c.cleared || !strings.Contains(it.CacheByHand, c.why) || s.purges != c.purges {
			t.Errorf("%s: %d purges, %+v", name, s.purges, it)
		}
		if byHand := strings.Contains(lines, "Clear the page cache now") && strings.Contains(lines, "acme.test"); byHand == c.cleared {
			t.Errorf("%s: lines = %s", name, lines)
		}
	}
}

func TestPurgeTask(t *testing.T) {
	s := rolloutSite(t, "acme")
	a, _, _ := rolloutSetup(t, s)
	task, err := a.PurgeTask(s.site)
	if err != nil || task.Ask != "Clear every page cache on acme.test?" || s.purges != 0 {
		t.Fatalf("%v %+v", err, task)
	}
	sum, err := task.Run(context.Background(), &strings.Builder{})
	if err != nil || sum.Headline != "acme.test: page cache cleared and checked (hummingbird)" {
		t.Errorf("%v %+v", err, sum)
	}
	s.purgeErr = live.ErrNoPurge
	if _, err := task.Run(context.Background(), &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "isn't cleared") {
		t.Errorf("an old companion: %v", err)
	}
	if _, err := a.PurgeTask(site.Site{Slug: "other"}); err == nil {
		t.Error("no production_url: nothing to clear")
	}
}

// Nothing merges unless what's there right before the merge still passes.
func TestRolloutStopsBeforeTheMerge(t *testing.T) {
	cases := map[string]struct {
		now  func(s *fakeSite) // what changed since the plan
		want string
	}{
		"new commits":       {func(s *fakeSite) { s.pr().HeadSHA = "h2" }, "new commits"},
		"CI failed":         {func(s *fakeSite) { s.pr().Checks = site.ChecksFailing }, "CI failed"},
		"CI never ran":      {func(s *fakeSite) { s.pr().Checks = site.ChecksNone }, "no CI ran"},
		"more files":        {func(s *fakeSite) { s.pr().ChangedFiles = 2 }, "more than composer.lock"},
		"blocked":           {func(s *fakeSite) { s.pr().MergeState = "blocked" }, "blocked"},
		"closed":            {func(s *fakeSite) { s.before[0].PRs = nil }, "isn't open any more"},
		"other work landed": {func(s *fakeSite) { s.before[0].Head = "new" }, "other work"},
		"uncommitted work":  {func(s *fakeSite) { g := *s.theme.Git; g.Dirty = 1; s.theme.Git = &g }, "1 uncommitted"},
		"unverified live":   {func(s *fakeSite) { s.live[0].Verified = false }, "verified signature"},
	}
	for name, c := range cases {
		s, other := rolloutSite(t, "acme"), rolloutSite(t, "beta")
		a, _, w := rolloutSetup(t, s, other)
		plan, err := a.PlanRollout(context.Background(), []site.Site{s.site, other.site}, nil)
		if err != nil || len(plan.Jobs) != 2 {
			t.Fatalf("%s: plan %v %+v", name, err, plan.Entries)
		}
		c.now(s)
		task, _ := a.RolloutTask(plan)
		var out strings.Builder
		sum, err := task.Run(context.Background(), &out)
		if err != nil {
			t.Fatal(err)
		}
		items := sum.Report.(RolloutOutcome).Run.Items
		if items[0].State != rollout.Stopped || !strings.Contains(items[0].Reason, c.want) || w.merger.merged[repoOwner+"acme"] {
			t.Errorf("%s: %+v, want stopped with %q", name, items[0], c.want)
		}
		if items[1].State != rollout.Live || !sum.Failed {
			t.Errorf("%s: the next site still goes: %+v", name, items[1])
		}
	}
}

// A failure after a merge stops the next merges, and the next rollout looks
// at that site first.
func TestRolloutFailureAfterTheMerge(t *testing.T) {
	cases := map[string]struct {
		after func(s *fakeSite)
		want  string
	}{
		"deploy failed": {func(s *fakeSite) {
			s.after = s.after[:1]
			s.after[0].Deploy = &site.Deploy{Deployed: "old", Failed: &site.Run{SHA: "abcdef123", URL: "https://run"}}
		}, "the deploy failed: https://run"},
		"CI failed on main": {func(s *fakeSite) { s.after = s.after[:1]; s.after[0].HeadCI = site.ChecksFailing }, "CI failed on main"},
		"old version":       {func(s *fakeSite) { s.live[0].TawCore = "1.105.2" }, "says taw/core 1.105.2, not 1.107.0"},
		"home page down":    {func(s *fakeSite) { s.home = 500 }, "home page answers 500"},
	}
	for name, c := range cases {
		s, other := rolloutSite(t, "acme"), rolloutSite(t, "beta")
		c.after(s)
		a, _, w := rolloutSetup(t, s, other)
		sum, items, _ := a.rolloutFor(t, s, other)
		if items["acme"].State != rollout.Failed || !strings.Contains(items["acme"].Reason, c.want) {
			t.Errorf("%s: %+v, want %q", name, items["acme"], c.want)
		}
		if items["beta"].State != rollout.NotRun || w.merger.merged[repoOwner+"beta"] || !sum.Failed {
			t.Errorf("%s: the next site must not merge: %+v", name, items["beta"])
		}

		// Fixed by hand: the next run only checks acme, then takes beta.
		good := rolloutSite(t, "acme")
		s.after, s.live, s.home, s.before = good.after[1:], good.live, 200, good.after[1:]
		s.site.Themes = []site.Theme{s.theme}
		_, items, out := a.rolloutFor(t, s, other)
		if items["acme"].State != rollout.Live || items["beta"].State != rollout.Live || strings.Count(out, "» merge") != 1 {
			t.Errorf("%s: the next rollout: acme %+v, beta %+v\n%s", name, items["acme"], items["beta"], out)
		}
		if left := rollout.Unconfirmed(a.RolloutDir(), a.now()); len(left) != 0 {
			t.Errorf("%s: still unconfirmed: %+v", name, left)
		}
	}
}

func TestRolloutRunsTheUpdate(t *testing.T) {
	cases := map[string]struct {
		report, state, want string
		fix                 int
	}{
		"opens its pull request": {`{"status":"updated","branch":"taw/update-1","delivered":{"how":"pr","url":"https://github.com/Acme/acme/pull/41"}}`, rollout.Live, "", 0},
		"ran a migration":        {`{"status":"updated","migrations":["1.107.0/x"],"delivered":{"how":"pr","url":"https://github.com/Acme/acme/pull/41"}}`, rollout.Stopped, "ran migrations (1.107.0/x)", 0},
		"left a manual step":     {`{"status":"updated","manual":["y"],"delivered":{"how":"pr","url":"https://github.com/Acme/acme/pull/41"}}`, rollout.Stopped, "1 step for a person", 0},
		"failed a check":         {`{"status":"failed","failure":{"step":"phpstan"}}`, rollout.Stopped, "stopped at phpstan", 1},
		"nothing to do":          {`{"status":"up-to-date"}`, rollout.Nothing, "", 0},
	}
	for name, c := range cases {
		s := rolloutSite(t, "acme")
		open := s.before[0]
		none := open
		none.PRs = nil
		s.before = []site.RepoState{none, none, open} // the plan, then right after the update, then it shows
		s.site.Themes[0].Core = site.CoreInfo{Installed: "v1.105.2", Locked: "v1.105.2", Latest: "v1.107.0", Behind: true}
		a, f, w := rolloutSetup(t, s)
		mustWriteBody(t, filepath.Join(s.theme.RealPath, "vendor", "composer", "installed.json"), `{"packages":[{"name":"taw/core","version":"v1.105.2"}]}`)
		f.Script = func(sp exec.Spec) (exec.Result, error) {
			if slices.Contains(sp.Args, "update") {
				return exec.Result{Stdout: []byte(c.report)}, nil
			}
			return exec.Result{}, nil
		}
		sum, items, out := a.rolloutFor(t, s)
		it := items["acme"]
		if it.State != c.state || !strings.Contains(it.Reason, c.want) || len(sum.Report.(RolloutOutcome).Updates) != c.fix {
			t.Errorf("%s: %+v\n%s", name, it, out)
		}
		if w.merger.merged[repoOwner+"acme"] != (c.state == rollout.Live) {
			t.Errorf("%s: merged = %v", name, w.merger.merged)
		}
	}
}

func TestRolloutOneAtATimeAndOnly(t *testing.T) {
	s, other := rolloutSite(t, "acme"), rolloutSite(t, "beta")
	a, _, w := rolloutSetup(t, s, other)
	plan, err := a.PlanRollout(context.Background(), []site.Site{s.site, other.site}, []string{"beta"})
	if err != nil || len(plan.Jobs) != 1 || plan.Jobs[0].Site.Slug != "beta" {
		t.Fatalf("only: %v %+v", err, plan.Jobs)
	}
	a.CoreLatest = func(context.Context) (string, error) { return "v1.108.0", nil }
	if fresh, err := a.PlanRollout(context.Background(), []site.Site{other.site}, nil); err != nil || fresh.Jobs[0].Theme.Core.Latest != "v1.108.0" {
		t.Errorf("the newest version is the one just asked for: %v %+v", err, fresh.Jobs)
	}
	a.CoreLatest = nil
	release, err := rollout.Lock(a.RolloutDir())
	if err != nil {
		t.Fatal(err)
	}
	task, _ := a.RolloutTask(plan)
	if _, err := task.Run(context.Background(), &strings.Builder{}); !errors.Is(err, rollout.ErrRunning) || len(w.merger.merged) != 0 {
		t.Errorf("a second rollout: %v", err)
	}
	release()
	if _, err := task.Run(context.Background(), &strings.Builder{}); err != nil {
		t.Errorf("after the first: %v", err)
	}
}
