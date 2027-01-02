package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// serve answers each "METHOD /path" of answers with its body, to a request with
// the right headers, and anything else with 404.
func serve(t *testing.T, answers map[string]string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		if body, ok := answers[r.Method+" "+r.URL.Path]; ok {
			writeJSON(w, 200, body)
			return
		}
		writeJSON(w, 404, `{"error":true,"message":"no answer for this path"}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A title can hold a line break or a tab. In a table it stays in its own cell, and
// JSON keeps the exact text.
func TestTitleWithALineBreakOrATab(t *testing.T) {
	const title, inTable = "Two\nlines\tand a tab", `Two\nlines\tand a tab`
	const blueprint = `{"id":"bp_1","title":"Two\nlines\tand a tab","status":"active","steps_count":2,"last_updated":"2026-06-01","created_at":"2026-05-01"}`
	url := serve(t, map[string]string{
		"GET /organizations/org_test/checklists":      `{"data":[` + blueprint + `]}`,
		"GET /organizations/org_test/checklists/bp_1": `{"data":` + blueprint + `}`,
	})
	for _, tc := range []struct {
		args  []string
		lines int
	}{
		{[]string{"blueprint", "list"}, 2}, // the header and one row
		{[]string{"blueprint", "get", "bp_1"}, 6},
	} {
		res := run(t, url, "", tc.args...)
		if res.code != 0 || !strings.Contains(res.stdout, inTable) || strings.Count(res.stdout, "\n") != tc.lines {
			t.Errorf("%q: exit = %d, want 0, %d lines and %s in\n%s%s", tc.args, res.code, tc.lines, inTable, res.stdout, res.stderr)
		}
	}
	var one struct {
		Title string `json:"title"`
	}
	res := run(t, url, "", "blueprint", "get", "bp_1", "-o", "json")
	if err := json.Unmarshal([]byte(res.stdout), &one); err != nil || one.Title != title {
		t.Errorf("title = %q (%v), want %q", one.Title, err, title)
	}
}

// Each command that prints the API's own JSON shows a control character as an
// escape, which is the same text to a script.
func TestJSONFromTheAPIHoldsNoControlCharacter(t *testing.T) {
	const title = "a\u007fb\u009b2Kc" // JSON allows both as they are
	const object = `{"id":"x_1","title":"` + title + `"}`
	url := serve(t, map[string]string{
		"GET /organizations/org_test/thing":                                  object + "\r\n",
		"GET /organizations/org_test/checklists/bp_1":                        `{"data":` + object + `}`,
		"POST /organizations/org_test/runs/run_1/export":                     `{"data":` + object + `}`,
		"POST /organizations/org_test/checklists/bp_1/automated-actions":     `{"data":` + object + `}`,
		"PUT /organizations/org_test/checklists/bp_1/automated-actions/aa_1": `{"data":` + object + `}`,
	})
	file := filepath.Join(t.TempDir(), "body.json")
	if err := os.WriteFile(file, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{
		"api GET organizations/org_test/thing",
		"blueprint export bp_1",
		"process export run_1",
		"blueprint automation create bp_1 --from-file " + file,
		"blueprint automation update bp_1 aa_1 --from-file " + file,
	} {
		res := run(t, url, "", append([]string{"--yes"}, strings.Fields(args)...)...)
		if res.code != 0 || !strings.Contains(res.stdout, `a\u007fb\u009b2Kc`) {
			t.Errorf("%s: exit = %d, want 0 and the title with escapes in %q; stderr=%s", args, res.code, res.stdout, res.stderr)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(res.stdout), &got); err != nil || !strings.Contains(mustJSON(t, got), mustJSON(t, title)) {
			t.Errorf("%s: a script does not read the title %q (%v) in %q", args, title, err, res.stdout)
		}
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A list is an array in JSON with one row too, and a single view is an object.
func TestOneRowListIsAnArray(t *testing.T) {
	const blueprint = `{"id":"bp_1","title":"Only one"}`
	url := serve(t, map[string]string{
		"GET /organizations/org_test/checklists":      `{"data":[` + blueprint + `]}`,
		"GET /organizations/org_test/checklists/bp_1": `{"data":` + blueprint + `}`,
	})
	for args, want := range map[string]string{"blueprint list": "[", "blueprint get bp_1": "{"} {
		res := run(t, url, "", append(strings.Fields(args), "-o", "json")...)
		if res.code != 0 || !strings.HasPrefix(res.stdout, want) || !strings.Contains(res.stdout, "Only one") {
			t.Errorf("%s: exit = %d, want 0 and output that starts with %s, got %s%s", args, res.code, want, res.stdout, res.stderr)
		}
	}
}

// `tallyfy run` takes the global flags like every other command, before the name
// of the saved command too, and prints its own help.
func TestRunTakesGlobalFlags(t *testing.T) {
	ws := newWorkspace(t)
	writeFile(t, ws.home, "commands/who.yaml", `{description: "Show a setting", command: "config get output"}`)
	run := func(args ...string) result {
		t.Helper()
		return runBinary(t, ws.home, ws.env(), args...)
	}
	for _, tc := range []struct {
		args string
		code int
		want string
	}{
		{"run -o json", 0, `"Name": "who"`},
		{"-o json run", 0, `"Name": "who"`},
		{"run --quiet", 0, "Show a setting"},
		{"run --help", 0, "Run a reusable command saved in"},
		{"run -h", 0, "Run a reusable command saved in"},
		{"run who", 0, "table\n"},
		{"run -o csv who", 0, "csv\n"},
		{"-o csv run who", 0, "csv\n"},
		{"run who -o csv", 0, "csv\n"},
		{"run --nosuch", 2, "unknown flag: --nosuch"},
		{"run --param a=b", 2, "unknown flag: --param"},
	} {
		res := run(strings.Fields(tc.args)...)
		if res.code != tc.code || !strings.Contains(res.stdout+res.stderr, tc.want) {
			t.Errorf("%s: exit = %d, want %d and %q in\n%s%s", tc.args, res.code, tc.code, tc.want, res.stdout, res.stderr)
		}
	}
}

// `tallyfy api --dry-run` prints JSON when you ask for JSON.
func TestAPIDryRunAsJSON(t *testing.T) {
	res := run(t, "http://127.0.0.1:9", "", "--dry-run", "-o", "json", "api", "post", "organizations/org_test/tags", "--query", "a=1")
	var got struct {
		DryRun bool                `json:"dry_run"`
		Method string              `json:"method"`
		Path   string              `json:"path"`
		Query  map[string][]string `json:"query"`
		Bytes  *int                `json:"body_bytes"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &got); res.code != 0 || err != nil {
		t.Fatalf("exit = %d, want 0 and JSON (%v), got %q; stderr=%s", res.code, err, res.stdout, res.stderr)
	}
	if !got.DryRun || got.Method != "POST" || got.Path != "organizations/org_test/tags" || len(got.Query["a"]) != 1 || got.Bytes == nil {
		t.Errorf("dry run = %s", res.stdout)
	}
	if res := run(t, "http://127.0.0.1:9", "", "--dry-run", "api", "GET", "me"); res.stdout != "[dry-run] GET me query=map[] body=0B\n" {
		t.Errorf("dry run in a table = %q", res.stdout)
	}
}

// A key helper that fails is a sign-in problem, so it has the exit code of one.
func TestFailingKeyHelperExitCode(t *testing.T) {
	ws := newWorkspace(t)
	writeFile(t, ws.home, "settings.json", `{"auth":{"apiKeyHelper":"exit 3"}}`)
	res := runBinary(t, ws.home, ws.env("TALLYFY_BASE_URL=http://127.0.0.1:9"), "whoami")
	if res.code != 3 || !strings.Contains(res.stderr, "apiKeyHelper failed") {
		t.Errorf("exit = %d, want 3 and the reason; stderr=%s", res.code, res.stderr)
	}
}

// In the help, text in backticks in a flag's description becomes the name of its
// value.
func TestHelpNamesTheValueOfOrg(t *testing.T) {
	help := run(t, "http://127.0.0.1:9", "", "--help").stdout
	if !strings.Contains(help, "--org string ") || !strings.Contains(help, "tallyfy org use") {
		t.Errorf("the help of --org should name a string and `tallyfy org use`: %s", help)
	}
}
