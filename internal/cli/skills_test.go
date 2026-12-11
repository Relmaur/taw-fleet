package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkills(t *testing.T) {
	p := fixture(t)
	theme := filepath.Join(p.Home, "Local Sites", "acme", "app", "public", "wp-content", "themes", "acme-theme")
	write(t, filepath.Join(theme, ".claude", "skills", "hello", "SKILL.md"), "---\nname: hello\ndescription: Says hello.\nowner: taw\n---\nBody.\n")

	out, err := run(t, p, "skills", "acme", "--theme", "acme-theme", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var got struct {
		Schema int         `json:"schema"`
		Site   string      `json:"site"`
		Theme  string      `json:"theme"`
		Skills []skillJSON `json:"skills"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got.Schema != Schema || got.Site != "acme" || got.Theme != "acme-theme" || len(got.Skills) < 2 ||
		got.Skills[0] != (skillJSON{Name: "hello", Description: "Says hello.", Owner: "taw"}) {
		t.Fatalf("%+v", got)
	}
	fleetSkill := ""
	for _, s := range got.Skills[1:] {
		if s.Owner != "taw-fleet" {
			t.Errorf("after the theme's, only fleet skills: %+v", s)
		}
		fleetSkill = s.Name
	}

	if out, err := run(t, p, "skills", "acme", "hello", "--theme", "acme-theme"); err != nil ||
		!strings.HasPrefix(out, "Use the hello skill on this site.") || !strings.Contains(out, "What taw-fleet knows") {
		t.Errorf("theme skill: %v\n%s", err, out)
	}
	if out, err := run(t, p, "skills", "acme", fleetSkill, "--theme", "acme-theme"); err != nil || out != "Use the "+fleetSkill+" skill.\n" {
		t.Errorf("fleet skill: %v\n%q", err, out)
	}
	if _, err := run(t, p, "skills", "acme", "nope", "--theme", "acme-theme"); err == nil || !strings.Contains(err.Error(), `no skill "nope"`) {
		t.Errorf("unknown skill: %v", err)
	}
}
