package cli

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/tallyfy/cli/internal/config"
	"github.com/tallyfy/cli/internal/output"
)

func init() {
	register(func(root *cobra.Command) {
		cmd := &cobra.Command{
			Use:   "trust",
			Short: "Let this workspace's settings, hooks and saved commands apply",
			Long: `Mark the current workspace as trusted.

A workspace's .tallyfy folder can come from someone else, for example with a
repository you cloned. Until you trust the workspace, its settings.json and
settings.local.json can only make the CLI stricter. Only these apply:

  permissions.deny         rules that block a command
  permissions.ask          rules that ask first, unless the default mode is deny
  permissions.defaultMode  when it is at least as strict as your own
  mcp.disabledServers      MCP servers that are turned off
  telemetry.enabled        when it is false
  update.autoUpdate        when it is false

Every other setting is skipped with a warning, hooks and env included, and the
command carries on. A command that needs one of these three stops with exit
code 2, unless you already use the same value or name one yourself:

  baseUrl             where requests go: --base-url, TALLYFY_BASE_URL
  org                 the organization to act in: --org
  auth.apiKeyHelper   where the token comes from: --api-key, TALLYFY_API_TOKEN

"tallyfy run" refuses a command that only the workspace has, and "tallyfy mcp
snippet" refuses to print the workspace's servers. Keys for managed settings
only, such as permissions.allowManagedRulesOnly, never apply from a workspace.

Look at the .tallyfy folder before you trust it. Trust belongs to the path of
the folder, so whatever arrives in that path later is trusted too. The list of
trusted folders is in ~/.tallyfy/state.json, so trusting needs a home folder.

"tallyfy trust" asks no question and needs no API token, so a CI job can run it
after the checkout. Do that only for branches that the repository's owners
control. For a build of someone else's change, name the values yourself as
above. On a runner that keeps its home folder, trust lasts from one job to the
next.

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
					return fileError(err)
				}
				ctx.Infof("trusted workspace %s\n", output.Printable(ctx.Cfg.ProjectDir))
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
			trusted, err := config.WorkspaceTrusted(dir)
			if err != nil {
				return fileError(err)
			}
			status := "untrusted"
			if trusted {
				status = "trusted"
			}
			return ctx.RenderItem([]string{"WORKSPACE", "STATUS"}, ctx.fileRow(dir, status),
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
				return fileError(err)
			}
			ctx.Infof("revoked trust for workspace %s\n", output.Printable(dir))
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
