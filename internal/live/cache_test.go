package live

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Relmaur/taw-fleet/internal/companion"
)

func TestPurgeCache(t *testing.T) {
	status, body := 200, `{"purged":["hummingbird"],"failed":{"my-cdn":"timeout"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != companion.Namespace+"/cache/purge" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		siteKey.Sign(w.Header(), "RESPONSE", r.URL.Path, time.Now().Unix(), "resp-nonce-1", []byte(body))
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	pr := prober(Pins{"acme": {ID: siteKey.ID, Public: siteKey.Public()}})
	tg := Target{Slug: "acme", URL: srv.URL}

	got, err := pr.PurgeCache(context.Background(), tg)
	if err != nil || len(got.Purged) != 1 || got.Failed["my-cdn"] != "timeout" {
		t.Errorf("%+v %v", got, err)
	}
	status, body = 404, `{"code":"rest_no_route"}`
	if _, err := pr.PurgeCache(context.Background(), tg); !errors.Is(err, ErrNoPurge) {
		t.Errorf("an older companion: %v", err)
	}
	if _, err := pr.PurgeCache(context.Background(), Target{Slug: "unknown", URL: srv.URL}); err == nil {
		t.Error("a site with no pinned key isn't asked")
	}
}

func TestFromCache(t *testing.T) {
	for v, want := range map[string]bool{"HIT": true, "hit": true, "MISS": false, "BYPASS": false, "": false} {
		if got := FromCache(http.Header{"X-Cache": {v}}); got != want {
			t.Errorf("X-Cache: %s = %v", v, got)
		}
	}
	if !FromCache(http.Header{"Cf-Cache-Status": {"HIT"}}) {
		t.Error("Cloudflare's too")
	}
}
