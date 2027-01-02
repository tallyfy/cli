package cli

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/tallyfy/cli/internal/auth"
	"github.com/tallyfy/cli/internal/config"
	"github.com/tallyfy/cli/internal/hooks"
	"github.com/tallyfy/cli/internal/output"
	"github.com/tallyfy/cli/internal/permissions"
	"github.com/tallyfy/cli/internal/version"
	"github.com/tallyfy/cli/pkg/tallyfy"
)

// Context carries everything a command needs for one invocation.
type Context struct {
	Cfg  *config.Resolved
	Cred *auth.Credential
	API  *tallyfy.Client

	Org string // effective org (managed settings > --org > other settings files > `tallyfy org use`)

	OutputMode  output.Mode
	Interactive bool // stdin AND stdout are TTYs and --no-input not set
	Yes         bool
	DryRun      bool
	Quiet       bool
	Verbose     bool

	Started time.Time
	cmdPath string // e.g. "blueprint list" (for telemetry)
}

// globalFlags reads the persistent flags defined on the root command.
type globalFlags struct {
	Org      string
	Output   string
	JSON     bool
	Quiet    bool
	Yes      bool
	DryRun   bool
	NoInput  bool
	Settings string
	APIKey   string
	BaseURL  string
	Verbose  bool
	NoColor  bool
}

func readGlobalFlags(cmd *cobra.Command) globalFlags {
	f := globalFlags{}
	fl := cmd.Flags()
	f.Org, _ = fl.GetString("org")
	f.Output, _ = fl.GetString("output")
	f.JSON, _ = fl.GetBool("json")
	f.Quiet, _ = fl.GetBool("quiet")
	f.Yes, _ = fl.GetBool("yes")
	f.DryRun, _ = fl.GetBool("dry-run")
	f.NoInput, _ = fl.GetBool("no-input")
	f.Settings, _ = fl.GetString("settings")
	f.APIKey, _ = fl.GetString("api-key")
	f.BaseURL, _ = fl.GetString("base-url")
	f.Verbose, _ = fl.GetBool("verbose")
	f.NoColor, _ = fl.GetBool("no-color")
	return f
}

// lastContext is used by Execute() for the end-of-run update notice and
// telemetry without re-loading config.
var lastContext *Context

// stdinIsTerminal and stdoutIsTerminal say whether a person types the input and
// reads the output. Indirected for tests.
var (
	stdinIsTerminal  = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
	stdoutIsTerminal = func() bool { return term.IsTerminal(int(os.Stdout.Fd())) }
)

// NewContext loads config and (when needsAuth) resolves a credential and
// builds the API client. Commands call this at the top of RunE.
func NewContext(cmd *cobra.Command, needsAuth bool) (*Context, error) {
	return newContext(cmd, needsAuth, true)
}

// newContext is NewContext, with a choice to print the load warnings or not.
func newContext(cmd *cobra.Command, needsAuth, warn bool) (*Context, error) {
	f := readGlobalFlags(cmd)
	out := f.Output
	if f.JSON {
		out = "json"
	}
	cfg, err := config.Load(config.Overrides{
		SettingsArg: f.Settings,
		Org:         f.Org,
		Output:      out,
		BaseURL:     f.BaseURL,
	})
	if err != nil {
		return nil, err
	}
	// `tallyfy update` starts in every version, because the newest one can be one
	// that the managed settings allow.
	if err := config.VersionGate(cfg, version.Version); err != nil && cmd.CommandPath() != "tallyfy update" {
		return nil, err
	}
	if warn {
		for _, w := range slices.Concat(cfg.Warnings, ruleWarnings(cfg.Deny, cfg.Ask)) {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning:", output.Printable(w))
		}
	}

	mode, err := output.ParseMode(cfg.Output)
	if err != nil {
		return nil, &UsageError{Msg: err.Error()}
	}

	interactive := !f.NoInput && stdinIsTerminal() && stdoutIsTerminal()

	ctx := &Context{
		Cfg:         cfg,
		Org:         effectiveOrg(cfg),
		OutputMode:  mode,
		Interactive: interactive,
		Yes:         f.Yes,
		DryRun:      f.DryRun,
		Quiet:       f.Quiet,
		Verbose:     f.Verbose,
		Started:     time.Now(),
		cmdPath:     strings.TrimPrefix(cmd.CommandPath(), "tallyfy "),
	}

	if needsAuth {
		baseURL, err := ctx.RequireBaseURL()
		if err != nil {
			return nil, err
		}
		cred, err := auth.NewResolver().Resolve(cfg, f.APIKey)
		if err != nil {
			return nil, err
		}
		ctx.Cred = cred
		opts := tallyfy.Options{
			BaseURL:   baseURL,
			Token:     cred.Token,
			UserAgent: fmt.Sprintf("tallyfy-cli/%s (%s/%s)", version.Version, runtime.GOOS, runtime.GOARCH),
		}
		if f.Verbose {
			opts.Verbose = cmd.ErrOrStderr()
		}
		ctx.API = tallyfy.New(opts)
	}

	lastContext = ctx
	return ctx, nil
}

// effectiveOrg applies managed forceOrg above everything else.
func effectiveOrg(cfg *config.Resolved) string {
	if cfg.ForceOrg != "" {
		return cfg.ForceOrg
	}
	return cfg.Org
}

// RequireBaseURL returns the address to send requests to. It errors when the
// workspace names another one that waits for trust.
func (c *Context) RequireBaseURL() (string, error) {
	return c.Cfg.BaseURL, c.Cfg.StopIfHeld("baseUrl", "pass --base-url or set "+config.EnvBaseURL)
}

// StopIfOrgHeld errors when the workspace names another org than the user's,
// and that one waits for trust.
func (c *Context) StopIfOrgHeld() error {
	return c.Cfg.StopIfHeld("org", "pass --org")
}

// RequireOrg errors with a helpful message when no org context exists, or when
// the workspace names another org that waits for trust.
func (c *Context) RequireOrg() (string, error) {
	if err := c.StopIfOrgHeld(); err != nil {
		return "", err
	}
	if c.Org == "" {
		return "", fmt.Errorf("no organization selected: pass --org <id>, run `tallyfy org use <id>`, or set \"org\" in settings")
	}
	return c.Org, nil
}

// Guard enforces the permission engine and fires the Pre* hook for a
// mutating command, with payload. Call before any API mutation. An empty
// hookEvent fires no hook.
func (c *Context) Guard(resource, verb string, hookEvent string, payload hooks.Payload) error {
	if err := c.checkPermission(permissions.Token{Resource: resource, Verb: verb}, deletesToken(hookEvent, payload)); err != nil {
		return err
	}
	return c.FirePre(hookEvent, payload, resource, verb)
}

// CheckPermission enforces the permission engine alone. Use it with FirePre in
// place of Guard when a command has to read from the API before its hook runs.
func (c *Context) CheckPermission(resource, verb string) error {
	return c.checkPermission(permissions.Token{Resource: resource, Verb: verb}, permissions.Token{})
}

// stopIfLimitUnreadable refuses the command tok while the managed settings have a
// limit that cannot be read. checkPermission calls it, and so does a command that reads
// from the API before that.
func (c *Context) stopIfLimitUnreadable(tok permissions.Token) error {
	if reason := unreadableLimit(c.Cfg); reason != "" {
		return &PermissionDeniedError{Token: tok, Result: permissions.Result{Decision: permissions.Deny, Reason: reason}}
	}
	return nil
}

// checkPermission enforces the permission engine for the command tok, which deletes
// when deletes is not empty, see deletesToken.
func (c *Context) checkPermission(tok, deletes permissions.Token) error {
	if err := c.stopIfLimitUnreadable(tok); err != nil {
		return err
	}
	res := permissions.Evaluate(permissions.Input{
		Token:                 tok,
		Deletes:               deletes,
		Org:                   c.Org,
		Allow:                 toRules(c.Cfg.Allow),
		AskRules:              toRules(c.Cfg.Ask),
		Deny:                  toRules(c.Cfg.Deny),
		DefaultMode:           c.Cfg.PermissionDefaultMode,
		AllowManagedRulesOnly: c.Cfg.AllowManagedRulesOnly,
	})
	switch res.Decision {
	case permissions.Deny:
		// Deny always blocks, even a dry-run preview.
		return &PermissionDeniedError{Token: tok, Result: res}
	case permissions.Ask:
		// A dry-run executes nothing, so it previews without confirmation.
		if !c.DryRun && !c.confirm(fmt.Sprintf("Proceed with %s?", tok.String())) {
			res.Reason = "declined (ask rule; use --yes in non-interactive runs)"
			return &PermissionDeniedError{Token: tok, Result: res}
		}
	}
	return nil
}

// FirePre fires a Pre* hook, whose failure stops the command. An empty event
// fires none.
func (c *Context) FirePre(event string, payload hooks.Payload, tokenResource, tokenVerb string) error {
	// Pre* hooks have side effects (exec/HTTP), so they never fire during a
	// dry run - the preview reports intended API calls only.
	if event == "" || c.DryRun {
		return nil
	}
	payload.Event = event
	payload.Org = c.Org
	payload.Timestamp = time.Now().UTC()
	tok := permissions.Token{Resource: tokenResource, Verb: tokenVerb}
	warns, err := hooks.NewRunner(c.hookOptions(tok, payload)).Fire(event, c.Cfg.Hooks[event], payload)
	for _, w := range warns {
		_, _ = fmt.Fprintln(Stderr, "warning:", w)
	}
	return err
}

// FirePost fires an advisory Post* hook (never fails the command).
func (c *Context) FirePost(event string, payload hooks.Payload, tokenResource, tokenVerb string) {
	if len(c.Cfg.Hooks[event]) == 0 {
		return
	}
	payload.Event = event
	payload.Org = c.Org
	payload.Timestamp = time.Now().UTC()
	tok := permissions.Token{Resource: tokenResource, Verb: tokenVerb}
	warns, _ := hooks.NewRunner(c.hookOptions(tok, payload)).Fire(event, c.Cfg.Hooks[event], payload)
	for _, w := range warns {
		_, _ = fmt.Fprintln(Stderr, "warning:", w)
	}
}

// deletesToken names a command that runs the delete hooks by what it deletes. Its own
// token can have another verb, such as Blueprint(automation), and with the two of them
// *(delete) covers every delete. It is empty for the other events.
func deletesToken(event string, payload hooks.Payload) permissions.Token {
	if event != hooks.PreDelete && event != hooks.PostDelete {
		return permissions.Token{}
	}
	return permissions.Token{Resource: payload.Resource, Verb: "delete"}
}

// hookOptions matches a hook against the command's token and its deletesToken.
func (c *Context) hookOptions(tok permissions.Token, payload hooks.Payload) hooks.Options {
	return hooks.Options{
		Env:              c.Cfg.Env,
		WorkspaceTrusted: c.Cfg.Trusted,
		MatchToken: func(matcher string) (bool, error) {
			ok, err := permissions.MatchesMatcher(matcher, tok, c.Org)
			if ok || err != nil {
				return ok, err
			}
			return permissions.MatchesMatcher(matcher, deletesToken(payload.Event, payload), c.Org)
		},
	}
}

// confirm prompts interactively; non-interactive resolves via --yes.
func (c *Context) confirm(prompt string) bool {
	if c.Yes {
		return true
	}
	if !c.Interactive {
		return false
	}
	_, _ = fmt.Fprintf(Stderr, "%s [y/N]: ", prompt)
	var answer string
	_, _ = fmt.Fscanln(os.Stdin, &answer)
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes"
}

// ConfirmDestructive gates destructive verbs: requires --yes when
// non-interactive, or an interactive yes.
func (c *Context) ConfirmDestructive(what string) error {
	if c.confirm(fmt.Sprintf("Really %s? This cannot be undone via the CLI", what)) {
		return nil
	}
	return &UsageError{Msg: fmt.Sprintf("refusing to %s without confirmation (pass --yes in non-interactive runs)", what)}
}

// unreadableLimit names the first thing in the managed settings that can limit
// commands and cannot be read, and its file: a whole file, a value of the wrong kind,
// or a deny or ask rule that does not parse. Nobody knows what it was meant to stop,
// so it stops every command that rules cover. It is "" when all of them can be read.
func unreadableLimit(cfg *config.Resolved) string {
	if len(cfg.UnreadableManaged) > 0 {
		return output.Printable(cfg.UnreadableManaged[0] + ". Your administrator has to correct that first")
	}
	for _, s := range cfg.Sources {
		if s.Scope != config.ScopeManaged || s.Key != "permissions.deny" && s.Key != "permissions.ask" {
			continue
		}
		if _, err := permissions.Parse(s.Value); err != nil {
			return output.Printable(fmt.Sprintf("%v in %s. Your administrator has to correct that rule first", err, s.File))
		}
	}
	return ""
}

// ruleWarnings returns a warning for each rule that does not parse. Such a rule has
// no effect, unless it is a deny or ask rule of the managed settings, see
// unreadableLimit.
func ruleWarnings(sets ...[]config.Rule) []string {
	var out []string
	for _, r := range slices.Concat(sets...) {
		if _, err := permissions.Parse(r.Raw); err != nil {
			what := "ignored"
			if r.Scope == config.ScopeManaged {
				what = "cannot read"
			}
			out = append(out, fmt.Sprintf("%s a rule of the %s settings: %v", what, r.Scope, err))
		}
	}
	return out
}

func toRules(in []config.Rule) []permissions.Rule {
	out := make([]permissions.Rule, 0, len(in))
	for _, r := range in {
		p, err := permissions.Parse(r.Raw)
		if err != nil {
			continue // ruleWarnings names it
		}
		p.Scope = r.Scope
		out = append(out, p)
	}
	return out
}
