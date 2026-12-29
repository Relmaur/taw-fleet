package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Relmaur/taw-fleet/internal/rollout"
	"github.com/Relmaur/taw-fleet/internal/style"
)

func TestRolloutPlansAndRefuses(t *testing.T) {
	p := fixture(t)
	if _, err := run(t, p, "rollout", "--offline"); err == nil || !strings.Contains(err.Error(), "without --offline") {
		t.Errorf("offline it must refuse: %v", err)
	}
	if _, err := run(t, p, "rollout", "--json"); err == nil || !strings.Contains(err.Error(), "--plan") {
		t.Errorf("--json without --plan: %v", err)
	}
	out, err := run(t, p, "rollout", "--plan", "--json", "--offline")
	var got struct {
		Schema int             `json:"schema"`
		Themes []rollout.Entry `json:"themes"`
	}
	if err != nil || json.Unmarshal([]byte(out), &got) != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	// Neither fixture theme has a composer.lock: never safe, never "current".
	if got.Schema != Schema || len(got.Themes) != 2 {
		t.Fatalf("plan = %+v", got)
	}
	for _, e := range got.Themes {
		if e.Site != "acme" || e.Lane != rollout.Attention || e.Action != "" {
			t.Errorf("entry = %+v", e)
		}
	}
}

func TestRolloutPlanInWords(t *testing.T) {
	out := rolloutPlan(style.Palette{}, []rollout.Entry{
		{Site: "acme", Lane: rollout.Safe, Action: rollout.Merge, PR: 41, Production: "https://acme.test", Superseded: []int{40}},
		{Site: "beta", Lane: rollout.Safe, Action: rollout.Update, Core: "v1.105.2", Latest: "v1.107.0"},
		{Site: "gamma", Lane: rollout.Attention, Reasons: []string{"2 uncommitted change(s)"}},
	})
	for _, want := range []string{"merge #41", "acme.test", "weekly #40 is a duplicate", "1.105.2 → 1.107.0", "2 uncommitted"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
