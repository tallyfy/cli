package e2e

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// TestManagedSettings runs a second build of the CLI, version 1.2.0. That build
// reads managed settings from a temporary folder, because a test cannot write to
// the system folder, and asks a local server for the newest release, which is
// 1.3.0 until a test changes it.
func TestManagedSettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the folder comes from %ProgramData% on Windows")
	}
	var downloads atomic.Int32
	var newest atomic.Value
	newest.Store("1.3.0")
	var releases *httptest.Server
	releases = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/releases/latest") {
			downloads.Add(1)
			http.Error(w, "this server has no files", http.StatusNotFound)
			return
		}
		asset := fmt.Sprintf("tallyfy_%s_%s_%s.tar.gz", newest.Load(), runtime.GOOS, runtime.GOARCH)
		_, _ = fmt.Fprintf(w, `{"tag_name":"v%s","assets":[{"name":%q,"browser_download_url":"%s/a"},{"name":"checksums.txt","browser_download_url":"%s/c"}]}`, newest.Load(), asset, releases.URL, releases.URL)
	}))
	defer releases.Close()

	root := t.TempDir()
	bin, managed := filepath.Join(root, "tallyfy"), filepath.Join(root, "managed")
	const module = "github.com/tallyfy/cli/internal/"
	build := exec.Command("go", "build", "-o", bin, "-ldflags",
		"-X "+module+"version.Version=1.2.0 -X "+module+"config.systemDir="+managed+" -X "+module+"update.APIBaseURL="+releases.URL, "./cmd/tallyfy")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	if err := os.Mkdir(managed, 0o700); err != nil {
		t.Fatal(err)
	}
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "mcp.json", `{"mcpServers":{"a":{"type":"http","url":"https://a.example"},"b":{"type":"http","url":"https://b.example"}}}`)
	// run writes the managed settings and then runs the second build.
	run := func(t *testing.T, settings string, args ...string) result {
		t.Helper()
		if err := os.WriteFile(filepath.Join(managed, "managed-settings.json"), []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
		return runProgram(t, bin, ws.dir, ws.env(), args...)
	}
	if res := run(t, `{}`, "trust"); res.code != 0 {
		t.Fatalf("trust: exit = %d; stderr=%s", res.code, res.stderr)
	}

	for _, tc := range []struct{ name, limits, refusal string }{
		{"below", `{"requiredMinimumVersion":"1.2.1"}`, "tallyfy 1.2.0 is older than"},
		{"inside", `{"requiredMinimumVersion":"1.2.0","requiredMaximumVersion":"1.2.0"}`, ""},
		{"above", `{"requiredMaximumVersion":"1.1.9"}`, "tallyfy 1.2.0 is newer than"},
		{"not a version", `{"requiredMinimumVersion":"soon"}`, ""},
	} {
		t.Run("version "+tc.name, func(t *testing.T) {
			for _, args := range [][]string{{"config", "get", "output"}, {"run"}, {"trust", "status"}, {"mcp", "list"}} {
				res := run(t, tc.limits, args...)
				if refused := res.code == 1 && res.stdout == "" && strings.Contains(res.stderr, "tallyfy: "+tc.refusal); tc.refusal != "" && !refused {
					t.Errorf("%q: exit = %d, stdout = %q, want 1 and a refusal; stderr=%s", args, res.code, res.stdout, res.stderr)
				}
				if tc.refusal == "" && res.code != 0 {
					t.Errorf("%q: exit = %d, want 0; stderr=%s", args, res.code, res.stderr)
				}
			}
			// The way to another version, and what tells you which one you have.
			for _, args := range [][]string{{"update", "--check"}, {"version"}, {"--version"}, {"help"}, {"completion", "zsh"}} {
				if res := run(t, tc.limits, args...); res.code != 0 || res.stdout == "" {
					t.Errorf("%q: exit = %d, want 0; stderr=%s", args, res.code, res.stderr)
				}
			}
		})
	}

	t.Run("update stays inside the limits", func(t *testing.T) {
		res := run(t, `{"requiredMaximumVersion":"1.2.9"}`, "update")
		if res.code != 1 || !strings.Contains(res.stderr, "not updated: tallyfy v1.3.0 is newer than") || downloads.Load() != 0 {
			t.Errorf("exit = %d, downloads = %d, want 1 and none; stderr=%s", res.code, downloads.Load(), res.stderr)
		}
		for limit, available := range map[string]bool{"1.2.9": false, "1.3.0": true} {
			res := run(t, `{"requiredMaximumVersion":"`+limit+`"}`, "update", "--check", "-o", "json")
			told := strings.Contains(res.stderr, "run `tallyfy update`")
			why := strings.Contains(res.stderr, "tallyfy v1.3.0 is newer than")
			if res.code != 0 || !strings.Contains(res.stdout, fmt.Sprintf(`"update_available": %t`, available)) || told != available || why == available {
				t.Errorf("--check with the limit %s: exit = %d, want 0 and update_available %t in %s; stderr=%s", limit, res.code, available, res.stdout, res.stderr)
			}
		}
		for _, args := range [][]string{{"update", "--dry-run"}, {"--dry-run", "update", "-o", "json"}} {
			if res := run(t, `{}`, args...); res.code != 0 || !strings.Contains(res.stdout, "1.3.0") || downloads.Load() != 0 {
				t.Errorf("%q: exit = %d, downloads = %d, want 0, the new version and none; got %s%s", args, res.code, downloads.Load(), res.stdout, res.stderr)
			}
		}
		if res := run(t, `{}`, "update", "--dry-run"); !strings.Contains(res.stdout, "[dry-run] install tallyfy v1.3.0 in place of 1.2.0") {
			t.Errorf("update --dry-run says %q", res.stdout)
		}
		// Homebrew updates its own install, so the command and its dry run say that.
		brew := filepath.Join(root, "Cellar", "tallyfy")
		if err := os.Mkdir(filepath.Dir(brew), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(bin, brew); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"update"}, {"update", "--dry-run"}, {"update", "--dry-run", "-o", "json"}} {
			res := runProgram(t, brew, ws.dir, ws.env(), args...)
			if res.code != 1 || res.stdout != "" || !strings.Contains(res.stderr, "update it with: brew upgrade tallyfy/tap/tallyfy") || downloads.Load() != 0 {
				t.Errorf("%q under Homebrew: exit = %d, downloads = %d, want 1, none and the brew command; got %s%s", args, res.code, downloads.Load(), res.stdout, res.stderr)
			}
		}
		res = runProgram(t, brew, ws.dir, ws.env(), "update", "--check", "--channel", "latest")
		if res.code != 0 || !strings.Contains(res.stderr, "update available: 1.2.0 -> v1.3.0 (run `brew upgrade tallyfy/tap/tallyfy`)") {
			t.Errorf("update --check under Homebrew: exit = %d, want 0 and the brew command; got %s", res.code, res.stderr)
		}
		run(t, `{"requiredMaximumVersion":"1.3.0"}`, "update")
		if downloads.Load() == 0 {
			t.Error("a release inside the limits was not downloaded")
		}
	})

	// None of these is a case for `tallyfy update`: the newest release is outside
	// the limits too, or it is older than the version that runs.
	t.Run("a refusal names a way that works", func(t *testing.T) {
		defer newest.Store("1.3.0")
		for _, tc := range []struct{ limits, newest, versions, why string }{
			{`{"requiredMinimumVersion":"1.2.9","requiredMaximumVersion":"1.2.9"}`, "1.3.0", "(>= 1.2.9 and <= 1.2.9)", "tallyfy v1.3.0 is newer than"},
			{`{"requiredMinimumVersion":"2.0.0"}`, "1.3.0", "(>= 2.0.0)", "tallyfy v1.3.0 is older than"},
			{`{"requiredMinimumVersion":"2.0.0"}`, "1.2.0", "(>= 2.0.0)", "tallyfy 1.2.0 is older than"},
			{`{"requiredMaximumVersion":"1.1.9"}`, "1.3.0", "(<= 1.1.9)", "tallyfy v1.3.0 is newer than"},
			{`{"requiredMaximumVersion":"1.1.9"}`, "1.2.0", "(<= 1.1.9)", "tallyfy 1.2.0 is newer than"},
			{`{"requiredMaximumVersion":"1.1.9"}`, "1.1.9", "(<= 1.1.9)", "tallyfy 1.2.0 is newer than"},
		} {
			newest.Store(tc.newest)
			before := downloads.Load()
			check := func(code int, says string, args ...string) {
				t.Helper()
				res := run(t, tc.limits, args...)
				for _, want := range []string{says, tc.versions, "Install a release inside that range from https://github.com/tallyfy/cli/releases, or ask your administrator"} {
					if res.code != code || !strings.Contains(res.stderr, want) {
						t.Errorf("%s, newest %s: %q: exit = %d, want %d and %q; stderr=%s", tc.limits, tc.newest, args, res.code, code, want, res.stderr)
					}
				}
				if strings.Contains(res.stderr, "tallyfy update") || strings.Contains(res.stderr, "already the latest") || strings.Contains(res.stdout, "true") {
					t.Errorf("%s, newest %s: %q says that `tallyfy update` helps, or that all is well: %s%s", tc.limits, tc.newest, args, res.stdout, res.stderr)
				}
			}
			check(1, "tallyfy: tallyfy 1.2.0 is ", "config", "get", "output")
			check(1, "not updated: "+tc.why, "update")
			check(0, "no update: "+tc.why, "update", "--check")
			if downloads.Load() != before {
				t.Errorf("%s, newest %s: a release was downloaded", tc.limits, tc.newest)
			}
		}
	})

	// A deny or ask rule that cannot be read stops what rules cover, because nobody
	// knows what it was meant to stop. The commands that help you find it still run.
	t.Run("a rule that does not parse", func(t *testing.T) {
		const typo, rule = `["Blueprint(delete)@org.prod"]`, "invalid permission rule \"Blueprint(delete)@org.prod\""
		file := filepath.Join(managed, "managed-settings.json")
		api := newRequests(t)
		for settings, stops := range map[string]bool{
			`{"permissions":{"deny":` + typo + `}}`:                   true,
			`{"permissions":{"ask":` + typo + `}}`:                    true,
			`{"permissions":{"allow":` + typo + `}}`:                  false, // it lets less through
			`{"permissions":{"deny":["Blueprint(delete)@org_prod"]}}`: false,
		} {
			for _, args := range [][]string{{"tag", "list"}, {"--yes", "tag", "create", "--title", "x"}, {"--dry-run", "tag", "create", "--title", "x"}, {"--yes", "api", "GET", "me"}} {
				res := run(t, settings, append([]string{"--api-key", e2eToken, "--org", "org_test", "--base-url", api.url}, args...)...)
				reached := len(api.take()) > 0
				if stops && (res.code != 4 || reached || !strings.Contains(res.stderr, rule) || !strings.Contains(res.stderr, file)) {
					t.Errorf("%s: %q: exit = %d, sent = %t, want 4, no request, the rule and %s; stderr=%s", settings, args, res.code, reached, file, res.stderr)
				}
				if !stops && res.code != 0 {
					t.Errorf("%s: %q: exit = %d, want 0; stderr=%s", settings, args, res.code, res.stderr)
				}
			}
			for _, args := range [][]string{{"config", "get", "output"}, {"config", "list", "--show-sources"}, {"doctor"}, {"update", "--check"}} {
				res := run(t, settings, args...)
				if warned := strings.Contains(res.stderr, "warning: cannot read a rule of the managed settings: "+rule); res.code != 0 || warned != stops {
					t.Errorf("%s: %q: exit = %d, warned = %t, want 0 and %t; stderr=%s", settings, args, res.code, warned, stops, res.stderr)
				}
			}
		}
	})

	// The same goes for a file that is not JSON and for a limit of the wrong kind.
	t.Run("a limit that cannot be read", func(t *testing.T) {
		api := newRequests(t)
		create := func(t *testing.T, settings string, args ...string) (result, int) {
			t.Helper()
			res := run(t, settings, append([]string{"--yes", "--api-key", e2eToken, "--org", "org_test", "--base-url", api.url}, args...)...)
			return res, len(api.take())
		}
		file := filepath.Join(managed, "managed-settings.json")
		for settings, what := range map[string]string{
			`{"permissions":{"deny":"Tag(create)"}}`:           `invalid value for "permissions.deny"`,
			`{"permissions":{"ask":[{"rule":"Tag(create)"}]}}`: `invalid value for "permissions.ask[0]"`,
			`{"permissions":["Tag(create)"]}`:                  `invalid value for "permissions"`,
			`{"permissions":{"defaultMode":"Deny"}}`:           `invalid permissions.defaultMode "Deny"`,
			`{"permissions":{"allowManagedRulesOnly":"true"}}`: `invalid value for "permissions.allowManagedRulesOnly"`,
			`{"auth":{"forceOrg":["org_test"]}}`:               `invalid value for "auth.forceOrg"`,
			`{"permissions":{"deny":["Tag(create)"],}}`:        "invalid JSON",
			``: "invalid JSON",
			`{"permissions":{"allow":"Tag(create)"}}`:            "",
			`{"org":5,"hooks":[],"auth":{"loginMethod":"none"}}`: "",
		} {
			launch := []string{"process", "launch", "--blueprint", "bp_1", "--name", "x"}
			for _, args := range [][]string{{"tag", "create", "--title", "x"}, {"--dry-run", "tag", "create", "--title", "x"}, {"tag", "list"}, {"api", "GET", "me"}, launch} {
				res, sent := create(t, settings, args...)
				if what != "" && (res.code != 4 || sent != 0 || !strings.Contains(res.stderr, file+": "+what) || !strings.Contains(res.stderr, "Your administrator has to correct that first")) {
					t.Errorf("%s: %q: exit = %d, requests = %d, want 4, none, %s and %s; stderr=%s", settings, args, res.code, sent, file, what, res.stderr)
				}
				if what == "" && res.code != 0 {
					t.Errorf("%s: %q: exit = %d, want 0; stderr=%s", settings, args, res.code, res.stderr)
				}
			}
			if what != "" {
				// With a kick-off value the launch reads from the API first, unless it has to stop.
				if res, sent := create(t, settings, append(launch, "--field", "a=b")...); res.code != 4 || sent != 0 {
					t.Errorf("%s: a launch with a kick-off value: exit = %d, requests = %d, want 4 and none; stderr=%s", settings, res.code, sent, res.stderr)
				}
			}
			for _, args := range [][]string{{"config", "get", "output"}, {"update", "--check"}, {"doctor", "-o", "csv", "--base-url", releases.URL}} {
				res := run(t, settings, args...)
				warned := strings.Contains(res.stderr, "; the commands that permission rules cover stop\n")
				if failed := strings.Contains(res.stdout, "permission rules,fail,"); res.code != 0 || warned != (what != "") || args[0] == "doctor" && failed != warned {
					t.Errorf("%s: %q: exit = %d, warned = %t, want 0 and %t; got %s%s", settings, args, res.code, warned, what != "", res.stdout, res.stderr)
				}
			}
		}

		writeFile(t, ws.home, "settings.json", `{"permissions":{"deny":"Tag(create)"}}`)
		if res, sent := create(t, `{}`, "tag", "create", "--title", "x"); res.code != 0 || sent != 1 {
			t.Errorf("a list of the wrong kind in your own settings: exit = %d, requests = %d, want 0 and 1; stderr=%s", res.code, sent, res.stderr)
		}
		if err := os.Remove(filepath.Join(ws.home, ".tallyfy", "settings.json")); err != nil {
			t.Fatal(err)
		}

		// A key that this version does not know is a warning, and the rest counts.
		res, sent := create(t, `{"permissions":{"Deny":["Tag(list)"],"deny":["Tag(create)"]},"auth":{"forceorg":"org_9"}}`, "tag", "list")
		for _, key := range []string{"permissions.Deny", "auth.forceorg"} {
			if want := fmt.Sprintf("warning: %s: unknown key %q; entry ignored\n", file, key); res.code != 0 || sent != 1 || !strings.Contains(res.stderr, want) {
				t.Errorf("unknown key %s: exit = %d, requests = %d, want 0, 1 and %s; stderr=%s", key, res.code, sent, want, res.stderr)
			}
		}

		if os.Geteuid() == 0 {
			t.Skip("root can read every file")
		}
		drops := filepath.Join(managed, "managed-settings.d")
		drop := filepath.Join(drops, "10.json")
		defer func() { _ = os.RemoveAll(drops) }()
		if err := os.Mkdir(drops, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(drop, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			path string
			mode os.FileMode
			code int
		}{{drop, 0o600, 0}, {drop, 0, 4}, {drop, 0o600, 0}, {drops, 0, 4}, {drops, 0o700, 0}} {
			if err := os.Chmod(tc.path, tc.mode); err != nil {
				t.Fatal(err)
			}
			res, _ := create(t, `{}`, "tag", "list")
			if res.code != tc.code || tc.code != 0 && !strings.Contains(res.stderr, tc.path+": unreadable (") {
				t.Errorf("%s with mode %o: exit = %d, want %d and the path; stderr=%s", tc.path, tc.mode, res.code, tc.code, res.stderr)
			}
		}
	})

	t.Run("an ask rule asks whatever you allow", func(t *testing.T) {
		const allow, ask = `{"permissions":{"allow":["Tag(create)"]}}`, `{"permissions":{"ask":["Tag(create)"]}}`
		api := newRequests(t)
		create := func(settings string, args ...string) (result, int) {
			t.Helper()
			res := run(t, settings, append([]string{"--api-key", e2eToken, "--org", "org_test", "--base-url", api.url, "tag", "create", "--title", "x"}, args...)...)
			return res, len(api.take())
		}
		for name, set := range map[string]struct {
			base, file string
			args       []string
		}{
			"user":     {ws.home, "settings.json", nil},
			"project":  {ws.dir, "settings.json", nil},
			"local":    {ws.dir, "settings.local.json", nil},
			"settings": {args: []string{"--settings", allow}},
		} {
			if set.file != "" {
				writeFile(t, set.base, set.file, allow)
			}
			if res, sent := create(ask, set.args...); res.code != 4 || sent != 0 || !strings.Contains(res.stderr, "--yes") {
				t.Errorf("%s allow rule: exit = %d, requests = %d, want 4 and none; stderr=%s", name, res.code, sent, res.stderr)
			}
			if res, sent := create(ask, append(set.args, "--yes")...); res.code != 0 || sent != 1 {
				t.Errorf("%s allow rule with --yes: exit = %d, requests = %d, want 0 and 1; stderr=%s", name, res.code, sent, res.stderr)
			}
			if res, sent := create(`{}`, set.args...); res.code != 0 || sent != 1 {
				t.Errorf("%s allow rule alone: exit = %d, requests = %d, want 0 and 1; stderr=%s", name, res.code, sent, res.stderr)
			}
			if set.file != "" {
				if err := os.Remove(filepath.Join(set.base, ".tallyfy", set.file)); err != nil {
					t.Fatal(err)
				}
			}
		}
	})

	t.Run("forceOrg holds for a raw request", func(t *testing.T) {
		const force = `{"auth":{"forceOrg":"org_test"}}`
		api := newRequests(t)
		body := func(text string) string {
			file := filepath.Join(t.TempDir(), "body.json")
			if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			return file
		}
		const clone = "POST organizations/org_test/checklists/bp_1/clone"
		for request, want := range map[string]int{
			"GET organizations/org_test/checklists":                         0,
			"GET me":                                                        0,
			"GET organizations/org_other/checklists":                        4,
			"GET organizations/org_test/../org_other/checklists":            4,
			"GET organizations/org_test/%2E%2e/org_other/folders":           4,
			"GET me/invitations/org_other/accept":                           4,
			"GET watch/token_1/org_other":                                   4,
			"GET org_other/organization-assets/groups/a_1":                  4,
			"GET me?tenant=org_other":                                       4,
			"GET me --query org=org_other":                                  4,
			"GET me --query organization_id=org_other":                      4,
			"GET me --query title=org_other":                                0,
			"GET support/org_other/users":                                   4,
			"GET support/org_test/users":                                    0,
			"GET me --query Tenant=org_other":                               4,
			"GET me --query organization.id=org_other":                      4,
			"GET me?%20tenant[]=org_other":                                  4,
			"GET me?a=1;b=2":                                                4,
			clone:                                                           0,
			clone + " --query tenant=org_other":                             4,
			clone + " --input " + body(`{"tenant":"org_other"}`):            4,
			clone + " --input " + body(`{"tenant":"org_test"}`):             0,
			clone + " --input " + body(`{"title":"org_other"}`):             0,
			clone + " --input " + body(`{"organization_id":["org_other"]}`): 4,
			clone + " --input " + body(`{"rows":[{"Tenant":"org_other"}]}`): 4,
			clone + " --input " + body(`{"rows":[{"tenant":"org_test"}]}`):  0,
			clone + " --input " + body(`{"tenant":"org_test","TENANT":""}`): 4,
			clone + " --input " + body(`tenant=org_test`):                   4,
		} {
			for _, more := range [][]string{nil, {"--org", "org_other"}, {"--dry-run"}} {
				args := slices.Concat([]string{"--yes", "--api-key", e2eToken, "--base-url", api.url, "api"}, strings.Fields(request), more)
				res := run(t, force, args...)
				sent := len(api.take())
				if res.code != want || want != 0 && (sent != 0 || !strings.Contains(res.stderr, "org_test") && !strings.Contains(res.stderr, "cannot be read in full")) {
					t.Errorf("%s %q: exit = %d, requests = %d, want %d; stderr=%s", request, more, res.code, sent, want, res.stderr)
				}
			}
		}
		if res := run(t, `{}`, "--yes", "--api-key", e2eToken, "--base-url", api.url, "api", "GET", "organizations/org_other/checklists"); res.code != 0 {
			t.Errorf("without forceOrg: exit = %d, want 0; stderr=%s", res.code, res.stderr)
		}
	})

	t.Run("apiKeyHelper comes before a key of your own", func(t *testing.T) {
		const helper = `{"auth":{"apiKeyHelper":"echo from-the-helper"}}`
		api := newRequests(t)
		for settings, want := range map[string]string{helper: "from-the-helper", `{}`: e2eToken} {
			res := run(t, settings, "--yes", "--api-key", e2eToken, "--base-url", api.url, "api", "GET", "me")
			if _, keys := api.takeKeys(); res.code != 0 || !slices.Equal(keys, []string{want}) {
				t.Errorf("%s: exit = %d, sent the keys %q, want 0 and %s; stderr=%s", settings, res.code, keys, want, res.stderr)
			}
		}
	})

	// A helper that fails is the reason why nothing works, and a token of your own helps
	// only when the helper is yours.
	t.Run("apiKeyHelper fails", func(t *testing.T) {
		const helper = `{"auth":{"apiKeyHelper":"echo the vault is down >&2; exit 3"}}`
		defer func() { _ = os.Remove(filepath.Join(ws.home, ".tallyfy", "settings.json")) }()
		for _, tc := range []struct {
			managed, own, file, advice string
			env                        []string
		}{
			{helper, `{}`, filepath.Join(managed, "managed-settings.json"), "Ask them to correct it", []string{"TALLYFY_API_TOKEN=" + e2eToken}},
			{`{}`, helper, "", "pass --api-key or set TALLYFY_API_TOKEN", nil},
		} {
			writeFile(t, ws.home, "settings.json", tc.own)
			for _, args := range [][]string{{"doctor", "-o", "csv"}, {"auth", "status"}, {"auth", "status", "-o", "json"}} {
				if err := os.WriteFile(filepath.Join(managed, "managed-settings.json"), []byte(tc.managed), 0o600); err != nil {
					t.Fatal(err)
				}
				res := runProgram(t, bin, ws.dir, append(ws.env(), tc.env...), append(args, "--base-url", releases.URL)...)
				for _, want := range []string{"auth.apiKeyHelper failed: exit status 3: the vault is down", tc.file, tc.advice} {
					if res.code != 0 || !strings.Contains(res.stdout, want) || strings.Contains(res.stdout, "tallyfy login") {
						t.Errorf("%q with the managed settings %s: exit = %d, want 0 and %q; got %s%s", args, tc.managed, res.code, want, res.stdout, res.stderr)
					}
				}
			}
		}
	})

	t.Run("update.channel holds for --channel", func(t *testing.T) {
		const stable = `{"update":{"channel":"stable"}}`
		for _, args := range [][]string{{"update", "--channel", "latest"}, {"update", "--check", "--channel", "latest"}} {
			before := downloads.Load()
			res := run(t, stable, args...)
			if res.code != 2 || downloads.Load() != before || !strings.Contains(res.stderr, "update.channel") || !strings.Contains(res.stderr, "managed-settings.json") {
				t.Errorf("%q: exit = %d, want 2, no download, the setting and its file; stderr=%s", args, res.code, res.stderr)
			}
		}
		if res := run(t, stable, "update", "--check", "--channel", "stable"); res.code != 0 {
			t.Errorf("the same channel: exit = %d, want 0; stderr=%s", res.code, res.stderr)
		}
		if res := run(t, `{}`, "update", "--check", "--channel", "latest"); strings.Contains(res.stderr, "update.channel") {
			t.Errorf("no managed channel: stderr=%s", res.stderr)
		}
	})

	t.Run("doctor", func(t *testing.T) {
		for settings, want := range map[string]string{
			`{"requiredMinimumVersion":"1.0.0"}`: "managed policy,ok,active (managed settings present)\n",
			`{"deniedMcpServers":["a"]}`:         "managed policy,ok,active (managed settings present)\n",
			`{}`:                                 "managed policy,ok,none\n",
			`{"permissions":{"allow":["a"],"ask":["b"],"deny":["c"]}}`: "permission rules,fail,",
			`{"permissions":{"allow":["a"]}}`:                          "permission rules,warn,1 rule(s) cannot be read and are ignored\n",
		} {
			if res := run(t, settings, "doctor", "-o", "csv", "--api-key", e2eToken, "--base-url", releases.URL); !strings.Contains(res.stdout, want) {
				t.Errorf("%s: exit = %d, want %s in\n%s%s", settings, res.code, want, res.stdout, res.stderr)
			}
		}
	})

	for _, tc := range []struct{ setting, value string }{
		{"deniedMcpServers", `["a"]`},
		{"allowedMcpServers", `["b"]`},
	} {
		t.Run(tc.setting, func(t *testing.T) {
			settings := fmt.Sprintf(`{%q:%s}`, tc.setting, tc.value)
			off := "off (" + tc.setting + ")"
			want := "NAME,TYPE,URL/COMMAND,STATUS\na,http,https://a.example," + off + "\nb,http,https://b.example,\n"
			if res := run(t, settings, "mcp", "list", "-o", "csv"); res.code != 0 || res.stdout != want {
				t.Errorf("exit = %d, list =\n%swant 0 and\n%s", res.code, res.stdout, want)
			}
			if res := run(t, settings, "mcp", "snippet", "a"); res.code != 2 || res.stdout != "" || !strings.Contains(res.stderr, "MCP server a is "+off) {
				t.Errorf("snippet a: exit = %d, stdout = %q, want 2 and a refusal; stderr=%s", res.code, res.stdout, res.stderr)
			}
			if res := run(t, settings, "mcp", "snippet", "b"); res.code != 0 {
				t.Errorf("snippet b: exit = %d, want 0; stderr=%s", res.code, res.stderr)
			}
		})
	}
}
