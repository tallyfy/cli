package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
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
	// Everyone has to complete these two, and others still have to.
	"task_board":  `{"id":"task_board","title":"Board sign-off","status":"in-progress","task_type":"approval","is_approved":null,"completed_at":null,"completer_id":null,"everyone_must_complete":true}`,
	"task_shared": `{"id":"task_shared","title":"Read the policy","status":"in-progress","task_type":"task","is_approved":null,"completed_at":null,"completer_id":null,"everyone_must_complete":true}`,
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

// task wait passes the gate only when the answer is Approve. Exit code 10 means
// the task ended without an approval, so a pipeline can tell it from a timeout
// (exit 1).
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

// A task in a process's task list has archived_at when it was deleted, and also when its
// process is archived. A deleted task never answers for a live process. When a title
// leaves a choice between tasks, the command stops and names them.
func TestTaskWaitWithDeletedAndArchivedTasks(t *testing.T) {
	const (
		approved = `"task_type":"approval","status":"completed","is_approved":true,"completed_at":"2026-12-01T10:00:00Z"`
		rejected = `"task_type":"approval","status":"completed","is_approved":false,"completed_at":"2026-12-01T10:00:00Z"`
		open     = `"task_type":"approval","status":"in-progress","is_approved":null,"completed_at":null`
		done     = `"task_type":"task","status":"completed","completed_at":"2026-12-01T10:00:00Z"`
		todo     = `"task_type":"task","status":"not-started","completed_at":null`
		archived = `,"archived_at":"2026-12-01T11:00:00Z"`
	)
	task := func(id, title, fields string) string {
		return fmt.Sprintf(`{"id":%q,"title":%q,%s}`, id, title, fields)
	}
	const runs = "/organizations/org_test/runs/"
	replies := map[string]string{
		runs + "run_live": `{"id":"run_live","archived_at":null}`,
		runs + "run_live/tasks": "[" + strings.Join([]string{
			task("vp", "VP sign-off", approved+archived),
			task("cto_old", "CTO sign-off", approved+archived),
			task("cto_new", "CTO sign-off", open),
			task("cfo_old", "CFO sign-off", open+archived),
			task("cfo_new", "CFO sign-off", approved),
			task("draft", "Legal sign-off", approved),
			task("final", "Legal sign-off", open),
		}, ",") + "]",
		runs + "run_archived": `{"id":"run_archived","archived_at":"2026-12-01T11:00:00Z"}`,
		runs + "run_archived/tasks": "[" + strings.Join([]string{
			task("vp", "VP sign-off", approved+archived),
			task("cto", "CTO sign-off", rejected+archived),
			task("cfo", "CFO sign-off", open+archived),
			task("legal_1", "Legal sign-off", approved+archived),
			task("legal_2", "Legal sign-off", rejected+archived),
			task("ops_1", "Ops sign-off", open+archived),
			task("ops_2", "Ops sign-off", approved+archived),
			task("hr_1", "HR sign-off", approved+archived),
			task("hr_2", "HR sign-off", approved+archived),
			task("notes_1", "Write notes", done+archived),
			task("notes_2", "Write notes", todo+archived),
		}, ",") + "]",
		runs + "run_unread/tasks": "[" + task("vp", "VP sign-off", approved+archived) + "]",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		if reply, ok := replies[r.URL.Path]; ok {
			writeJSON(w, 200, `{"data":`+reply+`}`)
			return
		}
		writeJSON(w, 404, `{"error":true,"message":"no such process"}`)
	}))
	t.Cleanup(srv.Close)

	for _, tc := range []struct {
		name, process string
		tasks         []string // a title, an ID or both
		wantCode      int
		wantStderr    string
	}{
		{"only a deleted one", "run_live", []string{"VP sign-off", "vp"}, 1, "(last status: deleted)"},
		{"approved and deleted, the new one is open", "run_live", []string{"CTO sign-off"}, 1, "(last status: in-progress)"},
		{"open and deleted, the new one is approved", "run_live", []string{"CFO sign-off"}, 0, "is complete"},
		{"two tasks with one title", "run_live", []string{"Legal sign-off"}, 2, "2 tasks (draft, final)"},
		{"one of the two by its ID", "run_live", []string{"draft"}, 0, "is complete"},
		{"archived, approved", "run_archived", []string{"VP sign-off", "vp"}, 0, "is complete"},
		{"archived, rejected", "run_archived", []string{"CTO sign-off", "cto"}, 10, "was rejected"},
		{"archived, open", "run_archived", []string{"CFO sign-off", "cfo"}, 1, "(last status: in-progress, in an archived process)"},
		{"archived, approved and then rejected", "run_archived", []string{"Legal sign-off"}, 2, "2 tasks (legal_1, legal_2)"},
		{"archived, open and then approved", "run_archived", []string{"Ops sign-off"}, 2, "2 tasks (ops_1, ops_2)"},
		{"archived, one done and one not", "run_archived", []string{"Write notes"}, 2, "2 tasks (notes_1, notes_2)"},
		{"the process cannot be read", "run_unread", []string{"VP sign-off"}, 5, "no such process"},
		{"archived, the same answer twice", "run_archived", []string{"HR sign-off"}, 0, "is complete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, sel := range tc.tasks {
				res := run(t, srv.URL, "", "task", "wait", "--process", tc.process, "--task", sel, "--timeout", "0s")
				if res.code != tc.wantCode || !strings.Contains(res.stderr, tc.wantStderr) {
					t.Errorf("%s: exit = %d, want %d and %q; stderr=%s", sel, res.code, tc.wantCode, tc.wantStderr, res.stderr)
				}
			}
		})
	}
}

// A rejection still writes the task to stdout, so a script can read it.
func TestTaskWaitPrintsTheRejectedTask(t *testing.T) {
	srv := newGateAPI(t)
	res := run(t, srv.URL, "", "-o", "json", "task", "wait", "--process", "run_gate", "--task", "task_rejected", "--timeout", "0s")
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

// completeAPI is a stand-in API for `task complete`, with what it was sent.
type completeAPI struct {
	url      string
	requests int    // all requests, also the ones that only read a task
	body     string // of the last request to complete a task
}

// newCompleteAPI serves each task of run_gate. It answers a request to complete
// a task as the API does: an approval task needs is_approved, and any other
// task is completed whatever answer comes with it.
func newCompleteAPI(t *testing.T) *completeAPI {
	t.Helper()
	api := &completeAPI{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.requests++
		if !authorized(w, r) {
			return
		}
		if r.Method == http.MethodGet {
			task, ok := gateTasks[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]
			if !ok {
				writeJSON(w, 404, `{"error":true,"message":"no such task"}`)
				return
			}
			writeJSON(w, 200, `{"data":`+task+`}`)
			return
		}
		api.body = readBody(r)
		var sent struct {
			TaskID     string `json:"task_id"`
			IsApproved *bool  `json:"is_approved"`
		}
		if err := json.Unmarshal([]byte(api.body), &sent); err != nil {
			t.Errorf("body is not JSON: %v", err)
		}
		reply := sent.TaskID
		switch {
		case reply == "task_open" && sent.IsApproved == nil, reply == "task_blank":
			writeJSON(w, 422, `{"error":true,"errors":{"is_approved":["The is approved field is required."]}}`)
			return
		case reply == "task_form":
			writeJSON(w, 422, `{"error":true,"errors":{"taskdata.f1":["Please fill out the required field"]}}`)
			return
		case reply == "task_open" && *sent.IsApproved:
			reply = "task_approved"
		case reply == "task_open":
			reply = "task_rejected"
		}
		writeJSON(w, 200, `{"data":`+gateTasks[reply]+`}`)
	}))
	t.Cleanup(srv.Close)
	api.url = srv.URL
	return api
}

func TestTaskCompleteAnswersAnApprovalTask(t *testing.T) {
	const (
		needsAnswer = "task task_open is an approval task: pass --approve or --reject"
		notApproval = "task task_plain is not an approval task: --approve and --reject are only for approval tasks"
	)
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
		{"approve=true", []string{"task_open", "--approve=true"}, 0, `{"task_id":"task_open","is_approved":true}`, "ANSWER\tapproved\n"},
		{"approve=false", []string{"task_open", "--approve=false"}, 2, "", "pass --reject"},
		{"reject=false", []string{"task_open", "--reject=false"}, 2, "", "pass --approve"},
		{"approve=false on an ordinary task", []string{"task_plain", "--approve=false"}, 2, "", "pass --reject"},
		{"reject=false on an ordinary task", []string{"task_plain", "--reject=false"}, 2, "", "pass --approve"},
		{"approve and reject=false", []string{"task_open", "--approve", "--reject=false"}, 2, "", "--approve and --reject"},
		{"ordinary task", []string{"task_plain"}, 0, `{"task_id":"task_plain"}`, "ANSWER\t\n"},
		{"approve an ordinary task", []string{"task_plain", "--approve"}, 2, "", notApproval},
		{"reject an ordinary task", []string{"task_plain", "--reject"}, 2, "", notApproval},
		{"approve a task that is not there", []string{"task_gone", "--approve"}, 5, "", "no such task"},
		{"dry run", []string{"task_open", "--reject", "--dry-run"}, 0, "", "{task_id:task_open, is_approved:false}"},
		{"dry run on an ordinary task", []string{"task_plain", "--reject", "--dry-run"}, 2, "", notApproval},
	} {
		for _, where := range [][]string{{"--process", "run_gate"}, nil} {
			t.Run(tc.name+strings.Join(where, " "), func(t *testing.T) {
				api := newCompleteAPI(t)
				args := append(append([]string{"--yes", "task", "complete"}, tc.args...), where...)
				res := run(t, api.url, "", args...)
				if res.code != tc.wantCode {
					t.Errorf("exit = %d, want %d; stderr=%s", res.code, tc.wantCode, res.stderr)
				}
				if api.body != tc.wantBody {
					t.Errorf("sent %q, want %q", api.body, tc.wantBody)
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

// Another refusal of the API is not taken for a missing answer, and nobody who
// gave an answer is told to give one. The API refuses every answer for
// task_blank.
func TestTaskCompleteKeepsOtherErrors(t *testing.T) {
	api := newCompleteAPI(t)
	for _, args := range [][]string{{"task_form"}, {"task_blank", "--approve"}} {
		res := run(t, api.url, "", append([]string{"--yes", "task", "complete"}, args...)...)
		if res.code != 7 || strings.Contains(res.stderr, "pass --approve") {
			t.Errorf("%v: exit = %d, want 7 and no word of --approve; stderr=%s", args, res.code, res.stderr)
		}
	}
}

// An answer has its own permission verb. Rules for Task(complete) that hold a
// command back cover it too, and an allow rule for Task(complete) does not.
func TestTaskCompleteAnswerPermission(t *testing.T) {
	const (
		allow     = `{"permissions":{"allow":["%s"]}}`
		deny      = `{"permissions":{"defaultMode":"allow","deny":["%s"]}}`
		ask       = `{"permissions":{"defaultMode":"allow","ask":["%s"]}}`
		blockHook = `{"permissions":{"defaultMode":"allow"},"hooks":{"PreComplete":[{"matcher":"%s","command":"exit 1"}]}}`
	)
	approve, reject, plain := []string{"task_open", "--approve"}, []string{"task_open", "--reject"}, []string{"task_plain"}
	for _, tc := range []struct {
		name, settings, rule string
		args                 []string
		wantCode             int
	}{
		{"allow", allow, "Task(complete)", plain, 0},
		{"allow", allow, "Task(complete)", approve, 4},
		{"allow", allow, "Task(complete)", reject, 4},
		{"allow", allow, "Task(approve)", approve, 0},
		{"allow", allow, "Task(approve)", reject, 4},
		{"allow", allow, "Task(reject)", reject, 0},
		{"deny", deny, "Task(complete)", plain, 4},
		{"deny", deny, "Task(complete)", approve, 4},
		{"deny", deny, "Task(complete)", reject, 4},
		{"deny", deny, "Task(approve)", approve, 4},
		{"deny", deny, "Task(approve)", reject, 0},
		{"deny", deny, "Task(approve)", plain, 0},
		{"ask", ask, "Task(complete)", approve, 4},
		{"ask", ask, "Task(complete)", reject, 4},
		{"ask", ask, "Task(reject)", approve, 0},
		{"blocking hook", blockHook, "Task(complete)", plain, 8},
		{"blocking hook", blockHook, "Task(complete)", approve, 8},
		{"blocking hook", blockHook, "Task(complete)", reject, 8},
		{"blocking hook", blockHook, "Task(reject)", approve, 0},
	} {
		t.Run(tc.name+" "+tc.rule+" "+strings.Join(tc.args, " "), func(t *testing.T) {
			api := newCompleteAPI(t)
			settings := fmt.Sprintf(tc.settings, tc.rule)
			res := run(t, api.url, "", append([]string{"--settings", settings, "task", "complete"}, tc.args...)...)
			if res.code != tc.wantCode {
				t.Errorf("exit = %d, want %d; stderr=%s", res.code, tc.wantCode, res.stderr)
			}
			if sent := api.body != ""; sent != (tc.wantCode == 0) {
				t.Errorf("sent %q with exit code %d", api.body, res.code)
			}
		})
	}
}

// Permission comes before the read that --approve and --reject need, so a
// denied caller gets exit code 4 whatever the task is, and no request is made.
func TestTaskCompleteDeniedAnswerMakesNoRequest(t *testing.T) {
	const denied = `{"permissions":{"deny":["Task(approve)"]}}`
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"approval task", []string{"task_open"}},
		{"ordinary task", []string{"task_plain"}},
		{"no such task", []string{"task_gone"}},
		{"dry run", []string{"task_plain", "--dry-run"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newCompleteAPI(t)
			res := run(t, api.url, "", append([]string{"--settings", denied, "--yes", "task", "complete", "--approve"}, tc.args...)...)
			if res.code != 4 || api.requests != 0 {
				t.Errorf("exit = %d after %d requests, want 4 after none; stderr=%s", res.code, api.requests, res.stderr)
			}
		})
	}
}

// Hooks get the caller's own answer. After the request they also learn whether
// the task is complete, and its answer once the API has one.
func TestTaskCompleteHookArgs(t *testing.T) {
	type args = map[string]any
	for _, tc := range []struct {
		name     string
		args     []string
		wantPre  args
		wantPost args
	}{
		{"approve", []string{"task_open", "--approve"},
			args{"caller_answer": "approved"},
			args{"caller_answer": "approved", "task_complete": true, "is_approved": true}},
		{"reject", []string{"task_open", "--reject"},
			args{"caller_answer": "rejected"},
			args{"caller_answer": "rejected", "task_complete": true, "is_approved": false}},
		{"others still have to answer", []string{"task_board", "--approve"},
			args{"caller_answer": "approved"},
			args{"caller_answer": "approved", "task_complete": false}},
		{"the last answer, and most people rejected", []string{"task_panel", "--approve"},
			args{"caller_answer": "approved"},
			args{"caller_answer": "approved", "task_complete": true, "is_approved": false}},
		{"ordinary task", []string{"task_plain"}, nil, args{"task_complete": true}},
		{"ordinary task that others still have to complete", []string{"task_shared"}, nil, args{"task_complete": false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newCompleteAPI(t)
			dir := t.TempDir()
			hook := func(event string) string {
				return `"` + event + `":[{"command":"cat > '` + filepath.Join(dir, event) + `'"}]`
			}
			settings := `{"hooks":{` + hook("PreComplete") + `,` + hook("PostComplete") + `}}`
			res := run(t, api.url, "", append([]string{"--settings", settings, "--yes", "task", "complete"}, tc.args...)...)
			if res.code != 0 {
				t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
			}
			for event, want := range map[string]args{"PreComplete": tc.wantPre, "PostComplete": tc.wantPost} {
				raw, err := os.ReadFile(filepath.Join(dir, event))
				if err != nil {
					t.Fatalf("the %s hook did not run: %v", event, err)
				}
				var payload struct {
					ID   string `json:"id"`
					Args args   `json:"args"`
				}
				if err := json.Unmarshal(raw, &payload); err != nil {
					t.Fatalf("%s payload: %v", event, err)
				}
				if payload.ID != tc.args[0] || !reflect.DeepEqual(payload.Args, want) {
					t.Errorf("%s got args %v for %s, want %v", event, payload.Args, payload.ID, want)
				}
			}
		})
	}
}
