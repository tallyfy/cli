package update

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tallyfy/cli/internal/config"
	"github.com/tallyfy/cli/internal/version"
)

// clearEnv unsets variables for the test with automatic restore.
func clearEnv(t *testing.T, keys ...string) {
	t.Helper()
	for _, k := range keys {
		t.Setenv(k, "") // registers restoration of the original value
		_ = os.Unsetenv(k)
	}
}

// noticeSetup makes every gate pass: release version, TTY stderr, no CI env,
// fresh temp state file seeded with the given state.
func noticeSetup(t *testing.T, st State) {
	t.Helper()
	fakeStatePath(t)
	if err := writeState(st); err != nil {
		t.Fatal(err)
	}

	oldTTY := stderrIsTerminal
	stderrIsTerminal = func() bool { return true }
	t.Cleanup(func() { stderrIsTerminal = oldTTY })

	oldVersion := version.Version
	version.Version = "0.1.0"
	t.Cleanup(func() { version.Version = oldVersion })

	clearEnv(t, EnvNoUpdateCheck, "CI", "GITHUB_ACTIONS", "TF_BUILD", "JENKINS_URL")
}

func noticeCfg() *config.Resolved {
	return &config.Resolved{UpdateAutoUpdate: true, UpdateChannel: "stable"}
}

const wantNotice = "A new version of tallyfy is available: v0.1.0 -> v0.2.0 (run: tallyfy update)\n"

// The notice comes with the check, so it is there on the first run that finds a newer
// release, and at most once a day.
func TestMaybeNoticeOnceADay(t *testing.T) {
	noticeSetup(t, State{})
	githubStub(t, stubRelease("v0.2.0", false, false, true), nil, nil)
	now := time.Now()
	oldNow := timeNow
	timeNow = func() time.Time { return now }
	t.Cleanup(func() { timeNow = oldNow })

	for _, tc := range []struct {
		when, want string
		later      time.Duration
	}{
		{"on the first run", wantNotice, 0},
		{"a minute later", "", time.Minute},
		{"a day later", wantNotice, 25 * time.Hour},
	} {
		now = now.Add(tc.later)
		var buf bytes.Buffer
		MaybeNotice(noticeCfg(), &buf, "table", false)
		if buf.String() != tc.want {
			t.Errorf("%s: got %q, want %q", tc.when, buf.String(), tc.want)
		}
	}
}

// Homebrew updates its own install, where `tallyfy update` refuses. It has no prerelease,
// so the message names none, also on the latest channel.
func TestMaybeNoticeUnderHomebrew(t *testing.T) {
	for _, channel := range []string{"stable", "latest"} {
		noticeSetup(t, State{})
		fakeExecutable(t, "/opt/homebrew/Cellar/tallyfy/0.1.0/bin/tallyfy")
		githubStub(t, stubRelease("v0.2.0", false, false, true), []map[string]any{stubRelease("v0.3.0-rc.1", false, true, true)}, nil)
		cfg := noticeCfg()
		cfg.UpdateChannel = channel
		var buf bytes.Buffer
		MaybeNotice(cfg, &buf, "table", false)
		want := "A new version of tallyfy is available: v0.1.0 -> v0.2.0 (run: brew upgrade tallyfy/tap/tallyfy)\n"
		if buf.String() != want {
			t.Errorf("%s channel: got %q, want %q", channel, buf.String(), want)
		}
	}
}

func TestMaybeNoticeEnvZeroStillPrints(t *testing.T) {
	noticeSetup(t, State{})
	githubStub(t, stubRelease("v0.2.0", false, false, true), nil, nil)
	t.Setenv(EnvNoUpdateCheck, "0")
	var buf bytes.Buffer
	MaybeNotice(noticeCfg(), &buf, "table", false)
	if buf.String() != wantNotice {
		t.Errorf("TALLYFY_NO_UPDATE_CHECK=0 must not suppress: got %q", buf.String())
	}
}

// The variable does not decide for the managed settings.
func TestMaybeNoticeManagedSettingBeatsEnv(t *testing.T) {
	for scope, want := range map[config.Scope]string{config.ScopeManaged: wantNotice, config.ScopeUser: ""} {
		noticeSetup(t, State{})
		githubStub(t, stubRelease("v0.2.0", false, false, true), nil, nil)
		t.Setenv(EnvNoUpdateCheck, "1")
		cfg := noticeCfg()
		cfg.Sources = []config.SourceInfo{{Key: "update.autoUpdate", Value: "true", Scope: scope, File: "settings.json"}}
		var buf bytes.Buffer
		MaybeNotice(cfg, &buf, "table", false)
		if buf.String() != want {
			t.Errorf("update.autoUpdate true at %s scope: got %q, want %q", scope, buf.String(), want)
		}
	}
}

// The daily check does not say who asks. `tallyfy update` may, see TestCheckSendsHeaders.
func TestMaybeNoticeSendsNoToken(t *testing.T) {
	noticeSetup(t, State{})
	t.Setenv("GITHUB_TOKEN", "tok123")
	var seen []string
	note := func(r *http.Request) { seen = append(seen, r.URL.Path+r.Header.Get("Authorization")) }
	githubStub(t, stubRelease("v0.2.0", false, false, true), []map[string]any{stubRelease("v0.2.0", false, false, true)}, note)
	for channel, path := range map[string]string{"stable": "/repos/tallyfy/cli/releases/latest", "latest": "/repos/tallyfy/cli/releases"} {
		seen = nil
		if err := writeState(State{}); err != nil {
			t.Fatal(err)
		}
		cfg := noticeCfg()
		cfg.UpdateChannel = channel
		MaybeNotice(cfg, io.Discard, "table", false)
		if !slices.Equal(seen, []string{path}) {
			t.Errorf("%s channel: asked %q, want only %s and no token", channel, seen, path)
		}
	}
}

// A check that fails counts for the day too, so that a computer with no way to
// GitHub does not wait for an answer after each command. A newer version that an
// earlier check found is still named.
func TestMaybeNoticeWhenTheCheckFails(t *testing.T) {
	noticeSetup(t, State{LatestSeen: "v0.2.0"})
	old := APIBaseURL
	APIBaseURL = "http://127.0.0.1:1"
	t.Cleanup(func() { APIBaseURL = old })
	for _, want := range []string{wantNotice, ""} {
		var buf bytes.Buffer
		MaybeNotice(noticeCfg(), &buf, "table", false)
		if buf.String() != want {
			t.Errorf("got %q, want %q", buf.String(), want)
		}
	}
	if st := readState(); st.LatestSeen != "v0.2.0" || st.LastCheckUnix == 0 {
		t.Errorf("state = %+v, want the time of the check and the version found earlier", st)
	}
}

// The version that an earlier check found is named only when it is on the channel of this
// install. Before, the channel can have been another one, or the install not Homebrew's.
func TestMaybeNoticeWithAnEarlierVersion(t *testing.T) {
	old := APIBaseURL
	APIBaseURL = "http://127.0.0.1:1"
	t.Cleanup(func() { APIBaseURL = old })
	const (
		direct = "/usr/local/bin/tallyfy"
		brew   = "/opt/homebrew/Cellar/tallyfy/0.1.0/bin/tallyfy"
	)
	for _, tc := range []struct{ path, channel, seen, command string }{
		{direct, "stable", "v0.3.0-rc.1", ""},
		{direct, "latest", "v0.3.0-rc.1", "tallyfy update"},
		{direct, "latest", "v0.2.0", "tallyfy update"},
		{brew, "stable", "v0.3.0-rc.1", ""},
		{brew, "latest", "v0.3.0-rc.1", ""},
		{brew, "latest", "v0.2.0", "brew upgrade tallyfy/tap/tallyfy"},
	} {
		noticeSetup(t, State{LatestSeen: tc.seen})
		fakeExecutable(t, tc.path)
		cfg := noticeCfg()
		cfg.UpdateChannel = tc.channel
		want := ""
		if tc.command != "" {
			want = "A new version of tallyfy is available: v0.1.0 -> " + tc.seen + " (run: " + tc.command + ")\n"
		}
		var buf bytes.Buffer
		MaybeNotice(cfg, &buf, "table", false)
		if buf.String() != want {
			t.Errorf("%s on %s, %s seen earlier: got %q, want %q", tc.path, tc.channel, tc.seen, buf.String(), want)
		}
	}
}

// When the time of a check cannot be saved, every command would check again. So
// there is no check then.
func TestMaybeNoticeWithoutAPlaceForItsState(t *testing.T) {
	noticeSetup(t, State{})
	githubStub(t, stubRelease("v0.2.0", false, false, true), nil, nil)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	StatePath = func() (string, error) { return filepath.Join(file, "update-check.json"), nil }
	var buf bytes.Buffer
	MaybeNotice(noticeCfg(), &buf, "table", false)
	if buf.Len() != 0 {
		t.Errorf("printed %q, want nothing", buf.String())
	}
}

func TestMaybeNoticeGates(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, cfg *config.Resolved) (outputMode string, quiet bool)
	}{
		{"quiet", func(_ *testing.T, _ *config.Resolved) (string, bool) { return "table", true }},
		{"json mode", func(_ *testing.T, _ *config.Resolved) (string, bool) { return "json", false }},
		{"csv mode", func(_ *testing.T, _ *config.Resolved) (string, bool) { return "csv", false }},
		{"ndjson mode", func(_ *testing.T, _ *config.Resolved) (string, bool) { return "ndjson", false }},
		{"autoUpdate off", func(_ *testing.T, cfg *config.Resolved) (string, bool) {
			cfg.UpdateAutoUpdate = false
			return "table", false
		}},
		{"env opt-out 1", func(t *testing.T, _ *config.Resolved) (string, bool) {
			t.Setenv(EnvNoUpdateCheck, "1")
			return "table", false
		}},
		{"env opt-out true", func(t *testing.T, _ *config.Resolved) (string, bool) {
			t.Setenv(EnvNoUpdateCheck, "true")
			return "table", false
		}},
		{"CI", func(t *testing.T, _ *config.Resolved) (string, bool) {
			t.Setenv("CI", "true")
			return "table", false
		}},
		{"GITHUB_ACTIONS", func(t *testing.T, _ *config.Resolved) (string, bool) {
			t.Setenv("GITHUB_ACTIONS", "true")
			return "table", false
		}},
		{"TF_BUILD", func(t *testing.T, _ *config.Resolved) (string, bool) {
			t.Setenv("TF_BUILD", "True")
			return "table", false
		}},
		{"JENKINS_URL", func(t *testing.T, _ *config.Resolved) (string, bool) {
			t.Setenv("JENKINS_URL", "https://ci.local")
			return "table", false
		}},
		{"not a TTY", func(_ *testing.T, _ *config.Resolved) (string, bool) {
			stderrIsTerminal = func() bool { return false }
			return "table", false
		}},
		{"dev build", func(_ *testing.T, _ *config.Resolved) (string, bool) {
			version.Version = "dev"
			return "table", false
		}},
		{"nil cfg handled by caller guard", func(_ *testing.T, _ *config.Resolved) (string, bool) {
			return "table", false
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Fresh state per subtest: notice would fire if gates passed.
			noticeSetup(t, State{})
			githubStub(t, stubRelease("v0.2.0", false, false, true), nil, nil)
			cfg := noticeCfg()
			mode, quiet := tc.mutate(t, cfg)
			if tc.name == "nil cfg handled by caller guard" {
				cfg = nil
			}
			var buf bytes.Buffer
			MaybeNotice(cfg, &buf, mode, quiet)
			if buf.Len() != 0 {
				t.Errorf("gate %q failed: printed %q", tc.name, buf.String())
			}
		})
	}
}

// The notice offers only a version that `tallyfy update` would install.
func TestMaybeNoticeStaysInsideTheManagedLimits(t *testing.T) {
	for limit, want := range map[string]string{"0.1.9": "", "0.2.0": wantNotice} {
		noticeSetup(t, State{})
		githubStub(t, stubRelease("v0.2.0", false, false, true), nil, nil)
		cfg := noticeCfg()
		cfg.RequiredMaximumVersion = limit
		var buf bytes.Buffer
		MaybeNotice(cfg, &buf, "table", false)
		if buf.String() != want {
			t.Errorf("newest version allowed is %s: got %q, want %q", limit, buf.String(), want)
		}
	}
}

func TestMaybeNoticeUpToDateStaysSilent(t *testing.T) {
	for _, newest := range []string{"v0.1.0", "v0.0.9"} {
		noticeSetup(t, State{})
		githubStub(t, stubRelease(newest, false, false, true), nil, nil)
		var buf bytes.Buffer
		MaybeNotice(noticeCfg(), &buf, "table", false)
		if buf.Len() != 0 {
			t.Errorf("newest=%q: unexpectedly printed %q", newest, buf.String())
		}
		if st := readState(); st.LatestSeen != newest || st.LastCheckUnix == 0 {
			t.Errorf("newest=%q: state = %+v", newest, st)
		}
	}
}
