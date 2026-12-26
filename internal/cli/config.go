package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tallyfy/cli/internal/config"
	"github.com/tallyfy/cli/internal/output"
)

func init() {
	register(func(root *cobra.Command) {
		cmd := &cobra.Command{
			Use:     "config",
			Aliases: []string{"settings"},
			Short:   "Read and write configuration settings",
			Long: `Read and write the CLI's layered configuration.

Settings merge across six scopes (defaults < user < project < local < flags
< managed). Scalars override; list keys (permissions, hooks, MCP servers)
merge. Use ` + "`config list --show-sources`" + ` to see which file set each value.

Until you run ` + "`tallyfy trust`" + ` in a project, its two files (project and local
scope) can only make the CLI stricter, for example with deny rules. Every other
setting in them waits, and ` + "`config list`, `config get` and `doctor`" + ` mark it.

On Windows, a hook or auth.apiKeyHelper that names a program without a path gets
it from your PATH, and not from the current folder. For a program or a script in
the current folder, write .\name or its full path.`,
		}
		cmd.AddCommand(configGetCmd(), configSetCmd(), configListCmd())
		root.AddCommand(cmd)
	})
}

func configGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <key>",
		Short: "Print the resolved value of one setting",
		Long: `Print the value of one setting after all scopes are merged.

A value that holds a control character, such as a line break, is printed in
quotes with the character escaped. Use ` + "`config list --output json`" + ` to read
such a value in a script.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, err := NewContext(cmd, false)
			if err != nil {
				return err
			}
			key := args[0]
			val, ok := config.Get(ctx.Cfg, key)
			if !ok {
				return &UsageError{Msg: "unknown setting " + key + " (run `tallyfy config list`)"}
			}
			ctx.Printf("%s\n", output.Printable(val))
			for _, h := range ctx.Cfg.Held {
				if h.Key == key || strings.HasPrefix(h.Key, key+".") {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "waits for trust: %q in %s\n", h.Key+"="+h.Value, output.Printable(h.File))
				}
			}
			return nil
		},
	}
}

func configSetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Write a setting to a scope's settings file",
		Long: `Write a setting into a scope's settings file.

  tallyfy config set output json                 # user scope (default)
  tallyfy config set org org_123 --scope project # .tallyfy/settings.json
  tallyfy config set telemetry.enabled false

Managed settings (/etc/tallyfy, %PROGRAMDATA%\Tallyfy) are read-only here.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, err := NewContext(cmd, false)
			if err != nil {
				return err
			}
			scope, _ := cmd.Flags().GetString("scope")
			if err := config.SetKey(scope, ctx.Cfg.ProjectDir, args[0], args[1]); err != nil {
				return &UsageError{Msg: output.Printable(err.Error())}
			}
			ctx.Infof("set %s = %s (%s scope)\n", args[0], args[1], scope)
			return nil
		},
	}
	cmd.Flags().String("scope", "user", "which settings file to write: user, project, or local")
	return cmd
}

func configListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List effective settings",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, err := NewContext(cmd, false)
			if err != nil {
				return err
			}
			withSources, _ := cmd.Flags().GetBool("show-sources")
			entries := config.ListEffective(ctx.Cfg)
			status := func(e config.EffectiveEntry) string {
				if e.Held {
					return "waits for trust"
				}
				return ""
			}

			if withSources {
				cols := []string{"KEY", "VALUE", "SCOPE", "FILE", "STATUS"}
				rows := make([][]string, 0, len(entries))
				items := make([]any, 0, len(entries))
				for _, e := range entries {
					rows = append(rows, ctx.fileRow(e.Key, e.Value, e.Scope.String(), e.File, status(e)))
					items = append(items, map[string]string{
						"key": e.Key, "value": e.Value, "scope": e.Scope.String(), "file": e.File, "status": status(e),
					})
				}
				return ctx.RenderList(cols, rows, items)
			}
			cols := []string{"KEY", "VALUE", "STATUS"}
			rows := make([][]string, 0, len(entries))
			items := make([]any, 0, len(entries))
			for _, e := range entries {
				rows = append(rows, ctx.fileRow(e.Key, e.Value, status(e)))
				items = append(items, map[string]string{"key": e.Key, "value": e.Value, "status": status(e)})
			}
			return ctx.RenderList(cols, rows, items)
		},
	}
	cmd.Flags().Bool("show-sources", false, "show the scope and file that set each value")
	return cmd
}
