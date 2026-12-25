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
repository you cloned. Some of its settings can run a command or change where
your requests go. The CLI ignores these until you trust the workspace:

  hooks               run a command before or after an action
  auth.apiKeyHelper   runs a command that supplies the API token
  env                 environment variables for those commands
  baseUrl             the address that requests and your token are sent to
  telemetry           sends usage data to an address

This holds for .tallyfy/settings.json and .tallyfy/settings.local.json. When
the CLI ignores one of them, it says so on stderr. The same settings always
apply from your own ~/.tallyfy/settings.json and from managed settings.

Commands saved in .tallyfy/commands also wait for trust. Until then,
"tallyfy run <name>" refuses to run them.

Look at the .tallyfy folder before you trust it. The workspace stays trusted
when its files change later.

  tallyfy trust           # trust the current workspace
  tallyfy trust status    # is the current workspace trusted?
  tallyfy trust remove    # revoke trust`,
			Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				ctx, dir, err := trustContext(cmd)
				if err != nil {
					return err
				}
				if err := config.TrustWorkspace(dir); err != nil {
					return err
				}
				ctx.Infof("trusted workspace %s\n", dir)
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

// trustContext resolves the workspace directory: the discovered .tallyfy
// project dir, or the current working directory when none was found.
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
