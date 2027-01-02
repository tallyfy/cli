package e2e

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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
// too, and a PreDelete hook that fails stops it.
func TestEveryDeleteRunsTheDeleteHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hooks are sh commands")
	}
	rs := newRequests(t)
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "settings.json", `{}`)
	hooks := func(pre string) {
		writeFile(t, ws.home, "settings.json", fmt.Sprintf(`{"hooks":{"PreDelete":[{"command":%q}],"PostDelete":[{"command":%q}]}}`,
			pre, "echo post >> '"+ws.log+"'"))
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
		{"api POST organizations/org_test/tags/tag_1 --input " + body, "api", "POST organizations/org_test/tags/tag_1"},
	} {
		hooks("cat >> '" + ws.log + "'")
		res := run(tc.args)
		log := ws.takeLog(t)
		wanted := fmt.Sprintf(`"event":"PreDelete","resource":%q,"id":%q,"org":"org_test"`, tc.resource, tc.id)
		if res.code != 0 || !strings.Contains(log, wanted) || !strings.HasSuffix(log, "post\n") || len(rs.take()) != 1 {
			t.Errorf("%s: exit = %d, hooks = %q, want 0, %s and post; stderr=%s", tc.args, res.code, log, wanted, res.stderr)
		}
		hooks("echo no >&2; exit 1")
		res = run(tc.args)
		if seen := rs.take(); res.code != 8 || len(seen) != 0 || ws.takeLog(t) != "" {
			t.Errorf("%s with a hook that fails: exit = %d, requests = %q, want 8 and none; stderr=%s", tc.args, res.code, seen, res.stderr)
		}
		if res = run("--dry-run " + tc.args); res.code != 0 || len(rs.take()) != 0 {
			t.Errorf("%s as a dry run: exit = %d, want 0, no hook and no request; stderr=%s", tc.args, res.code, res.stderr)
		}
	}
	for _, args := range []string{"api GET organizations/org_test/tags", "api POST organizations/org_test/tags"} {
		if res := run(args); res.code != 0 || ws.takeLog(t) != "" {
			t.Errorf("%s: exit = %d, want 0 and no delete hook; stderr=%s", args, res.code, res.stderr)
		}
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
