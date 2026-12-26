package cli

import (
	"github.com/spf13/cobra"

	"github.com/tallyfy/cli/internal/config"
	"github.com/tallyfy/cli/internal/hooks"
	"github.com/tallyfy/cli/internal/output"
	"github.com/tallyfy/cli/pkg/tallyfy"
)

func init() {
	register(func(root *cobra.Command) {
		cmd := &cobra.Command{
			Use:   "org",
			Short: "List your organizations and choose the active one",
			Long: `List the organizations you belong to and select which one commands
target by default.

The active org is stored in state.json and used whenever --org is not passed
and no "org" setting is configured. Managed policy (forceOrg) overrides it.

When the project you are in names another org and you have not trusted that
project, no org is active. ` + "`org list`" + ` then marks the project's org as waiting
for trust, and ` + "`org current`" + ` stops with exit code 2.`,
		}
		cmd.AddCommand(orgListCmd(), orgUseCmd(), orgCurrentCmd())
		root.AddCommand(cmd)
	})
}

func orgListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List organizations you belong to",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, err := NewContext(cmd, true)
			if err != nil {
				return err
			}
			if err := ctx.Guard("Org", "list", "", hooks.Payload{}); err != nil {
				return err
			}
			all, _ := cmd.Flags().GetBool("all")
			orgs, _, err := ctx.API.MyOrganizations(cmd.Context(), tallyfy.ListOptions{All: all})
			if err != nil {
				return err
			}
			active := map[string]string{ctx.Org: "*"}
			if held, waits := ctx.Cfg.HeldValue("org"); waits {
				active = map[string]string{held.Value: "waits for trust"}
			}
			cols := []string{"ACTIVE", "ID", "NAME", "CREATED"}
			rows := make([][]string, 0, len(orgs))
			items := make([]any, 0, len(orgs))
			for i := range orgs {
				o := orgs[i]
				rows = append(rows, []string{active[o.ID], o.ID, truncate(o.Name, 50), o.CreatedAt})
				items = append(items, o)
			}
			return ctx.RenderList(cols, rows, items)
		},
	}
	cmd.Flags().Bool("all", false, "fetch every page (default: first page only)")
	return cmd
}

func orgUseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "use <id>",
		Short: "Set the active organization",
		Long: `Set the active organization for commands that name none with --org.

An "org" in a settings file wins over this choice. When the project you are in
names another org, the choice has no effect in this folder. While that org waits
for ` + "`tallyfy trust`" + `, the command says so.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, err := NewContext(cmd, true)
			if err != nil {
				return err
			}
			id := args[0]
			if err := ctx.Guard("Org", "use", "", hooks.Payload{Resource: "org", ID: id}); err != nil {
				return err
			}
			// Validate the org is one the user belongs to (catches typos before
			// every later command fails with a confusing 404).
			orgs, _, err := ctx.API.MyOrganizations(cmd.Context(), tallyfy.ListOptions{All: true})
			if err != nil {
				return err
			}
			found := false
			for _, o := range orgs {
				if o.ID == id {
					found = true
					break
				}
			}
			if !found {
				return &UsageError{Msg: "you do not belong to organization " + id + " (run `tallyfy org list`)"}
			}
			err = config.UpdateState(func(st *config.State) bool {
				changed := st.CurrentOrg != id
				st.CurrentOrg = id
				return changed
			})
			if err != nil {
				return fileError(err)
			}
			ctx.Infof("active organization set to %s\n", id)
			// What waits for trust depends on the org in use, so look again.
			after, err := newContext(cmd, false, false)
			if err != nil {
				return err
			}
			if held, waits := after.Cfg.HeldValue("org"); waits && held.Value != id {
				ctx.Infof("note: this choice has no effect in this folder: %s sets org to %q, which waits for trust. Pass --org to choose another one here\n", output.Printable(held.File), held.Value)
			}
			return nil
		},
	}
}

func orgCurrentCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "current",
		Short: "Print the active organization ID",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, err := NewContext(cmd, false)
			if err != nil {
				return err
			}
			if err := ctx.StopIfOrgHeld(); err != nil {
				return err
			}
			if ctx.Org == "" {
				return &UsageError{Msg: "no active organization (run `tallyfy org use <id>` or pass --org)"}
			}
			ctx.Printf("%s\n", output.Printable(ctx.Org))
			return nil
		},
	}
}
