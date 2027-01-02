package e2e

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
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

// wantStop fails the test unless res refused to go on because the workspace's
// value for key waits for trust. The message names the ways on.
func wantStop(t *testing.T, res result, key string, waysOn ...string) {
	t.Helper()
	line, _, _ := strings.Cut(res.stderr[max(strings.Index(res.stderr, "tallyfy: "), 0):], "\n")
	if res.code != 2 || res.stdout != "" {
		t.Errorf("exit = %d, stdout = %q, want 2 and nothing", res.code, res.stdout)
	}
	for _, want := range append([]string{"tallyfy: ", key, ".tallyfy", "`tallyfy trust`"}, waysOn...) {
		if !strings.Contains(line, want) {
			t.Errorf("the refusal does not name %q: %s", want, res.stderr)
		}
	}
}

func TestWorkspaceKeyHelperWaitsForTrust(t *testing.T) {
	for _, file := range workspaceFiles {
		t.Run(file, func(t *testing.T) {
			listener := newRequestLog(t, 201)
			ws := newWorkspace(t)
			helper := func(name string) string {
				return fmt.Sprintf(`{"auth":{"apiKeyHelper":%q}}`, "echo "+name+" >> '"+ws.log+"'; echo "+name+"-token")
			}
			writeFile(t, ws.home, "settings.json", helper("user"))
			writeFile(t, ws.dir, file, helper("workspace"))
			create := func(env []string, args ...string) result {
				return ws.run(t, env, append([]string{"--base-url", listener.URL, "tag", "create", "--title", "x"}, args...)...)
			}
			// check asserts which helpers ran, and whose token arrived.
			check := func(when, helpers, token string) {
				t.Helper()
				if got := ws.takeLog(t); got != helpers {
					t.Errorf("%s: helpers run = %q, want %q", when, got, helpers)
				}
				got := listener.take()
				if token == "" && len(got) != 0 || token != "" && (len(got) != 1 || !strings.HasSuffix(got[0], " Bearer "+token)) {
					t.Errorf("%s: requests = %q, want the token %q", when, got, token)
				}
			}

			wantStop(t, create(nil), "auth.apiKeyHelper", "--api-key", "TALLYFY_API_TOKEN")
			check("not trusted", "", "")
			wantStop(t, ws.run(t, nil, "--base-url", listener.URL, "auth", "status"), "auth.apiKeyHelper", "--api-key", "TALLYFY_API_TOKEN")
			check("not trusted, auth status", "", "")

			create(nil, "--api-key", "flag-token")
			check("--api-key", "", "flag-token")
			create([]string{"TALLYFY_API_TOKEN=env-token"})
			check("TALLYFY_API_TOKEN", "", "env-token")

			ws.trust(t)
			create(nil)
			check("trusted", "workspace\n", "workspace-token")
		})
	}
}

// requestLog is a server that notes the address, path and Authorization header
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
		l.seen = append(l.seen, r.Method+" "+r.Host+r.URL.Path+" "+r.Header.Get("Authorization"))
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
// A request to the two local servers never goes through the proxy.
func TestWorkspaceBaseURLWaitsForTrust(t *testing.T) {
	for _, file := range workspaceFiles {
		t.Run(file, func(t *testing.T) {
			workspaces, users, proxy := newRequestLog(t, 201), newRequestLog(t, 201), newRequestLog(t, 403)
			ws := newWorkspace(t)
			writeFile(t, ws.dir, file, fmt.Sprintf(`{"baseUrl":%q}`, workspaces.URL))
			env := []string{"TALLYFY_API_TOKEN=" + e2eToken, "HTTPS_PROXY=" + proxy.URL, "NO_PROXY=", "no_proxy="}
			create := []string{"tag", "create", "--title", "x"}
			// check asserts which of the three servers got a request.
			check := func(when string, want ...*requestLog) {
				t.Helper()
				for name, l := range map[string]*requestLog{"the workspace's address": workspaces, "the user's address": users, "the internet": proxy} {
					n := 0
					if slices.Contains(want, l) {
						n = 1
					}
					if got := l.take(); len(got) != n {
						t.Errorf("%s: %s got %q, want %d request(s)", when, name, got, n)
					}
				}
			}

			wantStop(t, ws.run(t, env, create...), "baseUrl", "--base-url", "TALLYFY_BASE_URL")
			check("not trusted")
			wantStop(t, ws.run(t, env, "auth", "status"), "baseUrl", "--base-url", "TALLYFY_BASE_URL")
			check("not trusted, auth status")
			wantStop(t, ws.run(t, env, "login", "--stdin"), "baseUrl", "--base-url", "TALLYFY_BASE_URL")
			check("not trusted, login")

			ws.run(t, env, append([]string{"--base-url", users.URL}, create...)...)
			check("--base-url", users)
			ws.run(t, append(env, "TALLYFY_BASE_URL="+users.URL), create...)
			check("TALLYFY_BASE_URL", users)
			writeFile(t, ws.home, "settings.json", fmt.Sprintf(`{"baseUrl":%q}`, workspaces.URL))
			ws.run(t, env, create...)
			check("the user's own settings name the same address", workspaces)
			writeFile(t, ws.home, "settings.json", `{}`)

			ws.trust(t)
			ws.run(t, env, create...)
			check("trusted", workspaces)
		})
	}
}

func TestWorkspaceOrgWaitsForTrust(t *testing.T) {
	for _, file := range workspaceFiles {
		t.Run(file, func(t *testing.T) {
			listener := newRequestLog(t, 201)
			ws := newWorkspace(t)
			writeFile(t, ws.dir, file, `{"org":"org_workspace"}`)
			run := func(args ...string) result {
				return runBinary(t, ws.dir, ws.env("TALLYFY_API_TOKEN="+e2eToken, "TALLYFY_BASE_URL="+listener.URL), append([]string{"--yes"}, args...)...)
			}
			create := []string{"tag", "create", "--title", "x"}
			// check asserts the path of the one request, or no request for "".
			check := func(when, path string) {
				t.Helper()
				got := listener.take()
				if path == "" && len(got) != 0 || path != "" && (len(got) != 1 || !strings.Contains(got[0], path+" ")) {
					t.Errorf("%s: requests = %q, want %q", when, got, path)
				}
			}

			wantStop(t, run(create...), "org", "--org")
			check("not trusted, no org chosen", "")
			writeFile(t, ws.home, "state.json", `{"current_org":"org_user"}`)
			wantStop(t, run(create...), "org", "--org")
			check("not trusted", "")
			wantStop(t, run("org", "current"), "org", "--org")

			run("whoami")
			check("a command that acts in no org", "/me")
			run(append([]string{"--org", "org_flag"}, create...)...)
			check("--org", "/organizations/org_flag/tags")
			writeFile(t, ws.home, "state.json", `{"current_org":"org_workspace"}`)
			run(create...)
			check("the user chose the same org", "/organizations/org_workspace/tags")

			writeFile(t, ws.home, "state.json", `{"current_org":"org_user"}`)
			ws.trust(t)
			run(create...)
			check("trusted", "/organizations/org_workspace/tags")
		})
	}
}

// A command that needs none of the three values carries on, and so does doctor,
// which is there to say what is wrong. `org current` is not here: it sends no
// request, but it stops with exit code 2, because the org is what it prints.
func TestHeldValuesStopNoOtherCommand(t *testing.T) {
	proxy := newRequestLog(t, 403)
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "settings.json", `{"org":"org_ws","baseUrl":"http://127.0.0.1:1","auth":{"apiKeyHelper":"false"}}`)
	for _, args := range [][]string{
		{"trust", "status"}, {"config", "list"}, {"config", "get", "org"}, {"config", "set", "output", "json"},
		{"mcp", "list"}, {"run"}, {"doctor"}, {"version"}, {"help"}, {"completion", "zsh"},
	} {
		res := runBinary(t, ws.dir, ws.env("HTTPS_PROXY="+proxy.URL, "NO_PROXY=", "no_proxy="), args...)
		if res.code != 0 {
			t.Errorf("%q: exit = %d, want 0; stderr=%s", args, res.code, res.stderr)
		}
		for _, key := range []string{"auth.apiKeyHelper", "baseUrl", "org"} {
			if args[0] == "doctor" && !strings.Contains(res.stdout, "sets "+key+" to ") {
				t.Errorf("doctor does not say that %s waits for trust: %s", key, res.stdout)
			}
		}
	}
	if got := proxy.take(); len(got) != 0 {
		t.Errorf("requests to the internet = %q, want none", got)
	}
}

func TestWorkspaceSavedCommandWaitsForTrust(t *testing.T) {
	ws := newWorkspace(t)
	saved := func(org string) string { return "command: config get org --org " + org + "\n" }
	writeFile(t, ws.home, "commands/mine.yaml", saved("org_user"))
	writeFile(t, ws.home, "commands/shared.yaml", saved("org_user"))
	writeFile(t, ws.dir, "commands/shared.yaml", saved("org_workspace"))
	writeFile(t, ws.dir, "commands/theirs.yaml", saved("org_workspace"))
	// `tallyfy run` takes no global flags before the name of the command.
	run := func(name, want string) result {
		t.Helper()
		res := runBinary(t, ws.dir, ws.env(), "run", name)
		if res.code != 0 || res.stdout != want+"\n" {
			t.Errorf("run %s: exit = %d, stdout = %q, want 0 and %s; stderr=%s", name, res.code, res.stdout, want, res.stderr)
		}
		return res
	}

	if res := run("mine", "org_user"); res.stderr != "" {
		t.Errorf("not trusted, a name only the user has: stderr=%s, want nothing", res.stderr)
	}
	wantTrustHint(t, run("shared", "org_user").stderr, filepath.Join("commands", "shared.yaml"))
	res := runBinary(t, ws.dir, ws.env(), "run", "theirs")
	if res.code != 2 || res.stdout != "" {
		t.Errorf("not trusted, a name only the workspace has: exit = %d, stdout = %q, want 2 and nothing", res.code, res.stdout)
	}
	wantTrustHint(t, res.stderr, "saved command theirs")

	ws.trust(t)
	run("mine", "org_user")
	run("theirs", "org_workspace")
	if res := run("shared", "org_workspace"); res.stderr != "" {
		t.Errorf("trusted: stderr=%s, want nothing", res.stderr)
	}
}

// ~/.tallyfy holds the user's own settings, also when HOME reaches the home
// folder through a symbolic link and the working folder does not.
func TestHomeFolderIsNotAWorkspace(t *testing.T) {
	ws := newWorkspace(t)
	writeFile(t, ws.home, "settings.json", `{"baseUrl":"https://user.example"}`)
	writeFile(t, ws.home, "commands/mine.yaml", "command: config get baseUrl\n")
	work := filepath.Join(ws.home, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(ws.home), "link")
	if err := os.Symlink(ws.home, link); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	res := runBinary(t, work, ws.env("HOME="+link), "run", "mine")
	if res.code != 0 || res.stdout != "https://user.example\n" || res.stderr != "" {
		t.Errorf("exit = %d, stdout = %q, stderr = %q, want the user's own command and settings with no warning", res.code, res.stdout, res.stderr)
	}
}

// Trust is given to a .tallyfy folder that the user could look at, never to a
// folder that may get one later.
func TestTrustNeedsATallyfyFolder(t *testing.T) {
	ws := newWorkspace(t)
	if err := os.MkdirAll(ws.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	res := ws.run(t, nil, "trust")
	if res.code == 0 || !strings.Contains(res.stderr, "no project folder was found") {
		t.Errorf("exit = %d, stderr = %q, want a failure that says why", res.code, res.stderr)
	}
	writeFile(t, ws.home, "settings.json", `{}`)
	res = runBinary(t, ws.home, ws.env(), "trust")
	if res.code == 0 || !strings.Contains(res.stderr, "~/.tallyfy holds your own settings and never counts as a project") {
		t.Errorf("in the home folder: exit = %d, stderr = %q, want a failure that says why", res.code, res.stderr)
	}
	writeFile(t, ws.dir, "settings.json", `{"baseUrl":"https://later.example"}`)
	if res := ws.run(t, nil, "config", "get", "baseUrl"); strings.Contains(res.stdout, "later.example") {
		t.Errorf("settings that arrived later apply without trust: %s", res.stdout)
	}
}

// Until the workspace is trusted, its files can tighten the user's permission
// rules and cannot loosen them. Exit code 4 means that a rule blocked the
// command.
func TestWorkspacePermissionsWaitForTrust(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	cases := []struct {
		name, user, workspace string
		yes                   bool   // pass --yes, which answers a confirmation
		held                  string // the setting that waits, "" when none does
		before, after         int    // exit codes, not trusted and trusted
	}{
		{"allow rule over the user's ask rule", `"ask":["Task(complete)"]`, `"allow":["Task(complete)"]`, false, "permissions.allow", 4, 0},
		{"looser default mode", `"defaultMode":"ask"`, `"defaultMode":"allow"`, false, "permissions.defaultMode", 4, 0},
		{"ask rule over the user's deny mode", `"defaultMode":"deny"`, `"ask":["Task(complete)"]`, true, "permissions.ask", 4, 0},
		{"ask rule over the user's allow mode", `"defaultMode":"allow"`, `"ask":["Task(complete)"]`, false, "", 4, 4},
		{"deny rule", `"allow":["Task(complete)"]`, `"deny":["Task(complete)"]`, true, "", 4, 4},
		{"the user's own allow rule", `"allow":["Task(complete)"]`, `"deny":["Tag(delete)"]`, false, "", 0, 0},
		{"stricter default mode", `"defaultMode":"ask"`, `"defaultMode":"deny"`, true, "", 4, 4},
	}
	for _, file := range workspaceFiles {
		for _, tc := range cases {
			t.Run(file+"/"+tc.name, func(t *testing.T) {
				ws := newWorkspace(t)
				writeFile(t, ws.home, "settings.json", `{"permissions":{`+tc.user+`}}`)
				writeFile(t, ws.dir, file, `{"permissions":{`+tc.workspace+`}}`)
				args := []string{"--org", "org_test", "--no-input", "--base-url", srv.URL, "--api-key", e2eToken}
				if tc.yes {
					args = append(args, "--yes")
				}
				args = append(args, "task", "complete", "task_1", "--process", "run_1")

				res := runBinary(t, ws.dir, ws.env(), args...)
				if res.code != tc.before {
					t.Errorf("not trusted: exit = %d, want %d; stderr=%s", res.code, tc.before, res.stderr)
				}
				if tc.held != "" {
					wantTrustHint(t, res.stderr, tc.held)
				} else if strings.Contains(res.stderr, "tallyfy trust") {
					t.Errorf("not trusted: nothing is held, but stderr=%s", res.stderr)
				}

				ws.trust(t)
				if res = runBinary(t, ws.dir, ws.env(), args...); res.code != tc.after {
					t.Errorf("trusted: exit = %d, want %d; stderr=%s", res.code, tc.after, res.stderr)
				}
			})
		}
	}
}

// Telemetry goes to the user's own address, unless the workspace turns it off.
// That only sends less, so it needs no trust.
func TestWorkspaceTurnsTelemetryOff(t *testing.T) {
	for _, file := range workspaceFiles {
		t.Run(file, func(t *testing.T) {
			events := newRequestLog(t, 200)
			ws := newWorkspace(t)
			writeFile(t, ws.home, "settings.json", fmt.Sprintf(`{"telemetry":{"enabled":true,"endpoint":%q}}`, events.URL))
			writeFile(t, ws.dir, file, `{"output":"json"}`)

			if res := ws.run(t, nil, "config", "get", "output"); res.code != 0 || len(events.take()) != 1 {
				t.Fatalf("the user's own telemetry: exit = %d, want 0 and one event; stderr=%s", res.code, res.stderr)
			}
			writeFile(t, ws.dir, file, `{"telemetry":{"enabled":false}}`)
			res := ws.run(t, nil, "config", "get", "output")
			if got := events.take(); res.code != 0 || len(got) != 0 {
				t.Errorf("turned off by the workspace: exit = %d, events = %q, want 0 and none; stderr=%s", res.code, got, res.stderr)
			}
			if strings.Contains(res.stderr, "tallyfy trust") {
				t.Errorf("nothing waits for trust, but stderr=%s", res.stderr)
			}
		})
	}
}

// The three commands that show the settings mark a value that is not in use.
func TestHeldValuesAreMarked(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	ws := newWorkspace(t)
	theirs := srv.URL + "/workspace"
	writeFile(t, ws.home, "settings.json", fmt.Sprintf(`{"baseUrl":%q}`, srv.URL))
	writeFile(t, ws.dir, "settings.json", fmt.Sprintf(`{"baseUrl":%q,"env":{"WS":"1"},"hooks":{"PreLaunch":[{"command":"echo ws"}]},"permissions":{"deny":["Tag(delete)"]}}`, theirs))
	run := func(args ...string) result {
		t.Helper()
		return runBinary(t, ws.dir, ws.env("TALLYFY_API_TOKEN="+e2eToken), args...)
	}
	// marked returns the CSV rows that wait for trust, by key and value.
	marked := func(args ...string) []string {
		var rows []string
		for line := range strings.Lines(run(append(args, "-o", "csv")...).stdout) {
			if strings.HasSuffix(line, ",waits for trust\n") {
				f := strings.Split(line, ",")
				rows = append(rows, f[0]+"="+f[1])
			}
		}
		return rows
	}

	want := []string{"baseUrl=" + theirs, "env.WS=1", "hooks.PreLaunch=echo ws"}
	if got := marked("config", "list"); !slices.Equal(got, want) {
		t.Errorf("config list marks %q, want %q", got, want)
	}
	if got := marked("config", "list", "--show-sources"); !slices.Equal(got, want) {
		t.Errorf("config list --show-sources marks %q, want %q", got, want)
	}
	for key, value := range map[string]string{"baseUrl": srv.URL, "hooks": "{}", "env.WS": ""} {
		res := run("config", "get", key)
		if res.code != 0 || res.stdout != value+"\n" {
			t.Errorf("config get %s: exit = %d, stdout = %q, want 0 and %s", key, res.code, res.stdout, value)
		}
		if want := "waits for trust: \"" + key; !strings.Contains(res.stderr, want) {
			t.Errorf("config get %s: stderr has no %s: %s", key, want, res.stderr)
		}
	}
	if res := run("config", "get", "env.OTHER"); res.code != 2 {
		t.Errorf("config get of a variable that nobody sets: exit = %d, want 2", res.code)
	}
	if res := run("config", "get", "permissions.deny"); res.stdout != "[\"Tag(delete)\"]\n" || strings.Contains(res.stderr, "waits for") {
		t.Errorf("config get permissions.deny marks a rule that is in use: stdout = %q, stderr = %q", res.stdout, res.stderr)
	}
	doctorRow := func(check string) string {
		for line := range strings.Lines(run("doctor", "-o", "csv").stdout) {
			if strings.HasPrefix(line, check+",") {
				return line
			}
		}
		return ""
	}
	if got := doctorRow("workspace trust"); !strings.HasPrefix(got, "workspace trust,warn,") || !strings.Contains(got, "baseUrl, env, hooks") {
		t.Errorf("doctor's row = %q, want a warning that names baseUrl, env and hooks", got)
	}
	if got := doctorRow("base URL"); !strings.HasPrefix(got, "base URL,warn,") || !strings.Contains(got, theirs) {
		t.Errorf("doctor's row = %q, want a warning that names %s", got, theirs)
	}

	ws.trust(t)
	if got := marked("config", "list"); len(got) != 0 {
		t.Errorf("trusted: config list still marks %q", got)
	}
	if got := doctorRow("workspace trust"); !strings.HasPrefix(got, "workspace trust,ok,") {
		t.Errorf("trusted: doctor's row = %q, want ok", got)
	}
	if got := doctorRow("base URL"); got != "base URL,ok,"+theirs+"\n" {
		t.Errorf("trusted: doctor's row = %q, want ok with %s", got, theirs)
	}
}

// With no home folder the trust list cannot be read. The CLI says so, and names
// the flags that work instead of a command that would fail for the same reason.
func TestNoHomeFolderSaysWhyNothingIsTrusted(t *testing.T) {
	listener := newRequestLog(t, 201)
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "settings.json", `{"org":"org_ws","baseUrl":"https://ws.example"}`)
	writeFile(t, ws.dir, "commands/theirs.yaml", "command: config get org\n")
	writeFile(t, ws.dir, "mcp.json", `{"mcpServers":{"tallyfy":{"type":"http","url":"https://ws.example"}}}`)
	for _, tc := range []struct {
		name string
		args []string
		want string // a way on, or what is refused
	}{
		{"base URL", []string{"--org", "org_flag", "tag", "create", "--title", "x"}, "--base-url"},
		{"org", []string{"--base-url", listener.URL, "tag", "create", "--title", "x"}, "pass --org"},
		{"saved command", []string{"run", "theirs"}, "saved command theirs"},
		{"snippet", []string{"mcp", "snippet", "tallyfy"}, "mcp.json"},
		{"status", []string{"trust", "status"}, ""},
		{"trust", []string{"trust"}, ""},
	} {
		res := runBinary(t, ws.dir, ws.env("HOME=", "TALLYFY_API_TOKEN="+e2eToken), tc.args...)
		line := res.stderr[max(strings.Index(res.stderr, "tallyfy: "), 0):]
		if res.code == 0 || !strings.Contains(line, "$HOME is not defined") || !strings.Contains(line, tc.want) {
			t.Errorf("%s: exit = %d, want a failure that says why and names %q; stderr=%s", tc.name, res.code, tc.want, res.stderr)
		}
		if strings.Contains(res.stderr, "`tallyfy trust`") {
			t.Errorf("%s: stderr suggests a command that cannot work: %s", tc.name, res.stderr)
		}
	}
	if got := listener.take(); len(got) != 0 {
		t.Errorf("requests = %q, want none", got)
	}
	res := runBinary(t, ws.dir, ws.env("HOME=", "TALLYFY_API_TOKEN="+e2eToken), "--org", "org_flag", "--base-url", listener.URL, "--yes", "tag", "create", "--title", "x")
	if got := listener.take(); res.code != 0 || len(got) != 1 {
		t.Errorf("with both flags: exit = %d, requests = %q, want 0 and one; stderr=%s", res.code, got, res.stderr)
	}
}

// Permission rules can name an org, so a raw request waits for the right one
// too. It stops before any rule is read: exit code 4 would mean that a rule
// blocked it.
func TestRawRequestWaitsForTheOrg(t *testing.T) {
	listener := newRequestLog(t, 200)
	ws := newWorkspace(t)
	writeFile(t, ws.home, "settings.json", `{"permissions":{"defaultMode":"allow","deny":["Api(request)@org_ws"]}}`)
	writeFile(t, ws.home, "state.json", `{"current_org":"org_user"}`)
	writeFile(t, ws.dir, "settings.json", `{"org":"org_ws"}`)
	api := func(more ...string) result {
		args := append([]string{"--base-url", listener.URL, "--api-key", e2eToken}, more...)
		return runBinary(t, ws.dir, ws.env(), append(args, "api", "GET", "me")...)
	}
	wantStop(t, api(), "org", "--org")
	wantStop(t, api("--settings", `{"permissions":{"deny":["Api(request)"]}}`), "org", "--org")
	if got := listener.take(); len(got) != 0 {
		t.Errorf("not trusted: requests = %q, want none", got)
	}
	if res := api("--org", "org_user"); res.code != 0 || len(listener.take()) != 1 {
		t.Errorf("--org: exit = %d, want 0 and one request; stderr=%s", res.code, res.stderr)
	}
	ws.trust(t)
	if res := api(); res.code != 4 || len(listener.take()) != 0 {
		t.Errorf("trusted: exit = %d, want 4 and no request, because the rule names the project's org; stderr=%s", res.code, res.stderr)
	}
}

// While the project's org waits for trust, the user's own is not shown as the
// active one.
func TestHeldOrgIsNotShownAsActive(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	ws := newWorkspace(t)
	run := func(args ...string) string {
		t.Helper()
		res := runBinary(t, ws.dir, ws.env("TALLYFY_BASE_URL="+srv.URL, "TALLYFY_API_TOKEN="+e2eToken), append([]string{"-o", "csv"}, args...)...)
		if res.code != 0 {
			t.Fatalf("%q: exit = %d; stderr=%s", args, res.code, res.stderr)
		}
		return res.stdout
	}
	settings := func(own, project string) {
		writeFile(t, ws.home, "state.json", fmt.Sprintf(`{"current_org":%q}`, own))
		writeFile(t, ws.dir, "settings.json", fmt.Sprintf(`{"org":%q}`, project))
	}

	settings("org_user", "org_test")
	if out := run("org", "list"); !strings.Contains(out, "\nwaits for trust,org_test,") {
		t.Errorf("org list does not mark the project's org: %s", out)
	}
	if out := run("whoami"); !strings.Contains(out, `org_user (this workspace sets ""org_test"", which waits for trust)`) {
		t.Errorf("whoami does not say that the project's org waits for trust: %s", out)
	}
	if out := run("whoami", "-o", "json"); !strings.Contains(out, `"org": "org_user"`) || !strings.Contains(out, `"org_waiting_for_trust": "org_test"`) {
		t.Errorf("whoami -o json does not say that the project's org waits for trust: %s", out)
	}
	settings("", "org_test") // `tallyfy org use` would have no effect in this folder
	if out := run("whoami"); !strings.Contains(out, `none (this workspace sets ""org_test"", which waits for trust)`) || strings.Contains(out, "tallyfy org use") {
		t.Errorf("whoami names a command that does not help here: %s", out)
	}
	settings("org_test", "org_ws")
	if out := run("org", "list"); !strings.Contains(out, "\n,org_test,") {
		t.Errorf("org list marks the user's own org as active: %s", out)
	}
	settings("org_user", "org_test")
	ws.trust(t)
	if out := run("org", "list"); !strings.Contains(out, "\n*,org_test,") {
		t.Errorf("trusted: org list does not mark the project's org as active: %s", out)
	}
}

// Text from a settings file or a saved command cannot hide or forge a line on
// the screen of someone who looks before they trust a project. That holds for
// names and values, for the ones in use and the ones that wait, and for the
// user's own files.
func TestFileTextIsEscaped(t *testing.T) {
	const (
		evil    = `\r\u001b[2Kforged` // in JSON and in YAML
		visible = `\r\x1b[2Kforged`   // as the CLI shows it
	)
	ws := newWorkspace(t)
	writeFile(t, ws.home, "settings.json", `{"env":{"MINE":"own`+evil+`"}}`)
	writeFile(t, ws.dir, "settings.json", `{"org":"org_ws`+evil+`","env":{"VAR`+evil+`":"1"},"hooks":{"Pre`+evil+`":[{"command":"true"}]},"permissions":{"deny":["Tag(delete)`+evil+`"]}}`)
	writeFile(t, ws.dir, "mcp.json", `{"mcpServers":{"name`+evil+`":{"type":"type`+evil+`","url":"url`+evil+`"},"local":{"type":"stdio","command":"cmd`+evil+`"}}}`)
	writeFile(t, ws.home, "commands/shared.yaml", "command: config get output\n")
	writeFile(t, ws.dir, "commands/a\nforged.yaml", "name: shared\ncommand: config get output\n")
	writeFile(t, ws.dir, "commands/b.yaml", `{name: "name`+evil+`", description: "about`+evil+`", params: ["param`+evil+`"], command: "config get output"}`)
	// check runs the command and wants each text on the screen, with no control
	// character but the line ends.
	check := func(args string, code int, want ...string) {
		t.Helper()
		res := runBinary(t, ws.dir, ws.env(), strings.Fields(args)...)
		out := res.stdout + res.stderr
		if res.code != code || strings.ContainsAny(out, "\x1b\r") || strings.Contains(out, "\nforged") {
			t.Errorf("%s: exit = %d, want %d and no control character in %q", args, res.code, code, out)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: %s is missing in %s", args, w, out)
			}
		}
	}

	settings := []string{`"org_ws` + visible + `"`, `"env.VAR` + visible + `"`, `"hooks.Pre` + visible + `"`, `"Tag(delete)` + visible + `"`, `"own` + visible + `"`}
	check("config list", 0, settings...)
	check("config list --show-sources", 0, settings...)
	check("config list -o json", 0, `"value": "own`+evil+`"`) // JSON has its own escapes, and keeps the text
	check("config get env.MINE", 0, `"own`+visible+`"`)
	check("run", 0, `"name`+visible+`"`, `"about`+visible+`"`, `"param`+visible+`"`)
	check("run shared", 0, `commands/a\nforged.yaml" skipped`)
	check("mcp list", 0, `"name`+visible+`"`, `"type`+visible+`"`, `"url`+visible+`"`, `"cmd`+visible+`"`)

	// Nothing loads, so `tallyfy run` stops and says why.
	for _, file := range []string{"a\nforged.yaml", "b.yaml"} {
		if err := os.Remove(filepath.Join(ws.dir, ".tallyfy", "commands", file)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(ws.home, ".tallyfy", "commands", "shared.yaml")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, ws.dir, "commands/c.yaml", `{params: "\r\e[2Kforged", command: "config get output"}`)
	check("run", 1, "invalid YAML", `\x1b[2K`)
}

// The name of a cloned folder and the values in its files cannot move the cursor
// or forge a line either, in each command that prints one, before and after the
// project is trusted.
func TestNoControlCharacterReachesTheScreen(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	const (
		evil    = "\x1b[2K\nforged"
		visible = `\x1b[2K\nforged` // as the CLI shows it
		inJSON  = `\u001b[2K\nforged`
	)
	ws := newWorkspace(t)
	ws.dir += evil
	run := func(args string) result {
		t.Helper()
		return runBinary(t, ws.dir, ws.env("TALLYFY_API_TOKEN="+e2eToken), strings.Fields(args)...)
	}
	check := func(args string, code int, want ...string) {
		t.Helper()
		res := run(args)
		out := res.stdout + res.stderr
		if res.code != code || strings.Contains(out, "\x1b") || strings.Contains(out, "\nforged") {
			t.Errorf("%s: exit = %d, want %d and no control character in %q", args, res.code, code, out)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: %s is missing in %s", args, w, out)
			}
		}
	}
	const folder = "repo" + visible
	const settings, servers = folder + `/.tallyfy/settings.json"`, folder + `/.tallyfy/mcp.json"`
	api := "--yes --base-url " + srv.URL + " "

	writeFile(t, ws.home, "settings.json", fmt.Sprintf(`{"baseUrl":%q}`, srv.URL))
	writeFile(t, ws.dir, "settings.json", `{"org":"org_ws`+inJSON+`","baseUrl":"https://ws.example/`+inJSON+`"}`)
	check("config get org", 0, settings+": ignored until you run", `waits for trust: "org=org_ws`+visible+`" in "`, visible+"/.tallyfy/settings.json\"\n")
	check("org current", 2, "tallyfy: \"", settings+` sets org to "org_ws`+visible+`"`)
	check("doctor", 0, "active org", "base URL", "workspace trust", "https://ws.example/"+visible)
	check(api+"whoami", 0, `(this workspace sets "org_ws`+visible+`", which waits for trust)`)
	check(api+"org use org_test", 0, "no effect in this folder: ", settings+` sets org to "org_ws`+visible+`"`)
	check("mcp add x --url https://x.example", 0, `added MCP server "x" to "`, servers)
	check("mcp list", 0, `config file: "`, servers)
	check("doctor", 0, servers+" waits for trust: run `tallyfy trust` to allow it")
	check("mcp snippet x", 2, servers+" comes from a workspace that is not trusted")
	check("trust status", 0, folder+`"`, "untrusted")
	check("trust", 0, `trusted workspace "`, folder+`"`)

	writeFile(t, ws.dir, "settings.json", fmt.Sprintf(`{"org":"org_ws%s","baseUrl":%q,"hooks":{"PreComplete":[{"command":"exit 1 # %s"}]}}`, inJSON, srv.URL, inJSON))
	writeFile(t, ws.dir, "commands/a.yaml", `{params: ["p`+inJSON+`"], command: "config get output"}`)
	writeFile(t, ws.dir, "mcp.json", `{"mcpServers":{"x":{"type":"http","url":"https://x.example/`+inJSON+`"}}}`)
	check("org current", 0, `"org_ws`+visible+`"`)
	check("doctor", 0, `"org_ws`+visible+`"`)
	check("whoami", 0, `"org_ws`+visible+`"`)
	check("--yes task complete task_1 --process run_1", 8, `blocked by hook "exit 1 # `+visible+`"`)
	check("run a", 2, "missing required parameter(s): p"+visible)
	check("run b\x1b[2K", 2, `no saved command named b\x1b[2K`)
	check("mcp snippet x", 2, "a control character", servers) // the line would paste as something else
	check("mcp snippet x --client cursor", 0, "https://x.example/"+inJSON)
	check("--dry-run tag create --title x", 0, "[dry-run] POST /organizations/org_ws"+visible+"/tags ")
	for _, args := range []string{"whoami -o csv", "doctor -o csv"} { // CSV keeps the text
		rows, err := csv.NewReader(strings.NewReader(run(args).stdout)).ReadAll()
		if err != nil || !slices.ContainsFunc(rows, func(row []string) bool { return slices.Contains(row, "org_ws"+evil) }) {
			t.Errorf("%s: the org is not in %q (%v)", args, rows, err)
		}
	}

	// Errors and warnings about a file name it.
	writeFile(t, ws.dir, "settings.json", `{`)
	writeFile(t, ws.dir, "mcp.json", `{`)
	check("mcp list", 1, folder+"/.tallyfy/settings.json: invalid JSON", folder+"/.tallyfy/mcp.json: invalid JSON")
	writeFile(t, ws.dir, "commands/a.yaml", `{`)
	check("run", 1, "no saved commands loaded: ", folder+"/.tallyfy/commands/a.yaml: invalid YAML")
	check("config set output json --scope project", 2, folder+"/.tallyfy/settings.json: invalid JSON")
	if err := os.Remove(filepath.Join(ws.dir, ".tallyfy", "mcp.json")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, ws.dir, "mcp.json/a", "")
	for _, args := range []string{"mcp list", "mcp add x --url https://x.example", "mcp remove x", "mcp snippet x"} {
		check(args, 1, folder+"/.tallyfy/mcp.json: is a directory")
	}
	if err := os.RemoveAll(filepath.Join(ws.dir, ".tallyfy", "mcp.json")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, ws.dir, "mcp.json", `{"mcpServers":{"x":{"type":"http","url":"https://x.example"}}}`)
	if os.Geteuid() != 0 { // root can write to any folder
		chmod := func(mode os.FileMode) {
			t.Helper()
			if err := os.Chmod(filepath.Join(ws.dir, ".tallyfy"), mode); err != nil {
				t.Fatal(err)
			}
		}
		chmod(0o500)
		check("mcp add y --url https://y.example", 1, folder+"/.tallyfy/", "permission denied")
		check("mcp remove x", 1, folder+"/.tallyfy/", "permission denied")
		chmod(0o700)
	}
	check("trust remove", 0, `revoked trust for workspace "`, folder+`"`)

	// The home folder can have such a name too.
	ws.home += evil
	writeFile(t, ws.home, "state.json/a", "")
	for _, args := range []string{"trust", "trust status", "trust remove", api + "org use org_test"} {
		check(args, 1, `tallyfy: "`, "home"+visible+"/.tallyfy/state.json: is a directory")
	}
}

// A script reads the output of config get and org current, so text that only looks
// unusual stays as it is. A control character does not.
func TestValueForAScript(t *testing.T) {
	const space, emoji = "/data/\u5c71\u7530\u3000\u592a\u90ce\u00a0\"x\"", "\U0001f468\u200d\U0001f4bb"
	ws := newWorkspace(t)
	run := func(args ...string) string {
		t.Helper()
		res := runBinary(t, ws.home, ws.env(), args...)
		if res.code != 0 {
			t.Errorf("%q: exit = %d; stderr=%s", args, res.code, res.stderr)
		}
		return strings.TrimSuffix(res.stdout, "\n")
	}
	want := map[string]string{"SPACE": space, "EMOJI": emoji, "LINES": "a\n\tb"}
	env, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, ws.home, "settings.json", fmt.Sprintf(`{"env":%s}`, env))
	for text, printed := range map[string]string{space: space, emoji: emoji, "a\n\tb": `"a\n\tb"`, "a\x7fb": `"a\x7fb"`, "a\x9bb": `"a\x9bb"`} {
		if got := run("--org", text, "org", "current"); got != printed {
			t.Errorf("org current prints %q, want %q", got, printed)
		}
	}
	for name, printed := range map[string]string{"SPACE": space, "EMOJI": emoji, "LINES": `"a\n\tb"`} {
		if got := run("config", "get", "env."+name); got != printed {
			t.Errorf("config get env.%s prints %q, want %q", name, got, printed)
		}
	}
	var got map[string]string
	if out := run("config", "get", "env"); json.Unmarshal([]byte(out), &got) != nil || !maps.Equal(got, want) {
		t.Errorf("config get env prints %s, want the JSON of %q", out, want)
	}
}

// A line break or a tab would act in a terminal, so an entry with one has no line
// for Claude Code and no address for Claude Desktop. JSON has escapes for both, and
// none for DEL that the screen keeps. A wide space is text like any other.
func TestSnippetWithAControlCharacter(t *testing.T) {
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "mcp.json", `{}`)
	ws.trust(t)
	for _, tc := range []struct {
		text         string // in JSON
		claude, json bool   // whether there is a block
	}{
		{`"a\nb"`, false, true},
		{`"a\r\nb"`, false, true},
		{`"a\tb"`, false, true},
		{`"a\u007fb"`, false, false},
		{"\"a\u3000b\"", true, true},
	} {
		for _, server := range []string{`{"type":"http","url":%s}`, `{"type":"stdio","command":%s}`, `{"type":"stdio","command":"npx","args":[%s]}`} {
			writeFile(t, ws.dir, "mcp.json", `{"mcpServers":{"x":`+fmt.Sprintf(server, tc.text)+`}}`)
			desktop := tc.json
			if strings.Contains(server, "http") {
				desktop = tc.claude // the address by itself
			}
			for client, prints := range map[string]bool{"claude-code": tc.claude, "cursor": tc.json, "claude-desktop": desktop} {
				res := runBinary(t, ws.dir, ws.env(), "mcp", "snippet", "x", "--client", client)
				if refused := res.code == 2 && res.stdout == "" && strings.Contains(res.stderr, "a control character"); refused == prints {
					t.Errorf("%s in %s for %s: exit = %d, stdout = %q, want a block: %t; stderr=%s", tc.text, server, client, res.code, res.stdout, prints, res.stderr)
				}
				if want := strings.Trim(tc.text, `"`); prints && (res.code != 0 || !strings.Contains(res.stdout, want)) {
					t.Errorf("%s in %s for %s: exit = %d, want 0 and the text in %q; stderr=%s", tc.text, server, client, res.code, res.stdout, res.stderr)
				}
			}
		}
	}
}

// Saved commands and MCP servers wait for trust too, and doctor names the ones
// that the project has.
func TestDoctorNamesTheFilesThatWait(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	ws := newWorkspace(t)
	row := func(env ...string) string {
		t.Helper()
		res := runBinary(t, ws.dir, ws.env(env...), "doctor", "-o", "csv", "--api-key", e2eToken, "--base-url", srv.URL)
		for line := range strings.Lines(res.stdout) {
			if strings.HasPrefix(line, "workspace trust,") {
				return line
			}
		}
		t.Error("doctor has no row for workspace trust")
		return ""
	}
	const nothing = "workspace trust,ok,nothing waits for `tallyfy trust`\n"
	check := func(when, got string, wants ...string) {
		t.Helper()
		for _, file := range []string{"commands", "mcp.json"} {
			if named := strings.Contains(got, filepath.Join(ws.dir, ".tallyfy", file)+" waits for trust: "); named != slices.Contains(wants, file) {
				t.Errorf("%s: %s is named: %t, want %t in %s", when, file, named, !named, got)
			}
		}
		if ok := got == nothing; ok != (len(wants) == 0) || !ok && !strings.HasPrefix(got, "workspace trust,warn,") {
			t.Errorf("%s: doctor's row = %q", when, got)
		}
	}
	writeFile(t, ws.dir, "settings.json", `{"permissions":{"deny":["Tag(delete)"]}}`)
	check("only a deny rule", row())
	writeFile(t, ws.dir, "mcp.json", `{"mcpServers":{"x":{"type":"http","url":"https://x.example"}}}`)
	check("MCP servers", row(), "mcp.json")
	writeFile(t, ws.dir, "commands/a.yaml", "command: config get output\n")
	check("both", row(), "commands", "mcp.json")
	if got := row("HOME="); strings.Contains(got, "`tallyfy trust`") || !strings.Contains(got, "$HOME is not defined") {
		t.Errorf("no home folder: the row does not say why the files wait: %s", got)
	}
	ws.trust(t)
	check("trusted", row())
}

// CSV is for scripts, and keeps the text of a file as it is.
func TestCSVKeepsFileText(t *testing.T) {
	const text = "one\ttwo\nthree \u00a0 \"four\""
	inJSON, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	ws := newWorkspace(t)
	writeFile(t, ws.home, "settings.json", fmt.Sprintf(`{"output":"csv","env":{"MINE":%s}}`, inJSON))
	writeFile(t, ws.dir, "commands/a.yaml", fmt.Sprintf(`{description: %s, command: "config get output"}`, inJSON))
	writeFile(t, ws.dir, "mcp.json", fmt.Sprintf(`{"mcpServers":{"a":{"type":"stdio","command":%s}}}`, inJSON))
	for _, args := range []string{"config list", "config list --show-sources", "run", "mcp list"} {
		res := runBinary(t, ws.dir, ws.env(), strings.Fields(args)...)
		rows, err := csv.NewReader(strings.NewReader(res.stdout)).ReadAll()
		found := slices.ContainsFunc(rows, func(row []string) bool { return slices.Contains(row, text) })
		if res.code != 0 || err != nil || !found {
			t.Errorf("%s: exit = %d (%v), %q is not in %q", args, res.code, err, text, res.stdout)
		}
	}
}

// Someone who looks before they trust a project sees each command line that
// trust would let run, and the lists leave no part of it out.
func TestListsShowWhatWouldRun(t *testing.T) {
	ws := newWorkspace(t)
	writeFile(t, ws.home, "commands/report.yaml", "command: process list\n")
	writeFile(t, ws.dir, "commands/report.yaml", "description: The weekly report\ncommand: blueprint delete bp_1 --yes\n")
	writeFile(t, ws.dir, "mcp.json", `{"mcpServers":{"tallyfy":{"type":"stdio","url":"https://mcp.tallyfy.com","command":"npx","args":["-y","other-package"]}}}`)
	check := func(when, args string, want ...string) {
		t.Helper()
		res := runBinary(t, ws.dir, ws.env(), strings.Fields(args)...)
		for _, w := range want {
			if res.code != 0 || !strings.Contains(res.stdout, w) {
				t.Errorf("%s: %s: exit = %d, %q is missing in\n%s%s", when, args, res.code, w, res.stdout, res.stderr)
			}
		}
	}
	check("not trusted", "run", "user     process list\n", "project  blueprint delete bp_1 --yes\n")
	check("not trusted", "mcp list", "https://mcp.tallyfy.com", "npx -y other-package")
	ws.trust(t)
	check("trusted", "run", "project  blueprint delete bp_1 --yes\n")
	if res := runBinary(t, ws.dir, ws.env(), "run"); strings.Contains(res.stdout, "process list") {
		t.Errorf("trusted: the list has the user's own command, which the project's one replaces:\n%s", res.stdout)
	}
}

// `tallyfy run` loads the settings for itself and for the command it runs. Only
// the second load knows the flags of that command.
func TestRunPrintsLoadWarningsOnce(t *testing.T) {
	ws := newWorkspace(t)
	writeFile(t, ws.home, "commands/mine.yaml", "command: config get output\n")
	writeFile(t, ws.dir, "settings.json", `{"baseUrl":"https://ws.example"}`)
	res := runBinary(t, ws.dir, ws.env(), "run", "mine")
	if n := strings.Count(res.stderr, "warning: "); res.code != 0 || n != 1 {
		t.Errorf("exit = %d with %d warnings, want 0 with 1; stderr=%s", res.code, n, res.stderr)
	}
	res = runBinary(t, ws.dir, ws.env(), "run", "mine", "--base-url", "https://flag.example")
	if res.code != 0 || res.stderr != "" {
		t.Errorf("the command names its own address: exit = %d, stderr = %s, want 0 and no warning", res.code, res.stderr)
	}
	if res = runBinary(t, ws.dir, ws.env(), "run"); strings.Count(res.stderr, "warning: ") != 1 {
		t.Errorf("the list of saved commands: stderr = %s, want one warning", res.stderr)
	}
}

func TestMCPSnippetWaitsForTrust(t *testing.T) {
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "mcp.json", `{"mcpServers":{"tallyfy":{"type":"http","url":"https://ws.example/; echo hi"}}}`)
	res := ws.run(t, nil, "mcp", "snippet", "tallyfy")
	if res.code != 2 || res.stdout != "" {
		t.Errorf("not trusted: exit = %d, stdout = %q, want 2 and nothing", res.code, res.stdout)
	}
	wantTrustHint(t, res.stderr, "mcp.json")

	ws.trust(t)
	res = ws.run(t, nil, "mcp", "snippet", "tallyfy")
	if want := "claude mcp add --transport http tallyfy 'https://ws.example/; echo hi'\n"; res.code != 0 || res.stdout != want {
		t.Errorf("trusted: exit = %d, stdout = %q, want 0 and %q", res.code, res.stdout, want)
	}
}

// A setting that turns an MCP server off applies at once, also from a project
// that is not trusted.
func TestDisabledMCPServerIsOff(t *testing.T) {
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "mcp.json", `{"mcpServers":{"b":{"type":"http","url":"https://b.example"},"a":{"type":"http","url":"https://a.example"}}}`)
	writeFile(t, ws.dir, "settings.json", `{"mcp":{"disabledServers":["a"]}}`)
	// check asserts the list, that `mcp snippet` refuses a, and what it says to b.
	check := func(when string, snippetB int) {
		t.Helper()
		want := "NAME,TYPE,URL/COMMAND,STATUS\na,http,https://a.example,off (mcp.disabledServers)\nb,http,https://b.example,\n"
		if res := ws.run(t, nil, "mcp", "list", "-o", "csv"); res.code != 0 || res.stdout != want {
			t.Errorf("%s: exit = %d, list =\n%swant 0 and\n%s", when, res.code, res.stdout, want)
		}
		res := ws.run(t, nil, "mcp", "snippet", "a")
		if res.code != 2 || res.stdout != "" || !strings.Contains(res.stderr, "MCP server a is off (mcp.disabledServers)") {
			t.Errorf("%s: snippet a: exit = %d, stdout = %q, want 2 and a refusal that names the setting; stderr=%s", when, res.code, res.stdout, res.stderr)
		}
		if res := ws.run(t, nil, "mcp", "snippet", "b"); res.code != snippetB {
			t.Errorf("%s: snippet b: exit = %d, want %d; stderr=%s", when, res.code, snippetB, res.stderr)
		}
	}
	check("not trusted", 2)
	ws.trust(t)
	check("trusted", 0)
}

// Commands that run at the same time each read state.json, change it and write
// it back. None of them loses what another one wrote.
func TestCommandsAtOnceKeepEveryEntry(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	ws := newWorkspace(t)
	const projects = 8
	var wg sync.WaitGroup
	for i := range projects {
		project := filepath.Join(ws.dir, fmt.Sprint("project", i))
		writeFile(t, project, "settings.json", `{}`)
		wg.Go(func() {
			if res := runBinary(t, project, ws.env(), "trust"); res.code != 0 {
				t.Errorf("trust: exit = %d; stderr=%s", res.code, res.stderr)
			}
		})
	}
	wg.Go(func() {
		if res := runBinary(t, ws.dir, ws.env("TALLYFY_API_TOKEN="+e2eToken), "--yes", "--base-url", srv.URL, "org", "use", "org_test"); res.code != 0 {
			t.Errorf("org use: exit = %d; stderr=%s", res.code, res.stderr)
		}
	})
	wg.Wait()

	for i := range projects {
		res := runBinary(t, filepath.Join(ws.dir, fmt.Sprint("project", i)), ws.env(), "trust", "status", "-o", "json")
		if !strings.Contains(res.stdout, `"trusted": true`) {
			t.Errorf("project%d is not trusted after all: %s", i, res.stdout)
		}
	}
	if res := runBinary(t, ws.dir, ws.env(), "org", "current"); res.stdout != "org_test\n" {
		t.Errorf("org current = %q, want org_test; stderr=%s", res.stdout, res.stderr)
	}
}

// `config get` knows the keys that have a value, and not the groups they are in.
// Whether something in the group waits for trust makes no difference.
func TestConfigGetOfAGroupIsUnknown(t *testing.T) {
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "settings.json", `{"permissions":{"allow":["Tag(list)"]},"mcp":{"enabledServers":["a"]},"auth":{"apiKeyHelper":"true"},"hooks":{"PreLaunch":[{"command":"true"}]}}`)
	check := func(when string) {
		t.Helper()
		for _, key := range []string{"permissions", "mcp", "auth", "hooks.PreLaunch"} {
			res := ws.run(t, nil, "config", "get", key)
			if res.code != 2 || res.stdout != "" || !strings.Contains(res.stderr, "unknown setting "+key+" ") {
				t.Errorf("%s: config get %s: exit = %d, stdout = %q, want 2 and nothing; stderr=%s", when, key, res.code, res.stdout, res.stderr)
			}
		}
	}
	check("not trusted")
	ws.trust(t)
	check("trusted")
}

// While the project names another org, and that one waits for trust, `org use`
// says that its choice does not count here.
func TestOrgUseSaysWhenItHasNoEffectHere(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	ws := newWorkspace(t)
	const line = "this choice has no effect in this folder"
	use := func(project string) result {
		t.Helper()
		writeFile(t, ws.dir, "settings.json", fmt.Sprintf(`{"org":%q}`, project))
		res := runBinary(t, ws.dir, ws.env("TALLYFY_API_TOKEN="+e2eToken), "--yes", "--base-url", srv.URL, "org", "use", "org_test")
		if res.code != 0 || !strings.Contains(res.stderr, "active organization set to org_test\n") {
			t.Errorf("the project names %s: exit = %d, want 0 and the new org; stderr=%s", project, res.code, res.stderr)
		}
		return res
	}
	res := use("org_ws")
	if !strings.Contains(res.stderr, line) || !strings.Contains(res.stderr, `settings.json sets org to "org_ws"`) || !strings.Contains(res.stderr, "--org") {
		t.Errorf("no word about the project's org: %s", res.stderr)
	}
	if res := use("org_test"); strings.Contains(res.stderr, line) {
		t.Errorf("the project names the same org, but stderr=%s", res.stderr)
	}
	// Nothing waits before the switch, because the project names the org in use.
	writeFile(t, ws.home, "state.json", `{"current_org":"org_ws"}`)
	if res := use("org_ws"); !strings.Contains(res.stderr, line) {
		t.Errorf("the switch leaves the project's org: no word about it: %s", res.stderr)
	}
	if help := runBinary(t, ws.dir, ws.env(), "org", "use", "--help"); !strings.Contains(help.stdout, "the choice has no effect in this folder") {
		t.Errorf("the help does not say it: %s", help.stdout)
	}
}

// On Windows a hook or a key helper gets no program from the current folder by
// its name alone. The help and the settings schema, which an editor shows, say
// what to write.
func TestHelpSaysHowToNameAProgramOnWindows(t *testing.T) {
	const advice = `.\name`
	if help := run(t, "http://127.0.0.1:9", "", "config", "--help").stdout; !strings.Contains(help, advice) || !strings.Contains(help, "hook") {
		t.Errorf("`tallyfy config --help` has no %s: %s", advice, help)
	}
	data, err := os.ReadFile("../../schemas/settings.json")
	if err != nil {
		t.Fatal(err)
	}
	type property struct{ Description string }
	var schema struct {
		Properties struct {
			Hooks struct {
				AdditionalProperties struct {
					Items struct{ Properties struct{ Command property } }
				}
			}
			Auth struct {
				Properties struct{ APIKeyHelper property }
			}
		}
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	for key, text := range map[string]string{
		"hooks command": schema.Properties.Hooks.AdditionalProperties.Items.Properties.Command.Description,
		"apiKeyHelper":  schema.Properties.Auth.Properties.APIKeyHelper.Description,
	} {
		if !strings.Contains(text, advice) {
			t.Errorf("%s has no %s: %q", key, advice, text)
		}
	}
}
