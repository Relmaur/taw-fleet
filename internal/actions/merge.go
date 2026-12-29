package actions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Relmaur/taw-fleet/internal/exec"
	"github.com/Relmaur/taw-fleet/internal/github"
	"github.com/Relmaur/taw-fleet/internal/restore"
	"github.com/Relmaur/taw-fleet/internal/site"
)

// Merger merges pull requests (internal/github's Client).
type Merger interface {
	Merge(ctx context.Context, repo string, pr site.PullRequest) (github.Merged, error)
	DeleteBranch(ctx context.Context, repo, branch string) error
	ClosePR(ctx context.Context, repo string, number int, comment string) error
}

// MergeResult is a MergeTask's Summary.Report: what to follow next.
type MergeResult struct {
	Repo       string // owner/name
	SHA        string // the commit on the default branch
	Number     int
	Production string // the production URL, when configured
	Deploys    bool   // the repository has a deploy workflow
}

// MergeTask merges one of the theme's open pull requests, deletes its
// branch, and brings the local theme onto the updated default branch when
// that's safe (a clean tree on the merged branch or the default one).
func (a *Actions) MergeTask(s site.Site, t site.Theme, pr site.PullRequest) (Task, error) {
	st := t.GitHub
	if st == nil {
		return Task{}, errors.New("GitHub hasn't been read yet (L reads it)")
	}
	if a.Merger == nil {
		return Task{}, errors.New("GitHub isn't available here")
	}
	switch {
	case pr.Draft:
		return Task{}, fmt.Errorf("#%d is a draft", pr.Number)
	case pr.Conflicted:
		return Task{}, fmt.Errorf("#%d conflicts with %s: resolve it first", pr.Number, st.Default)
	case pr.Checks == site.ChecksFailing:
		return Task{}, fmt.Errorf("#%d: CI failed", pr.Number)
	case pr.Checks == site.ChecksPending:
		return Task{}, fmt.Errorf("#%d: CI is still running; wait for it", pr.Number)
	}
	prod := a.Config.Site(s.Slug).ProductionURL
	ci := "CI passed"
	if pr.Checks == site.ChecksNone {
		ci = "It has no CI"
	}
	ask := fmt.Sprintf("Merge #%d “%s” into %s? %s.", pr.Number, pr.Title, st.Default, ci)
	switch {
	case st.Deploy != nil && prod != "":
		ask += " This deploys " + prod + " (production)."
	case st.Deploy != nil:
		ask += " This starts the " + st.Deploy.Workflow + " workflow."
	}
	if t.Git != nil && t.Git.Remote != "" {
		ask += " Then origin (the copy) gets " + st.Default + " too, when it can follow."
	}
	res := MergeResult{Repo: st.Repo, Number: pr.Number, Production: prod, Deploys: st.Deploy != nil}

	return a.noted(s.Slug, Task{
		Title:  fmt.Sprintf("Merge #%d: %s", pr.Number, t.Dir),
		Writes: true,
		Ask:    ask,
		Quiet:  true,
		Run: func(ctx context.Context, out io.Writer) (Summary, error) {
			say := sayTo(out)
			note := fmt.Sprintf("before merging #%d", pr.Number)
			if st.Deploy != nil && st.Deploy.Deployed != "" {
				note += " (production had " + short(st.Deploy.Deployed) + ")"
			}
			if err := a.checkpoint(ctx, s, t, restore.BeforeMerge, note, out); err != nil {
				return Summary{}, err
			}
			m, err := a.Merger.Merge(ctx, st.Repo, pr)
			if err != nil {
				return Summary{}, err
			}
			res.SHA = m.SHA
			say("Merged #%d into %s (%s, %s)", pr.Number, st.Default, m.Method, short(m.SHA))
			lines := []string{fmt.Sprintf("merged #%d (%s %s)", pr.Number, m.Method, short(m.SHA))}
			if pr.SameRepo {
				if err := a.Merger.DeleteBranch(ctx, st.Repo, pr.Branch); err != nil {
					lines = append(lines, "branch not deleted: "+err.Error())
				} else {
					say("Deleted the branch %s on GitHub", pr.Branch)
				}
			}
			if note := a.pullDefault(ctx, t, st.Default, pr.Branch, say); note != "" {
				lines = append(lines, note)
			}
			head := fmt.Sprintf("Merged #%d into %s", pr.Number, st.Default)
			if res.Deploys {
				lines = append(lines, CacheAfterDeploy)
			}
			switch {
			case res.Deploys && prod != "":
				head += "; deploying " + strings.TrimPrefix(strings.TrimPrefix(prod, "https://"), "http://")
			case res.Deploys:
				head += "; the " + st.Deploy.Workflow + " workflow runs next"
			}
			mergeNote := fmt.Sprintf("Merged #%d (%s) into %s", pr.Number, pr.Title, st.Default) + strings.TrimPrefix(head, fmt.Sprintf("Merged #%d into %s", pr.Number, st.Default))
			return Summary{Headline: head, Lines: lines, Report: res, Note: mergeNote}, nil
		},
	}), nil
}

// CacheAfterDeploy is taw/core's own reminder (TAW\Update\Report::CACHE_AFTER_DEPLOY):
// a page cache cleared while the deploy runs is rebuilt from the old code.
const CacheAfterDeploy = "Once the deploy has finished, not while it runs, clear the site's page cache " +
	"(Hummingbird, WP Rocket, the host's cache): a cache cleared during the deploy is rebuilt from the old code."

// pullDefault switches the local theme to the default branch and pulls,
// then deletes the merged branch, when the tree is clean and on one of
// those two branches. It says what it left alone and why.
func (a *Actions) pullDefault(ctx context.Context, t site.Theme, def, merged string, say func(string, ...any)) string {
	g := t.Git
	switch {
	case g == nil:
		return ""
	case g.Branch != def && g.Branch != merged:
		return "local theme left alone: it's on " + g.Branch
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var stdout string
	git := func(args ...string) error {
		res, err := a.Exec.Run(ctx, exec.Spec{Name: "git", Dir: t.RealPath, Args: args})
		if err == nil && res.Code != 0 {
			err = errors.New(strings.TrimSpace(string(res.Stderr)))
		}
		stdout = string(res.Stdout)
		return err
	}
	// Only changes to tracked files block it: untracked ones (the update's
	// .taw/ report, say) don't move with a switch or a pull.
	if g.Dirty > 0 {
		if err := git("status", "--porcelain", "--untracked-files=no"); err != nil {
			return "local theme left alone: git status: " + err.Error()
		}
		if n := countNonEmpty(stdout); n > 0 {
			return fmt.Sprintf("local theme left alone: %d uncommitted change(s); pull %s yourself", n, def)
		}
	}
	if g.Branch != def {
		if err := git("switch", def); err != nil {
			return "local theme: git switch " + def + ": " + err.Error()
		}
	}
	pull := []string{"pull", "--ff-only"}
	if g.Remote != "" { // taw.json's delivery remote: where the merge happened
		pull = append(pull, g.Remote, def)
	}
	if err := git(pull...); err != nil {
		return "local theme: git pull: " + err.Error()
	}
	say("Pulled %s in %s", def, t.Dir)
	if merged != def && git("branch", "-d", merged) == nil {
		say("Deleted the local branch %s", merged)
	}
	if g.Remote != "" {
		return a.updateCopy(git, def, say)
	}
	return ""
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// updateCopy brings origin's default branch up to the merge when the theme
// delivers to another remote (taw.json's update.remote): origin is then a
// copy, and it follows by fast-forward only. A copy with commits of its own
// is left alone, with what to do.
func (a *Actions) updateCopy(git func(...string) error, def string, say func(string, ...any)) string {
	if git("remote", "get-url", "origin") != nil {
		return ""
	}
	if err := git("push", "origin", def+":"+def); err != nil {
		return "the copy on origin wasn't updated: its " + def + " has commits of its own, so it can't follow by fast-forward. " +
			"Realign it once (git push --force-with-lease origin " + def + ", after checking it has nothing the other repository lacks), then M keeps it in step"
	}
	say("Pushed %s to origin too (the copy)", def)
	return ""
}

func countNonEmpty(s string) int {
	n := 0
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	return n
}
