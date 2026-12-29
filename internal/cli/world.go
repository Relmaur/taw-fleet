package cli

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/Relmaur/taw-fleet/internal/live"
	"github.com/Relmaur/taw-fleet/internal/site"
)

// world is what a rollout looks at (actions.World): GitHub, this Mac and
// production, asked each time.
type world struct {
	d       Deps
	offline bool // the caches only: enough for a plan
}

func (w world) Repos(ctx context.Context, repos []string) map[string]site.RepoState {
	return w.d.github(&globals{offline: w.offline}).Repos(ctx, repos)
}

func (w world) Local(ctx context.Context, slug, theme string) (site.Site, site.Theme, error) {
	rep, err := w.d.scanner(&globals{offline: true}).Run(ctx)
	if err != nil {
		return site.Site{}, site.Theme{}, err
	}
	for _, s := range rep.Sites {
		for _, t := range s.Themes {
			if s.Slug == slug && t.Dir == theme {
				return s, t, nil
			}
		}
	}
	return site.Site{}, site.Theme{}, fmt.Errorf("%s / %s isn't on this Mac any more", slug, theme)
}

func (w world) Live(ctx context.Context, slug, url string) site.Production {
	pr, err := w.d.prober(ctx)
	if err != nil {
		return site.Production{URL: url, Error: err.Error()}
	}
	return pr.Probe(ctx, live.Target{Slug: slug, URL: url})
}

// Home gets the page visitors get, cache and all.
func (w world) Home(ctx context.Context, url string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "taw-fleet")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	return res.StatusCode, res.Body.Close()
}
