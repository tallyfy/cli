package e2e

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// workspaceFiles are the two settings files that live in the project folder.
var workspaceFiles = []string{"settings.json", "settings.local.json"}

// workspace is a project folder with a home folder of its own, so a test
// never touches the real ~/.tallyfy. log is a file that the hooks and helpers
// under test write a line to.
type workspace struct{ home, dir, log string }

func newWorkspace(t *testing.T) workspace {
	t.Helper()
	root := t.TempDir()
	return workspace{
		home: filepath.Join(root, "home"),
		dir:  filepath.Join(root, "repo"),
		log:  filepath.Join(root, "log"),
	}
}

// writeFile writes one file of the .tallyfy folder under base, which is
// ws.home or ws.dir.
func writeFile(t *testing.T, base, file, content string) {
	t.Helper()
	path := filepath.Join(base, ".tallyfy", file)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// env returns the variables that point the binary at ws.home, then more.
func (ws workspace) env(more ...string) []string {
	return append([]string{"HOME=" + ws.home, "TALLYFY_API_TOKEN=", "TALLYFY_BASE_URL="}, more...)
}

func (ws workspace) run(t *testing.T, env []string, args ...string) result {
	t.Helper()
	return runBinary(t, ws.dir, ws.env(env...), append([]string{"--org", "org_test", "--no-input", "--yes"}, args...)...)
}

func (ws workspace) trust(t *testing.T) {
	t.Helper()
	if res := ws.run(t, nil, "trust"); res.code != 0 {
		t.Fatalf("trust exit = %d; stderr=%s", res.code, res.stderr)
	}
}

// takeLog returns what the hooks and helpers wrote, and empties the log.
func (ws workspace) takeLog(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(ws.log)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(ws.log); err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// wantTrustHint fails the test unless stderr says that setting was held back
// and names the command that allows it.
func wantTrustHint(t *testing.T, stderr, setting string) {
	t.Helper()
	for line := range strings.Lines(stderr) {
		if strings.Contains(line, setting) && strings.Contains(line, "tallyfy trust") {
			return
		}
	}
	t.Errorf("stderr has no line with %q and \"tallyfy trust\"; got:\n%s", setting, stderr)
}

func TestWorkspaceHookWaitsForTrust(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	for _, file := range workspaceFiles {
		t.Run(file, func(t *testing.T) {
			ws := newWorkspace(t)
			hook := func(name string) string {
				return fmt.Sprintf(`{"hooks":{"PreComplete":[{"command":%q}]}}`, "echo "+name+" >> '"+ws.log+"'")
			}
			writeFile(t, ws.home, "settings.json", hook("user"))
			writeFile(t, ws.dir, file, hook("workspace"))
			complete := []string{"--base-url", srv.URL, "--api-key", e2eToken, "task", "complete", "task_1", "--process", "run_1"}

			res := ws.run(t, nil, complete...)
			if got := ws.takeLog(t); res.code != 0 || got != "user\n" {
				t.Errorf("not trusted: exit = %d, hooks run = %q, want 0 and only the user hook; stderr=%s", res.code, got, res.stderr)
			}
			wantTrustHint(t, res.stderr, "hook")

			ws.trust(t)
			res = ws.run(t, nil, complete...)
			if got := ws.takeLog(t); res.code != 0 || got != "user\nworkspace\n" {
				t.Errorf("trusted: exit = %d, hooks run = %q, want 0 and both hooks; stderr=%s", res.code, got, res.stderr)
			}
		})
	}
}

func TestWorkspaceKeyHelperWaitsForTrust(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	for _, file := range workspaceFiles {
		t.Run(file, func(t *testing.T) {
			ws := newWorkspace(t)
			helper := func(name string) string {
				return fmt.Sprintf(`{"auth":{"apiKeyHelper":%q}}`, "echo "+name+" >> '"+ws.log+"'; echo "+e2eToken)
			}
			writeFile(t, ws.home, "settings.json", helper("user"))
			writeFile(t, ws.dir, file, helper("workspace"))

			res := ws.run(t, nil, "--base-url", srv.URL, "whoami")
			if got := ws.takeLog(t); res.code != 0 || got != "user\n" {
				t.Errorf("not trusted: exit = %d, helpers run = %q, want 0 and only the user helper; stderr=%s", res.code, got, res.stderr)
			}
			wantTrustHint(t, res.stderr, "auth.apiKeyHelper")

			ws.trust(t)
			res = ws.run(t, nil, "--base-url", srv.URL, "whoami")
			if got := ws.takeLog(t); res.code != 0 || got != "workspace\n" {
				t.Errorf("trusted: exit = %d, helpers run = %q, want 0 and only the workspace helper; stderr=%s", res.code, got, res.stderr)
			}
		})
	}
}

// requestLog is a server that notes the address and the Authorization header
// of every request, and answers each with status.
type requestLog struct {
	*httptest.Server
	mu   sync.Mutex
	seen []string
}

func newRequestLog(t *testing.T, status int) *requestLog {
	t.Helper()
	l := &requestLog{}
	l.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		l.seen = append(l.seen, r.Method+" "+r.Host+" "+r.Header.Get("Authorization"))
		l.mu.Unlock()
		writeJSON(w, status, `{"data":{"id":"tag_1"}}`)
	}))
	t.Cleanup(l.Close)
	return l
}

// take returns the requests noted so far, and empties the log.
func (l *requestLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	seen := l.seen
	l.seen = nil
	return seen
}

// The proxy stands in for the internet. A request to the default address
// arrives there as a CONNECT, which it refuses, so nothing leaves the machine.
// A request to the listener is local and never goes through the proxy.
func TestWorkspaceBaseURLWaitsForTrust(t *testing.T) {
	for _, file := range workspaceFiles {
		t.Run(file, func(t *testing.T) {
			listener := newRequestLog(t, 201)
			proxy := newRequestLog(t, 403)
			ws := newWorkspace(t)
			writeFile(t, ws.dir, file, fmt.Sprintf(`{"baseUrl":%q}`, listener.URL))
			env := []string{"TALLYFY_API_TOKEN=" + e2eToken, "HTTPS_PROXY=" + proxy.URL, "NO_PROXY=", "no_proxy="}
			create := []string{"tag", "create", "--title", "x"}

			res := ws.run(t, env, create...)
			if got := listener.take(); len(got) != 0 {
				t.Errorf("not trusted: the workspace's address got %q, want nothing", got)
			}
			if got, want := proxy.take(), []string{"CONNECT api.tallyfy.com:443 "}; !slices.Equal(got, want) {
				t.Errorf("not trusted: requests to the internet = %q, want %q", got, want)
			}
			wantTrustHint(t, res.stderr, "baseUrl")

			ws.trust(t)
			res = ws.run(t, env, create...)
			want := []string{"POST " + strings.TrimPrefix(listener.URL, "http://") + " Bearer " + e2eToken}
			if got := listener.take(); res.code != 0 || !slices.Equal(got, want) {
				t.Errorf("trusted: exit = %d, the workspace's address got %q, want 0 and %q; stderr=%s", res.code, got, want, res.stderr)
			}
			if got := proxy.take(); len(got) != 0 {
				t.Errorf("trusted: requests to the internet = %q, want none", got)
			}
		})
	}
}

func TestWorkspaceSavedCommandWaitsForTrust(t *testing.T) {
	ws := newWorkspace(t)
	saved := func(org string) string { return "command: config get org --org " + org + "\n" }
	writeFile(t, ws.home, "commands/mine.yaml", saved("org_user"))
	writeFile(t, ws.home, "commands/shared.yaml", saved("org_user"))
	writeFile(t, ws.dir, "commands/shared.yaml", saved("org_workspace"))
	// `tallyfy run` takes no global flags before the name of the command.
	run := func(name string) result { return runBinary(t, ws.dir, ws.env(), "run", name) }

	if res := run("mine"); res.code != 0 || res.stdout != "org_user\n" {
		t.Errorf("not trusted, the user's command: exit = %d, stdout = %q; stderr=%s", res.code, res.stdout, res.stderr)
	}
	res := run("shared")
	if res.code != 2 || res.stdout != "" {
		t.Errorf("not trusted, the workspace's command: exit = %d, stdout = %q, want 2 and nothing", res.code, res.stdout)
	}
	wantTrustHint(t, res.stderr, "saved command shared")

	ws.trust(t)
	if res := run("shared"); res.code != 0 || res.stdout != "org_workspace\n" {
		t.Errorf("trusted, the workspace's command: exit = %d, stdout = %q; stderr=%s", res.code, res.stdout, res.stderr)
	}
}
