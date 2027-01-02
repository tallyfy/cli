package cli

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// A text names a form field by its alias, as {{ alias }}. A document names one by
// its ID, as data-field-id="'<id>. The API gives every new field a new alias and a
// new ID, so an import points both at the new field.
var (
	fieldVariable = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)
	documentField = regexp.MustCompile(`(data-field-id="')([a-z0-9]+)`)
)

// The keys of a blueprint and of a form field whose text can name a form field.
var (
	templateTextKeys = []string{"summary", "guidance", "kickoff_description", "default_process_name_format"}
	stepTextKeys     = []string{"title", "summary"}
	fieldTextKeys    = []string{"guidance", "default_value"}
)

// launchNameKey is where a step's bp_to_launch holds the name of the process it
// launches.
const launchNameKey = "default_name_format"

// formField is a form field, as the file or an API answer has it.
type formField struct {
	ID    string `json:"id"`
	Alias string `json:"alias"`
	Label string `json:"label"`
	Type  string `json:"field_type"`
}

func (f formField) same(g formField) bool {
	return f.Type == g.Type && strings.TrimSpace(f.Label) == strings.TrimSpace(g.Label)
}

func formFields(raw json.RawMessage) []formField {
	var fields []formField
	_ = json.Unmarshal(raw, &fields)
	return fields
}

// fieldRefs knows the form fields of the file, and the new field of each one made
// so far.
type fieldRefs struct {
	labels  map[string]string // alias or ID in the file -> label
	renamed map[string]string // alias or ID in the file -> the new one
}

func newFieldRefs(plan *importPlan) *fieldRefs {
	r := &fieldRefs{labels: map[string]string{}, renamed: map[string]string{}}
	r.know(plan.kickoff)
	for _, s := range plan.steps {
		r.know(s.fields)
	}
	return r
}

func (r *fieldRefs) know(fields []formField) {
	for _, f := range fields {
		for _, key := range []string{f.ID, f.Alias} {
			if key != "" {
				r.labels[key] = f.Label
			}
		}
	}
}

// made pairs the fields of the file with the ones in an API answer. The API keeps
// their order, type and label.
func (r *fieldRefs) made(inFile []formField, answer json.RawMessage) {
	left := formFields(answer)
	for _, old := range inFile {
		for i, f := range left {
			if !old.same(f) || f.ID == "" || f.Alias == "" {
				continue
			}
			if old.ID != "" {
				r.renamed[old.ID] = f.ID
			}
			if old.Alias != "" {
				r.renamed[old.Alias] = f.Alias
			}
			left = append(left[:i:i], left[i+1:]...)
			break
		}
	}
}

// text points each reference in s at the new field, if that field is made.
func (r *fieldRefs) text(s string) string {
	s = fieldVariable.ReplaceAllStringFunc(s, func(ref string) string {
		if alias := r.renamed[fieldVariable.FindStringSubmatch(ref)[1]]; alias != "" {
			return "{{" + alias + "}}"
		}
		return ref
	})
	return documentField.ReplaceAllStringFunc(s, func(ref string) string {
		m := documentField.FindStringSubmatch(ref)
		if id := r.renamed[m[2]]; id != "" {
			return m[1] + id
		}
		return ref
	})
}

// json is text for a JSON value. Any other value than a string stays as it is.
func (r *fieldRefs) json(raw json.RawMessage) json.RawMessage {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return raw
	}
	now := r.text(s)
	if now == s {
		return raw
	}
	b, _ := json.Marshal(now)
	return b
}

// changed returns the given texts of obj that name a field whose new name is known.
func (r *fieldRefs) changed(obj map[string]json.RawMessage, keys []string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for _, k := range keys {
		if now := r.json(obj[k]); string(now) != string(obj[k]) {
			out[k] = now
		}
	}
	return out
}

// step is changed for a step: its own texts and the name of the process it
// launches.
func (r *fieldRefs) step(body map[string]json.RawMessage) map[string]json.RawMessage {
	out := r.changed(body, stepTextKeys)
	var launch map[string]json.RawMessage
	if json.Unmarshal(body["bp_to_launch"], &launch) == nil {
		if name, ok := r.changed(launch, []string{launchNameKey})[launchNameKey]; ok {
			launch[launchNameKey] = name
			out["bp_to_launch"], _ = json.Marshal(launch)
		}
	}
	return out
}

// fields is raw, a list of form fields, with the texts of each field changed.
func (r *fieldRefs) fields(raw json.RawMessage) json.RawMessage {
	var fields []map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return raw
	}
	for _, f := range fields {
		for k, v := range r.changed(f, fieldTextKeys) {
			f[k] = v
		}
	}
	b, _ := json.Marshal(fields)
	return b
}

// old returns the labels of the file's fields that the texts still name by their
// old alias or ID.
func (r *fieldRefs) old(texts ...json.RawMessage) []string {
	var labels []string
	for _, raw := range texts {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			continue
		}
		var names []string
		for _, m := range fieldVariable.FindAllStringSubmatch(s, -1) {
			names = append(names, m[1])
		}
		for _, m := range documentField.FindAllStringSubmatch(s, -1) {
			names = append(names, m[2])
		}
		for _, name := range names {
			if label, inFile := r.labels[name]; inFile && r.renamed[name] != name {
				labels = append(labels, fmt.Sprintf("%q", label))
			}
		}
	}
	return labels
}

// oldPlaces returns each place of the new blueprint whose text still names a field
// of the old one. sent holds each step as it was created.
func (r *fieldRefs) oldPlaces(plan *importPlan, sent []map[string]json.RawMessage) []string {
	var places []string
	add := func(where string, texts ...json.RawMessage) {
		if labels := r.old(texts...); len(labels) > 0 {
			places = append(places, where+" names "+strings.Join(labels, ", "))
		}
	}
	addFields := func(raw json.RawMessage, kind, where string) {
		var fields []map[string]json.RawMessage
		_ = json.Unmarshal(raw, &fields)
		for _, f := range fields {
			var label string
			_ = json.Unmarshal(f["label"], &label)
			add(fmt.Sprintf("%s %q%s", kind, label, where), f["guidance"], f["default_value"])
		}
	}
	for _, k := range templateTextKeys {
		add("the blueprint's "+k, r.json(plan.template[k]))
	}
	addFields(plan.template["prerun"], "the kick-off field", "")
	for i, s := range plan.steps {
		where := fmt.Sprintf("step %d (%q)", i+1, s.title)
		var launch map[string]json.RawMessage
		_ = json.Unmarshal(s.body["bp_to_launch"], &launch)
		add(where, r.json(s.body["title"]), r.json(s.body["summary"]), r.json(launch[launchNameKey]))
		addFields(sent[i]["captures"], "the field", " on "+where)
	}
	return places
}
