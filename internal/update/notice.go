package update

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/mod/semver"
	"golang.org/x/term"

	"github.com/tallyfy/cli/internal/config"
	"github.com/tallyfy/cli/internal/version"
)

// stderrIsTerminal probes whether stderr is a TTY; package variable so tests
// can force either answer.
var stderrIsTerminal = func() bool {
	return term.IsTerminal(int(os.Stderr.Fd()))
}

// timeNow is the clock; package variable for tests.
var timeNow = time.Now

// recheckAfter is how long after one check the next one is due.
const recheckAfter = 24 * time.Hour

// noticeCheckTimeout is how long a command may wait at its end for the check.
const noticeCheckTimeout = 1500 * time.Millisecond

// ciEnvVars suppress the passive notice when present in the environment.
var ciEnvVars = []string{"CI", "GITHUB_ACTIONS", "TF_BUILD", "JENKINS_URL"}

// MaybeNotice asks GitHub at most once in 24 hours for the newest release, and
// prints one line to w (stderr) when that is newer than the running version and
// inside the version limits of the managed settings. It never errors, waits at most
// noticeCheckTimeout, and does nothing unless ALL gates hold:
//
//   - not --quiet, and output mode is "table" (never pollute machine output)
//   - update.autoUpdate is enabled in settings
//   - TALLYFY_NO_UPDATE_CHECK is unset (or "0"), or the managed settings decide
//     update.autoUpdate
//   - not in CI (CI, GITHUB_ACTIONS, TF_BUILD, JENKINS_URL all absent)
//   - stderr is a TTY
//   - this is a release build (version != "dev")
//
// The state file keeps the time of the last check, also of one that failed, and the
// newest version that a check found.
func MaybeNotice(cfg *config.Resolved, w io.Writer, outputMode string, quiet bool) {
	if quiet || outputMode != "table" || cfg == nil || !cfg.UpdateAutoUpdate {
		return
	}
	if v := os.Getenv(EnvNoUpdateCheck); v != "" && v != "0" && cfg.ManagedFile("update.autoUpdate") == "" {
		return
	}
	for _, name := range ciEnvVars {
		if _, ok := os.LookupEnv(name); ok {
			return
		}
	}
	if !stderrIsTerminal() {
		return
	}
	if version.Version == "dev" {
		return
	}

	st := readState()
	if timeNow().Unix()-st.LastCheckUnix <= int64(recheckAfter/time.Second) {
		return
	}
	// The time goes first. When it cannot be saved, every command would check again.
	st.LastCheckUnix = timeNow().Unix()
	if writeState(st) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), noticeCheckTimeout)
	defer cancel()
	if res, err := check(ctx, version.Version, Channel(cfg.UpdateChannel), ""); err == nil {
		st.LatestSeen = res.Latest
		_ = writeState(st)
	}

	current, latest := normalizeV(version.Version), normalizeV(st.LatestSeen)
	newer := semver.IsValid(latest) && semver.IsValid(current) && semver.Compare(latest, current) > 0
	// The version can come from an earlier check, on another channel or before this install.
	offered := semver.Prerelease(latest) == "" || channelHere(Channel(cfg.UpdateChannel)) == ChannelLatest
	if newer && offered && config.VersionGate(cfg, latest) == nil {
		_, _ = fmt.Fprintf(w, "A new version of tallyfy is available: %s -> %s (run: %s)\n", current, latest, Command())
	}
}
