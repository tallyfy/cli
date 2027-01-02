// Package e2e compiles the real tallyfy binary and exercises it end to end
// against an httptest mock API. The mock asserts the three mandatory headers
// (Authorization, Accept, X-Tallyfy-Client) on every request, so these tests
// prove the client contract as well as command wiring and the exit-code map.
package e2e

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/tallyfy/cli/internal/mcpconfig"
)

// binPath is the compiled test binary, built once in TestMain.
var binPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tallyfy-e2e")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	binPath = filepath.Join(dir, "tallyfy")
	// Build from the repo root (two levels up from test/e2e).
	build := exec.Command("go", "build", "-o", binPath, "./cmd/tallyfy")
	build.Dir = "../.."
	build.Env = os.Environ()
	if out, berr := build.CombinedOutput(); berr != nil {
		panic("build failed: " + berr.Error() + "\n" + string(out))
	}
	os.Exit(m.Run())
}

// --- mock API ---------------------------------------------------------------

const e2eToken = "e2e-token"

type mockAPI struct {
	mu                sync.Mutex
	sawGoodHeaders    bool
	runPosts          int
	deletes           int
	completePosts     int      // POSTs to /runs/{run}/completed-tasks
	taskReads         int      // GETs of run_1's task list or of task_1
	koFetches         int      // GETs of bp_1 (the kick-off field lookup)
	lastRunBody       string   // most recent POST /runs request body
	runBodies         []string // every POST /runs request body, in order
	lastChecklistBody string   // most recent POST /checklists request body
}

func newMockAPI() (*mockAPI, *httptest.Server) {
	api := &mockAPI{}
	srv := httptest.NewServer(http.HandlerFunc(api.handle))
	return api, srv
}

func (a *mockAPI) handle(w http.ResponseWriter, r *http.Request) {
	// Enforce the three mandatory headers on EVERY request.
	if r.Header.Get("Accept") != "application/json" ||
		r.Header.Get("X-Tallyfy-Client") != "APIClient" ||
		!strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		writeJSON(w, 401, `{"error":true,"message":"missing required headers"}`)
		return
	}
	// Enforce the token value (wrong token -> 401 -> exit 3).
	if r.Header.Get("Authorization") != "Bearer "+e2eToken {
		writeJSON(w, 401, `{"error":true,"message":"invalid token"}`)
		return
	}
	a.mu.Lock()
	a.sawGoodHeaders = true
	a.mu.Unlock()

	path := r.URL.Path
	switch {
	case r.Method == "GET" && path == "/me":
		writeJSON(w, 200, `{"data":{"id":123,"email":"e2e@example.com","first_name":"E","last_name":"2E"}}`)
	case r.Method == "GET" && path == "/me/organizations":
		writeJSON(w, 200, `{"data":[{"id":"org_test","name":"E2E Org","created_at":"2026-01-01"}]}`)
	case r.Method == "GET" && path == "/organizations/org_test/checklists":
		writeJSON(w, 200, `{"data":[{"id":"bp_1","title":"Onboarding","status":"published"},{"id":"bp_2","title":"Offboarding","status":"draft"}],"meta":{"pagination":{"total":2,"count":2,"per_page":20,"current_page":1,"total_pages":1}}}`)
	case r.Method == "GET" && path == "/organizations/org_test/checklists/bp_404":
		writeJSON(w, 404, `{"error":true,"message":"blueprint not found"}`)
	case r.Method == "GET" && path == "/organizations/org_test/checklists/bp_1":
		// "prerun" carries the kick-off fields, keyed by timeline_id, exactly
		// as the live API emits them (option ids are numbers).
		a.mu.Lock()
		a.koFetches++
		a.mu.Unlock()
		writeJSON(w, 200, `{"data":{"id":"bp_1","title":"Onboarding","status":"published","prerun":[`+
			`{"id":"tl_dept","alias":"dept-1","label":"Department","field_type":"text","options":[]},`+
			`{"id":"tl_prio","alias":"priority-1","label":"Priority","field_type":"dropdown","options":[{"id":1,"text":"High","value":null},{"id":2,"text":"Normal","value":null}]},`+
			`{"id":"tl_doc","alias":"contract-1","label":"Contract","field_type":"file","options":[]},`+
			`{"id":"tl_kit","alias":"kit-1","label":"Kit","field_type":"table","options":[],`+
			`"columns":[{"id":1,"label":"Item"},{"id":2,"label":"Qty"}]}`+
			`]}}`)
	case r.Method == "POST" && path == "/organizations/org_test/checklists":
		// The real API requires a "type" field on create; mirror that so the
		// suite catches a regression if the create body drops it.
		body := readBody(r)
		a.mu.Lock()
		a.lastChecklistBody = body
		a.mu.Unlock()
		if !strings.Contains(body, `"type"`) {
			writeJSON(w, 422, `{"error":true,"message":"The type field is required."}`)
			return
		}
		writeJSON(w, 201, `{"data":{"id":"bp_new","title":"Created","status":"draft"}}`)
	case r.Method == "DELETE" && strings.HasPrefix(path, "/organizations/org_test/checklists/"):
		a.mu.Lock()
		a.deletes++
		a.mu.Unlock()
		w.WriteHeader(204)
	case r.Method == "POST" && path == "/organizations/org_test/runs":
		body := readBody(r)
		a.mu.Lock()
		a.runPosts++
		a.lastRunBody = body
		a.runBodies = append(a.runBodies, body)
		a.mu.Unlock()
		// Rows whose name contains "fail" get a 422 (drives the bulk-partial test).
		if strings.Contains(strings.ToLower(body), "fail") {
			writeJSON(w, 422, `{"error":true,"message":"validation failed"}`)
			return
		}
		writeJSON(w, 201, `{"data":{"id":"run_9","name":"launched","status":"active"}}`)
	case r.Method == "GET" && path == "/organizations/org_test/runs/run_1/tasks":
		a.mu.Lock()
		a.taskReads++
		a.mu.Unlock()
		writeJSON(w, 200, `{"data":[{"id":"task_1","title":"Approve","status":"active"},{"id":"task_2","title":"Sign","status":"completed"}]}`)
	case r.Method == "GET" && path == "/organizations/org_test/runs/run_1/tasks/task_1":
		a.mu.Lock()
		a.taskReads++
		a.mu.Unlock()
		writeJSON(w, 200, `{"data":{"id":"task_1","title":"Approve","status":"active"}}`)
	case r.Method == "POST" && path == "/organizations/org_test/runs/run_1/completed-tasks":
		a.mu.Lock()
		a.completePosts++
		a.mu.Unlock()
		writeJSON(w, 200, `{"data":{"id":"task_1","title":"Approve","status":"completed"}}`)
	case r.Method == "GET" && path == "/organizations/org_test/folders":
		// Blueprints and processes have folders of their own, and a list holds the
		// folders of one parent.
		kind := map[string]string{"": "blueprints", "run": "processes"}[r.FormValue("folder_type")]
		writeJSON(w, 200, fmt.Sprintf(`{"data":[{"id":"folder_1","name":"%s in %s"}]}`, kind, cmp.Or(r.FormValue("parent_id"), "no folder")))
	case r.Method == "POST" && path == "/organizations/org_test/tags":
		writeJSON(w, 422, `{"error":true,"message":"title already taken"}`)
	default:
		writeJSON(w, 404, `{"error":true,"message":"no mock route: `+r.Method+" "+path+`"}`)
	}
}

func writeJSON(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(body))
}

func readBody(r *http.Request) string {
	if r.Body == nil {
		return ""
	}
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

// --- run helper -------------------------------------------------------------

type result struct {
	stdout string
	stderr string
	code   int
}

// run executes the compiled binary against baseURL with the standard test
// credentials, plus any extra args. token overrides the api-key when non-empty.
func run(t *testing.T, baseURL, token string, args ...string) result {
	t.Helper()
	if token == "" {
		token = e2eToken
	}
	full := append([]string{
		"--base-url", baseURL,
		"--api-key", token,
		"--org", "org_test",
		"--no-input",
	}, args...)
	return runBinary(t, "", []string{
		"TALLYFY_API_TOKEN=", // force the flag path, not a stray env token
	}, full...)
}

// runBinary starts the binary in dir with exactly these args. An empty dir
// keeps the test's own working directory. env is added to the test's own
// environment and wins over it.
func runBinary(t *testing.T, dir string, env []string, args ...string) result {
	t.Helper()
	return runProgram(t, binPath, dir, env, args...)
}

func runProgram(t *testing.T, bin, dir string, env []string, args ...string) result {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "TALLYFY_NO_UPDATE_CHECK=1"), env...)
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("failed to run binary: %v", err)
		}
	}
	return result{stdout: out.String(), stderr: errb.String(), code: code}
}

// --- tests ------------------------------------------------------------------

func TestHeadersEnforcedAndWhoami(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()

	res := run(t, srv.URL, "", "whoami")
	if res.code != 0 {
		t.Fatalf("whoami exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	if !strings.Contains(res.stdout, "e2e@example.com") {
		t.Errorf("whoami stdout missing email: %q", res.stdout)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if !api.sawGoodHeaders {
		t.Error("mock never saw a request with all three mandatory headers")
	}
}

func TestBlueprintListTable(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	res := run(t, srv.URL, "", "blueprint", "list")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	for _, want := range []string{"bp_1", "Onboarding", "bp_2", "Offboarding"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("table output missing %q; got:\n%s", want, res.stdout)
		}
	}
}

func TestBlueprintListJSON(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	res := run(t, srv.URL, "", "blueprint", "list", "-o", "json")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	var parsed any
	if err := json.Unmarshal([]byte(res.stdout), &parsed); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, res.stdout)
	}
}

func TestExitNotFound(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	res := run(t, srv.URL, "", "blueprint", "get", "bp_404")
	if res.code != 5 {
		t.Fatalf("exit = %d, want 5 (not found); stderr=%s", res.code, res.stderr)
	}
}

// TestBlueprintCreateSendsType guards the fix for the real-API requirement that
// a checklist create include a "type" field (found by the live staging suite).
func TestBlueprintCreateSendsType(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()
	res := run(t, srv.URL, "", "--yes", "blueprint", "create", "--title", "Q3 rollout")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	api.mu.Lock()
	body := api.lastChecklistBody
	api.mu.Unlock()
	if !strings.Contains(body, `"type"`) {
		t.Errorf("create body did not include a type field: %s", body)
	}
	if !strings.Contains(body, `"procedure"`) {
		t.Errorf("create body did not default type to procedure: %s", body)
	}
}

func TestExitValidation(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	// create is a mutation: under the default "ask" mode a non-interactive run
	// needs --yes to reach the API (where the mock returns 422 -> exit 7).
	res := run(t, srv.URL, "", "--yes", "tag", "create", "--title", "dupe")
	if res.code != 7 {
		t.Fatalf("exit = %d, want 7 (validation); stderr=%s", res.code, res.stderr)
	}
}

func TestExitAuth(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	res := run(t, srv.URL, "wrong-token", "whoami")
	if res.code != 3 {
		t.Fatalf("exit = %d, want 3 (auth); stderr=%s", res.code, res.stderr)
	}
}

func TestDryRunMakesNoMutation(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()
	res := run(t, srv.URL, "", "process", "launch", "--blueprint", "bp_1", "--name", "Preview", "--dry-run")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	if !strings.Contains(res.stdout, "[dry-run]") {
		t.Errorf("dry-run output missing [dry-run] marker: %q", res.stdout)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.runPosts != 0 {
		t.Errorf("dry-run made %d POST(s) to /runs, want 0", api.runPosts)
	}
}

func TestPermissionDenyWinsOverYes(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()
	// A deny rule must block even with --yes, and must not reach the API.
	res := run(t, srv.URL, "",
		"--settings", `{"permissions":{"deny":["Blueprint(delete)"]}}`,
		"--yes", "blueprint", "delete", "bp_1")
	if res.code != 4 {
		t.Fatalf("exit = %d, want 4 (permission); stderr=%s", res.code, res.stderr)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.deletes != 0 {
		t.Errorf("denied delete still hit the API %d time(s)", api.deletes)
	}
}

// Reads are guarded too, each under its own verb. Denying a command's own
// verb refuses it before any request reaches the API. Denying only the other
// verb leaves it working, and that request is counted, which shows the
// zero-reads check on the denied run can fail. A command checked under the
// wrong verb fails here too.
func TestPermissionDenyBlocksTaskReads(t *testing.T) {
	for _, tc := range []struct {
		name, verb, otherVerb string
		args                  []string
	}{
		{name: "task list", verb: "list", otherVerb: "get", args: []string{"task", "list", "--process", "run_1"}},
		{name: "task get", verb: "get", otherVerb: "list", args: []string{"task", "get", "task_1", "--process", "run_1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			own, ownReads := runTaskReadWithDeny(t, "Task("+tc.verb+")", tc.args)
			if own.code != 4 {
				t.Errorf("deny Task(%s): exit = %d, want 4 (permission); stderr=%s", tc.verb, own.code, own.stderr)
			}
			if ownReads != 0 {
				t.Errorf("deny Task(%s): the API still served %d task read(s)", tc.verb, ownReads)
			}

			other, otherReads := runTaskReadWithDeny(t, "Task("+tc.otherVerb+")", tc.args)
			if other.code != 0 || otherReads == 0 || !strings.Contains(other.stdout, "task_1") {
				t.Errorf("deny only Task(%s): exit = %d, reads = %d, want 0 and at least 1 with task_1 printed; stderr=%s",
					tc.otherVerb, other.code, otherReads, other.stderr)
			}
		})
	}
}

// runTaskReadWithDeny runs args against a fresh mock API with one deny rule,
// and returns the result and how many task reads reached the mock.
func runTaskReadWithDeny(t *testing.T, rule string, args []string) (result, int) {
	t.Helper()
	api, srv := newMockAPI()
	t.Cleanup(srv.Close)
	settings := `{"permissions":{"deny":["` + rule + `"]}}`
	res := run(t, srv.URL, "", append([]string{"--settings", settings}, args...)...)
	api.mu.Lock()
	defer api.mu.Unlock()
	return res, api.taskReads
}

func TestBulkPartialExit9(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()

	csv := "name\nGood One\nfail row\nGood Two\n"
	csvPath := filepath.Join(t.TempDir(), "hires.csv")
	if err := os.WriteFile(csvPath, []byte(csv), 0o600); err != nil {
		t.Fatal(err)
	}
	res := run(t, srv.URL, "",
		"--settings", `{"permissions":{"allow":["Process(launch)"]}}`,
		"process", "launch", "--blueprint", "bp_1", "--from-csv", csvPath)
	if res.code != 9 {
		t.Fatalf("exit = %d, want 9 (bulk partial); stderr=%s\nstdout=%s", res.code, res.stderr, res.stdout)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.runPosts != 3 {
		t.Errorf("bulk launch made %d POSTs, want 3 (one per row)", api.runPosts)
	}
}

// TestBulkLaunchResolvesKickoffFieldsOnce covers the data-loss bug this suite
// exists to prevent: CSV headers naming kick-off fields must reach the API as
// the fields' timeline_ids (api-v2 matches on timeline_id and silently drops
// anything else), typed per field_type, with ONE field lookup for the batch.
// TestLaunchFileFieldSendsObjectList checks the shape that actually goes over
// the wire for a file field, through the compiled binary rather than the
// encoder alone.
//
// A file value sent as the bare URL a user types is not a clean 422: nothing
// validates it (FormValuesValidator has no file arm), so it reaches
// Task::updateCaptureValues, whose `foreach ($payload as $item)` dies with
// "foreach() argument must be of type array|object, string given". That was a
// hard 500 for anyone filling a file kick-off field in v0.1.1.
func TestLaunchFileFieldSendsObjectList(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()

	res := run(t, srv.URL, "",
		"--settings", `{"permissions":{"allow":["Process(launch)"]}}`,
		"process", "launch", "--blueprint", "bp_1", "--name", "Solo",
		"--field", "Contract=https://cdn.example.com/docs/signed.pdf?sig=abc")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s\nstdout=%s", res.code, res.stderr, res.stdout)
	}

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.runBodies) != 1 {
		t.Fatalf("launched %d processes, want 1", len(api.runBodies))
	}
	body := api.runBodies[0]

	// The bare-scalar form is the bug. Assert on it directly so a regression
	// names itself rather than showing up as a 500 in production.
	if strings.Contains(body, `"tl_doc":"`) {
		t.Errorf("file field went out as a bare scalar - this 500s api-v2:\n%s", body)
	}
	want := `"tl_doc":[{"filename":"signed.pdf","source":"url","url":"https://cdn.example.com/docs/signed.pdf?sig=abc"}]`
	if !strings.Contains(body, want) {
		t.Errorf("body missing %s:\n%s", want, body)
	}
}

// A CSV where the table column is sparse must still launch every row. A blank
// cell used to go out as "", and FormValuesValidator's table arm - the only one
// with no empty($values) early-break - answers 422 "Invalid table field", so a
// whole bulk run failed on rows that simply left an optional table blank.
func TestBulkLaunchOmitsBlankTableCells(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()

	csv := "name,Department,Kit\n" +
		"Onboard ACME,Sales,\"[{\"\"Item\"\":\"\"Laptop\"\"},{\"\"Qty\"\":\"\"1\"\"}]\"\n" +
		"Onboard Beta,Ops,\n"
	path := filepath.Join(t.TempDir(), "rows.csv")
	if err := os.WriteFile(path, []byte(csv), 0o600); err != nil {
		t.Fatal(err)
	}

	res := run(t, srv.URL, "",
		"--settings", `{"permissions":{"allow":["Process(launch)"]}}`,
		"process", "launch", "--blueprint", "bp_1", "--from-csv", path)
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s\nstdout=%s", res.code, res.stderr, res.stdout)
	}

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.runBodies) != 2 {
		t.Fatalf("launched %d processes, want 2", len(api.runBodies))
	}
	// Row 1 supplied a real table value: it must survive untouched.
	if !strings.Contains(api.runBodies[0], `"tl_kit":[{"Item":"Laptop"},{"Qty":"1"}]`) {
		t.Errorf("row 1 lost its table value:\n%s", api.runBodies[0])
	}
	// Row 2 left it blank: the key must be absent, NOT sent as "".
	if strings.Contains(api.runBodies[1], `"tl_kit"`) {
		t.Errorf("row 2 still sends the blank table field; api-v2 answers 422 Invalid table field:\n%s", api.runBodies[1])
	}
	// ...and the rest of row 2 must still be there.
	if !strings.Contains(api.runBodies[1], `"tl_dept":"Ops"`) {
		t.Errorf("row 2 lost its other kick-off values:\n%s", api.runBodies[1])
	}
}

func TestBulkLaunchResolvesKickoffFieldsOnce(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()

	// "Department" is a label, "priority-1" is an alias: both must resolve.
	csv := "name,Department,priority-1\nOnboard ACME,Sales,High\nOnboard Beta,Ops,Normal\n"
	csvPath := filepath.Join(t.TempDir(), "hires.csv")
	if err := os.WriteFile(csvPath, []byte(csv), 0o600); err != nil {
		t.Fatal(err)
	}
	res := run(t, srv.URL, "",
		"--settings", `{"permissions":{"allow":["Process(launch)"]}}`,
		"process", "launch", "--blueprint", "bp_1", "--from-csv", csvPath)
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s\nstdout=%s", res.code, res.stderr, res.stdout)
	}

	api.mu.Lock()
	defer api.mu.Unlock()
	if api.koFetches != 1 {
		t.Errorf("kick-off fields fetched %d times, want exactly 1 for the whole CSV", api.koFetches)
	}
	if len(api.runBodies) != 2 {
		t.Fatalf("launched %d processes, want 2", len(api.runBodies))
	}
	// Text goes through as a scalar; a dropdown must become {id, text}.
	for _, want := range []string{`"tl_dept":"Sales"`, `"tl_prio":{"id":1,"text":"High"}`} {
		if !strings.Contains(api.runBodies[0], want) {
			t.Errorf("row 1 body missing %s:\n%s", want, api.runBodies[0])
		}
	}
	if !strings.Contains(api.runBodies[1], `"tl_prio":{"id":2,"text":"Normal"}`) {
		t.Errorf("row 2 body missing the Normal dropdown value:\n%s", api.runBodies[1])
	}
	// The header names must never survive into the payload.
	for _, leaked := range []string{"Department", "priority-1"} {
		if strings.Contains(api.runBodies[0], `"`+leaked+`":`) {
			t.Errorf("payload is keyed by %q instead of the field's timeline_id:\n%s", leaked, api.runBodies[0])
		}
	}
}

// TestBulkLaunchUnknownFieldFailsBeforeLaunching proves the silent drop is
// gone: a header that names no kick-off field stops the batch up front.
func TestBulkLaunchUnknownFieldFailsBeforeLaunching(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()

	csv := "name,customer_email\nOnboard ACME,contact@acme.example\n"
	csvPath := filepath.Join(t.TempDir(), "hires.csv")
	if err := os.WriteFile(csvPath, []byte(csv), 0o600); err != nil {
		t.Fatal(err)
	}
	res := run(t, srv.URL, "",
		"--settings", `{"permissions":{"allow":["Process(launch)"]}}`,
		"process", "launch", "--blueprint", "bp_1", "--from-csv", csvPath)
	if res.code != 2 {
		t.Fatalf("exit = %d, want 2 (usage); stderr=%s", res.code, res.stderr)
	}
	// The message must name the bad header AND list what does exist.
	for _, want := range []string{`unknown kick-off field "customer_email"`, "Department", "Priority", "id=tl_prio"} {
		if !strings.Contains(res.stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, res.stderr)
		}
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.runPosts != 0 {
		t.Errorf("%d process(es) launched despite an unresolvable header; want 0", api.runPosts)
	}
}

// TestLaunchRejectsInvalidDropdownValue keeps the option check honest: a value
// that is not one of the field's options must be refused with the valid set.
func TestLaunchRejectsInvalidDropdownValue(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()

	res := run(t, srv.URL, "", "--yes",
		"process", "launch", "--blueprint", "bp_1", "--name", "Solo",
		"--field", "Priority=Urgent")
	if res.code != 2 {
		t.Fatalf("exit = %d, want 2 (usage); stderr=%s", res.code, res.stderr)
	}
	if !strings.Contains(res.stderr, `choose one of "High", "Normal"`) {
		t.Errorf("stderr should list the valid options:\n%s", res.stderr)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.runPosts != 0 {
		t.Errorf("%d process(es) launched despite an invalid option; want 0", api.runPosts)
	}
}

// TestLaunchWithoutFieldsSkipsLookup keeps the extra API call opt-in: a launch
// that sets no kick-off values must not pay for a field lookup.
func TestLaunchWithoutFieldsSkipsLookup(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()

	res := run(t, srv.URL, "", "--yes", "process", "launch", "--blueprint", "bp_1", "--name", "Solo")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.koFetches != 0 {
		t.Errorf("kick-off fields fetched %d time(s) for a launch with no fields; want 0", api.koFetches)
	}
}

func TestProcessLaunchSingleSuccess(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()

	// launch is a mutation: the ask default needs --yes non-interactively.
	res := run(t, srv.URL, "", "process", "launch", "--blueprint", "bp_1", "--name", "Solo", "--yes")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	// The mock returns the launched run as run_9; the result table must show it.
	if !strings.Contains(res.stdout, "run_9") {
		t.Errorf("launch stdout missing run id run_9: %q", res.stdout)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.runPosts != 1 {
		t.Errorf("single launch made %d POST(s) to /runs, want 1", api.runPosts)
	}
	// json.Marshal of the payload map orders keys alphabetically and emits no
	// spaces, so the raw body contains this exact substring.
	if !strings.Contains(api.lastRunBody, `"checklist_id":"bp_1"`) {
		t.Errorf("POST /runs body missing checklist_id bp_1: %q", api.lastRunBody)
	}
}

func TestTaskListInProcess(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()

	res := run(t, srv.URL, "", "task", "list", "--process", "run_1")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	for _, want := range []string{"task_1", "Approve"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("task list output missing %q; got:\n%s", want, res.stdout)
		}
	}
}

func TestTaskCompleteInProcess(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()

	// complete is a mutation: the ask default needs --yes non-interactively.
	res := run(t, srv.URL, "", "task", "complete", "task_1", "--process", "run_1", "--yes")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.completePosts != 1 {
		t.Errorf("complete made %d POST(s) to /runs/run_1/completed-tasks, want exactly 1", api.completePosts)
	}
}

func TestOrgList(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()

	res := run(t, srv.URL, "", "org", "list")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	for _, want := range []string{"org_test", "E2E Org"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("org list output missing %q; got:\n%s", want, res.stdout)
		}
	}
}

func TestApiPassthroughGetMe(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()

	// The api command guards as Api(request) — not a read verb in the
	// permission engine — so the ask default needs --yes non-interactively
	// even for a GET. The mock's header enforcement (401 on any missing
	// header -> exit 3) proves the raw passthrough sends all three mandatory
	// headers too.
	res := run(t, srv.URL, "", "--yes", "api", "GET", "me")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	if !strings.Contains(res.stdout, "e2e@example.com") {
		t.Errorf("api GET me output missing email; got:\n%s", res.stdout)
	}
}

func TestConfigListLocalOnly(t *testing.T) {
	// config list resolves layered settings locally: point the CLI at a dead
	// URL to prove no network round-trip and no auth resolution are needed.
	res := run(t, "http://127.0.0.1:1", "", "config", "list")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	if strings.TrimSpace(res.stdout) == "" {
		t.Fatal("config list produced empty stdout")
	}
	for _, want := range []string{"output", "baseUrl"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("config list output missing key %q; got:\n%s", want, res.stdout)
		}
	}
}

// `mcp snippet` with no --client prints the Claude Code line, its help names
// each accepted client, and every client the help offers produces a snippet.
// The default was once "claude", which the snippet builder rejects, so the
// bare command always failed.
func TestMCPSnippetDefaultClient(t *testing.T) {
	// The .tallyfy folder makes the temp dir the project, so nothing is written
	// to a project further up the tree.
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "settings.json", `{}`)
	// mcp commands are local: a dead URL proves no request is made.
	run := func(args ...string) result {
		return ws.run(t, []string{"TALLYFY_BASE_URL=http://127.0.0.1:9"}, args...)
	}
	if res := run("mcp", "add", "tallyfy"); res.code != 0 {
		t.Fatalf("mcp add: exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	ws.trust(t) // the snippet comes from a project file

	res := run("mcp", "snippet", "tallyfy")
	if res.code != 0 {
		t.Fatalf("mcp snippet: exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	if want := "claude mcp add --transport http tallyfy "; !strings.HasPrefix(res.stdout, want) {
		t.Errorf("mcp snippet printed %q, want a line starting %q", res.stdout, want)
	}

	// A file in the project does not reach an AI client by itself, so the help says
	// who reads it.
	if help := run("mcp", "--help"); !strings.Contains(help.stdout, "AI clients do not read") {
		t.Errorf("mcp --help does not say who reads mcp.json:\n%s", help.stdout)
	}

	// Only the --client flag's own help counts: the examples above it and
	// cobra's "(default ...)" note would name a client even if the help did not.
	help := run("mcp", "snippet", "--help")
	if help.code != 0 {
		t.Fatalf("mcp snippet --help: exit = %d, want 0; stderr=%s", help.code, help.stderr)
	}
	clientFlag := regexp.MustCompile(`^\s*(-\w, )?--client\s`)
	flagHelp := ""
	for _, line := range strings.Split(help.stdout, "\n") {
		if clientFlag.MatchString(line) {
			flagHelp, _, _ = strings.Cut(line, "(default ")
			break
		}
	}
	if flagHelp == "" {
		t.Fatalf("mcp snippet --help has no --client flag line:\n%s", help.stdout)
	}
	for _, client := range []string{"claude-code", "claude-desktop", "cursor"} {
		if !strings.Contains(flagHelp, client) {
			t.Errorf("the --client help %q does not name %q", strings.TrimSpace(flagHelp), client)
		}
	}

	// The help lists mcpconfig.SupportedClients, so each of them must produce
	// a snippet. A client the help offers but the builder rejects is how the
	// old "claude" default failed.
	if len(mcpconfig.SupportedClients) == 0 {
		t.Fatal("mcpconfig.SupportedClients is empty, so no client is checked")
	}
	for _, client := range mcpconfig.SupportedClients {
		if res := run("mcp", "snippet", "tallyfy", "--client", client); res.code != 0 {
			t.Errorf("mcp snippet --client %s: exit = %d, want 0; stderr=%s", client, res.code, res.stderr)
		}
	}
}

// An entry written by hand can leave the type out. One with a command runs on the
// computer, so Claude Desktop needs a config block for it.
func TestMCPSnippetOfAnEntryWithoutAType(t *testing.T) {
	ws := newWorkspace(t)
	writeFile(t, ws.dir, "mcp.json", `{"mcpServers":{"x":{"command":"npx","args":["my-mcp"]}}}`)
	ws.trust(t)
	res := ws.run(t, nil, "mcp", "snippet", "x", "--client", "claude-desktop")
	if res.code != 0 || !strings.Contains(res.stdout, `"command": "npx"`) || !strings.Contains(res.stdout, `"type": "stdio"`) {
		t.Errorf("exit = %d, want 0 and a config block:\n%s%s", res.code, res.stdout, res.stderr)
	}
}

func TestOutputColumnsPresent(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()

	res := run(t, srv.URL, "", "blueprint", "list")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	lines := strings.Split(strings.TrimSpace(res.stdout), "\n")
	if len(lines) == 0 {
		t.Fatal("blueprint list produced no output lines")
	}
	// blueprint list renders columns ID, TITLE, STATUS, STEPS, UPDATED
	// (internal/cli/blueprint.go); the table renderer prints the uppercased
	// header as the first line.
	header := lines[0]
	for _, want := range []string{"ID", "TITLE", "STATUS"} {
		if !strings.Contains(header, want) {
			t.Errorf("table header missing column %q; header line: %q", want, header)
		}
	}
}
