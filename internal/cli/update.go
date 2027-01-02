package cli

import (
	"fmt"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/tallyfy/cli/internal/config"
	"github.com/tallyfy/cli/internal/output"
	"github.com/tallyfy/cli/internal/update"
	"github.com/tallyfy/cli/internal/version"
)

func init() {
	register(func(root *cobra.Command) {
		cmd := &cobra.Command{
			Use:   "update",
			Short: "Update tallyfy to the latest release",
			Long: `Check for and install the latest tallyfy release.

  tallyfy update           # update to the latest release on your channel
  tallyfy update --check   # report whether an update is available, install nothing

With --dry-run the command names the newest version on your channel, and installs
nothing.

Downloaded binaries are verified against the release checksums before the
running executable is atomically replaced. Homebrew-managed installs are
directed to ` + "`brew upgrade`" + ` instead, also with --check and --dry-run.
Homebrew gets no prerelease, so the command looks at the stable channel there.

Your organization's managed settings can limit the versions you may run. This
command starts outside those limits too. It looks at the newest release, or at
your own version when no release is newer. When that version is outside the
limits, the command installs nothing, names the limits and stops with exit code 1.
With --check it only names them, and counts no update. When the managed settings
set update.channel, --channel cannot name another one.`,
			Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				ctx, err := NewContext(cmd, false)
				if err != nil {
					return err
				}
				channel := update.Channel(ctx.Cfg.UpdateChannel)
				if flag, _ := cmd.Flags().GetString("channel"); flag != "" && flag != ctx.Cfg.UpdateChannel {
					if file := ctx.Cfg.ManagedFile("update.channel"); file != "" {
						return &UsageError{Msg: fmt.Sprintf("your organization's managed settings set update.channel to %s in %s, so leave out --channel", channel, output.Printable(file))}
					}
					channel = update.Channel(flag)
				}

				res, err := update.Check(cmd.Context(), version.Version, channel)
				if err != nil {
					return err
				}

				report := func() error {
					return ctx.RenderItem([]string{"CURRENT", "LATEST", "CHANNEL", "UPDATE"},
						[]string{res.Current, res.Latest, res.Channel, strconv.FormatBool(res.UpdateAvailable)}, res)
				}
				checkOnly, _ := cmd.Flags().GetBool("check")
				// The version you have after this command. Outside the managed limits it
				// would not start.
				after := res.Current
				if res.UpdateAvailable {
					after = res.Latest
				}
				if err := config.VersionGate(ctx.Cfg, after); err != nil {
					if !checkOnly {
						return fmt.Errorf("not updated: %w", err)
					}
					ctx.Infof("no update: %v\n", err)
					res.UpdateAvailable = false
					return report()
				}
				if !res.UpdateAvailable {
					ctx.Infof("tallyfy %s is already the latest on the %s channel\n", res.Current, res.Channel)
					return report()
				}
				if checkOnly {
					ctx.Infof("update available: %s -> %s (run `%s`)\n", res.Current, res.Latest, update.Command())
					return report()
				}
				if ctx.DryRun {
					// The same refusal as without --dry-run.
					if _, err := update.Target(); err != nil {
						return err
					}
					if ctx.OutputMode != output.ModeTable {
						return report()
					}
					ctx.DryRunf("install tallyfy %s in place of %s, from the %s channel", res.Latest, res.Current, res.Channel)
					return nil
				}
				ctx.Infof("updating tallyfy %s -> %s...\n", res.Current, res.Latest)
				if err := update.Apply(cmd.Context(), res, Stderr); err != nil {
					return err
				}
				ctx.Infof("updated to %s\n", res.Latest)
				return nil
			},
		}
		cmd.Flags().Bool("check", false, "only check for an update; do not install")
		cmd.Flags().String("channel", "", "release channel: stable or latest (default from settings)")
		root.AddCommand(cmd)
	})
}
