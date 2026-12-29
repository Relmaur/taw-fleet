package live

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Relmaur/taw-fleet/internal/companion"
)

// ErrNoPurge means the live site's companion predates the cache route.
var ErrNoPurge = errors.New("its companion can't clear caches yet (0.5.1 can): update the site and deploy")

// Purged is what a companion's POST /cache/purge did, by layer.
type Purged struct {
	Purged []string          `json:"purged"`
	Failed map[string]string `json:"failed"`
}

// PurgeCache clears the production site's page caches through its companion.
func (pr *Prober) PurgeCache(ctx context.Context, t Target) (Purged, error) {
	resp, err := pr.signedCall(ctx, t, time.Minute, func(c *companion.Client, s companion.Site) (companion.Response, error) {
		return c.Post(ctx, s, "cache/purge", []byte("{}"))
	})
	var api *companion.APIError
	if errors.As(err, &api) && api.Status == http.StatusNotFound {
		return Purged{}, ErrNoPurge
	}
	if err != nil {
		return Purged{}, err
	}
	var out Purged
	return out, json.Unmarshal(resp.Body, &out)
}

// FromCache says whether a page's answer came from a page cache in front of
// the site, by the header the cache sets.
func FromCache(h http.Header) bool {
	for _, k := range []string{"X-Cache", "X-Cache-Status", "X-LiteSpeed-Cache", "X-Proxy-Cache", "CF-Cache-Status"} {
		if strings.Contains(strings.ToUpper(h.Get(k)), "HIT") {
			return true
		}
	}
	return false
}
