package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// `task list --open` leaves out each task that is done, was skipped, was deleted or
// belongs to a cancelled process, from every page, and --limit counts the open ones.
// A deleted task, or one of an archived process, keeps its old status.
func TestTaskListOpen(t *testing.T) {
	pages := map[string]string{
		"1": `[{"id":"t_done","title":"a","status":"completed"},{"id":"t_done_2","title":"b","status":"in-progress","completed_at":"2026-06-01"},{"id":"t_1","title":"c","status":"not-started"}]`,
		"2": `[{"id":"t_skipped","title":"d","status":"auto-skipped"},{"id":"t_cancelled","title":"g","status":"cancelled"},{"id":"t_deleted","title":"h","status":"not-started","archived_at":"2026-06-01"},{"id":"t_2","title":"e","status":"in-progress","completed_at":null,"archived_at":null},{"id":"t_3","title":"f","status":"not-started"}]`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		page := r.URL.Query().Get("page")
		writeJSON(w, 200, fmt.Sprintf(`{"data":%s,"meta":{"pagination":{"current_page":%s,"total_pages":2}}}`, pages[page], page))
	}))
	defer srv.Close()
	for args, want := range map[string][]string{
		"task list --open":                 {"t_1", "t_2", "t_3"},
		"task list --open --process run_1": {"t_1", "t_2", "t_3"},
		"task list --open --mine":          {"t_1", "t_2", "t_3"},
		"task list --open --user 7":        {"t_1", "t_2", "t_3"},
		"task list --open --limit 2":       {"t_1", "t_2"},
		"task list":                        {"t_done", "t_done_2", "t_1"}, // the first page, as before
	} {
		res := run(t, srv.URL, "", append(strings.Fields(args), "-o", "json")...)
		var tasks []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(res.stdout), &tasks); res.code != 0 || err != nil {
			t.Errorf("%s: exit = %d, want 0 and JSON (%v); stderr=%s", args, res.code, err, res.stderr)
			continue
		}
		var got []string
		for _, task := range tasks {
			got = append(got, task.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s lists %q, want %q", args, got, want)
		}
	}
}

// Processes have folders of their own, and `process launch --folder` takes the ID of
// one of those, so `folder list` can show them.
func TestFolderListOfProcesses(t *testing.T) {
	_, srv := newMockAPI()
	defer srv.Close()
	for args, want := range map[string]string{
		"":                              "blueprints in no folder",
		"--processes":                   "processes in no folder",
		"--processes --parent folder_7": "processes in folder_7",
		"--parent folder_7 --limit 5":   "blueprints in folder_7",
	} {
		res := run(t, srv.URL, "", append([]string{"folder", "list"}, strings.Fields(args)...)...)
		if res.code != 0 || !strings.Contains(res.stdout, want) {
			t.Errorf("folder list %s: exit = %d, want 0 and %q:\n%s%s", args, res.code, want, res.stdout, res.stderr)
		}
	}
	if help := run(t, srv.URL, "", "process", "launch", "--help"); !strings.Contains(help.stdout, "`tallyfy folder list --processes`") {
		t.Errorf("the help of process launch does not say where the ID of a folder comes from:\n%s", help.stdout)
	}
}

// A blueprint can make the launcher pick a tag or a folder, so launch sends the ones
// you name, for one process and for each row of a CSV file.
func TestProcessLaunchWithTagAndFolder(t *testing.T) {
	api, srv := newMockAPI()
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "rows.csv")
	if err := os.WriteFile(file, []byte("name\nOne\nTwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	picked := []string{`"folders":["folder_1"]`, `"tags":["tag_1","tag_2"]`}
	for _, tc := range []struct {
		args string
		runs int
		want []string // parts of the body
	}{
		{"--name One", 1, nil},
		{"--name One --tag tag_1 --tag tag_2 --folder folder_1", 1, picked},
		{"--from-csv " + file + " --tag tag_1 --tag tag_2 --folder folder_1", 2, picked},
	} {
		api.mu.Lock()
		api.runBodies = nil
		api.mu.Unlock()
		res := run(t, srv.URL, "", append([]string{"--yes", "process", "launch", "--blueprint", "bp_1"}, strings.Fields(tc.args)...)...)
		if res.code != 0 {
			t.Fatalf("%s: exit = %d, want 0; stderr=%s", tc.args, res.code, res.stderr)
		}
		api.mu.Lock()
		bodies := slices.Clone(api.runBodies)
		api.mu.Unlock()
		if len(bodies) != tc.runs {
			t.Errorf("%s launched %d, want %d", tc.args, len(bodies), tc.runs)
		}
		for _, body := range bodies {
			compact := strings.ReplaceAll(body, " ", "")
			if tc.want == nil && (strings.Contains(compact, "tags") || strings.Contains(compact, "folders")) {
				t.Errorf("%s sent %s, want no tag and no folder", tc.args, body)
			}
			for _, want := range tc.want {
				if !strings.Contains(compact, want) {
					t.Errorf("%s sent %s, want %s", tc.args, body, want)
				}
			}
		}
	}
}
