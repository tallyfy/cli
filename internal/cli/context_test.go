package cli

import (
	"testing"

	"github.com/tallyfy/cli/internal/config"
)

// A managed forceOrg outranks every other org, so a project's org that waits
// for trust changes nothing and does not stop the command.
func TestRequireOrgWithHeldOrg(t *testing.T) {
	held := []config.SourceInfo{{Key: "org", Value: "org_ws", Scope: config.ScopeProject, File: "settings.json"}}
	for _, tc := range []struct {
		name string
		cfg  config.Resolved
		want string // "" when the command stops
	}{
		{"held", config.Resolved{Org: "org_user", Held: held}, ""},
		{"held, with forceOrg", config.Resolved{Org: "org_user", ForceOrg: "org_forced", Held: held}, "org_forced"},
		{"nothing held", config.Resolved{Org: "org_user"}, "org_user"},
	} {
		c := &Context{Cfg: &tc.cfg, Org: effectiveOrg(&tc.cfg)}
		got, err := c.RequireOrg()
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s: RequireOrg() = %q, %v, want %q", tc.name, got, err, tc.want)
		}
		if err != nil && exitCodeFor(err) != ExitUsage {
			t.Errorf("%s: exit code = %d, want %d", tc.name, exitCodeFor(err), ExitUsage)
		}
	}
}
