package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// importNeed is something the org has to have before the import starts: a
// blueprint that a step launches, or a list that a form field takes its options
// from. The API refuses the step or the field without it, and by then the new
// blueprint exists.
type importNeed struct {
	id    string
	where string // what in the file needs it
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
	return fmt.Sprintf("nothing was imported, because org %s does not have what the file needs, or you cannot see it: %s. Make it there first and put its ID in the file, or take it out of the file",
		e.org, strings.Join(e.missing, ", "))
}

func (p *importPlan) needs() importNeeds {
	n := importNeeds{lists: listNeeds(p.template["prerun"], "the kick-off field", "")}
	for i, s := range p.steps {
		where := fmt.Sprintf("step %d (%q)", i+1, s.title)
		var launch struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(s.body["bp_to_launch"], &launch) == nil && launch.ID != "" {
			n.blueprints = append(n.blueprints, importNeed{launch.ID, fmt.Sprintf("blueprint %s, which %s launches", launch.ID, where)})
		}
		n.lists = append(n.lists, listNeeds(s.body["captures"], "the field", " on "+where)...)
	}
	return n
}

// listNeeds returns the lists that the form fields in raw take their options from.
func listNeeds(raw json.RawMessage, kind, where string) []importNeed {
	var fields []struct {
		Label string `json:"label"`
		List  struct {
			ID json.RawMessage `json:"id"`
		} `json:"list"`
	}
	_ = json.Unmarshal(raw, &fields)
	var needs []importNeed
	for _, f := range fields {
		if id := idKey(f.List.ID); id != "" {
			needs = append(needs, importNeed{id, fmt.Sprintf("list %s, which %s %q%s uses", id, kind, f.Label, where)})
		}
	}
	return needs
}

// checkNeeds stops the import when org does not have a blueprint or a list that the
// file needs.
func checkNeeds(cctx context.Context, ctx *Context, org string, n importNeeds) error {
	has := map[string]bool{}
	if len(n.blueprints) > 0 {
		found, err := ctx.API.BlueprintsExist(cctx, org, needIDs(n.blueprints))
		if err != nil {
			return err
		}
		has = found
	}
	hasList := map[string]bool{}
	for _, id := range needIDs(n.lists) {
		found, err := ctx.API.ListExists(cctx, org, id)
		if err != nil {
			return err
		}
		hasList[id] = found
	}
	var missing []string
	for _, b := range n.blueprints {
		if !has[b.id] {
			missing = append(missing, b.where)
		}
	}
	for _, l := range n.lists {
		if !hasList[l.id] {
			missing = append(missing, l.where)
		}
	}
	if len(missing) > 0 {
		return &importMissingError{org: org, missing: missing}
	}
	return nil
}
