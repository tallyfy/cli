package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The form fields of the recorded 3 step export: a text field on step 1 and a
// dropdown on step 2. kickoffField is the one the tests add.
const (
	textID, textAlias         = "63558526b6fcb04b5ac616dd252f32b0", "wq4260-text-field-369178"
	dropdownID, dropdownAlias = "2f3a1dd0948a5790883fd28c484134bd", "wq4260-dropdown-369180"
	kickoffID, kickoffAlias   = "9c1e5a7744be4d0f8a1b2c3d4e5f6071", "customer-369170"
	launchedID                = "aaaabbbbccccddddeeeeffff00001111"
)

func kickoffField(id, alias, label string) map[string]any {
	return map[string]any{"id": id, "alias": alias, "label": label, "field_type": "text", "required": false, "position": 1}
}

// importFile writes the recorded 3 step export as a file from sourceOrg, with edit
// applied to it first.
func importFile(t *testing.T, sourceOrg string, edit func(bp map[string]any, steps []map[string]any)) string {
	t.Helper()
	var bp map[string]any
	if err := json.Unmarshal(readFixture(t, "blueprint-export-milestone.json"), &bp); err != nil {
		t.Fatal(err)
	}
	raw := bp["steps"].(map[string]any)["data"].([]any)
	steps := make([]map[string]any, len(raw))
	for i, s := range raw {
		steps[i] = s.(map[string]any)
	}
	if len(steps) != 3 || capture(steps[0])["alias"] != textAlias || capture(steps[1])["id"] != dropdownID {
		t.Fatalf("the recorded export has changed: %v", steps)
	}
	bp["exported_from_org"] = sourceOrg
	if edit != nil {
		edit(bp, steps)
	}
	path := filepath.Join(t.TempDir(), "blueprint.json")
	b, _ := json.Marshal(bp)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// capture is the first form field of a step in the file.
func capture(step map[string]any) map[string]any {
	return step["captures"].([]any)[0].(map[string]any)
}

// warnings returns the warning lines of a run.
func warnings(stderr string) []string {
	var lines []string
	for _, line := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(line, "warning: ") {
			lines = append(lines, line)
		}
	}
	return lines
}

// Every text that names a form field names the new one after an import: the
// blueprint's own texts, a document's field, step titles and summaries, the name of
// a launched process, and the text of a later field. The fields are named before
// and after they are made.
func TestBlueprintImportPointsTextsAtTheNewFields(t *testing.T) {
	path := importFile(t, "org_source", func(bp map[string]any, steps []map[string]any) {
		bp["prerun"] = []any{kickoffField(kickoffID, kickoffAlias, "Customer")}
		bp["summary"] = `<p>{{` + textAlias + `}}</p><input data-field-id="'` + dropdownID + `'">`
		bp["guidance"] = "Ask {{ " + kickoffAlias + " }}"
		bp["kickoff_description"] = "For {{" + kickoffAlias + "}}"
		bp["default_process_name_format"] = "{{" + kickoffAlias + "}} {{DATE}} {{gone-1}}"
		steps[0]["title"] = "Greet {{" + kickoffAlias + "}}"
		steps[0]["summary"] = "Then {{" + textAlias + "}} and {{" + dropdownAlias + "}}"
		steps[0]["deadline"] = map[string]any{"step": steps[2]["id"], "unit": "days", "value": 1, "option": "before"}
		capture(steps[1])["guidance"] = "As in {{" + textAlias + "}}"
		steps[2]["bp_to_launch"] = map[string]any{"id": launchedID, "default_name_format": "After {{" + dropdownAlias + "}}"}
	})
	api, srv := newImportAPI(t)
	configure(api, func(a *importAPI) { a.blueprints[launchedID] = true })
	res := run(t, srv.URL, "", "--yes", "blueprint", "import", path, "-o", "json")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	tpl := api.templates[importedID(t, res.stdout)]
	kickoff := tpl.fields["prerun"].([]any)[0].(map[string]any)["alias"].(string)
	text, dropdown := tpl.steps[0].captures[0], tpl.steps[1].captures[0]
	launch, _ := tpl.steps[2].body["bp_to_launch"].(map[string]any)
	for _, c := range []struct {
		name      string
		got, want any
	}{
		{"summary", tpl.fields["summary"], fmt.Sprintf(`<p>{{%s}}</p><input data-field-id="'%s'">`, text["alias"], dropdown["id"])},
		{"guidance", tpl.fields["guidance"], "Ask {{" + kickoff + "}}"},
		{"kick-off description", tpl.fields["kickoff_description"], "For {{" + kickoff + "}}"},
		{"process name", tpl.fields["default_process_name_format"], "{{" + kickoff + "}} {{DATE}} {{gone-1}}"},
		{"step 1 title", tpl.steps[0].body["title"], "Greet {{" + kickoff + "}}"},
		{"step 1 summary", tpl.steps[0].body["summary"], fmt.Sprintf("Then {{%s}} and {{%s}}", text["alias"], dropdown["alias"])},
		{"step 1 deadline", tpl.steps[0].deadline["step"], tpl.steps[2].id},
		{"step 2 field", dropdown["guidance"], fmt.Sprintf("As in {{%s}}", text["alias"])},
		{"launched process name", launch["default_name_format"], fmt.Sprintf("After {{%s}}", dropdown["alias"])},
		{"launched blueprint", launch["id"], launchedID},
	} {
		if c.got != c.want {
			t.Errorf("%s = %v\nwant %v", c.name, c.got, c.want)
		}
	}
	if strings.Contains(res.stderr, "names") {
		t.Errorf("no text should be left with an old field:\n%s", res.stderr)
	}
}

// A form field is made with the fields beside it, so its own text can only name an
// earlier one. The import says where that leaves an old name.
func TestBlueprintImportNamesTheTextsItCannotChange(t *testing.T) {
	path := importFile(t, "org_source", func(bp map[string]any, steps []map[string]any) {
		second := kickoffField("0c1e5a7744be4d0f8a1b2c3d4e5f6072", "size-369171", "Size")
		second["guidance"] = "For {{" + kickoffAlias + "}}"
		bp["prerun"] = []any{kickoffField(kickoffID, kickoffAlias, "Customer"), second}
		capture(steps[0])["default_value"] = "{{" + dropdownAlias + "}}"
	})
	_, srv := newImportAPI(t)
	res := run(t, srv.URL, "", "--yes", "blueprint", "import", path, "-o", "json")
	want := `warning: 2 text(s) still name a form field of the original, so change them in Tallyfy: the kick-off field "Size" names "Customer", ` +
		`the field "wq4260 text field" on step 1 ("wq4260 import step 1") names "wq4260 dropdown"`
	if res.code != 0 || !strings.Contains(res.stderr, want+"\n") {
		t.Errorf("exit = %d, want 0 and\n%s\ngot:\n%s", res.code, want, res.stderr)
	}
}

// The title and the description of the kick-off form come across.
func TestBlueprintImportKeepsTheKickoffTexts(t *testing.T) {
	path := importFile(t, "org_source", func(bp map[string]any, _ []map[string]any) {
		bp["kickoff_title"], bp["kickoff_description"] = "Tell us about the customer", "Two questions"
	})
	api, srv := newImportAPI(t)
	res := run(t, srv.URL, "", "--yes", "blueprint", "import", path, "-o", "json")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	id := importedID(t, res.stdout)
	for key, want := range map[string]string{"kickoff_title": `"Tell us about the customer"`, "kickoff_description": `"Two questions"`} {
		if got := templateField(t, api, id, key); got != want {
			t.Errorf("%s = %s, want %s", key, got, want)
		}
	}
}

// An import says what it takes from the file without a check: a kick-off title that an
// older file may hold as a copy of an earlier title, and the member who shares the
// public kick-off form. It sends both as the file has them.
func TestBlueprintImportNamesWhatToCheck(t *testing.T) {
	const (
		titles = `warning: the kick-off form gets the title "Onboarding", and the blueprint gets "Onboarding 2027".`
		sharer = "warning: the file names user 456 as the member who shares the public kick-off form, and the import does not check that this is a member of org org_test."
	)
	retitled := func(bp map[string]any, _ []map[string]any) {
		bp["title"], bp["kickoff_title"] = "Onboarding 2027", "Onboarding"
	}
	for _, tc := range []struct {
		name string
		edit func(bp map[string]any, steps []map[string]any)
		want []string
	}{
		{"an older file with a new title", retitled, []string{titles}},
		{"an older file with one title", func(bp map[string]any, _ []map[string]any) { bp["kickoff_title"] = bp["title"] }, nil},
		{"a file that holds the count", func(bp map[string]any, steps []map[string]any) {
			retitled(bp, steps)
			bp["not_in_export"] = map[string]any{"tags": 0}
		}, nil},
		{"a file written by hand", func(bp map[string]any, steps []map[string]any) {
			retitled(bp, steps)
			delete(bp, "id")
		}, nil},
		{"a sharing member", func(bp map[string]any, _ []map[string]any) { bp["kickoff_sharing_user_id"] = 456 }, []string{sharer}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := importFile(t, "org_source", tc.edit)
			for _, flag := range []string{"--yes", "--dry-run"} {
				_, srv := newImportAPI(t)
				res := run(t, srv.URL, "", flag, "blueprint", "import", path)
				var got []string
				for _, line := range warnings(res.stderr) {
					if strings.Contains(line, "kick-off form") {
						got = append(got, line)
					}
				}
				if res.code != 0 || len(got) != len(tc.want) || len(got) == 1 && !strings.HasPrefix(got[0], tc.want[0]) {
					t.Errorf("%s: exit = %d, warnings %q, want 0 and %q", flag, res.code, got, tc.want)
				}
			}
			api, srv := newImportAPI(t)
			id := importedID(t, run(t, srv.URL, "", "--yes", "blueprint", "import", path, "-o", "json").stdout)
			api.mu.Lock()
			defer api.mu.Unlock()
			var file map[string]json.RawMessage
			data, err := os.ReadFile(path)
			if err != nil || json.Unmarshal(data, &file) != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			for _, key := range []string{"kickoff_title", "kickoff_sharing_user_id"} {
				if got := templateField(t, api, id, key); got != string(file[key]) {
					t.Errorf("%s = %s, want %s as in the file", key, got, file[key])
				}
			}
		})
	}
}

// An export counts what its file does not hold, without the names, and an import
// says each kind. A right that a member and a group have is one limit. The dry run says the same.
func TestBlueprintExportCountsWhatItLeavesOut(t *testing.T) {
	api, srv := newImportAPI(t)
	configure(api, func(a *importAPI) {
		for key, value := range map[string]string{
			"tags":            `{"data":[{"id":"t1","title":"secret tag"}]}`,
			"permissions":     `{"data":{"checklist_read":[123],"checklist_read_group":[],"checklist_edit":[],"checklist_edit_group":[],"process_launch":[123],"process_launch_group":["g1"],"checklist_read_guest":["guest_1"],"checklist_read_guest_group":["g2","g3"]}}`,
			"member_watchers": `{"data":[{"id":"w1"}]}`,
			"guest_watchers":  `{"data":[{"id":"w2"}]}`,
			"assets":          `{"data":[{"id":"f1"}]}`,
			"custom_fields":   `{"cf_1":"Gold"}`,
			"webhook_events":  `["task.completed"]`,
			"folder_id":       `"folder_1"`,
		} {
			a.source[key] = json.RawMessage(value)
		}
		var steps struct {
			Data []map[string]any `json:"data"`
		}
		_ = json.Unmarshal(a.source["steps"], &steps)
		steps.Data[0]["roles"] = map[string]any{"data": []any{map[string]any{"id": "r1"}, map[string]any{"id": "r2"}}}
		steps.Data[0]["tags"] = map[string]any{"data": []any{map[string]any{"id": "t2"}}}
		steps.Data[1]["assets"] = map[string]any{"data": []any{map[string]any{"id": "f2"}}}
		capture(steps.Data[1])["custom_fields"] = map[string]any{"cf_2": "Silver"}
		a.source["steps"], _ = json.Marshal(steps)
	})
	out := filepath.Join(t.TempDir(), "export.json")
	if res := run(t, srv.URL, "", "blueprint", "export", importSource, "--out", out); res.code != 0 {
		t.Fatalf("export exit = %d; stderr=%s", res.code, res.stderr)
	}
	b, _ := os.ReadFile(out)
	var file struct {
		NotInExport map[string]int `json:"not_in_export"`
		ID          string         `json:"id"`
	}
	if err := json.Unmarshal(b, &file); err != nil || file.ID != importSource {
		t.Fatalf("export is not the blueprint: %v\n%s", err, b)
	}
	if want := map[string]int{"job_titles": 2, "tags": 2, "permissions": 2, "shared_with": 3, "watchers": 2, "files": 2}; !reflect.DeepEqual(file.NotInExport, want) {
		t.Errorf("not_in_export = %v, want %v", file.NotInExport, want)
	}
	if strings.Contains(string(b), "secret tag") {
		t.Errorf("the file holds the name of a tag:\n%s", b)
	}
	const original = "warning: the original had "
	want := []string{
		original + "2 job title(s) on its steps, and the import does not carry them over, so add them in Tallyfy",
		original + "2 tag(s) on the blueprint and its steps, and the import does not carry them over, so add them in Tallyfy",
		original + "2 default watcher(s), and the import does not carry them over, so add them in Tallyfy",
		original + "2 attached file(s), and the import does not carry them over, so add them in Tallyfy",
		original + "3 guest(s) or guest group(s) it was shared with, and the import does not carry them over, so add them in Tallyfy",
		original + "limits on who can use it, and the import does not carry them over. The new blueprint starts with the default access of org org_test, which can be every member",
		original + "custom field values in 2 place(s), and the import does not carry them over, so add them in Tallyfy",
		original + "a choice of webhook events in 1 place(s), and the import does not carry them over, so add them in Tallyfy",
		"warning: the original was in a folder, and the new blueprint is in none",
	}
	for _, flag := range []string{"--yes", "--dry-run"} {
		res := run(t, srv.URL, "", flag, "blueprint", "import", out)
		if got := warnings(res.stderr); res.code != 0 || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: exit = %d, want 0 and\n%s\ngot:\n%s", flag, res.code, strings.Join(want, "\n"), strings.Join(got, "\n"))
		}
	}
}

// A file that does not say what it leaves out gets one general warning, and none at
// all when a person wrote it. An export that cannot count says so and is written.
func TestBlueprintImportOfAFileThatDoesNotSay(t *testing.T) {
	const general = "the file does not say whether the original had job titles, tags, default watchers, attached files, guests it was shared with or limits on who can use it"
	api, srv := newImportAPI(t)
	old := importFile(t, "org_source", nil)
	if res := run(t, srv.URL, "", "blueprint", "import", old, "--dry-run"); strings.Count(res.stderr, general) != 1 {
		t.Errorf("an older file should get one general warning:\n%s", res.stderr)
	}
	byHand := importFile(t, "org_source", func(bp map[string]any, _ []map[string]any) { delete(bp, "id") })
	if res := run(t, srv.URL, "", "blueprint", "import", byHand, "--dry-run"); res.code != 0 || len(warnings(res.stderr)) != 0 {
		t.Errorf("a file written by hand has no original, so it needs no warning:\n%s", res.stderr)
	}
	configure(api, func(a *importAPI) { a.failWith = "permissions" })
	res := run(t, srv.URL, "", "blueprint", "export", importSource)
	if res.code != 0 || !strings.Contains(res.stderr, "could not count what the file leaves out") || strings.Contains(res.stdout, "not_in_export") {
		t.Errorf("exit = %d, want 0, a warning and a file without the count; stderr=%s", res.code, res.stderr)
	}
	if !strings.Contains(res.stdout, `"exported_from_org": "org_test"`) {
		t.Errorf("the export is missing:\n%s", res.stdout)
	}
}

// A step that launches a blueprint, and a form field that takes its options from a
// list, need both in the org. Without them the import makes nothing, whichever org
// the file came from, and names each place.
func TestBlueprintImportStopsWhenTheOrgLacksWhatItNeeds(t *testing.T) {
	needs := func(bp map[string]any, steps []map[string]any) {
		field := kickoffField(kickoffID, kickoffAlias, "Country")
		field["field_type"], field["list"] = "dropdown", map[string]any{"id": 12, "label": 1, "key": 2}
		bp["prerun"] = []any{field}
		capture(steps[1])["list"] = map[string]any{"id": 13, "label": 3, "key": 4}
		steps[2]["bp_to_launch"] = map[string]any{"id": launchedID}
	}
	for _, source := range []string{"org_source", "org_test", ""} {
		t.Run("from "+source, func(t *testing.T) {
			api, srv := newImportAPI(t)
			configure(api, func(a *importAPI) { a.lists["12"] = []int{1, 2} })
			path := importFile(t, source, needs)
			res := run(t, srv.URL, "", "--yes", "blueprint", "import", path)
			if res.code != 7 {
				t.Errorf("exit = %d, want 7; stderr=%s", res.code, res.stderr)
			}
			for _, want := range []string{"nothing was imported, because org org_test does not have what the file needs, or you cannot see it: ",
				"blueprint " + launchedID + `, which step 3 ("wq4260 import step 3") launches`,
				`list 13 with its columns 3 and 4, which the field "wq4260 dropdown" on step 2 ("wq4260 import step 2") uses`,
				"put the new IDs in the file"} {
				if !strings.Contains(res.stderr, want) {
					t.Errorf("stderr missing %q:\n%s", want, res.stderr)
				}
			}
			if strings.Contains(res.stderr, "list 12") {
				t.Errorf("stderr names a list the org has:\n%s", res.stderr)
			}
			dry := run(t, srv.URL, "", "blueprint", "import", path, "--dry-run")
			want := "[dry-run] first check that org org_test has blueprint " + launchedID + ", list 12, list 13, and stop when one is missing\n"
			if dry.code != 0 || !strings.Contains(dry.stdout, want) {
				t.Errorf("dry run exit = %d, want 0 and\n%s\ngot:\n%s", dry.code, want, dry.stdout)
			}
			api.mu.Lock()
			if api.posts != 0 || len(api.templates) != 0 {
				t.Errorf("writes = %d, templates = %d, want nothing created", api.posts, len(api.templates))
			}
			api.mu.Unlock()

			// With both there, the import completes. List 13 is the org's own list of members.
			configure(api, func(a *importAPI) { a.blueprints[launchedID], a.systemLists["13"] = true, true })
			if res := run(t, srv.URL, "", "--yes", "blueprint", "import", path); res.code != 0 {
				t.Errorf("exit = %d, want 0 when the org has everything; stderr=%s", res.code, res.stderr)
			}
		})
	}
}

// Only an administrator sees every list of an org. Anybody else gets a warning about a
// list that they cannot see, and the API decides: it takes a list of the org, and
// refuses a field whose list is not there.
func TestBlueprintImportOfAListYouCannotSee(t *testing.T) {
	path := importFile(t, "org_test", func(_ map[string]any, steps []map[string]any) {
		capture(steps[1])["list"] = map[string]any{"id": 12, "label": 1, "key": 2}
	})
	const want = `you cannot see these in org org_test, so the import could not check them: list 12 with its columns 1 and 2, which the field "wq4260 dropdown" on step 2 ("wq4260 import step 2") uses. `
	for _, tc := range []struct {
		name   string
		role   string
		exists bool
		code   int
		warns  bool
	}{
		{"a colleague's list", "standard", true, 0, true},
		{"no such list", "standard", false, 7, true},
		{"an administrator sees it", "admin", true, 0, false},
		{"an administrator sees that it is not there", "admin", false, 7, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, srv := newImportAPI(t)
			configure(api, func(a *importAPI) {
				a.role, a.privateLists = tc.role, map[string]bool{"12": true}
				if tc.exists {
					a.lists["12"] = []int{1, 2}
				}
			})
			res := run(t, srv.URL, "", "--yes", "blueprint", "import", path)
			if res.code != tc.code || strings.Contains(res.stderr, want) != tc.warns {
				t.Errorf("exit = %d, want %d, and the warning = %t; stderr=%s", res.code, tc.code, tc.warns, res.stderr)
			}
			if stopped := strings.Contains(res.stderr, "nothing was imported"); stopped != (tc.code != 0 && !tc.warns) {
				t.Errorf("stopped before anything was made = %t; stderr=%s", stopped, res.stderr)
			}
		})
	}
}

// A field names two columns of its list. The API refuses a column of another list, so
// a list whose columns have other IDs stops the import too.
func TestBlueprintImportStopsWhenTheListHasOtherColumns(t *testing.T) {
	path := importFile(t, "org_source", func(_ map[string]any, steps []map[string]any) {
		capture(steps[1])["list"] = map[string]any{"id": 90, "label": 40, "key": 41}
	})
	const user = `of list 90, which the field "wq4260 dropdown" on step 2 ("wq4260 import step 2") uses. Make it there first`
	for _, tc := range []struct {
		columns []int
		missing string
	}{
		{[]int{300, 301}, ": columns 40 and 41 " + user},
		{[]int{40, 301}, ": column 41 " + user},
		{nil, ": columns 40 and 41 " + user},
		{[]int{41, 40, 42}, ""},
	} {
		api, srv := newImportAPI(t)
		configure(api, func(a *importAPI) { a.lists["90"] = tc.columns })
		res := run(t, srv.URL, "", "--yes", "blueprint", "import", path)
		api.mu.Lock()
		made := len(api.templates)
		api.mu.Unlock()
		if tc.missing == "" && (res.code != 0 || made != 1) {
			t.Errorf("columns %v: exit = %d, blueprints = %d, want 0 and 1; stderr=%s", tc.columns, res.code, made, res.stderr)
		}
		if tc.missing != "" && (res.code != 7 || made != 0 || !strings.Contains(res.stderr, tc.missing)) {
			t.Errorf("columns %v: exit = %d, blueprints = %d, want 7, none and %q; stderr=%s", tc.columns, res.code, made, tc.missing, res.stderr)
		}
	}
}

// A step can launch its own blueprint again. The import makes that blueprint, so it is
// not one that the org has to have, and the step launches the new one.
func TestBlueprintImportOfAStepThatLaunchesItsOwnBlueprint(t *testing.T) {
	for _, source := range []string{"org_source", "org_test"} {
		path := importFile(t, source, func(bp map[string]any, steps []map[string]any) {
			steps[2]["bp_to_launch"] = map[string]any{"id": bp["id"], "default_name_format": "Again after {{" + textAlias + "}}"}
		})
		api, srv := newImportAPI(t)
		configure(api, func(a *importAPI) { a.blueprints[importSource] = source == "org_test" })
		res := run(t, srv.URL, "", "--yes", "blueprint", "import", path, "-o", "json")
		if res.code != 0 {
			t.Fatalf("from %s: exit = %d, want 0; stderr=%s", source, res.code, res.stderr)
		}
		api.mu.Lock()
		id := importedID(t, res.stdout)
		tpl := api.templates[id]
		launch, _ := tpl.steps[2].body["bp_to_launch"].(map[string]any)
		if want := fmt.Sprintf("Again after {{%s}}", tpl.steps[0].captures[0]["alias"]); launch["id"] != id || launch["default_name_format"] != want {
			t.Errorf("from %s: step 3 launches %v, want %s with the name %q", source, launch, id, want)
		}
		api.mu.Unlock()
		if dry := run(t, srv.URL, "", "--dry-run", "blueprint", "import", path); dry.code != 0 || strings.Contains(dry.stdout, importSource) {
			t.Errorf("from %s: the dry run looks for the blueprint itself: exit = %d\n%s", source, dry.code, dry.stdout)
		}
	}
}

// Back into the org it came from, a file is checked too: what has left the org
// since the export is left off with a warning.
func TestBlueprintImportSameOrgLeavesOffWhatIsGone(t *testing.T) {
	path := importFile(t, "org_test", func(bp map[string]any, steps []map[string]any) {
		bp["default_tag"] = "tag_gone"
		steps[0]["assignees"], steps[0]["groups"] = []any{123, 456}, []any{"grp_gone"}
		steps[1]["guests"] = []any{"member123@example.com", "outsider@elsewhere.example"}
	})
	api, srv := newImportAPI(t)
	setMembers(api, []string{"123"}, nil)
	res := run(t, srv.URL, "", "--yes", "blueprint", "import", path, "-o", "json")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	for _, want := range []string{
		"warning: the import leaves off 2 assignee(s) that are not in org org_test: user 456 on step 1",
		"warning: the import leaves off the default tag tag_gone, which is not in org org_test",
		"warning: the import leaves off 1 guest(s) that org org_test would refuse: guest member123@example.com on step 2",
	} {
		if !strings.Contains(res.stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, res.stderr)
		}
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	id := importedID(t, res.stdout)
	if got := stepGuests(t, api, id)[1]; got != "[outsider@elsewhere.example]" {
		t.Errorf("step 2 guests = %s, want the guest who is no member", got)
	}
}

// One warning names each setting that works from the moment of the import, and
// shows no address. The settings are kept.
func TestBlueprintImportNamesWhatIsLive(t *testing.T) {
	path := importFile(t, "org_source", func(bp map[string]any, steps []map[string]any) {
		bp["webhook"], bp["is_public"], bp["is_public_kickoff"] = "https://hooks.example/a?key=s3cret", true, true
		steps[1]["webhook"] = "https://hooks.example/b?key=s3cret"
		steps[2]["webhook_step_url"] = "https://hooks.example/d?key=s3cret"
	})
	want := `warning: these settings work in org org_test right after the import: the blueprint's webhook address, the webhook address of step 2 ("wq4260 import step 2"), ` +
		`the webhook address of step 3 ("wq4260 import step 3"), ` +
		"the public library switch, the public kick-off form switch. Take out of the file what should not"
	api, srv := newImportAPI(t)
	for _, flag := range []string{"--dry-run", "--yes"} {
		res := run(t, srv.URL, "", flag, "blueprint", "import", path)
		if res.code != 0 || !strings.Contains(res.stderr, want+"\n") || strings.Contains(res.stderr+res.stdout, "s3cret") {
			t.Errorf("%s: exit = %d, want 0 and\n%s\ngot:\n%s", flag, res.code, want, res.stderr)
		}
	}
	plain := run(t, srv.URL, "", "--dry-run", "blueprint", "import", importFile(t, "org_source", nil))
	if strings.Contains(plain.stderr, "right after the import") {
		t.Errorf("a file with nothing live should not warn:\n%s", plain.stderr)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if got := templateField(t, api, "bp_imp_1", "webhook"); got != `"https://hooks.example/a?key=s3cret"` {
		t.Errorf("webhook = %s, want it kept", got)
	}
}

// A blueprint that was published is published after the import, and a draft gets a
// warning with the command. When the publish fails, the import says so as an error,
// also with --quiet, and exits with code 9, because the new blueprint is there.
func TestBlueprintImportPublishesAPublishedBlueprint(t *testing.T) {
	versions := func(enabled, published bool) string {
		return importFile(t, "org_source", func(bp map[string]any, _ []map[string]any) {
			bp["dual_version_enabled"], bp["is_published_state"] = enabled, published
		})
	}
	const command = "tallyfy blueprint publish bp_imp_1"
	for _, tc := range []struct {
		name               string
		enabled, published bool
		refused, denied    bool
		publishes          int
		message            string
		code               int
	}{
		{"published", true, true, false, false, 1, "", 0},
		{"a draft", true, false, false, false, 0, "warning: the new blueprint is a draft, like the original, so it cannot be launched before: " + command, 0},
		{"no versions", false, true, false, false, 0, "", 0},
		{"refused by the API", true, true, true, false, 0, "the new blueprint is a draft, because it could not be published: ", 9},
		{"denied by a rule", true, true, false, true, 0, "could not be published: permission denied for Blueprint(publish)", 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, srv := newImportAPI(t)
			configure(api, func(a *importAPI) { a.failPublish = tc.refused })
			args := []string{"--yes", "blueprint", "import", versions(tc.enabled, tc.published)}
			if tc.denied {
				args = append([]string{"--settings", `{"permissions":{"deny":["Blueprint(publish)"]}}`}, args...)
			}
			// The dry run says the same, except what only the API can refuse.
			dry := run(t, srv.URL, "", append([]string{"--dry-run"}, args...)...)
			publishes := strings.Contains(dry.stdout, "[dry-run] then publish the new blueprint, because the original was published (PUT /organizations/org_test/checklists/{new id}/publish)\n")
			if !tc.refused && (dry.code != tc.code || !strings.Contains(dry.stderr, strings.TrimSuffix(tc.message, "bp_imp_1"))) || publishes != (tc.enabled && tc.published && !tc.denied) {
				t.Errorf("dry run: exit = %d, want %d, the publish call when there will be one, and %q:\n%s%s", dry.code, tc.code, tc.message, dry.stdout, dry.stderr)
			}
			res := run(t, srv.URL, "", args...)
			if res.code != tc.code || !strings.Contains(res.stdout, "bp_imp_1") {
				t.Fatalf("exit = %d, want %d and the new blueprint; stdout=%s stderr=%s", res.code, tc.code, res.stdout, res.stderr)
			}
			if quiet := run(t, srv.URL, "", append([]string{"--quiet"}, args...)...); quiet.code != tc.code || strings.Contains(quiet.stderr, "could not be published") != (tc.code != 0) {
				t.Errorf("with --quiet: exit = %d, want %d; stderr=%s", quiet.code, tc.code, quiet.stderr)
			}
			api.mu.Lock()
			defer api.mu.Unlock()
			if len(api.published) != 2*tc.publishes {
				t.Errorf("published %v, want %d in each of the two runs", api.published, tc.publishes)
			}
			if !strings.Contains(res.stderr, tc.message) || strings.Contains(res.stderr, command) != (tc.message != "") {
				t.Errorf("want %q with the command:\n%s", tc.message, res.stderr)
			}
		})
	}
}

// The API has reasons of its own to refuse a guest. The import leaves that guest
// off, keeps the others, makes the step, and says so with what the API said. When the
// API names no guest, all of the step are left off, and the warning says why.
func TestBlueprintImportLeavesOffAGuestTheAPIRefuses(t *testing.T) {
	path := importFile(t, "org_source", func(_ map[string]any, steps []map[string]any) {
		steps[0]["guests"] = []any{"Bot@Elsewhere.example", "pat@elsewhere.example", "sam@nomail.example"}
		steps[1]["guests"] = []any{"a.kim@acme.example", "kim@acme.example.org", "kim@acme.example", "pat@elsewhere.example"}
		steps[2]["guests"] = []any{"odd@elsewhere.example", "pat@elsewhere.example"}
	})
	api, srv := newImportAPI(t)
	configure(api, func(a *importAPI) {
		a.refusedGuests["bot@elsewhere.example"] = `"bot@elsewhere.example": You can not use a bot email address.`
		a.refusedGuests["sam@nomail.example"] = `The domain "nomail.example" does not appear to accept mail, so "sam@nomail.example" cannot receive an invitation.`
		a.refusedGuests["kim@acme.example"] = "You cannot add kim@acme.example as a guest because their email domain matches one of your company domains - acme.example. You need to invite them as a member instead."
		a.refusedGuests["odd@elsewhere.example"] = "Invalid email address" // names nobody
	})
	res := run(t, srv.URL, "", "--yes", "blueprint", "import", path, "-o", "json")
	if res.code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if got, want := stepGuests(t, api, importedID(t, res.stdout)), []string{"[pat@elsewhere.example]", "[a.kim@acme.example kim@acme.example.org pat@elsewhere.example]", "[]"}; !reflect.DeepEqual(got, want) {
		t.Errorf("guests = %q, want %q", got, want)
	}
	if n := strings.Count(res.stderr, "warning: the API did not take"); n != 1 {
		t.Errorf("warnings = %d, want 1:\n%s", n, res.stderr)
	}
	for _, want := range []string{"warning: the API did not take a step with these 5 guest(s), so the import leaves them off: ",
		`guest Bot@Elsewhere.example on step 1 ("wq4260 import step 1") ("bot@elsewhere.example": You can not use a bot email address.)`,
		`guest sam@nomail.example on step 1`, `guest kim@acme.example on step 2 ("wq4260 import step 2") (You cannot add kim@acme.example as a guest`,
		`guest odd@elsewhere.example on step 3 ("wq4260 import step 3") (the API refused a guest of this step and did not say which: Invalid email address)`,
		`guest pat@elsewhere.example on step 3`} {
		if !strings.Contains(res.stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, res.stderr)
		}
	}
}

// An export says when its file holds email addresses of guests or webhook addresses,
// with a count and no address.
func TestBlueprintExportSaysWhatIsPrivate(t *testing.T) {
	api, srv := newImportAPI(t)
	if res := run(t, srv.URL, "", "blueprint", "export", importSource); res.code != 0 || len(warnings(res.stderr)) != 0 {
		t.Errorf("exit = %d, want 0 and no warning; stderr=%s", res.code, res.stderr)
	}
	configure(api, func(a *importAPI) {
		a.source["webhook"] = json.RawMessage(`"https://hooks.example/a?key=s3cret"`)
		a.source["automated_actions"] = json.RawMessage(`[{"id":"a1","then_actions":[{"webhook_url":"https://hooks.example/c?key=s3cret","assignees":null},
			{"webhook_url":null,"assignees":{"users":[1],"guests":["kim@elsewhere.example"]}}]}]`)
		var steps struct {
			Data []map[string]any `json:"data"`
		}
		_ = json.Unmarshal(a.source["steps"], &steps)
		steps.Data[0]["guests"] = []any{"pat@elsewhere.example", "sam@elsewhere.example"}
		steps.Data[1]["webhook_step_url"] = "https://hooks.example/d?key=s3cret"
		a.source["steps"], _ = json.Marshal(steps)
	})
	out := filepath.Join(t.TempDir(), "export.json")
	res := run(t, srv.URL, "", "blueprint", "export", importSource, "--out", out)
	want := "warning: the file holds 3 guest email address(es) and 3 webhook address(es), which can carry a secret, so keep it private\n"
	if res.code != 0 || res.stderr != want {
		t.Errorf("exit = %d, stderr = %q, want %q", res.code, res.stderr, want)
	}
}

// The API stores the blueprint's title a second time for its kick-off form. An export
// leaves that copy out, so a title that is changed in the file reaches the form of the
// imported blueprint too. A title of the form's own is kept.
func TestBlueprintExportLeavesOutACopyOfTheTitle(t *testing.T) {
	api, srv := newImportAPI(t)
	var title string
	_ = json.Unmarshal(api.source["title"], &title)
	for kickoffTitle, want := range map[string]string{title: "", "Tell us about the customer": `"Tell us about the customer"`} {
		configure(api, func(a *importAPI) { a.source["kickoff_title"], _ = json.Marshal(kickoffTitle) })
		out := filepath.Join(t.TempDir(), "export.json")
		if res := run(t, srv.URL, "", "blueprint", "export", importSource, "--out", out); res.code != 0 {
			t.Fatalf("export: exit = %d; stderr=%s", res.code, res.stderr)
		}
		var exported map[string]json.RawMessage
		if data, err := os.ReadFile(out); err != nil || json.Unmarshal(data, &exported) != nil {
			t.Fatalf("the export is not JSON: %v", err)
		}
		if got := string(exported["kickoff_title"]); got != want || len(exported) < 10 || len(exported["steps"]) == 0 {
			t.Errorf("kickoff_title = %s, want %s, and everything else kept: %d keys", got, want, len(exported))
		}
	}
}
