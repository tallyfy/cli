package e2e

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

	t.Run("a rule that does not parse", func(t *testing.T) {
		const typo, warning = `["Blueprint(delete)@org.prod"]`, "warning: ignored a rule of the managed settings: invalid permission rule \"Blueprint(delete)@org.prod\""
		for settings, want := range map[string]int{
			`{"permissions":{"deny":` + typo + `}}`:                   1,
			`{"permissions":{"ask":` + typo + `}}`:                    1,
			`{"permissions":{"allow":` + typo + `}}`:                  0, // it lets less through
			`{"permissions":{"deny":["Blueprint(delete)@org_prod"]}}`: 0,
		} {
			res := run(t, settings, "config", "get", "output")
			if got := strings.Count(res.stderr, warning); res.code != 0 || got != want || want == 0 && res.stderr != "" {
				t.Errorf("%s: exit = %d with %d warnings, want 0 with %d; stderr=%s", settings, res.code, got, want, res.stderr)
			}
		}
	})

	t.Run("doctor", func(t *testing.T) {
		for settings, want := range map[string]string{
			`{"requiredMinimumVersion":"1.0.0"}`: "managed policy,ok,active (managed settings present)\n",
			`{"deniedMcpServers":["a"]}`:         "managed policy,ok,active (managed settings present)\n",
			`{}`:                                 "managed policy,ok,none\n",
			`{"permissions":{"allow":["a"],"ask":["b"],"deny":["c"]}}`: "permission rules,warn,3 rule(s) failed to parse and are ignored\n",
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
