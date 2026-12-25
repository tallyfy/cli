package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// gateTasks are the tasks of run_gate, with the fields the API returns for a
// task list. A completed approval task has status "completed" for either
// answer; the answer is in is_approved. completer_guest is there only when a
// guest completed the task.
var gateTasks = map[string]string{
	"task_rejected": `{"id":"task_rejected","title":"VP sign-off","status":"completed","task_type":"approval","is_approved":false,"completed_at":"2026-12-01T10:00:00Z","completer_id":10432,"everyone_must_complete":false}`,
	"task_guest":    `{"id":"task_guest","title":"Client sign-off","status":"completed","task_type":"approval","is_approved":false,"completed_at":"2026-12-01T10:00:00Z","completer_id":null,"completer_guest":"jo@example.com","everyone_must_complete":false}`,
	"task_panel":    `{"id":"task_panel","title":"Panel sign-off","status":"completed","task_type":"approval","is_approved":false,"completed_at":"2026-12-01T10:00:00Z","completer_id":10432,"everyone_must_complete":true}`,
	"task_approved": `{"id":"task_approved","title":"CTO sign-off","status":"completed","task_type":"approval","is_approved":true,"completed_at":"2026-12-01T10:00:00Z","completer_id":10432,"everyone_must_complete":false}`,
	"task_blank":    `{"id":"task_blank","title":"Old sign-off","status":"completed","task_type":"approval","is_approved":null,"completed_at":"2026-12-01T10:00:00Z","completer_id":10432,"everyone_must_complete":false}`,
	"task_open":     `{"id":"task_open","title":"CFO sign-off","status":"in-progress","task_type":"approval","is_approved":null,"completed_at":null,"completer_id":null,"everyone_must_complete":false}`,
	"task_plain":    `{"id":"task_plain","title":"Write notes","status":"completed","task_type":"task","is_approved":null,"completed_at":"2026-12-01T10:00:00Z","completer_id":10432,"everyone_must_complete":false}`,
}

// newGateAPI serves run_gate's task list and each of its tasks.
func newGateAPI(t *testing.T) *httptest.Server {
	t.Helper()
	const listPath = "/organizations/org_test/runs/run_gate/tasks"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		if r.URL.Path == listPath {
			all := make([]string, 0, len(gateTasks))
			for _, task := range gateTasks {
				all = append(all, task)
			}
			writeJSON(w, 200, `{"data":[`+strings.Join(all, ",")+`]}`)
			return
		}
		if task, ok := gateTasks[strings.TrimPrefix(r.URL.Path, listPath+"/")]; ok {
			writeJSON(w, 200, `{"data":`+task+`}`)
			return
		}
		writeJSON(w, 404, `{"error":true,"message":"no mock route: `+r.URL.Path+`"}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// task wait passes the gate only when the answer is Approve. A rejection has
// its own exit code, so a pipeline can tell it from a timeout (exit 1).
func TestTaskWaitReadsTheApprovalAnswer(t *testing.T) {
	srv := newGateAPI(t)
	for _, tc := range []struct {
		name, task string
		wantCode   int
		wantStderr string
	}{
		{"rejected by a member", "VP sign-off", 10, `task "VP sign-off" was rejected by user 10432`},
		{"rejected by a guest", "Client sign-off", 10, `task "Client sign-off" was rejected by guest jo@example.com`},
		{"rejected by several people together", "Panel sign-off", 10, "task \"Panel sign-off\" was rejected\n"},
		{"completed with no stored answer", "Old sign-off", 10, "task \"Old sign-off\" is complete, but no approval answer is stored\n"},
		{"approved", "CTO sign-off", 0, `task "CTO sign-off" is complete`},
		{"ordinary task", "Write notes", 0, `task "Write notes" is complete`},
		{"not answered in time", "CFO sign-off", 1, "timed out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := run(t, srv.URL, "", "task", "wait", "--process", "run_gate", "--task", tc.task, "--timeout", "0s")
			if res.code != tc.wantCode {
				t.Errorf("exit = %d, want %d; stderr=%s", res.code, tc.wantCode, res.stderr)
			}
			if !strings.Contains(res.stderr, tc.wantStderr) {
				t.Errorf("stderr missing %q; got:\n%s", tc.wantStderr, res.stderr)
			}
		})
	}
}

// A rejection still writes the task to stdout, so a script can read it.
func TestTaskWaitPrintsTheRejectedTask(t *testing.T) {
	srv := newGateAPI(t)
	res := run(t, srv.URL, "", "-o", "json", "task", "wait", "--process", "run_gate", "--task", "task_rejected")
	if res.code != 10 {
		t.Errorf("exit = %d, want 10; stderr=%s", res.code, res.stderr)
	}
	wantRejectedJSON(t, res.stdout)
}

func TestTaskOutputShowsTheApprovalAnswer(t *testing.T) {
	srv := newGateAPI(t)

	t.Run("task get table", func(t *testing.T) {
		for id, answer := range map[string]string{
			"task_rejected": "rejected",
			"task_approved": "approved",
			"task_blank":    "none",
			"task_open":     "",
			"task_plain":    "",
		} {
			res := run(t, srv.URL, "", "task", "get", id, "--process", "run_gate")
			if want := "ANSWER\t" + answer + "\n"; !strings.Contains(res.stdout, want) {
				t.Errorf("task get %s: stdout missing %q; got:\n%s", id, want, res.stdout)
			}
		}
	})

	t.Run("task get json", func(t *testing.T) {
		wantRejectedJSON(t, run(t, srv.URL, "", "-o", "json", "task", "get", "task_rejected", "--process", "run_gate").stdout)
	})

	t.Run("task list csv", func(t *testing.T) {
		res := run(t, srv.URL, "", "-o", "csv", "task", "list", "--process", "run_gate")
		for _, want := range []string{
			"ID,TITLE,STATUS,DEADLINE,TYPE,ANSWER\n",
			"task_rejected,VP sign-off,completed,,approval,rejected\n",
			"task_approved,CTO sign-off,completed,,approval,approved\n",
			"task_open,CFO sign-off,in-progress,,approval,\n",
			"task_plain,Write notes,completed,,task,\n",
		} {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("task list: stdout missing %q; got:\n%s", want, res.stdout)
			}
		}
	})

	t.Run("task list json", func(t *testing.T) {
		res := run(t, srv.URL, "", "-o", "ndjson", "task", "list", "--process", "run_gate")
		for line := range strings.Lines(res.stdout) {
			if strings.Contains(line, `"task_rejected"`) {
				wantRejectedJSON(t, line)
				return
			}
		}
		t.Errorf("task list: no line for task_rejected; got:\n%s", res.stdout)
	})
}

// wantRejectedJSON fails the test unless out is one task with is_approved false.
func wantRejectedJSON(t *testing.T, out string) {
	t.Helper()
	var task struct {
		IsApproved *bool `json:"is_approved"`
	}
	if err := json.Unmarshal([]byte(out), &task); err != nil {
		t.Fatalf("output is not one JSON object: %v\n%s", err, out)
	}
	if task.IsApproved == nil || *task.IsApproved {
		t.Errorf("want is_approved false in:\n%s", out)
	}
}

// newCompleteAPI answers a request to complete a task as the API does: an
// approval task needs is_approved. It returns the body of the last request.
func newCompleteAPI(t *testing.T) (*httptest.Server, *string) {
	t.Helper()
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		body = readBody(r)
		answered := strings.Contains(body, `"is_approved":`)
		approval := strings.Contains(body, `"task_open"`)
		switch {
		case approval && !answered:
			writeJSON(w, 422, `{"error":true,"errors":{"is_approved":["The is approved field is required."]}}`)
		case approval && strings.Contains(body, `"is_approved":true`):
			writeJSON(w, 200, `{"data":`+gateTasks["task_approved"]+`}`)
		case approval:
			writeJSON(w, 200, `{"data":`+gateTasks["task_rejected"]+`}`)
		case strings.Contains(body, `"task_form"`):
			writeJSON(w, 422, `{"error":true,"errors":{"taskdata.f1":["Please fill out the required field"]}}`)
		default:
			writeJSON(w, 200, `{"data":`+gateTasks["task_plain"]+`}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &body
}

func TestTaskCompleteAnswersAnApprovalTask(t *testing.T) {
	const needsAnswer = "task task_open is an approval task: pass --approve or --reject"
	for _, tc := range []struct {
		name     string
		args     []string
		wantCode int
		wantBody string // "" when nothing may be sent
		wantOut  string // part of stdout, or of stderr after a failure
	}{
		{"approve", []string{"task_open", "--approve"}, 0, `{"task_id":"task_open","is_approved":true}`, "ANSWER\tapproved\n"},
		{"reject", []string{"task_open", "--reject"}, 0, `{"task_id":"task_open","is_approved":false}`, "ANSWER\trejected\n"},
		{"no answer", []string{"task_open"}, 7, `{"task_id":"task_open"}`, needsAnswer},
		{"both answers", []string{"task_open", "--approve", "--reject"}, 2, "", "--approve and --reject"},
		{"ordinary task", []string{"task_plain"}, 0, `{"task_id":"task_plain"}`, "ANSWER\t\n"},
		{"dry run", []string{"task_open", "--reject", "--dry-run"}, 0, "", "{task_id:task_open, is_approved:false}"},
	} {
		for _, where := range [][]string{{"--process", "run_gate"}, nil} {
			t.Run(tc.name+strings.Join(where, " "), func(t *testing.T) {
				srv, body := newCompleteAPI(t)
				args := append(append([]string{"--yes", "task", "complete"}, tc.args...), where...)
				res := run(t, srv.URL, "", args...)
				if res.code != tc.wantCode {
					t.Errorf("exit = %d, want %d; stderr=%s", res.code, tc.wantCode, res.stderr)
				}
				if *body != tc.wantBody {
					t.Errorf("sent %q, want %q", *body, tc.wantBody)
				}
				out := res.stdout
				if tc.wantCode != 0 {
					out = res.stderr
				}
				if !strings.Contains(out, tc.wantOut) {
					t.Errorf("output missing %q; got:\n%s", tc.wantOut, out)
				}
			})
		}
	}
}

// Another refusal of the API is not taken for a missing answer.
func TestTaskCompleteKeepsOtherErrors(t *testing.T) {
	srv, _ := newCompleteAPI(t)
	res := run(t, srv.URL, "", "--yes", "task", "complete", "task_form")
	if res.code != 7 || strings.Contains(res.stderr, "--approve") {
		t.Errorf("exit = %d, want 7 and no word of --approve; stderr=%s", res.code, res.stderr)
	}
}
