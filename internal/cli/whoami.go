package cli

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tallyfy/cli/internal/hooks"
)

func init() {
	register(func(root *cobra.Command) {
		root.AddCommand(&cobra.Command{
			Use:   "whoami",
			Short: "Show the authenticated user and active organization",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				ctx, err := NewContext(cmd, true)
				if err != nil {
					return err
				}
				if err := ctx.Guard("Me", "get", "", hooks.Payload{}); err != nil {
					return err
				}
				me, err := ctx.API.Me(cmd.Context())
				if err != nil {
					return err
				}
				name := strings.TrimSpace(me.FirstName + " " + me.LastName)
				org := ctx.Org
				item := map[string]any{
					"id":    me.ID,
					"email": me.Email,
					"name":  name,
					"org":   ctx.Org,
				}
				if held, waits := ctx.Cfg.HeldValue("org"); waits {
					// `tallyfy org use` helps only with the org that the project names, so
					// this does not offer it.
					org = fmt.Sprintf("%s (this workspace sets %q, which waits for trust)", cmp.Or(org, "none"), held.Value)
					item["org_waiting_for_trust"] = held.Value
				} else if org == "" {
					org = "(none - run `tallyfy org use <id>`)"
				}
				cols := []string{"ID", "EMAIL", "NAME", "ORG"}
				row := append([]string{me.ID.String(), me.Email, name}, ctx.fileRow(org)...)
				return ctx.RenderItem(cols, row, item)
			},
		})
	})
}
