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
