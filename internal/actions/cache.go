package actions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Relmaur/taw-fleet/internal/site"
)

// clearCache clears a live site's page caches and checks it: the first visit
// after a purge can't come from the cache. A visitor may get there first, so
// it looks twice. why says why it has to be done by hand.
func (a *Actions) clearCache(ctx context.Context, slug, url string) (layers []string, why string) {
	for range 2 {
		res, err := a.World.Purge(ctx, slug, url)
		if err != nil {
			return nil, err.Error()
		}
		var failed []string
		for name, msg := range res.Failed {
			failed = append(failed, name+": "+msg)
		}
		slices.Sort(failed)
		if len(failed) > 0 {
			return nil, "the companion couldn't clear " + strings.Join(failed, "; ")
		}
		page, err := a.World.Home(ctx, url)
		if err != nil {
			return nil, "the home page didn't answer after the purge: " + err.Error()
		}
		switch {
		case !page.Cached:
			return res.Purged, ""
		case len(res.Purged) == 0:
			return nil, "the companion found no cache it knows, but the home page comes from one"
		}
	}
	return nil, "the home page still comes from the cache after the purge"
}

// PurgeTask clears one production site's page caches.
func (a *Actions) PurgeTask(s site.Site) (Task, error) {
	url := a.Config.Site(s.Slug).ProductionURL
	if url == "" {
		return Task{}, fmt.Errorf("%s has no production_url in the settings", s.Slug)
	}
	if a.World == nil {
		return Task{}, errors.New("clearing the cache needs the live site (not --offline)")
	}
	host := bareHost(url)
	return Task{Title: "Clear the page cache · " + host, Writes: true, Ask: "Clear every page cache on " + host + "?",
		Run: func(ctx context.Context, _ io.Writer) (Summary, error) {
			layers, why := a.clearCache(ctx, s.Slug, url)
			switch {
			case why != "":
				return Summary{}, fmt.Errorf("%s's page cache isn't cleared: %s", host, why)
			case len(layers) == 0:
				return Summary{Headline: host + " has no page cache to clear", Unnoted: true}, nil
			}
			return Summary{Headline: host + ": page cache cleared and checked (" + strings.Join(layers, ", ") + ")", Unnoted: true}, nil
		}}, nil
}
