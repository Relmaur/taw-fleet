package rollout

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/Relmaur/taw-fleet/internal/site"
)

// Where a theme of a running rollout is.
const (
	Waiting = "waiting"
	Running = "running"
	Live    = "live"               // production has it, checked
	Nothing = "nothing"            // its update found nothing to do
	Stopped = "stopped"            // before its merge: production is as it was
	Failed  = "failed-after-merge" // production needs a look
	NotRun  = "not-run"            // another site failed after its merge, so it didn't start
)

// Item is one theme of a rollout, saved after every step.
type Item struct {
	Site       string    `json:"site"`
	Theme      string    `json:"theme"`
	Repo       string    `json:"repo"`
	Production string    `json:"production"`
	Action     string    `json:"action"`
	PR         int       `json:"pull_request,omitempty"`
	HeadSHA    string    `json:"head_sha,omitempty"`  // the commit it was judged at
	MergeSHA   string    `json:"merge_sha,omitempty"` // set = merged
	MergedAt   time.Time `json:"merged_at,omitzero"`
	Superseded []int     `json:"superseded,omitempty"`
	Core       string    `json:"core,omitempty"` // the taw/core production should answer with
	// The page cache, once it's live: cleared and checked, or why it's left to do by hand.
	CacheCleared bool     `json:"cache_cleared,omitempty"`
	CacheByHand  string   `json:"cache_by_hand,omitempty"`
	State        string   `json:"state"`
	Step         string   `json:"step,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	Notes        []string `json:"notes,omitempty"`
}

// Words is how the theme ended, in one line.
func (it Item) Words() string {
	switch it.State {
	case Live:
		cache := "clear its page cache"
		if it.CacheCleared {
			cache = "page cache cleared"
		}
		return "live on taw/core " + strings.TrimPrefix(it.Core, "v") + "  ·  " + cache
	case Nothing:
		return "nothing to update"
	case Failed:
		return fmt.Sprintf("#%d is merged, but %s", it.PR, it.Reason)
	case NotRun:
		return "not started: " + it.Reason
	}
	return it.Reason
}

// Run is a rollout's record: <fleet folder>/rollouts/<id>.json.
type Run struct {
	ID      string    `json:"id"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	Items   []*Item   `json:"items"`

	dir string
}

// NewRun starts a record in dir.
func NewRun(dir string, now time.Time) *Run {
	return &Run{ID: now.Format("20060102-150405"), Started: now, dir: dir}
}

// Save writes the record whole: a crash leaves the previous one.
func (r *Run) Save() error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return err
	}
	f := filepath.Join(r.dir, r.ID+".json")
	if err := os.WriteFile(f+".tmp", append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(f+".tmp", f)
}

// carryFor is how far back Unconfirmed looks.
const carryFor = 14 * 24 * time.Hour

// Unconfirmed are the themes earlier rollouts merged but never saw live (a
// failed deploy, a closed laptop), from each theme's newest record. The next
// rollout checks them first.
func Unconfirmed(dir string, now time.Time) []Item {
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	sort.Sort(sort.Reverse(sort.StringSlice(files)))
	seen := map[string]bool{}
	var out []Item
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // taw-fleet's own records
		if err != nil {
			continue
		}
		var r Run
		if json.Unmarshal(b, &r) != nil || now.Sub(r.Started) > carryFor {
			continue
		}
		for _, it := range r.Items {
			key := it.Site + "/" + it.Theme
			if it.State == NotRun || it.State == Waiting || seen[key] { // it says nothing newer
				continue
			}
			seen[key] = true
			if it.MergeSHA != "" && it.State != Live {
				out = append(out, *it)
			}
		}
	}
	return out
}

// ErrRunning means another rollout has the lock.
var ErrRunning = errors.New("another rollout is running")

// Lock keeps rollouts to one at a time. The system drops it with the
// process, so a crash never leaves it behind.
func Lock(dir string) (release func(), err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // taw-fleet's own folder
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil { //nolint:gosec // a file descriptor fits an int
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrRunning
		}
		return nil, fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	return func() { _ = f.Close() }, nil
}

// Recheck is the gate right before a merge, on the state read just then
// (t.GitHub): why it can't merge without someone looking, or nothing.
func Recheck(t site.Theme, pr site.PullRequest) []string {
	var why []string
	add := func(format string, args ...any) { why = append(why, fmt.Sprintf(format, args...)) }
	var e Entry
	e.repository(t, add)
	e.checkMerge(t, pr, add)
	return why
}
