package cli

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/tallyfy/cli/internal/config"
)

func init() {
	register(func(root *cobra.Command) {
		cmd := &cobra.Command{
			Use:   "trust",
			Short: "Trust this workspace so all of its settings apply",
			Long: `Mark the current workspace as trusted.

A workspace's .tallyfy folder can come from someone else, for example with a
repository you cloned. Some of its settings can run a command, change where
your requests go or loosen your permission rules. The CLI ignores these until
you trust the workspace:

  hooks               run a command before or after an action
  auth.apiKeyHelper   runs a command that supplies the API token
  env                 environment variables for those commands
  baseUrl             the address that requests and your token are sent to
  telemetry           sends usage data to an address
  permissions         allow and ask rules, and a less strict defaultMode

This holds for .tallyfy/settings.json and .tallyfy/settings.local.json. When
the CLI ignores one of them, it says so on stderr. The same settings always
apply from your own ~/.tallyfy/settings.json and from managed settings.
Deny rules and a stricter defaultMode apply from every file without trust.

Commands saved in .tallyfy/commands also wait for trust. Until then,
"tallyfy run <name>" refuses to run them.

Look at the .tallyfy folder before you trust it. The workspace stays trusted
when its files change later.

"tallyfy trust" asks no question and needs no API token, so a CI job can run it
after the checkout.

  tallyfy trust           # trust the current workspace
  tallyfy trust status    # is the current workspace trusted?
  tallyfy trust remove    # revoke trust`,
			Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				ctx, err := NewContext(cmd, false)
				if err != nil {
					return err
				}
				if err := config.TrustWorkspace(ctx.Cfg.ProjectDir); err != nil {
					return err
				}
				ctx.Infof("trusted workspace %s\n", ctx.Cfg.ProjectDir)
				return nil
			},
		}
		cmd.AddCommand(trustStatusCmd(), trustRemoveCmd())
		root.AddCommand(cmd)
	})
}

func trustStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Report whether the current workspace is trusted",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, dir, err := trustContext(cmd)
			if err != nil {
				return err
			}
			trusted := config.WorkspaceTrusted(dir)
			status := "untrusted"
			if trusted {
				status = "trusted"
			}
			return ctx.RenderItem([]string{"WORKSPACE", "STATUS"}, []string{dir, status},
				map[string]any{"workspace": dir, "trusted": trusted})
		},
	}
}

func trustRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "remove",
		Aliases: []string{"revoke", "untrust"},
		Short:   "Revoke trust for the current workspace",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, dir, err := trustContext(cmd)
			if err != nil {
				return err
			}
			if err := config.UntrustWorkspace(dir); err != nil {
				return err
			}
			ctx.Infof("revoked trust for workspace %s\n", dir)
			return nil
		},
	}
}

// trustContext resolves the workspace directory for status and remove: the
// discovered .tallyfy project dir, or the current working directory when none
// was found. Earlier versions could trust a folder without a .tallyfy folder,
// and that must stay visible and removable.
func trustContext(cmd *cobra.Command) (*Context, string, error) {
	ctx, err := NewContext(cmd, false)
	if err != nil {
		return nil, "", err
	}
	dir := ctx.Cfg.ProjectDir
	if dir == "" {
		dir, err = os.Getwd()
		if err != nil {
			return nil, "", err
		}
	}
	return ctx, dir, nil
}
