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
			Short: "Let this workspace's settings, hooks and saved commands apply",
			Long: `Mark the current workspace as trusted.

A workspace's .tallyfy folder can come from someone else, for example with a
repository you cloned. Until you trust the workspace, its settings.json and
settings.local.json can only make the CLI stricter.

These settings are skipped with a warning, and the command carries on:

  hooks                    run a command before or after an action
  env                      environment variables for hooks and helpers
  permissions.allow        rules that let a command through
  permissions.defaultMode  when it is less strict than your own
  telemetry                turning it on, or choosing its address
  update.channel           the releases that "tallyfy update" installs

A command that needs one of these stops with exit code 2, unless you already
use the same value or name one yourself:

  baseUrl             where requests go: --base-url, TALLYFY_BASE_URL
  org                 the organization to act in: --org
  auth.apiKeyHelper   where the token comes from: --api-key, TALLYFY_API_TOKEN

"tallyfy run" refuses a command that only the workspace has, and "tallyfy mcp
snippet" refuses to print the workspace's servers.

Deny rules, ask rules and a stricter defaultMode apply without trust. Ask rules
wait when the default mode is deny. Keys for managed settings only, such as
permissions.allowManagedRulesOnly, never apply from a workspace.

Look at the .tallyfy folder before you trust it. Trust belongs to the path of
the folder, so whatever arrives in that path later is trusted too.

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
			trusted, err := config.WorkspaceTrusted(dir)
			if err != nil {
				return err
			}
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
