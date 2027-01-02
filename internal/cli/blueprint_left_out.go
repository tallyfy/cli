package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// notInExportField is the key `blueprint export` adds to say how many things of the
// blueprint the file does not hold, so an import can name them.
const notInExportField = "not_in_export"

// notInExport counts them. An import makes none of them.
type notInExport struct {
	JobTitles   int `json:"job_titles"`
	Tags        int `json:"tags"`
	Permissions int `json:"permissions"`
	SharedWith  int `json:"shared_with"`
	Watchers    int `json:"watchers"`
	Files       int `json:"files"`
}

// readNotInExport reads the blueprint a second time, with the things the file does
// not hold. They stay out of the file, because most are names and IDs of people.
func readNotInExport(cctx context.Context, ctx *Context, org, id string) (*notInExport, error) {
	_, raw, err := ctx.API.GetBlueprint(cctx, org, id, []string{"tags", "permissions", "member_watchers", "guest_watchers", "assets",
		"steps", "steps.roles", "steps.tags", "steps.assets"})
	if err != nil {
		return nil, err
	}
	var bp struct {
		Tags           json.RawMessage `json:"tags"`
		Permissions    json.RawMessage `json:"permissions"`
		MemberWatchers json.RawMessage `json:"member_watchers"`
		GuestWatchers  json.RawMessage `json:"guest_watchers"`
		Assets         json.RawMessage `json:"assets"`
		Steps          json.RawMessage `json:"steps"`
	}
	if err := json.Unmarshal(raw, &bp); err != nil {
		return nil, err
	}
	count := func(raw json.RawMessage) int {
		items, _ := includeItems(raw)
		return len(items)
	}
	n := &notInExport{
		Tags:     count(bp.Tags),
		Watchers: count(bp.MemberWatchers) + count(bp.GuestWatchers),
		Files:    count(bp.Assets),
	}
	// Each right has a list of members and a list of groups, both empty while every
	// member has that right. Two more lists hold the guests and guest groups the
	// blueprint is shared with, and those limit nobody.
	var rights struct {
		Data map[string][]json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(bp.Permissions, &rights)
	limited := map[string]bool{}
	for right, who := range rights.Data {
		switch {
		case strings.Contains(right, "_guest"):
			n.SharedWith += len(who)
		case len(who) > 0:
			limited[strings.TrimSuffix(right, "_group")] = true
		}
	}
	n.Permissions = len(limited)
	steps, err := includeItems(bp.Steps)
	if err != nil {
		return nil, err
	}
	for _, s := range steps {
		var step struct {
			Roles  json.RawMessage `json:"roles"`
			Tags   json.RawMessage `json:"tags"`
			Assets json.RawMessage `json:"assets"`
		}
		_ = json.Unmarshal(s, &step)
		n.JobTitles += count(step.Roles)
		n.Tags += count(step.Tags)
		n.Files += count(step.Assets)
	}
	return n, nil
}

// leftOut returns one line for each kind of thing the new blueprint will not have,
// although the original had it.
func (p *importPlan) leftOut(org string) []string {
	var lines []string
	if p.automations > 0 {
		lines = append(lines, fmt.Sprintf("the file has %d automation(s), and import does not re-create automations yet, so add them again in Tallyfy", p.automations))
	}
	add := func(n int, what string) {
		if n > 0 {
			lines = append(lines, fmt.Sprintf("the original had "+what+", and the import does not carry them over, so add them in Tallyfy", n))
		}
	}
	if n := p.notInFile; n != nil {
		add(n.JobTitles, "%d job title(s) on its steps")
		add(n.Tags, "%d tag(s) on the blueprint and its steps")
		add(n.Watchers, "%d default watcher(s)")
		add(n.Files, "%d attached file(s)")
		add(n.SharedWith, "%d guest(s) or guest group(s) it was shared with")
		if n.Permissions > 0 {
			lines = append(lines, fmt.Sprintf("the original had limits on who can use it, and the import does not carry them over. The new blueprint starts with the default access of org %s, which can be every member", org))
		}
	} else if p.exported {
		lines = append(lines, "the file does not say whether the original had job titles, tags, default watchers, attached files, guests it was shared with or limits on who can use it, and the import carries none of them over. Export it again to know")
	}
	add(p.customValues, "custom field values in %d place(s)")
	add(p.webhookEvents, "a choice of webhook events in %d place(s)")
	if p.inFolder {
		lines = append(lines, "the original was in a folder, and the new blueprint is in none")
	}
	return lines
}

// toCheck returns one line for each thing that the import takes from the file as it
// is, and that may not be right for the new blueprint.
func (p *importPlan) toCheck(org string) []string {
	var lines []string
	title, formTitle := idKey(p.template["title"]), idKey(p.template["kickoff_title"])
	if p.exported && p.notInFile == nil && formTitle != "" && formTitle != title {
		lines = append(lines, fmt.Sprintf("the kick-off form gets the title %q, and the blueprint gets %q. This file has no count of what it leaves out. Files from version 0.1.6 or earlier have none, and they can hold an old copy of the blueprint's title there. When the form should have the title of the blueprint, take kickoff_title out of the file", formTitle, title))
	}
	if user := idKey(p.template["kickoff_sharing_user_id"]); user != "" {
		lines = append(lines, fmt.Sprintf("the file names user %s as the member who shares the public kick-off form, and the import does not check that this is a member of org %s. When it is not, the form runs as the owner of the new blueprint, so choose the member in Tallyfy", user, org))
	}
	return lines
}

// objects calls f for v and everything in it that is a JSON object: the blueprint,
// its steps, their form fields, its automations and their actions.
func objects(v any, f func(map[string]any)) {
	switch v := v.(type) {
	case []any:
		for _, item := range v {
			objects(item, f)
		}
	case map[string]any:
		f(v)
		for _, item := range v {
			objects(item, f)
		}
	}
}

// readLeftOut counts what the file holds and the API takes only on other routes, and
// what the export counted for it.
func (p *importPlan) readLeftOut(data []byte) {
	var bp map[string]any
	_ = json.Unmarshal(data, &bp)
	objects(bp, func(o map[string]any) {
		if values, _ := o["custom_fields"].(map[string]any); len(values) > 0 {
			p.customValues++
		}
		if o["webhook_events"] != nil {
			p.webhookEvents++
		}
	})
	_, p.exported = bp["id"]
	p.inFolder = bp["folder_id"] != nil
	var counted struct {
		NotInExport *notInExport `json:"not_in_export"`
	}
	_ = json.Unmarshal(data, &counted)
	p.notInFile = counted.NotInExport
}

// live names the settings in the file that work from the moment the import makes
// the new blueprint. It never shows a webhook address, which can carry a secret.
func (p *importPlan) live() []string {
	var names []string
	on := func(key string) bool {
		var yes bool
		return json.Unmarshal(p.template[key], &yes) == nil && yes
	}
	if idKey(p.template["webhook"]) != "" {
		names = append(names, "the blueprint's webhook address")
	}
	for i, s := range p.steps {
		if idKey(s.body["webhook"]) != "" || idKey(s.body["webhook_step_url"]) != "" {
			names = append(names, fmt.Sprintf("the webhook address of step %d (%q)", i+1, s.title))
		}
	}
	if on("is_public") {
		names = append(names, "the public library switch")
	}
	if on("is_public_kickoff") {
		names = append(names, "the public kick-off form switch")
	}
	return names
}

// privateData says how many addresses an exported file holds that should not be
// public, or "" when it holds none.
func privateData(raw json.RawMessage) string {
	var bp any
	_ = json.Unmarshal(raw, &bp)
	guests, webhooks := 0, 0
	objects(bp, func(o map[string]any) {
		emails, _ := o["guests"].([]any)
		guests += len(emails)
		for _, key := range []string{"webhook", "webhook_url", "webhook_step_url"} {
			if address, _ := o[key].(string); address != "" {
				webhooks++
			}
		}
	})
	var parts []string
	if guests > 0 {
		parts = append(parts, fmt.Sprintf("%d guest email address(es)", guests))
	}
	if webhooks > 0 {
		parts = append(parts, fmt.Sprintf("%d webhook address(es), which can carry a secret", webhooks))
	}
	return strings.Join(parts, " and ")
}
