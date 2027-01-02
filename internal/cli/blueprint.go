package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tallyfy/cli/internal/hooks"
	"github.com/tallyfy/cli/internal/output"
	"github.com/tallyfy/cli/pkg/tallyfy"
)

// blueprintImportStripFields are the server-managed fields removed from an
// exported blueprint before it is re-created via `blueprint import`, so a
// snapshot round-trips cleanly into any organization (workflows-as-code).
var blueprintImportStripFields = []string{
	"id", "owner_id", "created_by", "alias", "steps_count",
	"industry_tags", "topic_tags", "folder_id", "started_processes",
	"created_at", "last_updated", "archived_at",
}

func init() {
	register(func(root *cobra.Command) {
		cmd := &cobra.Command{
			Use:     "blueprint",
			Aliases: []string{"checklist"},
			Short:   "Manage blueprints (workflow templates; API name: checklist)",
			Long: `Manage blueprints - reusable workflow templates.

Tallyfy's app calls these "templates"; the API calls them "checklists". This
command answers to "blueprint" or "checklist". Use export/import to keep
blueprints in version control and promote them across organizations.`,
		}
		cmd.AddCommand(
			blueprintListCmd(),
			blueprintGetCmd(),
			blueprintCreateCmd(),
			blueprintUpdateCmd(),
			blueprintDeleteCmd(),
			blueprintCloneCmd(),
			blueprintPublishCmd(),
			blueprintExportCmd(),
			blueprintImportCmd(),
			blueprintStepsCmd(),
			blueprintAutomationCmd(),
		)
		root.AddCommand(cmd)
	})
}

func blueprintListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List blueprints",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			if err := ctx.Guard("Blueprint", "list", "", hooks.Payload{}); err != nil {
				return err
			}

			all, _ := cmd.Flags().GetBool("all")
			limit, _ := cmd.Flags().GetInt("limit")
			folder, _ := cmd.Flags().GetString("folder")
			status, _ := cmd.Flags().GetString("status")

			opts := tallyfy.ListOptions{All: all || limit > 0, Limit: limit}
			if limit > 0 {
				opts.PerPage = limit
			}
			extra := map[string]string{}
			if folder != "" {
				extra["folder_id"] = folder
			}
			if status != "" {
				extra["status"] = status
			}
			if len(extra) > 0 {
				opts.Extra = extra
			}

			bps, _, err := ctx.API.ListBlueprints(cmd.Context(), org, opts)
			if err != nil {
				return err
			}
			cols := []string{"ID", "TITLE", "STATUS", "STEPS", "UPDATED"}
			rows := make([][]string, 0, len(bps))
			items := make([]any, 0, len(bps))
			for i := range bps {
				b := bps[i]
				rows = append(rows, []string{b.ID, truncate(b.Title, 50), b.Status, b.StepsCount.String(), b.LastUpdated})
				items = append(items, b)
			}
			return ctx.RenderList(cols, rows, items)
		},
	}
	cmd.Flags().Bool("all", false, "fetch every page (default: first page only)")
	cmd.Flags().Int("limit", 0, "maximum blueprints to return (0 = server default page)")
	cmd.Flags().String("folder", "", "filter by folder ID")
	cmd.Flags().String("status", "", "filter by status")
	return cmd
}

func blueprintGetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get <id>",
		Short: "Show one blueprint",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			id := args[0]
			if err := ctx.Guard("Blueprint", "get", "", hooks.Payload{Resource: "blueprint", ID: id}); err != nil {
				return err
			}
			withArg, _ := cmd.Flags().GetString("with")
			b, raw, err := ctx.API.GetBlueprint(cmd.Context(), org, id, l6SplitCSV(withArg))
			if err != nil {
				return err
			}
			cols := []string{"ID", "TITLE", "STATUS", "SUMMARY", "STEPS", "CREATED"}
			row := []string{b.ID, b.Title, b.Status, b.Summary, b.StepsCount.String(), b.CreatedAt}
			var item any = b
			if len(raw) > 0 {
				item = raw
			}
			return ctx.RenderItem(cols, row, item)
		},
	}
	cmd.Flags().String("with", "steps", "comma-separated relationships to include (e.g. steps,automated_actions)")
	return cmd
}

func blueprintCreateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a blueprint",
		Long:  "Create a blueprint from --title/--summary, or from a JSON body via --from-file (\"-\" reads stdin).",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			fromFile, _ := cmd.Flags().GetString("from-file")
			title, _ := cmd.Flags().GetString("title")
			summary, _ := cmd.Flags().GetString("summary")
			bpType, _ := cmd.Flags().GetString("type")

			payload, err := blueprintWriteBody(fromFile, title, summary, bpType, "--title is required (or use --from-file)")
			if err != nil {
				return err
			}
			if err := ctx.Guard("Blueprint", "create", "", hooks.Payload{Resource: "blueprint"}); err != nil {
				return err
			}
			if ctx.DryRun {
				ctx.DryRunf("POST /organizations/%s/checklists %s", org, string(payload))
				return nil
			}
			b, raw, err := ctx.API.CreateBlueprint(cmd.Context(), org, payload)
			if err != nil {
				return err
			}
			return blueprintRenderResult(ctx, b, raw)
		},
	}
	cmd.Flags().String("title", "", "blueprint title")
	cmd.Flags().String("summary", "", "blueprint summary")
	cmd.Flags().String("type", "procedure", "blueprint type: procedure, form, or document")
	cmd.Flags().String("from-file", "", "read the full JSON body from a file (\"-\" for stdin)")
	return cmd
}

func blueprintUpdateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Update a blueprint",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			id := args[0]
			fromFile, _ := cmd.Flags().GetString("from-file")
			title, _ := cmd.Flags().GetString("title")
			summary, _ := cmd.Flags().GetString("summary")

			payload, err := blueprintWriteBody(fromFile, title, summary, "", "provide --title, --summary, or --from-file")
			if err != nil {
				return err
			}
			if err := ctx.Guard("Blueprint", "update", "", hooks.Payload{Resource: "blueprint", ID: id}); err != nil {
				return err
			}
			if ctx.DryRun {
				ctx.DryRunf("PUT /organizations/%s/checklists/%s %s", org, id, string(payload))
				return nil
			}
			b, err := ctx.API.UpdateBlueprint(cmd.Context(), org, id, payload)
			if err != nil {
				return err
			}
			return blueprintRenderResult(ctx, b, b.Raw)
		},
	}
	cmd.Flags().String("title", "", "new title")
	cmd.Flags().String("summary", "", "new summary")
	cmd.Flags().String("from-file", "", "read the full JSON body from a file (\"-\" for stdin)")
	return cmd
}

func blueprintDeleteCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete (archive) a blueprint",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			id := args[0]
			payload := hooks.Payload{Resource: "blueprint", ID: id}
			if err := ctx.Guard("Blueprint", "delete", hooks.PreDelete, payload); err != nil {
				return err
			}
			if ctx.DryRun {
				ctx.DryRunf("DELETE /organizations/%s/checklists/%s", org, id)
				return nil
			}
			if err := ctx.ConfirmDestructive(fmt.Sprintf("delete blueprint %s", id)); err != nil {
				return err
			}
			if err := ctx.API.DeleteBlueprint(cmd.Context(), org, id); err != nil {
				return err
			}
			ctx.FirePost(hooks.PostDelete, payload, "Blueprint", "delete")
			ctx.Infof("deleted blueprint %s\n", id)
			return nil
		},
	}
	return cmd
}

func blueprintCloneCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "clone <id>",
		Short: "Clone a blueprint within the organization",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			id := args[0]
			title, _ := cmd.Flags().GetString("title")
			if err := ctx.Guard("Blueprint", "clone", "", hooks.Payload{Resource: "blueprint", ID: id}); err != nil {
				return err
			}
			if ctx.DryRun {
				ctx.DryRunf("POST /organizations/%s/checklists/%s/clone title=%q", org, id, title)
				return nil
			}
			b, err := ctx.API.CloneBlueprint(cmd.Context(), org, id, title)
			if err != nil {
				return err
			}
			return blueprintRenderResult(ctx, b, b.Raw)
		},
	}
	cmd.Flags().String("title", "", "title for the cloned blueprint (optional)")
	return cmd
}

func blueprintPublishCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "publish <id>",
		Short: "Publish a blueprint",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			id := args[0]
			if err := ctx.Guard("Blueprint", "publish", "", hooks.Payload{Resource: "blueprint", ID: id}); err != nil {
				return err
			}
			if ctx.DryRun {
				ctx.DryRunf("PUT /organizations/%s/checklists/%s/publish", org, id)
				return nil
			}
			if err := ctx.API.PublishBlueprint(cmd.Context(), org, id); err != nil {
				return err
			}
			ctx.Infof("published blueprint %s\n", id)
			return nil
		},
	}
}

func blueprintExportCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "export <id>",
		Short: "Export a blueprint to JSON (git-committable)",
		Long: `Fetch a blueprint with its steps, milestones and automated actions and write the
JSON to stdout, or to --out. ` + "`tallyfy blueprint import`" + ` reads this form.

Two keys come before the API's own:
  exported_from_org  the org the file comes from
  not_in_export      how many job titles, tags, default watchers, attached files
                     and limits on access the blueprint has, and how many guests
                     and guest groups it is shared with (shared_with). The file
                     does not hold them, so an import can only say that they are
                     missing.

The file holds a title for the kick-off form only when it differs from the title
of the blueprint. Without one, the form of an imported blueprint takes the title
that the file gives the blueprint.

The file can hold email addresses of guests and webhook addresses. The command
says so when it does, because such a file should not go into a public place.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			id := args[0]
			if err := ctx.Guard("Blueprint", "export", "", hooks.Payload{Resource: "blueprint", ID: id}); err != nil {
				return err
			}
			// "stages" carries the milestone titles, so an import can re-create
			// them; the steps only carry each one's stage_id.
			_, raw, err := ctx.API.GetBlueprint(cmd.Context(), org, id, []string{"steps", "automated_actions", "stages"})
			if err != nil {
				return err
			}
			out, _ := cmd.Flags().GetString("out")
			if n, err := readNotInExport(cmd.Context(), ctx, org, id); err != nil {
				ctx.warnf("could not count what the file leaves out, such as job titles and tags: %v", err)
			} else {
				raw = withFirstKey(raw, notInExportField, n)
			}
			if private := privateData(raw); private != "" {
				ctx.warnf("the file holds %s, so keep it private", private)
			}
			raw = withFirstKey(raw, exportOrgField, org)
			// The API stores the title a second time for the kick-off form. Without the
			// copy, a title that is changed in the file reaches the form too.
			var titles struct {
				Blueprint string `json:"title"`
				Kickoff   string `json:"kickoff_title"`
			}
			if json.Unmarshal(raw, &titles) == nil && titles.Kickoff == titles.Blueprint {
				raw = withoutKey(raw, "kickoff_title")
			}
			return l6WritePrettyJSON(raw, out)
		},
	}
	cmd.Flags().String("out", "", "write to this file instead of stdout")
	return cmd
}

func blueprintImportCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "import <file>",
		Short: "Import a blueprint from an exported JSON file",
		Long: `Create a blueprint from a JSON file produced by "blueprint export" ("-" reads stdin).

Server-managed fields (id, owner_id, created_by, alias, steps_count,
industry_tags, topic_tags, folder_id, started_processes, created_at,
last_updated, archived_at) are stripped before POST so the snapshot re-creates
cleanly. Combine with --org to promote a blueprint into another organization
(workflows-as-code).

The API's template create takes no steps, so the import creates the template
with its kick-off fields, saves the blueprint's own users and groups with a
template edit (the create checks them but does not save them), then creates
its milestones, then each step in the file's order with its form fields,
puts each step back under its milestone, and re-points any deadline that
counts from another step at the new copy of that step. If a request fails
part way, the error names the blueprint that was created so you can delete it.

Variables in the texts, and the form fields in the text of a document, point at
the new fields after the import. A step that launches its own blueprint launches
the new one. The import does not change the text of a form field after it makes the
field. When that text names a field that is made later or together with it, such as
another field of the same step or another kick-off field, a warning names the place,
so that you can change it in Tallyfy.

Before it creates anything, the import checks these things of the file against the
org, also when the file comes from that same org. It stops with exit code 7 when a
step launches another blueprint that the org does not have, or a form field uses a
list, or a column of it, that the org does not have. Only an administrator sees every
list of an org. For anybody else a list that they cannot see gets a warning, and the
API refuses the field when the org does not have the list.

It leaves off these when the org would refuse them, with one warning for each kind
naming every one it left off:
  - users and groups assigned to the blueprint or to a step that are not
    members or groups of that org
  - the blueprint's default tag, when that org does not have it
  - the member who shares its public kick-off form, when they are not a member of
    that org. Choose another one in Tallyfy, because a public form needs one
  - the blueprint's default folder and a kick-off form it borrows from another
    blueprint, when the file comes from another org or does not name its org
  - the setting that asks for a tag or a folder at every launch (tag_process,
    folderize_process), together with the default tag or the default folder
  - step guests whose email belongs to a member of that org, or is at a
    company domain of that org while it has single sign-on turned on
A guest that the API refuses for another reason is left off when its step is
made, and a warning gives the reason.

The import also warns about
  - these things when the original had them, because the new blueprint does not:
    automations, job titles, tags, default watchers, attached files, guests it was
    shared with, custom field values, a choice of webhook events, its folder, and
    limits on who can use it
  - settings that work from the moment of the import: webhook addresses, the
    public library and the public kick-off form
  - a kick-off title that differs from the blueprint's title, when the file has the
    ID of the original and no count of what it leaves out. Files from version 0.1.6
    or earlier are like that, and they can hold an old copy of the blueprint's title
    there. A later export that could not make the count is like that too

When the original was published, the import publishes the new blueprint too. That
needs the permission Blueprint(publish). When it cannot be published, the import says
why and exits with code 9. A draft cannot be launched, so the message names the
command that publishes it. When the original was a draft, a warning names it.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			data, err := readInput(args[0])
			if err != nil {
				return &UsageError{Msg: err.Error()}
			}
			plan, err := parseImportPlan(data)
			if err != nil {
				return err
			}
			evtPayload := hooks.Payload{Resource: "blueprint"}
			if err := ctx.Guard("Blueprint", "import", hooks.PreImport, evtPayload); err != nil {
				return err
			}
			for _, line := range append(plan.leftOut(org), plan.toCheck()...) {
				ctx.warnf("%s", line)
			}
			if live := plan.live(); len(live) > 0 {
				ctx.warnf("these settings work in org %s right after the import: %s. Take out of the file what should not", org, strings.Join(live, ", "))
			}
			if ctx.DryRun {
				ctx.DryRunf("POST /organizations/%s/checklists (import from %s)", org, args[0])
				if plan.hasTemplateAssignees() {
					ctx.DryRunf("then save the blueprint's own users and groups, which the create does not save (PUT /organizations/%s/checklists/{new id})", org)
				}
				ctx.DryRunf("then %d milestone(s) (POST /organizations/%s/stages) and %d step(s) in order (POST /organizations/%s/checklists/{new id}/steps)",
					len(plan.milestones), org, len(plan.steps), org)
				ctx.DryRunf("then edit the blueprint or a step once more where a text names a new form field or a deadline counts from a later step (PUT /organizations/%s/checklists/{new id} and .../steps/{step id})", org)
				notPublished := publishImported(cmd.Context(), ctx, org, "{new id}", plan)
				if n := plan.needs(); n.any() {
					ctx.DryRunf("first check that org %s has %s, and stop when one is missing", org, output.Printable(n.describe()))
				}
				if c := plan.checks(org); c.needed() {
					ctx.DryRunf("first check the %s against org %s (%s), and leave off what org %s would refuse", c.describe(), org, output.Printable(plan.sourceDescription()), org)
				}
				if len(plan.stripped) == 0 {
					ctx.Printf("stripped system fields: (none present)\n")
				} else {
					ctx.Printf("stripped system fields: %s\n", strings.Join(plan.stripped, ", "))
				}
				return notPublished
			}
			res, err := runBlueprintImport(cmd.Context(), ctx, org, plan)
			if err != nil {
				return err
			}
			notPublished := publishImported(cmd.Context(), ctx, org, res.blueprint.ID, plan)
			evtPayload.ID = res.blueprint.ID
			ctx.FirePost(hooks.PostImport, evtPayload, "Blueprint", "import")
			ctx.Infof("imported blueprint %s with %d step(s) and %d milestone(s)\n", res.blueprint.ID, res.steps, res.milestones)
			// The create response predates the steps (steps_count 0), so show
			// the blueprint as it stands now; fall back to the create response.
			b, raw := res.blueprint, res.raw
			if fresh, freshRaw, gerr := ctx.API.GetBlueprint(cmd.Context(), org, res.blueprint.ID, nil); gerr == nil {
				b, raw = fresh, freshRaw
			}
			if err := blueprintRenderResult(ctx, b, raw); err != nil {
				return err
			}
			return notPublished
		},
	}
}

func blueprintStepsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "steps <id>",
		Short: "List a blueprint's steps",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			id := args[0]
			if err := ctx.Guard("Blueprint", "steps", "", hooks.Payload{Resource: "blueprint", ID: id}); err != nil {
				return err
			}
			raw, err := ctx.API.GetBlueprintSteps(cmd.Context(), org, id)
			if err != nil {
				return err
			}
			var steps []json.RawMessage
			if err := json.Unmarshal(raw, &steps); err != nil {
				return fmt.Errorf("unexpected steps payload (not a JSON array): %w", err)
			}
			cols := []string{"POSITION", "ID", "TITLE", "TYPE"}
			rows := make([][]string, 0, len(steps))
			items := make([]any, 0, len(steps))
			for i := range steps {
				var s struct {
					Position json.Number `json:"position"`
					ID       string      `json:"id"`
					Title    string      `json:"title"`
					StepType string      `json:"step_type"`
				}
				_ = json.Unmarshal(steps[i], &s)
				rows = append(rows, []string{s.Position.String(), s.ID, truncate(s.Title, 50), s.StepType})
				items = append(items, steps[i])
			}
			return ctx.RenderList(cols, rows, items)
		},
	}
}

func blueprintAutomationCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "automation",
		Aliases: []string{"automations", "rule"},
		Short:   "Manage a blueprint's automated actions (rules)",
	}
	cmd.AddCommand(
		blueprintAutomationListCmd(),
		blueprintAutomationCreateCmd(),
		blueprintAutomationUpdateCmd(),
		blueprintAutomationDeleteCmd(),
	)
	return cmd
}

func blueprintAutomationListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list <blueprint-id>",
		Short: "List automated actions on a blueprint",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			bpID := args[0]
			if err := ctx.Guard("Blueprint", "automation", "", hooks.Payload{Resource: "blueprint", ID: bpID}); err != nil {
				return err
			}
			raw, err := ctx.API.ListAutomations(cmd.Context(), org, bpID)
			if err != nil {
				return err
			}
			var actions []json.RawMessage
			if err := json.Unmarshal(raw, &actions); err != nil {
				return fmt.Errorf("unexpected automations payload (not a JSON array): %w", err)
			}
			cols := []string{"ID", "ALIAS"}
			rows := make([][]string, 0, len(actions))
			items := make([]any, 0, len(actions))
			for i := range actions {
				var a struct {
					ID    string `json:"id"`
					Alias string `json:"automated_alias"`
				}
				_ = json.Unmarshal(actions[i], &a)
				rows = append(rows, []string{a.ID, a.Alias})
				items = append(items, actions[i])
			}
			return ctx.RenderList(cols, rows, items)
		},
	}
}

func blueprintAutomationCreateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create <blueprint-id>",
		Short: "Create an automated action from a JSON body (--from-file)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			bpID := args[0]
			payload, err := blueprintRequireFile(cmd)
			if err != nil {
				return err
			}
			if err := ctx.Guard("Blueprint", "automation", "", hooks.Payload{Resource: "blueprint", ID: bpID}); err != nil {
				return err
			}
			if ctx.DryRun {
				ctx.DryRunf("POST /organizations/%s/checklists/%s/automated-actions %s", org, bpID, string(payload))
				return nil
			}
			raw, err := ctx.API.CreateAutomation(cmd.Context(), org, bpID, payload)
			if err != nil {
				return err
			}
			return l6WritePrettyJSON(raw, "")
		},
	}
	cmd.Flags().String("from-file", "", "read the JSON body from a file (\"-\" for stdin)")
	return cmd
}

func blueprintAutomationUpdateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "update <blueprint-id> <automation-id>",
		Short: "Update an automated action from a JSON body (--from-file)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			bpID, autoID := args[0], args[1]
			payload, err := blueprintRequireFile(cmd)
			if err != nil {
				return err
			}
			if err := ctx.Guard("Blueprint", "automation", "", hooks.Payload{Resource: "blueprint", ID: bpID}); err != nil {
				return err
			}
			if ctx.DryRun {
				ctx.DryRunf("PUT /organizations/%s/checklists/%s/automated-actions/%s %s", org, bpID, autoID, string(payload))
				return nil
			}
			raw, err := ctx.API.UpdateAutomation(cmd.Context(), org, bpID, autoID, payload)
			if err != nil {
				return err
			}
			return l6WritePrettyJSON(raw, "")
		},
	}
	cmd.Flags().String("from-file", "", "read the JSON body from a file (\"-\" for stdin)")
	return cmd
}

func blueprintAutomationDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <blueprint-id> <automation-id>",
		Short: "Delete an automated action",
		Long: `Delete an automated action of a blueprint.

This command runs the PreDelete and PostDelete hooks. Their event has the resource
"automation", the automation's ID, and the blueprint's ID as args.blueprint_id. A
permission rule or a hook matcher for it is Blueprint(automation). A hook matcher, a
deny rule or an ask rule *(delete) covers it too.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, org, err := blueprintContext(cmd)
			if err != nil {
				return err
			}
			bpID, autoID := args[0], args[1]
			payload := hooks.Payload{Resource: "automation", ID: autoID, Args: map[string]any{"blueprint_id": bpID}}
			if err := ctx.Guard("Blueprint", "automation", hooks.PreDelete, payload); err != nil {
				return err
			}
			if ctx.DryRun {
				ctx.DryRunf("DELETE /organizations/%s/checklists/%s/automated-actions/%s", org, bpID, autoID)
				return nil
			}
			if err := ctx.API.DeleteAutomation(cmd.Context(), org, bpID, autoID); err != nil {
				return err
			}
			ctx.FirePost(hooks.PostDelete, payload, "Blueprint", "automation")
			ctx.Infof("deleted automated action %s\n", autoID)
			return nil
		},
	}
}

// --- shared helpers ---------------------------------------------------------

// blueprintContext builds an authenticated context and resolves the org for a
// blueprint subcommand (every blueprint verb is org-scoped and hits the API).
func blueprintContext(cmd *cobra.Command) (*Context, string, error) {
	ctx, err := NewContext(cmd, true)
	if err != nil {
		return nil, "", err
	}
	org, err := ctx.RequireOrg()
	if err != nil {
		return nil, "", err
	}
	return ctx, org, nil
}

// blueprintWriteBody builds a create/update payload: the raw file body when
// --from-file is set, otherwise a {title,summary[,type]} object. missingMsg is
// the usage error when neither a file nor any field is supplied. checklistType,
// when non-empty, is added as the required "type" field (create only; the API
// rejects a create without it). It is appended after the required-field check
// so it does not, by itself, satisfy that check.
func blueprintWriteBody(fromFile, title, summary, checklistType, missingMsg string) (json.RawMessage, error) {
	if fromFile != "" {
		data, err := readInput(fromFile)
		if err != nil {
			return nil, &UsageError{Msg: err.Error()}
		}
		if !json.Valid(data) {
			return nil, &UsageError{Msg: "--from-file is not valid JSON"}
		}
		return data, nil
	}
	body := map[string]string{}
	if title != "" {
		body["title"] = title
	}
	if summary != "" {
		body["summary"] = summary
	}
	if len(body) == 0 {
		return nil, &UsageError{Msg: missingMsg}
	}
	if checklistType != "" {
		body["type"] = checklistType
	}
	return json.Marshal(body)
}

// blueprintRequireFile reads a mandatory --from-file JSON body.
func blueprintRequireFile(cmd *cobra.Command) (json.RawMessage, error) {
	fromFile, _ := cmd.Flags().GetString("from-file")
	if fromFile == "" {
		return nil, &UsageError{Msg: "--from-file is required"}
	}
	data, err := readInput(fromFile)
	if err != nil {
		return nil, &UsageError{Msg: err.Error()}
	}
	if !json.Valid(data) {
		return nil, &UsageError{Msg: "--from-file is not valid JSON"}
	}
	return data, nil
}

// blueprintRenderResult renders a single blueprint after a mutation, dumping
// the raw payload in json mode when available.
func blueprintRenderResult(ctx *Context, b *tallyfy.Blueprint, raw json.RawMessage) error {
	cols := []string{"ID", "TITLE", "STATUS"}
	row := []string{b.ID, b.Title, b.Status}
	var item any = b
	if len(raw) > 0 {
		item = raw
	}
	return ctx.RenderItem(cols, row, item)
}

// l6SplitCSV splits a comma-separated flag value into trimmed, non-empty parts.
func l6SplitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// l6WritePrettyJSON pretty-prints raw JSON to outPath (0600), or to Stdout when
// outPath is empty. A control character in a text becomes a JSON escape, which is
// the same text to whatever reads it. A reply that is not JSON, such as a file, is
// written through unchanged, except to a terminal, which would act on a control
// character in it.
func l6WritePrettyJSON(raw json.RawMessage, outPath string) error {
	text := string(raw)
	var buf bytes.Buffer
	if err := json.Indent(&buf, bytes.TrimSpace(raw), "", "  "); err == nil {
		text = output.EscapeJSON(buf.String())
	} else if outPath == "" && stdoutIsTerminal() {
		text = output.EscapeControl(text)
	}
	text += "\n"
	if outPath == "" {
		_, err := io.WriteString(Stdout, text)
		return err
	}
	return os.WriteFile(outPath, []byte(text), 0o600) //nolint:gosec // user-chosen export path is intentional
}
