package e2e

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

// requests is a server that answers every request, and keeps what it got.
type requests struct {
	url  string
	mu   sync.Mutex
	seen []string // "METHOD /path", with the query when there is one
	keys []string // the token of each
}

func newRequests(t *testing.T) *requests {
	t.Helper()
	rs := &requests{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rs.mu.Lock()
		defer rs.mu.Unlock()
		rs.seen = append(rs.seen, r.Method+" "+r.URL.RequestURI())
		rs.keys = append(rs.keys, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/tags") {
			writeJSON(w, 200, `{"data":[]}`)
			return
		}
		writeJSON(w, 200, `{"data":{"id":"x_1","title":"x"}}`)
	}))
	t.Cleanup(srv.Close)
	rs.url = srv.URL
	return rs
}

// take returns the requests since the last call.
func (rs *requests) take() []string {
	seen, _ := rs.takeKeys()
	return seen
}

// takeKeys is take with the token of each request.
func (rs *requests) takeKeys() (seen, keys []string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	seen, keys = rs.seen, rs.keys
	rs.seen, rs.keys = nil, nil
	return seen, keys
}

// Every command that deletes runs the delete hooks, a delete through `tallyfy api`
// too, and a PreDelete hook that fails stops it. The matcher *(delete) covers each of
// them, whatever the verb of the command's permission rule is, and so does a deny rule
// *(delete).
func TestEveryDeleteRunsTheDeleteHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hooks are sh commands")
	}
	rs := newRequests(t)
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "settings.json", `{}`)
	hooks := func(matcher, pre string) {
		writeFile(t, ws.home, "settings.json", fmt.Sprintf(`{"hooks":{"PreDelete":[{"matcher":%q,"command":%q}],"PostDelete":[{"matcher":%q,"command":%q}]}}`,
			matcher, pre, matcher, "echo post >> '"+ws.log+"'"))
	}
	body := filepath.Join(t.TempDir(), "body.json")
	if err := os.WriteFile(body, []byte(`{"_method":"DELETE"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args string) result {
		t.Helper()
		return ws.run(t, []string{"TALLYFY_API_TOKEN=" + e2eToken, "TALLYFY_BASE_URL=" + rs.url}, strings.Fields(args)...)
	}
	for _, tc := range []struct{ args, resource, id string }{
		{"blueprint delete bp_1", "blueprint", "bp_1"},
		{"blueprint automation delete bp_1 aa_1", "automation", "aa_1"},
		{"tag delete tag_1", "tag", "tag_1"},
		{"folder delete f_1", "folder", "f_1"},
		{"group delete g_1", "group", "g_1"},
		{"api DELETE organizations/org_test/tags/tag_1", "api", "DELETE organizations/org_test/tags/tag_1"},
		{"api POST organizations/org_test/tags/tag_1 --query _method=DELETE", "api", "POST organizations/org_test/tags/tag_1"},
		{"api POST organizations/org_test/tags/tag_1 --query _Method=DELETE", "api", "POST organizations/org_test/tags/tag_1"},
		{"api POST organizations/org_test/tags/tag_1 --input " + body, "api", "POST organizations/org_test/tags/tag_1"},
	} {
		for _, matcher := range []string{"", "*(delete)"} {
			hooks(matcher, "cat >> '"+ws.log+"'")
			res := run(tc.args)
			log := ws.takeLog(t)
			wanted := fmt.Sprintf(`"event":"PreDelete","resource":%q,"id":%q,"org":"org_test"`, tc.resource, tc.id)
			if res.code != 0 || !strings.Contains(log, wanted) || !strings.HasSuffix(log, "post\n") || len(rs.take()) != 1 {
				t.Errorf("%s, matcher %q: exit = %d, hooks = %q, want 0, %s and post; stderr=%s", tc.args, matcher, res.code, log, wanted, res.stderr)
			}
			hooks(matcher, "echo no >&2; exit 1")
			res = run(tc.args)
			if seen := rs.take(); res.code != 8 || len(seen) != 0 || ws.takeLog(t) != "" {
				t.Errorf("%s with a hook that fails, matcher %q: exit = %d, requests = %q, want 8 and none; stderr=%s", tc.args, matcher, res.code, seen, res.stderr)
			}
			if res = run("--dry-run " + tc.args); res.code != 0 || len(rs.take()) != 0 {
				t.Errorf("%s as a dry run: exit = %d, want 0, no hook and no request; stderr=%s", tc.args, res.code, res.stderr)
			}
		}
		writeFile(t, ws.home, "settings.json", `{"permissions":{"deny":["*(delete)"]}}`)
		if res := run(tc.args); res.code != 4 || len(rs.take()) != 0 {
			t.Errorf("%s with the deny rule *(delete): exit = %d, want 4 and no request; stderr=%s", tc.args, res.code, res.stderr)
		}
	}
	for _, tc := range []struct {
		matcher, args string
		runs          bool
	}{
		{"Blueprint(automation)", "blueprint automation delete bp_1 aa_1", true},
		{"Blueprint(delete)", "blueprint automation delete bp_1 aa_1", false},
		{"Api(request)", "api DELETE organizations/org_test/tags/tag_1", true},
		{"Tag(delete)", "blueprint delete bp_1", false},
	} {
		hooks(tc.matcher, "echo pre >> '"+ws.log+"'")
		res := run(tc.args)
		if log := ws.takeLog(t); res.code != 0 || (log == "pre\npost\n") != tc.runs || !tc.runs && log != "" {
			t.Errorf("%s, matcher %s: exit = %d, hooks = %q, want 0 and runs = %t; stderr=%s", tc.args, tc.matcher, res.code, log, tc.runs, res.stderr)
		}
		rs.take()
	}
	hooks("*(delete)", "echo pre >> '"+ws.log+"'")
	for _, args := range []string{"api GET organizations/org_test/tags", "api POST organizations/org_test/tags"} {
		if res := run(args); res.code != 0 || ws.takeLog(t) != "" {
			t.Errorf("%s: exit = %d, want 0 and no delete hook; stderr=%s", args, res.code, res.stderr)
		}
	}
}

// A request that the command cannot read in full is refused when a rule or a delete
// hook is for what it holds, and it goes out when none is.
func TestAPIRequestThatCannotBeRead(t *testing.T) {
	rs := newRequests(t)
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "settings.json", `{}`)
	var requests []string
	for name, text := range map[string]string{"text": "_method=DELETE", "part": `{"title":"x"`, "twice": `{"_METHOD":"DELETE","_method":"PUT"}`} {
		file := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, "organizations/org_test/tags --input "+file)
	}
	requests = append(requests, "organizations/org_test/tags?a=1;b=2", "organizations/org_test/tags?a=%zz")
	for settings, code := range map[string]int{
		`{}`:                                     0,
		`{"permissions":{"deny":["*(delete)"]}}`: 4,
		`{"permissions":{"ask":["*(delete)"]}}`:  4,
		`{"hooks":{"PreDelete":[{"matcher":"*","command":"echo no"}]}}`: 4,
	} {
		writeFile(t, ws.home, "settings.json", settings)
		for _, request := range requests {
			res := ws.run(t, []string{"TALLYFY_API_TOKEN=" + e2eToken, "TALLYFY_BASE_URL=" + rs.url}, strings.Fields("api POST "+request)...)
			sent := len(rs.take())
			if res.code != code || (sent == 1) != (code == 0) || code != 0 && !strings.Contains(res.stderr, "cannot be read in full") {
				t.Errorf("%s with %s: exit = %d, requests = %d, want %d; stderr=%s", request, settings, res.code, sent, code, res.stderr)
			}
		}
	}
}

// --query adds to the query that a path has of its own. A # would cut the address off.
func TestAPIQueryInThePath(t *testing.T) {
	rs := newRequests(t)
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "settings.json", `{}`)
	env := []string{"TALLYFY_API_TOKEN=" + e2eToken, "TALLYFY_BASE_URL=" + rs.url}
	res := ws.run(t, env, "api", "GET", "me?with=groups", "--query", "page=2")
	if seen := rs.take(); res.code != 0 || !slices.Equal(seen, []string{"GET /me?with=groups&page=2"}) {
		t.Errorf("exit = %d, sent %q; stderr=%s", res.code, seen, res.stderr)
	}
	res = ws.run(t, env, "api", "GET", "me#top", "--query", "page=2")
	if seen := rs.take(); res.code != 2 || len(seen) != 0 || !strings.Contains(res.stderr, "%23") {
		t.Errorf("with a #: exit = %d, sent %q, want 2 and none; stderr=%s", res.code, seen, res.stderr)
	}
}

// A rule for one org covers a raw request to that org, whichever org is active.
func TestAPIRuleCountsTheOrgOfThePath(t *testing.T) {
	rs := newRequests(t)
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "settings.json", `{}`)
	writeFile(t, ws.home, "settings.json", `{"permissions":{"deny":["Api(request)@org_prod"]}}`)
	env := []string{"TALLYFY_API_TOKEN=" + e2eToken, "TALLYFY_BASE_URL=" + rs.url}
	for path, code := range map[string]int{"organizations/org_prod/tags": 4, "organizations/org_test/tags": 0, "me": 0} {
		if res := ws.run(t, env, "api", "GET", path); res.code != code {
			t.Errorf("%s: exit = %d, want %d; stderr=%s", path, res.code, code, res.stderr)
		}
	}
}
