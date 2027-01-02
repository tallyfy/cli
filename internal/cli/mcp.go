package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tallyfy/cli/internal/config"
	"github.com/tallyfy/cli/internal/mcpconfig"
	"github.com/tallyfy/cli/internal/output"
)

func init() {
	register(func(root *cobra.Command) {
		cmd := &cobra.Command{
			Use:   "mcp",
			Short: "Manage MCP server entries in .tallyfy/mcp.json",
			Long: `Manage Model Context Protocol (MCP) server definitions for this project.

These entries live in .tallyfy/mcp.json, a list that your team can keep in the
project. Only this CLI reads that file. AI clients do not read it, so use
` + "`tallyfy mcp snippet`" + ` to print what a client needs, and add it there.`,
		}
		cmd.AddCommand(mcpListCmd(), mcpAddCmd(), mcpRemoveCmd(), mcpSnippetCmd())
		root.AddCommand(cmd)
	})
}

func mcpListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List configured MCP servers",
		Long: `List the MCP servers in the project's .tallyfy/mcp.json.

STATUS says "off", with the name of the setting, for a server that your
settings turn off. That is a server listed in mcp.disabledServers. In managed
settings it is also a server listed in deniedMcpServers, and one that is missing
from allowedMcpServers when that list is set. ` + "`tallyfy mcp snippet`" + ` refuses a
server that is off.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, err := NewContext(cmd, false)
			if err != nil {
				return err
			}
			f, err := mcpconfig.Load(ctx.Cfg.ProjectDir)
			if err != nil {
				return fileError(err)
			}
			cols := []string{"NAME", "TYPE", "URL/COMMAND", "STATUS"}
			rows := make([][]string, 0, len(f.MCPServers))
			items := make([]any, 0, len(f.MCPServers))
			for _, name := range slices.Sorted(maps.Keys(f.MCPServers)) {
				s, status := f.MCPServers[name], mcpStatus(ctx.Cfg, name)
				// The whole entry, whatever its type says.
				target := strings.TrimSpace(strings.Join(append([]string{s.URL, s.Cmd}, s.Args...), " "))
				rows = append(rows, ctx.fileRow(name, s.Type, target, status))
				items = append(items, map[string]any{"name": name, "server": s, "status": status})
			}
			ctx.Infof("config file: %s\n", output.Printable(mcpconfig.Path(ctx.Cfg.ProjectDir)))
			return ctx.RenderList(cols, rows, items)
		},
	}
}

// mcpStatus says that the settings turn an MCP server off, and which one does.
// It is "" for a server that is on.
func mcpStatus(cfg *config.Resolved, name string) string {
	if setting := cfg.MCPServerOffBy(name); setting != "" {
		return "off (" + setting + ")"
	}
	return ""
}

func mcpAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Add or update an MCP server",
		Long: `Add an MCP server entry.

  tallyfy mcp add tallyfy                         # the hosted Tallyfy MCP server
  tallyfy mcp add myhttp --url https://mcp.example.com
  tallyfy mcp add mytool --command my-mcp --arg --port --arg 8080`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, err := NewContext(cmd, false)
			if err != nil {
				return err
			}
			name := args[0]
			urlFlag, _ := cmd.Flags().GetString("url")
			cmdFlag, _ := cmd.Flags().GetString("command")
			argFlags, _ := cmd.Flags().GetStringArray("arg")

			var server mcpconfig.Server
			switch {
			case name == "tallyfy" && urlFlag == "" && cmdFlag == "":
				server = mcpconfig.DefaultTallyfyServer
			case urlFlag != "":
				server = mcpconfig.Server{Type: "http", URL: urlFlag}
			case cmdFlag != "":
				server = mcpconfig.Server{Type: "stdio", Cmd: cmdFlag, Args: argFlags}
			default:
				return &UsageError{Msg: "provide --url (http server) or --command (stdio server)"}
			}

			f, err := mcpconfig.Load(ctx.Cfg.ProjectDir)
			if err != nil {
				return fileError(err)
			}
			mcpconfig.Add(f, name, server)
			if err := mcpconfig.Save(ctx.Cfg.ProjectDir, f); err != nil {
				return fileError(err)
			}
			ctx.Infof("added MCP server %q to %s\n", name, output.Printable(mcpconfig.Path(ctx.Cfg.ProjectDir)))
			return nil
		},
	}
	cmd.Flags().String("url", "", "HTTP MCP server URL")
	cmd.Flags().String("command", "", "stdio MCP server command")
	cmd.Flags().StringArray("arg", nil, "argument for a stdio server command (repeatable)")
	return cmd
}

func mcpRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove an MCP server",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, err := NewContext(cmd, false)
			if err != nil {
				return err
			}
			name := args[0]
			f, err := mcpconfig.Load(ctx.Cfg.ProjectDir)
			if err != nil {
				return fileError(err)
			}
			if !mcpconfig.Remove(f, name) {
				return &UsageError{Msg: "no MCP server named " + name}
			}
			if err := mcpconfig.Save(ctx.Cfg.ProjectDir, f); err != nil {
				return fileError(err)
			}
			ctx.Infof("removed MCP server %q\n", name)
			return nil
		},
	}
}

func mcpSnippetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "snippet <name>",
		Short: "Print what an AI client needs to reach a configured server",
		Long: `Print the line or the configuration block to paste into an AI client so it can
reach one of your configured MCP servers. Claude Desktop takes a server on the web
by its address, so for that client the command prints the address. The servers
come from the project's .tallyfy/mcp.json, so run ` + "`tallyfy trust`" + ` in the
project first. A server that your settings turn off is refused, and
` + "`tallyfy mcp list`" + ` marks it.

  tallyfy mcp snippet tallyfy                     # for Claude Code, the default
  tallyfy mcp snippet tallyfy --client cursor`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, err := NewContext(cmd, false)
			if err != nil {
				return err
			}
			client, _ := cmd.Flags().GetString("client")
			snippet, note, err := mcpSnippet(ctx.Cfg, client, args[0])
			if err != nil {
				return err
			}
			ctx.Printf("%s\n", snippet)
			if note != "" {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "note:", note)
			}
			return nil
		},
	}
	cmd.Flags().String("client", "claude-code", "target AI client: "+strings.Join(mcpconfig.SupportedClients, ", "))
	return cmd
}

// mcpSnippet returns what a client needs for one server of mcp.json, and a note
// for the user, which is "" when there is nothing to say. It refuses a server that
// is off, one from a folder that the user does not trust, and one with a control
// character that the snippet cannot hold. JSON has escapes for a line break and a
// tab. The line for Claude Code and an address have none.
func mcpSnippet(cfg *config.Resolved, client, name string) (snippet, note string, err error) {
	f, err := mcpconfig.Load(cfg.ProjectDir)
	if err != nil {
		return "", "", fileError(err)
	}
	server, ok := f.MCPServers[name]
	if !ok {
		return "", "", &UsageError{Msg: "no MCP server named " + name + " (run `tallyfy mcp list`)"}
	}
	if status := mcpStatus(cfg, name); status != "" {
		return "", "", &UsageError{Msg: "MCP server " + name + " is " + status + ". `tallyfy config list --show-sources` names the file that says so"}
	}
	path := output.Printable(mcpconfig.Path(cfg.ProjectDir))
	switch {
	case cfg.ProjectDir != "" && !cfg.Trusted:
		return "", "", &UsageError{Msg: path + " comes from a workspace that is not trusted; " + cfg.NextStep()}
	case cfg.ProjectDir == "" && !config.InHomeDir():
		// No project was found, but the working folder has an mcp.json. That is the
		// root of a drive, which never counts as a project.
		return "", "", &UsageError{Msg: path + " is in the root folder of a drive, which cannot be trusted. Move your project to a folder of its own"}
	}
	snippet, note, err = mcpconfig.Snippet(runtime.GOOS, client, name, server)
	if err != nil {
		return "", "", &UsageError{Msg: err.Error()}
	}
	// An escape would paste as something else.
	if output.EscapeControl(snippet) != snippet || !json.Valid([]byte(snippet)) && output.Value(snippet) != snippet {
		return "", "", &UsageError{Msg: "MCP server " + name + " has a control character in it, and a terminal would act on that. Take it out in " + path}
	}
	return snippet, note, nil
}
