package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/tallyfy/cli/pkg/tallyfy"
)

// importNeed is something the org has to have before the import starts: a
// blueprint that a step launches, or a list that a form field takes its options
// from. The API refuses the step or the field without it, and by then the new
// blueprint exists.
type importNeed struct {
	id      string
	columns []string // the columns of a list that the form field names
	user    string   // what in the file needs it, and how
}

// importNeeds is every blueprint and list the file needs.
type importNeeds struct {
	blueprints []importNeed
	lists      []importNeed
}

func (n importNeeds) any() bool { return len(n.blueprints)+len(n.lists) > 0 }

// describe names them, for the dry run.
func (n importNeeds) describe() string {
	var parts []string
	for _, kind := range []struct {
		name  string
		needs []importNeed
	}{{"blueprint", n.blueprints}, {"list", n.lists}} {
		for _, id := range needIDs(kind.needs) {
			parts = append(parts, kind.name+" "+id)
		}
	}
	return strings.Join(parts, ", ")
}

// needIDs returns each ID once, in the order of the file.
func needIDs(needs []importNeed) []string {
	var ids []string
	seen := map[string]bool{}
	for _, n := range needs {
		if !seen[n.id] {
			seen[n.id] = true
			ids = append(ids, n.id)
		}
	}
	return ids
}

// importMissingError reports needs that the org does not have. Nothing was created,
// and the exit code is the one for a refused request.
type importMissingError struct {
	org     string
	missing []string
}

func (e *importMissingError) Error() string {
	return fmt.Sprintf("nothing was imported, because org %s does not have what the file needs, or you cannot see it: %s. Make it there first and put the new IDs in the file, or take it out of the file",
		e.org, strings.Join(e.missing, ", "))
}

func (p *importPlan) needs() importNeeds {
	n := importNeeds{lists: listNeeds(p.template["prerun"], "the kick-off field", "")}
	for i, s := range p.steps {
		where := fmt.Sprintf("step %d (%q)", i+1, s.title)
		var launch struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(s.body["bp_to_launch"], &launch)
		// A step can launch its own blueprint, which the import makes.
		if launch.ID != "" && launch.ID != p.sourceID {
			n.blueprints = append(n.blueprints, importNeed{id: launch.ID, user: where + " launches"})
		}
		n.lists = append(n.lists, listNeeds(s.body["captures"], "the field", " on "+where)...)
	}
	return n
}

// launchItself points each step that launches the blueprint of the file at the new
// blueprint instead.
func (p *importPlan) launchItself(newID string) {
	for _, s := range p.steps {
		var launch map[string]json.RawMessage
		if json.Unmarshal(s.body["bp_to_launch"], &launch) == nil && p.sourceID != "" && idKey(launch["id"]) == p.sourceID {
			launch["id"], _ = json.Marshal(newID)
			s.body["bp_to_launch"], _ = json.Marshal(launch)
		}
	}
}

// listNeeds returns the lists that the form fields in raw take their options from. A
// field names a column of the list for what it shows and one for what it stores.
func listNeeds(raw json.RawMessage, kind, where string) []importNeed {
	var fields []struct {
		Label string `json:"label"`
		List  struct {
			ID    json.RawMessage `json:"id"`
			Label json.RawMessage `json:"label"`
			Key   json.RawMessage `json:"key"`
		} `json:"list"`
	}
	_ = json.Unmarshal(raw, &fields)
	var needs []importNeed
	for _, f := range fields {
		id := idKey(f.List.ID)
		if id == "" {
			continue
		}
		need := importNeed{id: id, user: fmt.Sprintf("%s %q%s uses", kind, f.Label, where)}
		for _, column := range []string{idKey(f.List.Label), idKey(f.List.Key)} {
			if column != "" && !slices.Contains(need.columns, column) {
				need.columns = append(need.columns, column)
			}
		}
		needs = append(needs, need)
	}
	return needs
}

// columnNames is "column 1" or "columns 1 and 2".
func columnNames(ids []string) string {
	if len(ids) == 1 {
		return "column " + ids[0]
	}
	return "columns " + strings.Join(ids, " and ")
}

// missingList says what org lacks of a list that a form field uses, or "" when it has
// the list and its columns. list is nil when org does not have it.
func (n importNeed) missingList(list *tallyfy.List) string {
	if list == nil {
		what := "list " + n.id
		if len(n.columns) > 0 {
			what += " with its " + columnNames(n.columns)
		}
		return what + ", which " + n.user
	}
	missing := slices.DeleteFunc(slices.Clone(n.columns), list.HasColumn)
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("%s of list %s, which %s", columnNames(missing), n.id, n.user)
}

// checkNeeds stops the import when org does not have a blueprint, a list or a column
// of a list that the file needs.
func checkNeeds(cctx context.Context, ctx *Context, org string, n importNeeds) error {
	has := map[string]bool{}
	if len(n.blueprints) > 0 {
		found, err := ctx.API.BlueprintsExist(cctx, org, needIDs(n.blueprints))
		if err != nil {
			return err
		}
		has = found
	}
	lists := map[string]*tallyfy.List{}
	for _, id := range needIDs(n.lists) {
		list, err := ctx.API.FindList(cctx, org, id)
		if err != nil {
			return err
		}
		lists[id] = list
	}
	var missing []string
	for _, b := range n.blueprints {
		if !has[b.id] {
			missing = append(missing, fmt.Sprintf("blueprint %s, which %s", b.id, b.user))
		}
	}
	for _, l := range n.lists {
		if what := l.missingList(lists[l.id]); what != "" {
			missing = append(missing, what)
		}
	}
	if len(missing) > 0 {
		return &importMissingError{org: org, missing: missing}
	}
	return nil
}
