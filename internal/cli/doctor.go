package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tallyfy/cli/internal/auth"
	"github.com/tallyfy/cli/internal/config"
	"github.com/tallyfy/cli/internal/mcpconfig"
	"github.com/tallyfy/cli/internal/output"
)

func init() {
	register(func(root *cobra.Command) {
		root.AddCommand(&cobra.Command{
			Use:   "doctor",
			Short: "Diagnose configuration, authentication, and connectivity",
			Long: `Run a series of read-only checks and report what is healthy and what is
not: configuration, credential source, API reachability, active org,
permission-rule validity, and the credential backend.

Run this first whenever a command misbehaves.`,
			Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				ctx, err := NewContext(cmd, false)
				if err != nil {
					return err
				}
				apiKey, _ := cmd.Flags().GetString("api-key")
				checks := runDoctorChecks(ctx, apiKey)

				cols := []string{"CHECK", "STATUS", "DETAIL"}
				rows := make([][]string, 0, len(checks))
				items := make([]any, 0, len(checks))
				for _, c := range checks {
					rows = append(rows, ctx.fileRow(c.name, c.status, c.detail))
					items = append(items, map[string]string{"check": c.name, "status": c.status, "detail": c.detail})
				}
				return ctx.RenderList(cols, rows, items)
			},
		})
	})
}

type doctorCheck struct {
	name   string
	status string // ok | warn | fail
	detail string
}

func runDoctorChecks(ctx *Context, apiKey string) []doctorCheck {
	var checks []doctorCheck

	// 1. Configuration.
	cfgStatus, cfgDetail := "ok", "loaded"
	if n := len(ctx.Cfg.Warnings); n > 0 {
		cfgStatus = "warn"
		cfgDetail = fmt.Sprintf("loaded with %d warning(s): %s", n, ctx.Cfg.Warnings[0])
	}
	checks = append(checks, doctorCheck{"configuration", cfgStatus, cfgDetail})

	// 2. Base URL.
	baseURL, held := ctx.RequireBaseURL()
	checks = append(checks, valueCheck("base URL", baseURL, held))

	// 3. Credential + 4. API identity.
	cred, resolveErr := auth.NewResolver().Resolve(ctx.Cfg, apiKey)
	store := auth.NewStore()
	if resolveErr != nil || cred == nil {
		detail := "none found (run `tallyfy login` or set TALLYFY_API_TOKEN)"
		var none auth.ErrNoCredential
		if resolveErr != nil && !errors.As(resolveErr, &none) {
			detail = credentialError(ctx.Cfg, resolveErr)
		}
		checks = append(checks, doctorCheck{"credential", "fail", detail})
		checks = append(checks, doctorCheck{"API identity", "fail", "skipped (no credential)"})
	} else {
		checks = append(checks, doctorCheck{"credential", "ok", "resolved from " + string(cred.Source)})
		if me, verr := auth.ValidateToken(ctx.Cfg.BaseURL, cred.Token); verr == nil {
			checks = append(checks, doctorCheck{"API identity", "ok", fmt.Sprintf("%s (%s)", me.Email, me.ID.String())})
		} else {
			checks = append(checks, doctorCheck{"API identity", "fail", "token did not validate: " + verr.Error()})
		}
	}

	// 5. Active organization.
	if held := ctx.StopIfOrgHeld(); ctx.Org != "" || held != nil {
		checks = append(checks, valueCheck("active org", cmp.Or(ctx.Org, "none"), held))
	} else {
		checks = append(checks, doctorCheck{"active org", "warn", "none set (pass --org or run `tallyfy org use <id>`)"})
	}

	// 6. Permission rules parse.
	invalid := len(ruleWarnings(ctx.Cfg.Allow, ctx.Cfg.Ask, ctx.Cfg.Deny))
	if reason := unreadableLimit(ctx.Cfg); reason != "" {
		checks = append(checks, doctorCheck{"permission rules", "fail", "the commands that rules cover stop: " + reason})
	} else if invalid > 0 {
		checks = append(checks, doctorCheck{"permission rules", "warn", fmt.Sprintf("%d rule(s) cannot be read and are ignored", invalid)})
	} else {
		checks = append(checks, doctorCheck{"permission rules", "ok", fmt.Sprintf("default mode %q, all rules valid", ctx.Cfg.PermissionDefaultMode)})
	}

	// 7. Credential backend.
	checks = append(checks, doctorCheck{"credential backend", "ok", store.Backend()})

	// 8. Managed policy.
	managed := slices.ContainsFunc(ctx.Cfg.Sources, func(s config.SourceInfo) bool { return s.Scope == config.ScopeManaged })
	if managed || len(ctx.Cfg.UnreadableManaged) > 0 {
		checks = append(checks, doctorCheck{"managed policy", "ok", "active (managed settings present)"})
	} else {
		checks = append(checks, doctorCheck{"managed policy", "ok", "none"})
	}

	// 9. Workspace trust.
	trust := doctorCheck{"workspace trust", "ok", "nothing waits for `tallyfy trust`"}
	if waiting := append(ctx.Cfg.HeldWarnings(), heldFiles(ctx.Cfg)...); len(waiting) > 0 {
		trust.status, trust.detail = "warn", strings.Join(waiting, "; ")
	}
	checks = append(checks, trust)

	return checks
}

// valueCheck reports the user's own value. It is a warning when held says that
// the workspace names another one, which waits for trust.
func valueCheck(name, value string, held error) doctorCheck {
	if held != nil {
		return doctorCheck{name, "warn", value + ". " + held.Error()}
	}
	return doctorCheck{name, "ok", value}
}

// heldFiles names the workspace's saved commands and MCP servers when they wait
// for trust. HeldWarnings names the settings.
func heldFiles(cfg *config.Resolved) []string {
	if cfg.ProjectDir == "" || cfg.Trusted {
		return nil
	}
	var out []string
	for _, path := range []string{filepath.Join(cfg.ProjectDir, ".tallyfy", "commands"), mcpconfig.Path(cfg.ProjectDir)} {
		if _, err := os.Stat(path); err == nil {
			out = append(out, output.Printable(path)+" waits for trust: "+cfg.NextStep())
		}
	}
	return out
}
