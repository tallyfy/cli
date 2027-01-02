package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/tallyfy/cli/internal/auth"
	"github.com/tallyfy/cli/internal/config"
)

func init() {
	register(func(root *cobra.Command) {
		cmd := &cobra.Command{
			Use:   "auth",
			Short: "Manage authentication (login, logout, status)",
			Long: `Manage how the CLI authenticates to Tallyfy.

` + "`tallyfy login`" + ` and ` + "`tallyfy logout`" + ` are aliases for
` + "`tallyfy auth login`" + ` and ` + "`tallyfy auth logout`" + `.

Credentials resolve in this order: --api-key flag, TALLYFY_API_TOKEN, the
auth.apiKeyHelper script, then the token saved by ` + "`tallyfy login`" + `. When your
organization's managed settings name an auth.apiKeyHelper, its key is always used.`,
		}
		cmd.AddCommand(authLoginCmd(), authLogoutCmd(), authStatusCmd())
		root.AddCommand(cmd)

		// Top-level conveniences: `tallyfy login` / `tallyfy logout`.
		login := authLoginCmd()
		login.Use = "login"
		root.AddCommand(login)
		logout := authLogoutCmd()
		logout.Use = "logout"
		root.AddCommand(logout)
	})
}

func authLoginCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Save an API token to the OS keychain",
		Long: `Authenticate by pasting a personal API token.

  tallyfy login

Opens your Tallyfy settings in a browser, then prompts you to paste a token.
The token is validated against GET /me and stored in the OS keychain (or an
AES-256-GCM encrypted file when no keychain is available).

Non-interactive:
  echo "$TOKEN" | tallyfy login --stdin

With --no-input the command never asks, so it needs the token from a pipe.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, err := NewContext(cmd, false)
			if err != nil {
				return err
			}
			baseURL, err := ctx.RequireBaseURL()
			if err != nil {
				return err
			}
			fromStdin, _ := cmd.Flags().GetBool("stdin")
			noBrowser, _ := cmd.Flags().GetBool("no-browser")
			noInput, _ := cmd.Flags().GetBool("no-input")

			var token string
			switch {
			case fromStdin || !stdinIsTerminal():
				line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
				token = strings.TrimSpace(line)
			case noInput:
				return &UsageError{Msg: "--no-input stops the question for a token: pipe one to `tallyfy login --stdin`, or set " + auth.EnvToken}
			default:
				loginURL := auth.LoginURL(baseURL)
				ctx.Infof("Open this URL to create a token, then paste it below:\n  %s\n", loginURL)
				if !noBrowser {
					_ = auth.OpenBrowser(loginURL)
				}
				_, _ = fmt.Fprint(Stderr, "Paste your API token: ")
				b, rerr := term.ReadPassword(int(os.Stdin.Fd()))
				_, _ = fmt.Fprintln(Stderr)
				if rerr != nil {
					return fmt.Errorf("read token: %w", rerr)
				}
				token = strings.TrimSpace(string(b))
			}
			if token == "" {
				return &UsageError{Msg: "no token provided"}
			}

			me, err := auth.ValidateToken(baseURL, token)
			if err != nil {
				return err
			}
			store := auth.NewStore()
			if err := store.Save(token); err != nil {
				return err
			}
			ctx.Infof("Logged in as %s (%s). Token saved to the %s.\n",
				me.Email, me.ID.String(), store.Backend())
			return nil
		},
	}
	cmd.Flags().Bool("stdin", false, "read the token from stdin instead of prompting")
	cmd.Flags().Bool("no-browser", false, "do not open a browser (just print the URL)")
	return cmd
}

func authLogoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Delete the saved API token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, err := NewContext(cmd, false)
			if err != nil {
				return err
			}
			store := auth.NewStore()
			if err := store.Delete(); err != nil {
				return err
			}
			ctx.Infof("Logged out. Saved token deleted from the %s.\n", store.Backend())
			return nil
		},
	}
}

func authStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the active credential source and identity",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, err := NewContext(cmd, false)
			if err != nil {
				return err
			}
			baseURL, err := ctx.RequireBaseURL()
			if err != nil {
				return err
			}
			apiKey, _ := cmd.Flags().GetString("api-key")
			cred, resolveErr := auth.NewResolver().Resolve(ctx.Cfg, apiKey)
			var notTrusted *config.NotTrustedError
			if errors.As(resolveErr, &notTrusted) {
				return resolveErr
			}
			store := auth.NewStore()

			source := "none"
			identity := ""
			var failed *auth.HelperError
			if errors.As(resolveErr, &failed) {
				source, identity = string(auth.SourceHelper), "no token: "+credentialError(ctx.Cfg, resolveErr)
			} else if resolveErr == nil && cred != nil {
				source = string(cred.Source)
				if me, verr := auth.ValidateToken(baseURL, cred.Token); verr == nil {
					identity = fmt.Sprintf("%s (%s)", me.Email, me.ID.String())
				} else {
					identity = "token present but validation failed: " + verr.Error()
				}
			}
			cols := []string{"SOURCE", "BACKEND", "IDENTITY"}
			row := []string{source, store.Backend(), identity}
			return ctx.RenderItem(cols, row, map[string]string{
				"source":   source,
				"backend":  store.Backend(),
				"identity": identity,
			})
		},
	}
}

// credentialError says why a credential source gave no token, and for an
// auth.apiKeyHelper that failed also what helps. It names the file of the helper when
// that is a managed one.
func credentialError(cfg *config.Resolved, err error) string {
	var failed *auth.HelperError
	if !errors.As(err, &failed) {
		return err.Error()
	}
	if file := cfg.ManagedFile("auth.apiKeyHelper"); file != "" {
		return fmt.Sprintf("auth.%v. Your administrator sets that helper in %s, and no other token is used. Ask them to correct it", err, file)
	}
	return fmt.Sprintf("auth.%v. Correct that helper, or pass --api-key or set %s", err, auth.EnvToken)
}
