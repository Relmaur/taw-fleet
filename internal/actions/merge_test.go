package actions

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/Relmaur/taw-fleet/internal/config"
	"github.com/Relmaur/taw-fleet/internal/exec"
	"github.com/Relmaur/taw-fleet/internal/github"
	"github.com/Relmaur/taw-fleet/internal/notes"
	"github.com/Relmaur/taw-fleet/internal/site"
)

type fakeMerger struct {
	merged  int
	deleted string
	closed  []int
	err     error
}

func (f *fakeMerger) Merge(_ context.Context, _ string, pr site.PullRequest) (github.Merged, error) {
	if f.err != nil {
		return github.Merged{}, f.err
	}
	f.merged = pr.Number
	return github.Merged{SHA: "abcdef123", Method: "merge"}, nil
}

func (f *fakeMerger) DeleteBranch(_ context.Context, _, branch string) error {
	f.deleted = branch
	return nil
}

func (f *fakeMerger) ClosePR(_ context.Context, _ string, number int, _ string) error {
	f.closed = append(f.closed, number)
	return nil
}

func mergeFixture() (site.Site, site.Theme, site.PullRequest) {
	s, th := fixture()
	pr := site.PullRequest{Number: 12, Title: "Update taw/core", Branch: "chore/taw-core-1.78.1", Checks: site.ChecksPassing, SameRepo: true}
	th.Git.Branch = pr.Branch
	th.GitHub = &site.RepoState{Repo: "Relmaur/ls-mexico--theme", Default: "main", PRs: []site.PullRequest{pr}, Deploy: &site.Deploy{Workflow: "Deploy"}}
	return s, th, pr
}

func TestMergeTask(t *testing.T) {
	a, f := setup(t, config.Config{Sites: map[string]config.Site{"ls-mxico": {ProductionURL: "https://lsmexico.mx"}}})
	m := &fakeMerger{}
	a.Merger = m
	s, th, pr := mergeFixture()

	task, err := a.MergeTask(s, th, pr)
	if err != nil {
		t.Fatal(err)
	}
	if task.Ask != "Merge #12 “Update taw/core” into main? CI passed. This deploys https://lsmexico.mx (production)." || !task.Writes {
		t.Errorf("Ask = %q", task.Ask)
	}
	sum, err := task.Run(context.Background(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if m.merged != 12 || m.deleted != pr.Branch {
		t.Errorf("merged %d, deleted %q", m.merged, m.deleted)
	}
	var git []string
	for _, c := range f.Calls() {
		git = append(git, strings.Join(c.Args, " "))
		if c.Dir != th.RealPath {
			t.Errorf("git ran in %s", c.Dir)
		}
	}
	if strings.Join(git, " | ") != "switch main | pull --ff-only | branch -d chore/taw-core-1.78.1" {
		t.Errorf("local git = %v", git)
	}
	res, _ := sum.Report.(MergeResult)
	if sum.Headline != "Merged #12 into main; deploying lsmexico.mx" || res.SHA != "abcdef123" || !res.Deploys || res.Repo != "Relmaur/ls-mexico--theme" {
		t.Errorf("summary = %q, %+v", sum.Headline, res)
	}
	if !slices.Contains(sum.Lines, CacheAfterDeploy) {
		t.Errorf("no page-cache reminder: %q", sum.Lines)
	}
	// The merge is in the site's notes, with the pull request's title.
	if es, _ := notes.Read(a.NotesFile(s.Slug)); len(es) != 1 || es[0].By != notes.TawFleet || es[0].Text != "Merged #12 (Update taw/core) into main; deploying lsmexico.mx" {
		t.Errorf("notes = %+v", es)
	}
}

func TestMergeTaskRefusesAndLeavesDirtyThemesAlone(t *testing.T) {
	a, f := setup(t, config.Config{})
	a.Merger = &fakeMerger{}
	s, th, pr := mergeFixture()
	for _, c := range []struct {
		mutate func(*site.PullRequest)
		want   string
	}{
		{func(p *site.PullRequest) { p.Draft = true }, "draft"},
		{func(p *site.PullRequest) { p.Conflicted = true }, "conflicts"},
		{func(p *site.PullRequest) { p.Checks = site.ChecksFailing }, "CI failed"},
		{func(p *site.PullRequest) { p.Checks = site.ChecksPending }, "still running"},
	} {
		p := pr
		c.mutate(&p)
		if _, err := a.MergeTask(s, th, p); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("want %q, got %v", c.want, err)
		}
	}

	th.Git.Dirty = 4
	th.GitHub.Deploy = nil
	f.Script = func(sp exec.Spec) (exec.Result, error) {
		if sp.Args[0] == "status" {
			return exec.Result{Stdout: []byte(" M a.txt\n M b.txt\n")}, nil
		}
		return exec.Result{}, nil
	}
	task, _ := a.MergeTask(s, th, pr)
	if task.Ask != "Merge #12 “Update taw/core” into main? CI passed." {
		t.Errorf("no deploy workflow: %q", task.Ask)
	}
	sum, _ := task.Run(context.Background(), io.Discard)
	if len(f.Calls()) != 1 || !strings.Contains(strings.Join(sum.Lines, "\n"), "2 uncommitted change(s)") {
		t.Errorf("tracked changes leave it alone: calls %d, lines %v", len(f.Calls()), sum.Lines)
	}

	// Untracked files only (the update's .taw/ report): back on main anyway.
	a2, f2 := setup(t, config.Config{})
	a2.Merger = &fakeMerger{}
	task, _ = a2.MergeTask(s, th, pr)
	if _, err := task.Run(context.Background(), io.Discard); err != nil {
		t.Fatal(err)
	}
	var git []string
	for _, c := range f2.Calls() {
		git = append(git, strings.Join(c.Args, " "))
	}
	if strings.Join(git, " | ") != "status --porcelain --untracked-files=no | switch main | pull --ff-only | branch -d chore/taw-core-1.78.1" {
		t.Errorf("untracked only: %v", git)
	}

	a.Merger = &fakeMerger{err: errors.New("405 Base branch was modified")}
	task, _ = a.MergeTask(s, th, pr)
	if _, err := task.Run(context.Background(), io.Discard); err == nil {
		t.Error("a refused merge fails the task")
	}
}

func TestMergeTaskKeepsTheCopyInStep(t *testing.T) {
	a, f := setup(t, config.Config{})
	a.Merger = &fakeMerger{}
	s, th, pr := mergeFixture()
	th.Git.Remote = "origin-agency" // taw.json's update.remote: origin is a copy

	task, _ := a.MergeTask(s, th, pr)
	if !strings.Contains(task.Ask, "Then origin (the copy) gets main too") {
		t.Errorf("Ask = %q", task.Ask)
	}
	if _, err := task.Run(context.Background(), io.Discard); err != nil {
		t.Fatal(err)
	}
	var git []string
	for _, c := range f.Calls() {
		git = append(git, strings.Join(c.Args, " "))
	}
	want := "switch main | pull --ff-only origin-agency main | branch -d chore/taw-core-1.78.1 | remote get-url origin | push origin main:main"
	if strings.Join(git, " | ") != want {
		t.Errorf("local git = %v", git)
	}

	// A copy with commits of its own can't fast-forward: it's left alone.
	a2, f2 := setup(t, config.Config{})
	a2.Merger = &fakeMerger{}
	f2.Script = func(sp exec.Spec) (exec.Result, error) {
		if len(sp.Args) > 0 && sp.Args[0] == "push" {
			return exec.Result{Code: 1, Stderr: []byte("! [rejected] main -> main (non-fast-forward)")}, nil
		}
		return exec.Result{}, nil
	}
	task, _ = a2.MergeTask(s, th, pr)
	sum, err := task.Run(context.Background(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Join(sum.Lines, "\n"); !strings.Contains(lines, "has commits of its own") || !strings.Contains(lines, "--force-with-lease origin main") {
		t.Errorf("lines = %v", sum.Lines)
	}
}
