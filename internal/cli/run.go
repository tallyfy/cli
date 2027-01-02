package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tallyfy/cli/internal/output"
	"github.com/tallyfy/cli/internal/saved"
)

func init() {
	register(func(root *cobra.Command) {
		cmd := &cobra.Command{
			Use:   "run [name] [--param key=value ...]",
			Short: "Run a saved command from .tallyfy/commands",
			Long: `Run a reusable command saved in .tallyfy/commands/*.yaml (or the user-level
~/.tallyfy/commands).

  tallyfy run                       # list saved commands
  tallyfy run onboard --param name="Jo Lee" --param manager=jo@example.com

Each saved command names a tallyfy subcommand line with {{param}} placeholders;
--param values fill them in before the command runs in-process. Any other flag
goes to the saved command, and a global flag can also come before its name.

A command saved in the project runs only after ` + "`tallyfy trust`" + `. When the
project and your own ~/.tallyfy/commands both have a command of that name, the
project's one runs in a trusted project, and your own runs in any other. The
list then shows both, so that you can read the project's one before you trust it.`,
			Args: cobra.ArbitraryArgs,
			// DisableFlagParsing keeps --param and target flags out of this
			// command's own flag set; we parse --param manually and hand the rest
			// to the resolved command line.
			DisableFlagParsing: true,
			RunE: func(cmd *cobra.Command, args []string) error {
				global, args, err := parseGlobalFlags(cmd, args)
				if err != nil {
					return err
				}
				if help, _ := cmd.Flags().GetBool("help"); help {
					return cmd.Help()
				}
				name, params, passthrough, err := parseRunArgs(args)
				if err != nil {
					return err
				}
				// The saved command loads the settings again, with its own flags. It
				// prints the warnings that hold for them, so this load prints none.
				ctx, err := newContext(cmd, false, name == "")
				if err != nil {
					return err
				}
				trusted := ctx.Cfg.Trusted
				cmds, err := saved.LoadAll(ctx.Cfg.ProjectDir, trusted)
				if err != nil {
					return fileError(err)
				}

				if name == "" {
					return renderSavedList(ctx, cmds)
				}

				sc, ok := saved.Find(cmds, name)
				if !ok {
					return &UsageError{Msg: "no saved command named " + name + " (run `tallyfy run` to list)"}
				}
				if !trusted && sc.Hides != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s skipped: this workspace is not trusted, so your own %s runs; %s\n", output.Printable(sc.Hides.Path), name, ctx.Cfg.NextStep())
				}
				if !trusted && sc.Source == "project" {
					return &UsageError{Msg: "saved command " + name + " comes from a workspace that is not trusted; " + ctx.Cfg.NextStep()}
				}
				expanded, err := saved.Expand(*sc, params)
				if err != nil {
					return &UsageError{Msg: output.Printable(err.Error())}
				}
				expanded = slices.Concat(expanded, global, passthrough)

				// Execute the resolved command line against a fresh command tree so
				// global flags and PersistentPreRun wiring apply normally.
				fresh := NewRootCmd()
				fresh.SetArgs(expanded)
				return fresh.Execute()
			},
		}
		root.AddCommand(cmd)
	})
}

// parseGlobalFlags parses the flags that come before the name of the saved command,
// for cmd, and returns them and the arguments that follow.
func parseGlobalFlags(cmd *cobra.Command, args []string) (global, rest []string, err error) {
	cmd.DisableFlagParsing = false
	cmd.Flags().SetInterspersed(false) // stop at the name
	if err := cmd.ParseFlags(args); err != nil {
		return nil, nil, &UsageError{Msg: err.Error()}
	}
	rest = cmd.Flags().Args()
	return args[:len(args)-len(rest)], rest, nil
}

// parseRunArgs splits the arguments of `run` that start with the name of the saved
// command into that name, its --param key=value map, and any remaining passthrough
// arguments.
func parseRunArgs(args []string) (name string, params map[string]string, passthrough []string, err error) {
	params = map[string]string{}
	i := 0
	if len(args) > 0 {
		name = args[0]
		i = 1
	}
	for i < len(args) {
		switch {
		case args[i] == "--param" || args[i] == "-p":
			if i+1 >= len(args) {
				return "", nil, nil, &UsageError{Msg: "--param needs a key=value argument"}
			}
			k, v, ok := strings.Cut(args[i+1], "=")
			if !ok || k == "" {
				return "", nil, nil, &UsageError{Msg: "invalid --param " + args[i+1] + " (want key=value)"}
			}
			params[k] = v
			i += 2
		case strings.HasPrefix(args[i], "--param="):
			kv := strings.TrimPrefix(args[i], "--param=")
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k == "" {
				return "", nil, nil, &UsageError{Msg: "invalid --param " + kv + " (want key=value)"}
			}
			params[k] = v
			i++
		default:
			passthrough = append(passthrough, args[i])
			i++
		}
	}
	return name, params, passthrough, nil
}

func renderSavedList(ctx *Context, cmds []saved.Command) error {
	cols := []string{"NAME", "DESCRIPTION", "PARAMS", "SOURCE", "COMMAND"}
	rows := make([][]string, 0, len(cmds))
	items := make([]any, 0, len(cmds))
	add := func(c saved.Command) {
		rows = append(rows, ctx.fileRow(c.Name, truncate(c.Description, 50), strings.Join(c.Params, ","), c.Source, c.Command))
		items = append(items, c)
	}
	for _, c := range cmds {
		add(c)
		if c.Hides != nil && c.Hides.Source == "project" {
			add(*c.Hides) // it runs once the project is trusted
		}
	}
	if len(cmds) == 0 {
		ctx.Infof("no saved commands found (add YAML files under .tallyfy/commands/)\n")
	}
	return ctx.RenderList(cols, rows, items)
}
