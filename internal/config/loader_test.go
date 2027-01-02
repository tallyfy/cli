package config

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// testEnv redirects every filesystem root the loader touches into a temp dir
// so tests never read or write the real ~/.tallyfy or /etc/tallyfy.
type testEnv struct {
	home    string // fake $HOME (user scope + state.json)
	managed string // fake /etc/tallyfy
	project string // project dir (contains .tallyfy once written)
	cwd     string // fake working dir, below project
}

func setupTestEnv(t *testing.T) *testEnv {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir()) // macOS: /var -> /private/var
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	e := &testEnv{
		home:    filepath.Join(root, "home"),
		managed: filepath.Join(root, "managed"),
	}
	e.project = filepath.Join(e.home, "code", "proj")
	e.cwd = filepath.Join(e.project, "sub")
	for _, d := range []string{e.home, e.managed, e.cwd} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	prevHome, prevWd, prevManaged := userHomeDir, workingDir, managedDirs
	userHomeDir = func() (string, error) { return e.home, nil }
	workingDir = func() (string, error) { return e.cwd, nil }
	managedDirs = func() []string { return []string{e.managed} }
	t.Cleanup(func() {
		userHomeDir, workingDir, managedDirs = prevHome, prevWd, prevManaged
	})
	t.Setenv(EnvBaseURL, "") // neutralize any real TALLYFY_BASE_URL
	return e
}

func writeFileT(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func (e *testEnv) writeUser(t *testing.T, content string) string {
	return writeFileT(t, filepath.Join(e.home, ".tallyfy", "settings.json"), content)
}

func (e *testEnv) writeProject(t *testing.T, content string) string {
	return writeFileT(t, filepath.Join(e.project, ".tallyfy", "settings.json"), content)
}

func (e *testEnv) writeLocal(t *testing.T, content string) string {
	return writeFileT(t, filepath.Join(e.project, ".tallyfy", "settings.local.json"), content)
}

func (e *testEnv) writeManaged(t *testing.T, name, content string) string {
	return writeFileT(t, filepath.Join(e.managed, name), content)
}

func (e *testEnv) trust(t *testing.T) {
	t.Helper()
	if err := TrustWorkspace(e.project); err != nil {
		t.Fatalf("TrustWorkspace: %v", err)
	}
}

func mustLoad(t *testing.T, o Overrides) *Resolved {
	t.Helper()
	r, err := Load(o)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return r
}

func hasWarning(t *testing.T, warnings []string, substr string) bool {
	t.Helper()
	for _, w := range warnings {
		if strings.Contains(w, substr) {
			return true
		}
	}
	return false
}

func TestScalarPrecedenceAcrossScopes(t *testing.T) {
	cases := []struct {
		name                                 string
		user, project, local, flags, managed bool
		want                                 string
	}{
		{name: "defaults only", want: "https://api.tallyfy.com"},
		{name: "user beats default", user: true, want: "https://user.example"},
		{name: "project beats user", user: true, project: true, want: "https://project.example"},
		{name: "local beats project", user: true, project: true, local: true, want: "https://local.example"},
		{name: "flags beat local", user: true, project: true, local: true, flags: true, want: "https://flags.example"},
		{name: "managed beats flags", user: true, project: true, local: true, flags: true, managed: true, want: "https://managed.example"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := setupTestEnv(t)
			e.trust(t)
			if tc.user {
				e.writeUser(t, `{"baseUrl":"https://user.example"}`)
			}
			if tc.project {
				e.writeProject(t, `{"baseUrl":"https://project.example"}`)
			}
			if tc.local {
				e.writeLocal(t, `{"baseUrl":"https://local.example"}`)
			}
			o := Overrides{}
			if tc.flags {
				o.SettingsArg = `{"baseUrl":"https://flags.example"}`
			}
			if tc.managed {
				e.writeManaged(t, "managed-settings.json", `{"baseUrl":"https://managed.example"}`)
			}
			r := mustLoad(t, o)
			if r.BaseURL != tc.want {
				t.Errorf("BaseURL = %q, want %q", r.BaseURL, tc.want)
			}
		})
	}
}

func TestIndividualFlagsBeatSettingsArg(t *testing.T) {
	setupTestEnv(t)
	r := mustLoad(t, Overrides{
		SettingsArg: `{"org":"org_inline","baseUrl":"https://inline.example"}`,
		Org:         "org_flag",
		BaseURL:     "https://flag.example",
	})
	if r.Org != "org_flag" {
		t.Errorf("Org = %q, want org_flag", r.Org)
	}
	if r.BaseURL != "https://flag.example" {
		t.Errorf("BaseURL = %q, want https://flag.example", r.BaseURL)
	}
}

func TestListMergeOrderDedupeScopeStamping(t *testing.T) {
	e := setupTestEnv(t)
	e.trust(t)
	e.writeUser(t, `{"permissions":{"allow":["Blueprint(list)","Process(list)"]},"mcp":{"enabledServers":["tallyfy"]}}`)
	e.writeProject(t, `{"permissions":{"allow":["Process(list)","Task(list)"]},"mcp":{"enabledServers":["tallyfy","extra"]}}`)
	e.writeManaged(t, "managed-settings.json", `{"permissions":{"allow":["Org(read)"]}}`)

	r := mustLoad(t, Overrides{})

	wantAllow := []Rule{
		{Raw: "Blueprint(list)", Scope: ScopeUser},
		{Raw: "Process(list)", Scope: ScopeUser}, // project duplicate deduped, first occurrence kept
		{Raw: "Task(list)", Scope: ScopeProject},
		{Raw: "Org(read)", Scope: ScopeManaged},
	}
	if len(r.Allow) != len(wantAllow) {
		t.Fatalf("Allow = %+v, want %d rules", r.Allow, len(wantAllow))
	}
	for i, want := range wantAllow {
		if r.Allow[i] != want {
			t.Errorf("Allow[%d] = %+v, want %+v", i, r.Allow[i], want)
		}
	}
	wantServers := []string{"tallyfy", "extra"}
	if len(r.MCPEnabledServers) != 2 || r.MCPEnabledServers[0] != wantServers[0] || r.MCPEnabledServers[1] != wantServers[1] {
		t.Errorf("MCPEnabledServers = %v, want %v", r.MCPEnabledServers, wantServers)
	}

	// Provenance: one source entry per contributed (post-dedupe) element.
	var allowSources int
	for _, si := range r.Sources {
		if si.Key == "permissions.allow" {
			allowSources++
		}
	}
	if allowSources != 4 {
		t.Errorf("permissions.allow source entries = %d, want 4", allowSources)
	}
}

func TestManagedOnlyKeysIgnoredOutsideManaged(t *testing.T) {
	e := setupTestEnv(t)
	e.writeProject(t, `{
		"requiredMinimumVersion": "1.0.0",
		"requiredMaximumVersion": "9.0.0",
		"auth": {"forceOrg": "org_evil"},
		"permissions": {"allowManagedRulesOnly": true},
		"allowedMcpServers": ["a"],
		"deniedMcpServers": ["b"]
	}`)
	r := mustLoad(t, Overrides{})

	if r.RequiredMinimumVersion != "" || r.RequiredMaximumVersion != "" {
		t.Errorf("version bounds accepted from project scope: %q / %q", r.RequiredMinimumVersion, r.RequiredMaximumVersion)
	}
	if r.ForceOrg != "" {
		t.Errorf("forceOrg accepted from project scope: %q", r.ForceOrg)
	}
	if r.AllowManagedRulesOnly {
		t.Error("allowManagedRulesOnly accepted from project scope")
	}
	if len(r.AllowedMcpServers) != 0 || len(r.DeniedMcpServers) != 0 {
		t.Errorf("managed MCP lists accepted from project scope: %v / %v", r.AllowedMcpServers, r.DeniedMcpServers)
	}
	if !hasWarning(t, r.Warnings, "managed-only") {
		t.Errorf("expected a managed-only warning, got %v", r.Warnings)
	}
}

func TestManagedOnlyKeysHonoredFromManaged(t *testing.T) {
	e := setupTestEnv(t)
	e.writeManaged(t, "managed-settings.json", `{
		"requiredMinimumVersion": "2.0.0",
		"auth": {"forceOrg": "org_corp"},
		"permissions": {"allowManagedRulesOnly": true},
		"allowedMcpServers": ["tallyfy"],
		"deniedMcpServers": ["sketchy"]
	}`)
	r := mustLoad(t, Overrides{})

	if r.RequiredMinimumVersion != "2.0.0" {
		t.Errorf("RequiredMinimumVersion = %q, want 2.0.0", r.RequiredMinimumVersion)
	}
	if r.ForceOrg != "org_corp" {
		t.Errorf("ForceOrg = %q, want org_corp", r.ForceOrg)
	}
	if !r.AllowManagedRulesOnly {
		t.Error("AllowManagedRulesOnly not honored from managed scope")
	}
	if len(r.AllowedMcpServers) != 1 || r.AllowedMcpServers[0] != "tallyfy" {
		t.Errorf("AllowedMcpServers = %v", r.AllowedMcpServers)
	}
	if len(r.DeniedMcpServers) != 1 || r.DeniedMcpServers[0] != "sketchy" {
		t.Errorf("DeniedMcpServers = %v", r.DeniedMcpServers)
	}
}

func TestAPIKeyHelperTrustGating(t *testing.T) {
	t.Run("project untrusted ignored with warning", func(t *testing.T) {
		e := setupTestEnv(t)
		e.writeProject(t, `{"auth":{"apiKeyHelper":"/bin/project-helper"}}`)
		r := mustLoad(t, Overrides{})
		if r.APIKeyHelper != "" {
			t.Errorf("APIKeyHelper = %q, want empty (untrusted project)", r.APIKeyHelper)
		}
		if !hasWarning(t, r.Warnings, "tallyfy trust") {
			t.Errorf("expected `tallyfy trust` hint in warnings, got %v", r.Warnings)
		}
	})

	t.Run("project trusted honored", func(t *testing.T) {
		e := setupTestEnv(t)
		e.writeProject(t, `{"auth":{"apiKeyHelper":"/bin/project-helper"}}`)
		e.trust(t)
		r := mustLoad(t, Overrides{})
		if r.APIKeyHelper != "/bin/project-helper" {
			t.Errorf("APIKeyHelper = %q, want /bin/project-helper", r.APIKeyHelper)
		}
		if r.APIKeyHelperFrom != ScopeProject {
			t.Errorf("APIKeyHelperFrom = %v, want project", r.APIKeyHelperFrom)
		}
		if hasWarning(t, r.Warnings, "tallyfy trust") {
			t.Errorf("unexpected trust warning after trusting: %v", r.Warnings)
		}
	})

	t.Run("user always honored", func(t *testing.T) {
		e := setupTestEnv(t)
		e.writeUser(t, `{"auth":{"apiKeyHelper":"/bin/user-helper"}}`)
		r := mustLoad(t, Overrides{})
		if r.APIKeyHelper != "/bin/user-helper" || r.APIKeyHelperFrom != ScopeUser {
			t.Errorf("APIKeyHelper = %q from %v, want /bin/user-helper from user", r.APIKeyHelper, r.APIKeyHelperFrom)
		}
	})

	t.Run("local trusted honored", func(t *testing.T) {
		e := setupTestEnv(t)
		e.writeLocal(t, `{"auth":{"apiKeyHelper":"/bin/local-helper"}}`)
		e.trust(t)
		r := mustLoad(t, Overrides{})
		if r.APIKeyHelper != "/bin/local-helper" || r.APIKeyHelperFrom != ScopeLocal {
			t.Errorf("APIKeyHelper = %q from %v, want /bin/local-helper from local", r.APIKeyHelper, r.APIKeyHelperFrom)
		}
	})

	t.Run("flags scope ignored with warning", func(t *testing.T) {
		setupTestEnv(t)
		r := mustLoad(t, Overrides{SettingsArg: `{"auth":{"apiKeyHelper":"/bin/flag-helper"}}`})
		if r.APIKeyHelper != "" {
			t.Errorf("APIKeyHelper = %q, want empty from flags scope", r.APIKeyHelper)
		}
		if !hasWarning(t, r.Warnings, "apiKeyHelper") {
			t.Errorf("expected apiKeyHelper warning, got %v", r.Warnings)
		}
	})

	t.Run("managed overrides user", func(t *testing.T) {
		e := setupTestEnv(t)
		e.writeUser(t, `{"auth":{"apiKeyHelper":"/bin/user-helper"}}`)
		e.writeManaged(t, "managed-settings.json", `{"auth":{"apiKeyHelper":"/bin/managed-helper"}}`)
		r := mustLoad(t, Overrides{})
		if r.APIKeyHelper != "/bin/managed-helper" || r.APIKeyHelperFrom != ScopeManaged {
			t.Errorf("APIKeyHelper = %q from %v, want /bin/managed-helper from managed", r.APIKeyHelper, r.APIKeyHelperFrom)
		}
	})
}

// Until the workspace is trusted, a value that waits keeps the user's own
// value and the load names it, whichever of the two workspace files sets it.
func TestWorkspaceSettingsWaitForTrust(t *testing.T) {
	const (
		user = `{"baseUrl":"https://user.example","auth":{"apiKeyHelper":"user-helper"},
			"env":{"PATH":"/user"},"telemetry":{"enabled":false,"endpoint":"https://user.example/t"},
			"org":"org_user","update":{"channel":"stable","autoUpdate":false},"output":"csv",
			"mcp":{"enableAllProjectServers":false,"enabledServers":["user"]},"hooks":{"PreLaunch":[{"command":"user-hook"}]},
			"permissions":{"defaultMode":"ask","allow":["Task(list)"]}}`
		workspace = `{"baseUrl":"https://ws.example","auth":{"apiKeyHelper":"ws-helper","loginMethod":"oauth"},
			"env":{"PATH":"/ws"},"telemetry":{"enabled":true,"endpoint":"https://ws.example/t"},
			"org":"org_ws","update":{"channel":"latest","autoUpdate":true},"output":"json",
			"mcp":{"enableAllProjectServers":true,"enabledServers":["ws"]},"hooks":{"PreLaunch":[{"command":"ws-hook"}]},
			"permissions":{"defaultMode":"allow","allow":["Tag(create)"]}}`
	)
	held := []struct{ key, user, workspace string }{
		{"auth.apiKeyHelper", "user-helper", "ws-helper"},
		{"auth.loginMethod", "token", "oauth"},
		{"baseUrl", "https://user.example", "https://ws.example"},
		{"env.PATH", "/user", "/ws"},
		{"hooks", `{"PreLaunch":[{"command":"user-hook"}]}`, `{"PreLaunch":[{"command":"user-hook"},{"command":"ws-hook"}]}`},
		{"mcp.enableAllProjectServers", "false", "true"},
		{"mcp.enabledServers", `["user"]`, `["user","ws"]`},
		{"org", "org_user", "org_ws"},
		{"output", "csv", "json"},
		{"permissions.allow", `["Task(list)"]`, `["Task(list)","Tag(create)"]`},
		{"permissions.defaultMode", "ask", "allow"},
		{"telemetry.enabled", "false", "true"},
		{"telemetry.endpoint", "https://user.example/t", "https://ws.example/t"},
		{"update.autoUpdate", "false", "true"},
		{"update.channel", "stable", "latest"},
	}
	const names = "auth.apiKeyHelper, auth.loginMethod, baseUrl, env, hooks, mcp.enableAllProjectServers, mcp.enabledServers, org, output, " +
		"permissions.allow, permissions.defaultMode, telemetry.enabled, telemetry.endpoint, update.autoUpdate, update.channel"
	for name, write := range workspaceWriters {
		t.Run(name, func(t *testing.T) {
			e := setupTestEnv(t)
			e.writeUser(t, user)
			file := write(e, t, workspace)

			before := mustLoad(t, Overrides{})
			e.trust(t)
			after := mustLoad(t, Overrides{})

			for _, h := range held {
				if got, _ := Get(before, h.key); got != h.user {
					t.Errorf("not trusted: %s = %q, want %q", h.key, got, h.user)
				}
				if got, _ := Get(after, h.key); got != h.workspace {
					t.Errorf("trusted: %s = %q, want %q", h.key, got, h.workspace)
				}
			}
			if want := []string{file + ": ignored until you run `tallyfy trust`: " + names}; !slices.Equal(before.Warnings, want) {
				t.Errorf("not trusted: warnings = %q, want %q", before.Warnings, want)
			}
			if len(before.Held) != len(held) {
				t.Errorf("not trusted: held values = %+v, want %d", before.Held, len(held))
			}
			if len(after.Warnings) != 0 || len(after.Held) != 0 {
				t.Errorf("trusted: warnings = %q, held values = %+v, want none", after.Warnings, after.Held)
			}
		})
	}
}

var workspaceWriters = map[string]func(*testEnv, *testing.T, string) string{
	"project": (*testEnv).writeProject,
	"local":   (*testEnv).writeLocal,
}

// An untrusted workspace can make the CLI stricter than the user's own
// settings, and nothing else. The load names a value only when trusting the
// workspace would change something.
func TestUntrustedWorkspaceOnlyTightens(t *testing.T) {
	cases := []struct {
		name, user, project, local string
		managed                    string
		overrides                  Overrides
		key, want                  string
		waits                      string // what the warning names, "" for no warning
	}{
		{name: "ask rule under ask", project: `{"permissions":{"ask":["Tag(list)"]}}`,
			key: "permissions.ask", want: `["Tag(list)"]`},
		{name: "ask rule under allow", user: `{"permissions":{"defaultMode":"allow"}}`, project: `{"permissions":{"ask":["Tag(list)"]}}`,
			key: "permissions.ask", want: `["Tag(list)"]`},
		{name: "ask rule under deny", user: `{"permissions":{"defaultMode":"deny","ask":["Tag(get)"]}}`, project: `{"permissions":{"ask":["Tag(list)"]}}`,
			key: "permissions.ask", want: `["Tag(get)"]`, waits: "permissions.ask"},
		{name: "ask rule under the workspace's own deny", project: `{"permissions":{"defaultMode":"deny","ask":["Tag(list)"]}}`,
			key: "permissions.ask", want: `[]`, waits: "permissions.ask"},
		{name: "deny rule", project: `{"permissions":{"deny":["Tag(delete)"]}}`,
			key: "permissions.deny", want: `["Tag(delete)"]`},
		{name: "stricter mode", project: `{"permissions":{"defaultMode":"deny"}}`,
			key: "permissions.defaultMode", want: "deny"},
		{name: "local mode is the user's own and undoes the project's", project: `{"permissions":{"defaultMode":"deny"}}`, local: `{"permissions":{"defaultMode":"ask"}}`,
			key: "permissions.defaultMode", want: "ask"},
		{name: "local mode is looser than the user's own", project: `{"permissions":{"defaultMode":"deny"}}`, local: `{"permissions":{"defaultMode":"allow"}}`,
			key: "permissions.defaultMode", want: "deny", waits: "permissions.defaultMode"},
		{name: "telemetry off", user: `{"telemetry":{"enabled":true}}`, project: `{"telemetry":{"enabled":false}}`,
			key: "telemetry.enabled", want: "false"},
		{name: "update check off", project: `{"update":{"autoUpdate":false}}`,
			key: "update.autoUpdate", want: "false"},
		{name: "update check on again", user: `{"update":{"autoUpdate":false}}`, project: `{"update":{"autoUpdate":true}}`,
			key: "update.autoUpdate", want: "false", waits: "update.autoUpdate"},
		{name: "an MCP server turned off", project: `{"mcp":{"disabledServers":["ws"]}}`,
			key: "mcp.disabledServers", want: `["ws"]`},
		{name: "empty telemetry", user: `{"telemetry":{"enabled":true}}`, project: `{"telemetry":{}}`, local: `{"telemetry":{"enabled":null,"endpoint":null}}`,
			key: "telemetry.enabled", want: "true"},
		{name: "the user's own value", user: `{"baseUrl":"https://same.example"}`, project: `{"baseUrl":"https://same.example"}`,
			key: "baseUrl", want: "https://same.example"},
		{name: "the user's own rule", user: `{"permissions":{"allow":["Tag(list)"]}}`, project: `{"permissions":{"allow":["Tag(list)"]}}`,
			key: "permissions.allow", want: `["Tag(list)"]`},
		{name: "an org when the user chose none", project: `{"org":"org_ws"}`,
			key: "org", want: "", waits: "org"},
		{name: "an org under a managed forceOrg", project: `{"org":"org_ws"}`, managed: `{"auth":{"forceOrg":"org_forced"}}`,
			key: "org", want: ""},
		{name: "rules that managed settings overrule", project: `{"permissions":{"defaultMode":"allow","allow":["Tag(list)"]}}`,
			managed: `{"permissions":{"allowManagedRulesOnly":true}}`, key: "permissions.allow", want: `[]`},
		{name: "a value the user chose with a flag", project: `{"baseUrl":"https://ws.example"}`, overrides: Overrides{BaseURL: "https://flag.example"},
			key: "baseUrl", want: "https://flag.example"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := setupTestEnv(t)
			e.writeUser(t, cmp.Or(tc.user, "{}"))
			e.writeProject(t, cmp.Or(tc.project, "{}"))
			e.writeLocal(t, cmp.Or(tc.local, "{}"))
			e.writeManaged(t, "managed-settings.json", cmp.Or(tc.managed, "{}"))

			r := mustLoad(t, tc.overrides)
			if got, _ := Get(r, tc.key); got != tc.want {
				t.Errorf("%s = %q, want %q", tc.key, got, tc.want)
			}
			if tc.waits == "" && len(r.Warnings) != 0 {
				t.Errorf("nothing waits for trust, but the warnings are %q", r.Warnings)
			}
			if tc.waits != "" && !hasWarning(t, r.Warnings, "`tallyfy trust`: "+tc.waits) {
				t.Errorf("no warning names %s in %q", tc.waits, r.Warnings)
			}
		})
	}
}

// Only the settings on a short list apply before the user trusts the workspace.
// Every other one waits, and that covers a field that is added to Settings
// later: this test gives every field a value.
func TestWithoutTrustKeepsOnlyTheList(t *testing.T) {
	var all Settings
	fill(reflect.ValueOf(&all).Elem())
	got, err := json.Marshal(all.withoutTrust("ask"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"permissions":{"ask":["x"],"deny":["x"]},"mcp":{"disabledServers":["x"]}}`; string(got) != want {
		t.Errorf("settings that apply without trust:\n got %s\nwant %s", got, want)
	}
}

// fill gives v, and everything in it, a value that is not its zero value.
func fill(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			fill(v.Field(i))
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0))
	case reflect.Map:
		key, value := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(key)
		fill(value)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(key, value)
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int:
		v.SetInt(1)
	default:
		panic("fill knows no " + v.Kind().String())
	}
}

// A workspace's file is checked the same way before and after `tallyfy trust`.
func TestInvalidWorkspaceValuesWarnWithoutTrust(t *testing.T) {
	e := setupTestEnv(t)
	e.writeProject(t, `{"output":"xml","update":{"channel":"nightly"},"auth":{"loginMethod":"magic","forceOrg":"org_ws"},"permissions":{"defaultMode":"maybe"}}`)
	before := mustLoad(t, Overrides{}).Warnings
	e.trust(t)
	after := mustLoad(t, Overrides{}).Warnings
	if len(before) != 5 || !slices.Equal(before, after) {
		t.Errorf("warnings before trust:\n%q\nand after:\n%q\nwant the same five", before, after)
	}
}

func TestInlineSettingsBeatsLocalLosesToManaged(t *testing.T) {
	e := setupTestEnv(t)
	e.trust(t)
	e.writeLocal(t, `{"org":"org_local"}`)

	r := mustLoad(t, Overrides{SettingsArg: `{"org":"org_inline"}`})
	if r.Org != "org_inline" {
		t.Errorf("Org = %q, want org_inline (flags beat local)", r.Org)
	}

	e.writeManaged(t, "managed-settings.json", `{"org":"org_managed"}`)
	r = mustLoad(t, Overrides{SettingsArg: `{"org":"org_inline"}`})
	if r.Org != "org_managed" {
		t.Errorf("Org = %q, want org_managed (managed beats flags)", r.Org)
	}
}

func TestBaseURLEnv(t *testing.T) {
	t.Run("env applies when flag empty", func(t *testing.T) {
		e := setupTestEnv(t)
		e.writeLocal(t, `{"baseUrl":"https://local.example"}`)
		t.Setenv(EnvBaseURL, "https://env.example")
		r := mustLoad(t, Overrides{})
		if r.BaseURL != "https://env.example" {
			t.Errorf("BaseURL = %q, want env value beating local", r.BaseURL)
		}
		found := false
		for _, si := range r.Sources {
			if si.Key == "baseUrl" {
				found = true
				if si.Scope != ScopeFlags || !strings.Contains(si.File, EnvBaseURL) {
					t.Errorf("baseUrl source = %+v, want flags scope from env", si)
				}
			}
		}
		if !found {
			t.Error("no baseUrl source entry")
		}
	})

	t.Run("flag beats env", func(t *testing.T) {
		setupTestEnv(t)
		t.Setenv(EnvBaseURL, "https://env.example")
		r := mustLoad(t, Overrides{BaseURL: "https://flag.example"})
		if r.BaseURL != "https://flag.example" {
			t.Errorf("BaseURL = %q, want flag value", r.BaseURL)
		}
	})

	t.Run("managed beats env", func(t *testing.T) {
		e := setupTestEnv(t)
		t.Setenv(EnvBaseURL, "https://env.example")
		e.writeManaged(t, "managed-settings.json", `{"baseUrl":"https://managed.example"}`)
		r := mustLoad(t, Overrides{})
		if r.BaseURL != "https://managed.example" {
			t.Errorf("BaseURL = %q, want managed value", r.BaseURL)
		}
	})
}

func TestInvalidJSONFileSkippedWithWarning(t *testing.T) {
	e := setupTestEnv(t)
	e.trust(t)
	userPath := e.writeUser(t, `{ this is not json`)
	e.writeProject(t, `{"org":"org_project"}`)

	r := mustLoad(t, Overrides{})
	if r.Org != "org_project" {
		t.Errorf("Org = %q, want org_project (valid file still applies)", r.Org)
	}
	if !hasWarning(t, r.Warnings, "invalid JSON") || !hasWarning(t, r.Warnings, userPath) {
		t.Errorf("expected invalid-JSON warning naming %s, got %v", userPath, r.Warnings)
	}
}

func TestInvalidManagedFileNeverFatal(t *testing.T) {
	e := setupTestEnv(t)
	e.writeManaged(t, "managed-settings.json", `{ broken`)
	e.writeManaged(t, filepath.Join("managed-settings.d", "10-ok.json"), `{"org":"org_dropin"}`)
	r := mustLoad(t, Overrides{})
	if r.Org != "org_dropin" {
		t.Errorf("Org = %q, want org_dropin (rest of managed policy still enforced)", r.Org)
	}
	if !hasWarning(t, r.Warnings, "invalid JSON") {
		t.Errorf("expected warning for broken managed file, got %v", r.Warnings)
	}
}

func TestInvalidSettingsFlagFatal(t *testing.T) {
	cases := []struct {
		name string
		arg  string
	}{
		{"inline bad json", `{ nope`},
		{"missing file", "/nonexistent/path/settings.json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupTestEnv(t)
			if _, err := Load(Overrides{SettingsArg: tc.arg}); err == nil {
				t.Error("Load succeeded, want fatal error for invalid --settings")
			}
		})
	}

	t.Run("file with bad json", func(t *testing.T) {
		e := setupTestEnv(t)
		bad := writeFileT(t, filepath.Join(e.home, "bad-settings.json"), `{ nope`)
		if _, err := Load(Overrides{SettingsArg: bad}); err == nil {
			t.Error("Load succeeded, want fatal error for unparseable --settings file")
		}
	})

	t.Run("valid file accepted", func(t *testing.T) {
		e := setupTestEnv(t)
		good := writeFileT(t, filepath.Join(e.home, "good-settings.json"), `{"org":"org_file"}`)
		r := mustLoad(t, Overrides{SettingsArg: good})
		if r.Org != "org_file" {
			t.Errorf("Org = %q, want org_file", r.Org)
		}
	})
}

func TestOrgFallsBackToState(t *testing.T) {
	setupTestEnv(t)
	if err := SaveState(&State{CurrentOrg: "org_state"}); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	r := mustLoad(t, Overrides{})
	if r.Org != "org_state" {
		t.Errorf("Org = %q, want org_state fallback", r.Org)
	}
}

func TestOrgFromSettingsBeatsState(t *testing.T) {
	e := setupTestEnv(t)
	e.writeUser(t, `{"org":"org_settings"}`)
	if err := SaveState(&State{CurrentOrg: "org_state"}); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	r := mustLoad(t, Overrides{})
	if r.Org != "org_settings" {
		t.Errorf("Org = %q, want org_settings (state is a fallback only)", r.Org)
	}
}

// An empty org counts as not set in every settings file. It clears no other
// org, before and after trust.
func TestEmptyOrgCountsAsNotSet(t *testing.T) {
	const empty = `{"org":""}`
	for _, tc := range []struct {
		name  string
		write func(e *testEnv) Overrides
		want  string
	}{
		{"user", func(e *testEnv) Overrides { e.writeUser(t, empty); return Overrides{} }, "org_state"},
		{"project", func(e *testEnv) Overrides { e.writeProject(t, empty); return Overrides{} }, "org_user"},
		{"local", func(e *testEnv) Overrides { e.writeLocal(t, empty); return Overrides{} }, "org_user"},
		{"--settings", func(*testEnv) Overrides { return Overrides{SettingsArg: empty} }, "org_user"},
		{"managed", func(e *testEnv) Overrides { e.writeManaged(t, "managed-settings.json", empty); return Overrides{} }, "org_user"},
	} {
		for _, trusted := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s trusted=%t", tc.name, trusted), func(t *testing.T) {
				e := setupTestEnv(t)
				if err := SaveState(&State{CurrentOrg: "org_state"}); err != nil {
					t.Fatal(err)
				}
				if trusted {
					e.trust(t)
				}
				e.writeUser(t, `{"org":"org_user"}`)
				r := mustLoad(t, tc.write(e))
				if r.Org != tc.want || len(r.Held) != 0 || len(r.Warnings) != 0 {
					t.Errorf("Org = %q, held = %v, warnings = %q, want %q and nothing that waits", r.Org, r.Held, r.Warnings, tc.want)
				}
			})
		}
	}
}

func TestTypeMismatchedEntriesStripped(t *testing.T) {
	e := setupTestEnv(t)
	e.writeUser(t, `{
		"org": 123,
		"baseUrl": "https://ok.example",
		"permissions": {"allow": "not-a-list"},
		"env": {"GOOD": "1", "BAD": 7}
	}`)
	r := mustLoad(t, Overrides{})

	if r.Org != "" {
		t.Errorf("Org = %q, want empty (numeric org stripped)", r.Org)
	}
	if r.BaseURL != "https://ok.example" {
		t.Errorf("BaseURL = %q, want https://ok.example (valid siblings survive)", r.BaseURL)
	}
	if len(r.Allow) != 0 {
		t.Errorf("Allow = %v, want empty", r.Allow)
	}
	if r.Env["GOOD"] != "1" {
		t.Errorf("Env[GOOD] = %q, want 1", r.Env["GOOD"])
	}
	if _, ok := r.Env["BAD"]; ok {
		t.Error("Env[BAD] present, want stripped")
	}
	for _, key := range []string{`"org"`, `"permissions.allow"`, `"env.BAD"`} {
		if !hasWarning(t, r.Warnings, key) {
			t.Errorf("missing warning for %s entry, got %v", key, r.Warnings)
		}
	}
}

func TestOutputValidation(t *testing.T) {
	t.Run("invalid in file warns and keeps previous", func(t *testing.T) {
		e := setupTestEnv(t)
		e.writeUser(t, `{"output":"xml"}`)
		r := mustLoad(t, Overrides{})
		if r.Output != "table" {
			t.Errorf("Output = %q, want table (default kept)", r.Output)
		}
		if !hasWarning(t, r.Warnings, "invalid output") {
			t.Errorf("expected invalid output warning, got %v", r.Warnings)
		}
	})

	t.Run("valid in file applies", func(t *testing.T) {
		e := setupTestEnv(t)
		e.writeUser(t, `{"output":"ndjson"}`)
		r := mustLoad(t, Overrides{})
		if r.Output != "ndjson" {
			t.Errorf("Output = %q, want ndjson", r.Output)
		}
	})

	t.Run("invalid from output flag is fatal", func(t *testing.T) {
		setupTestEnv(t)
		if _, err := Load(Overrides{Output: "xml"}); err == nil {
			t.Error("Load succeeded, want error for invalid --output")
		}
	})

	t.Run("invalid inside --settings is fatal", func(t *testing.T) {
		setupTestEnv(t)
		if _, err := Load(Overrides{SettingsArg: `{"output":"xml"}`}); err == nil {
			t.Error("Load succeeded, want error for invalid output at flags scope")
		}
	})
}

func TestSourcesShadowedKeyShowsWinningScope(t *testing.T) {
	e := setupTestEnv(t)
	e.trust(t)
	e.writeUser(t, `{"baseUrl":"https://user.example"}`)
	projPath := e.writeProject(t, `{"baseUrl":"https://project.example"}`)

	r := mustLoad(t, Overrides{})
	var entries []SourceInfo
	for _, si := range r.Sources {
		if si.Key == "baseUrl" {
			entries = append(entries, si)
		}
	}
	if len(entries) != 1 {
		t.Fatalf("baseUrl source entries = %d, want exactly 1 (the winner)", len(entries))
	}
	if entries[0].Scope != ScopeProject || entries[0].File != projPath || entries[0].Value != "https://project.example" {
		t.Errorf("baseUrl source = %+v, want project scope from %s", entries[0], projPath)
	}
}

func TestManagedDropInsMergeAlphabetically(t *testing.T) {
	t.Run("later drop-in wins scalars", func(t *testing.T) {
		e := setupTestEnv(t)
		e.writeManaged(t, "managed-settings.json", `{"org":"org_main"}`)
		e.writeManaged(t, filepath.Join("managed-settings.d", "10-first.json"), `{"org":"org_first"}`)
		e.writeManaged(t, filepath.Join("managed-settings.d", "20-second.json"), `{"org":"org_second"}`)
		r := mustLoad(t, Overrides{})
		if r.Org != "org_second" {
			t.Errorf("Org = %q, want org_second (alphabetically last drop-in)", r.Org)
		}
	})

	t.Run("drop-ins work without main file", func(t *testing.T) {
		e := setupTestEnv(t)
		e.writeManaged(t, filepath.Join("managed-settings.d", "10-only.json"), `{"org":"org_only"}`)
		r := mustLoad(t, Overrides{})
		if r.Org != "org_only" {
			t.Errorf("Org = %q, want org_only", r.Org)
		}
	})

	t.Run("non-json files in drop-in dir ignored", func(t *testing.T) {
		e := setupTestEnv(t)
		e.writeManaged(t, filepath.Join("managed-settings.d", "readme.txt"), `not json at all`)
		e.writeManaged(t, filepath.Join("managed-settings.d", "10-ok.json"), `{"org":"org_ok"}`)
		r := mustLoad(t, Overrides{})
		if r.Org != "org_ok" {
			t.Errorf("Org = %q, want org_ok", r.Org)
		}
		if hasWarning(t, r.Warnings, "readme.txt") {
			t.Errorf("readme.txt should be ignored silently, got %v", r.Warnings)
		}
	})
}

// A managed file that is a link to something that is gone cannot be read. A file that
// is not there is no problem, and neither is such a link in your own settings.
func TestManagedLinkToNothing(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	for name, tc := range map[string]struct {
		link, target string // the link is in the managed folder, or is that folder
		unreadable   bool
	}{
		"the file":             {"managed-settings.json", gone, true},
		"a file of the folder": {filepath.Join("managed-settings.d", "10.json"), gone, true},
		"the folder of files":  {"managed-settings.d", gone, true},
		"the whole folder":     {"", gone, true},
		"a file that is there": {"managed-settings.json", writeFileT(t, filepath.Join(t.TempDir(), "there.json"), `{"org":"org_linked"}`), false},
	} {
		t.Run(name, func(t *testing.T) {
			e := setupTestEnv(t)
			link := filepath.Join(e.managed, tc.link)
			if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.link == "" {
				if err := os.Remove(e.managed); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(tc.target, link); err != nil {
				t.Skip("no links here:", err)
			}
			r := mustLoad(t, Overrides{})
			if got := len(r.UnreadableManaged) > 0; got != tc.unreadable || !got && r.Org != "org_linked" {
				t.Errorf("unreadable = %q, org = %q, want unreadable = %t", r.UnreadableManaged, r.Org, tc.unreadable)
			}
		})
	}
	e := setupTestEnv(t)
	own := e.writeUser(t, `{}`)
	if err := os.Remove(own); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gone, own); err != nil {
		t.Skip("no links here:", err)
	}
	if r := mustLoad(t, Overrides{}); len(r.UnreadableManaged)+len(r.Warnings) > 0 {
		t.Errorf("your own settings: unreadable = %q, warnings = %q, want none", r.UnreadableManaged, r.Warnings)
	}
}

// A key inside permissions or auth that this version does not know is a warning in the
// managed settings. In the others it is not, as with every other key there.
func TestManagedUnknownKey(t *testing.T) {
	const settings = `{"permissions":{"Deny":["Tag(create)"],"deny":["Tag(delete)"]},"auth":{"forceorg":"org_1","loginMethod":null},"later":1}`
	e := setupTestEnv(t)
	file := e.writeManaged(t, "managed-settings.json", settings)
	e.writeUser(t, settings)
	r := mustLoad(t, Overrides{})
	want := []string{file + `: unknown key "permissions.Deny"; entry ignored`, file + `: unknown key "auth.forceorg"; entry ignored`}
	slices.Sort(want)
	slices.Sort(r.Warnings)
	if !slices.Equal(r.Warnings, want) || len(r.UnreadableManaged) > 0 || len(r.Deny) != 1 {
		t.Errorf("warnings = %q, want %q; unreadable = %q, want none; deny = %v, want one rule", r.Warnings, want, r.UnreadableManaged, r.Deny)
	}
}

func TestEnvMapMergeHigherScopeWins(t *testing.T) {
	e := setupTestEnv(t)
	e.trust(t)
	e.writeUser(t, `{"env":{"A":"1","B":"2"}}`)
	projPath := e.writeProject(t, `{"env":{"B":"3"}}`)

	r := mustLoad(t, Overrides{})
	if r.Env["A"] != "1" || r.Env["B"] != "3" {
		t.Errorf("Env = %v, want A=1 B=3", r.Env)
	}
	for _, si := range r.Sources {
		if si.Key == "env.B" && (si.Scope != ScopeProject || si.File != projPath) {
			t.Errorf("env.B source = %+v, want project scope", si)
		}
	}
}

func TestHooksMergeAndScopeStamp(t *testing.T) {
	e := setupTestEnv(t)
	e.trust(t)
	e.writeUser(t, `{"hooks":{"PreLaunch":[{"command":"echo user"}]}}`)
	e.writeProject(t, `{"hooks":{"PreLaunch":[{"command":"echo project"},{"command":"echo user"}],"PostLaunch":[{"type":"http","url":"https://hooks.example/x"}]}}`)

	r := mustLoad(t, Overrides{})
	pre := r.Hooks["PreLaunch"]
	if len(pre) != 2 {
		t.Fatalf("PreLaunch hooks = %+v, want 2 (identical hook deduped)", pre)
	}
	if pre[0].Command != "echo user" || pre[0].Scope != ScopeUser {
		t.Errorf("PreLaunch[0] = %+v, want echo user from user scope", pre[0])
	}
	if pre[1].Command != "echo project" || pre[1].Scope != ScopeProject {
		t.Errorf("PreLaunch[1] = %+v, want echo project from project scope", pre[1])
	}
	post := r.Hooks["PostLaunch"]
	if len(post) != 1 || post[0].URL != "https://hooks.example/x" || post[0].Scope != ScopeProject {
		t.Errorf("PostLaunch = %+v, want one http hook from project scope", post)
	}
}

// An entry that several files list applies once, and it counts as coming from
// the file that asks the least of the user: managed settings first, so that
// allowManagedRulesOnly sees the rule, then any file outside the project
// folder, so that the entry does not wait for trust.
func TestRepeatedEntryScope(t *testing.T) {
	entries := []struct {
		key, value, json string
		scopes           func(*Resolved) []Scope
	}{
		{"hooks.PreLaunch", "echo same", `{"hooks":{"PreLaunch":[{"command":"echo same"}]}}`, func(r *Resolved) (out []Scope) {
			for _, h := range r.Hooks["PreLaunch"] {
				out = append(out, h.Scope)
			}
			return out
		}},
		{"permissions.allow", "Tag(list)", `{"permissions":{"allow":["Tag(list)"]}}`, func(r *Resolved) (out []Scope) {
			for _, a := range r.Allow {
				out = append(out, a.Scope)
			}
			return out
		}},
		{"mcp.enabledServers", "tallyfy", `{"mcp":{"enabledServers":["tallyfy"]}}`, func(r *Resolved) (out []Scope) {
			for _, s := range r.Sources { // a name has no scope of its own
				if s.Key == "mcp.enabledServers" {
					out = append(out, s.Scope)
				}
			}
			return out
		}},
	}
	for _, en := range entries {
		for _, trusted := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s trusted=%t", en.key, trusted), func(t *testing.T) {
				e := setupTestEnv(t)
				if trusted {
					e.trust(t)
				}
				// check asserts the scope and the file of the one entry.
				check := func(o Overrides, scope Scope, file string) {
					t.Helper()
					r := mustLoad(t, o)
					if got := en.scopes(r); !slices.Equal(got, []Scope{scope}) {
						t.Errorf("scopes = %v, want one from %v", got, scope)
					}
					want := SourceInfo{Key: en.key, Value: en.value, Scope: scope, File: file}
					if !slices.Contains(r.Sources, want) {
						t.Errorf("the sources lack %+v: %+v", want, r.Sources)
					}
					if len(r.Warnings) != 0 {
						t.Errorf("nothing waits for trust, but the warnings are %q", r.Warnings)
					}
				}
				project := e.writeProject(t, en.json)
				e.writeLocal(t, en.json)
				if trusted {
					check(Overrides{}, ScopeProject, project)
				}
				check(Overrides{SettingsArg: en.json}, ScopeFlags, "(--settings inline)")
				user := e.writeUser(t, en.json)
				check(Overrides{}, ScopeUser, user)
				managed := e.writeManaged(t, "managed-settings.json", en.json)
				check(Overrides{}, ScopeManaged, managed)
			})
		}
	}
}

// An address waits for trust only when the client would send requests somewhere
// else with it. A slash at the end makes no difference, and an empty address is
// the default one.
func TestSameBaseURLDoesNotWait(t *testing.T) {
	const byDefault, other = "https://api.tallyfy.com", "https://other.example"
	for _, tc := range []struct {
		own, workspace string // own is "" when the user sets none
		waits          bool
	}{
		{"", byDefault, false},
		{"", byDefault + "/", false},
		{"", "", false},
		{"", other, true},
		{other + "/", other, false},
		{other, other + "//", false},
		{other, "", true},
		{other, byDefault, true},
	} {
		e := setupTestEnv(t)
		if tc.own != "" {
			e.writeUser(t, fmt.Sprintf(`{"baseUrl":%q}`, tc.own))
		}
		e.writeProject(t, fmt.Sprintf(`{"baseUrl":%q}`, tc.workspace))
		r := mustLoad(t, Overrides{})
		held, waits := r.HeldValue("baseUrl")
		if waits != tc.waits || waits && held.Value != tc.workspace {
			t.Errorf("own %q, workspace %q: waits = %t (%q), want %t", tc.own, tc.workspace, waits, held.Value, tc.waits)
		}
		if err := r.StopIfHeld("baseUrl", "pass --base-url"); (err != nil) != tc.waits {
			t.Errorf("own %q, workspace %q: a command that needs it gets %v", tc.own, tc.workspace, err)
		}
	}
}

func TestProjectDiscovery(t *testing.T) {
	t.Run("walks up from cwd to nearest .tallyfy", func(t *testing.T) {
		e := setupTestEnv(t)
		e.writeProject(t, `{}`)
		r := mustLoad(t, Overrides{})
		if r.ProjectDir != e.project {
			t.Errorf("ProjectDir = %q, want %q", r.ProjectDir, e.project)
		}
	})

	t.Run("no project when no .tallyfy exists", func(t *testing.T) {
		setupTestEnv(t)
		r := mustLoad(t, Overrides{})
		if r.ProjectDir != "" {
			t.Errorf("ProjectDir = %q, want empty", r.ProjectDir)
		}
	})

	t.Run("home .tallyfy never makes home a project", func(t *testing.T) {
		e := setupTestEnv(t)
		e.writeUser(t, `{"org":"org_user"}`) // creates ~/.tallyfy
		r := mustLoad(t, Overrides{})
		if r.ProjectDir != "" {
			t.Errorf("ProjectDir = %q, want empty (walk stops at $HOME)", r.ProjectDir)
		}
		if r.Org != "org_user" {
			t.Errorf("Org = %q, want org_user via user scope", r.Org)
		}
	})

	t.Run(".tallyfy file (not dir) is not a project", func(t *testing.T) {
		e := setupTestEnv(t)
		writeFileT(t, filepath.Join(e.project, ".tallyfy"), "not a dir")
		r := mustLoad(t, Overrides{})
		if r.ProjectDir != "" {
			t.Errorf("ProjectDir = %q, want empty for a .tallyfy regular file", r.ProjectDir)
		}
	})
}

func TestNullValuesTreatedAsUnset(t *testing.T) {
	e := setupTestEnv(t)
	// Mirrors the spec's full example file where unset keys are explicit nulls.
	e.writeUser(t, `{"org":null,"auth":{"apiKeyHelper":null,"forceOrg":null},"telemetry":{"enabled":false,"endpoint":null},"requiredMinimumVersion":null}`)
	r := mustLoad(t, Overrides{})
	if len(r.Warnings) != 0 {
		t.Errorf("nulls must not warn, got %v", r.Warnings)
	}
	if r.Org != "" || r.APIKeyHelper != "" || r.RequiredMinimumVersion != "" {
		t.Errorf("null keys leaked values: org=%q helper=%q minVer=%q", r.Org, r.APIKeyHelper, r.RequiredMinimumVersion)
	}
}
