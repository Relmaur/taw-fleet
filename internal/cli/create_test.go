package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Relmaur/taw-fleet/internal/actions"
	"github.com/Relmaur/taw-fleet/internal/create"
)

func TestHidePassword(t *testing.T) {
	sum := actions.Summary{Lines: []string{"http://acme.local   http://acme.local/wp-admin", "Admin marco · password s3cr3t-Pass   (shown once: save it now)"},
		Secret: "s3cr3t-Pass", Report: create.Result{Slug: "acme", AdminUser: "marco"}}
	hidePassword(&sum)
	all := strings.Join(sum.Lines, "\n")
	if strings.Contains(all, "s3cr3t") || sum.Secret != "" || !strings.Contains(all, "Admin marco · password not shown; set one with: taw-fleet wp acme user update marco --prompt=user_pass") {
		t.Errorf("%q %q", sum.Lines, sum.Secret)
	}
}

// create --json never carries the new site's password unless it's asked for.
func TestCreateJSONLeavesThePasswordOut(t *testing.T) {
	const pw = "s3cret-pw"
	sum := actions.Summary{Report: create.Result{Slug: "acme", AdminUser: "marco", AdminPassword: pw}, Secret: pw}

	shown, err := json.Marshal(sum.Report) // what --show-password prints
	if err != nil || !strings.Contains(string(shown), `"admin_password":"`+pw+`"`) {
		t.Fatalf("with the password: %s (%v)", shown, err)
	}

	hint := dropPassword(&sum)
	out, err := json.Marshal(sum.Report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), pw) || strings.Contains(string(out), "admin_password") {
		t.Errorf("the password is in the output: %s", out)
	}
	if strings.Contains(hint, pw) || !strings.Contains(hint, "taw-fleet wp acme user update marco") {
		t.Errorf("hint = %q", hint)
	}

	other := actions.Summary{Report: map[string]string{"admin_password": pw}}
	if dropPassword(&other); other.Report != nil {
		t.Errorf("an unknown report is printed: %v", other.Report)
	}
}

func TestCreateShowPasswordFlags(t *testing.T) {
	for want, args := range map[string][]string{
		"goes with --json": {"--show-password"},
		"not both":         {"--json", "--show-password", "--no-password"},
	} {
		cmd := newCreateCmd(Deps{})
		if f := cmd.Flags().Lookup("show-password"); f == nil || f.Hidden {
			t.Fatal("--show-password isn't in the help")
		}
		if err := cmd.ParseFlags(args); err != nil {
			t.Fatal(err)
		}
		if err := cmd.PreRunE(cmd, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", args, err, want)
		}
	}
}
