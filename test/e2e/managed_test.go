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
// the system folder, and asks a local server for the newest release, 1.3.0.
func TestManagedSettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the folder comes from %ProgramData% on Windows")
	}
	var downloads atomic.Int32
	var releases *httptest.Server
	releases = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/releases/latest") {
			downloads.Add(1)
			http.Error(w, "this server has no files", http.StatusNotFound)
			return
		}
		asset := fmt.Sprintf("tallyfy_1.3.0_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
		_, _ = fmt.Fprintf(w, `{"tag_name":"v1.3.0","assets":[{"name":%q,"browser_download_url":"%s/a"},{"name":"checksums.txt","browser_download_url":"%s/c"}]}`, asset, releases.URL, releases.URL)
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
		run(t, `{"requiredMaximumVersion":"1.3.0"}`, "update")
		if downloads.Load() == 0 {
			t.Error("a release inside the limits was not downloaded")
		}
	})

	t.Run("doctor", func(t *testing.T) {
		for settings, want := range map[string]string{
			`{"requiredMinimumVersion":"1.0.0"}`: "managed policy,ok,active (managed settings present)\n",
			`{"deniedMcpServers":["a"]}`:         "managed policy,ok,active (managed settings present)\n",
			`{}`:                                 "managed policy,ok,none\n",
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
