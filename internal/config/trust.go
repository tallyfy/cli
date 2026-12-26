package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/tallyfy/cli/internal/output"
	"github.com/tallyfy/cli/pkg/tallyfy"
)

// lstat is os.Lstat. A test replaces it to see which paths are looked up.
var lstat = os.Lstat

// trustEntry returns the text that stands for a folder in the trust list: its
// absolute path with every symbolic link resolved. Trust then belongs to the
// folder that the user looked at, and not to a link that can lead elsewhere
// later.
func trustEntry(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// trusts reports whether the user trusts dir, a path from trustEntry. Trusting
// a folder says nothing about the folders above or below it.
func (s *State) trusts(dir string) bool {
	return slices.ContainsFunc(s.TrustedWorkspaces, func(entry string) bool { return namesDir(entry, dir) })
}

// namesDir reports whether an entry of the trust list stands for dir, a path
// from trustEntry. It compares text first, and asks the file system only about an
// entry whose text may be another spelling of dir. So it does not wait for each
// other trusted folder, such as one on a network drive that is gone. It asks for
// each part of the path that differs, so that a link in the entry never leads to
// dir.
func namesDir(entry, dir string) bool {
	const separator = string(filepath.Separator)
	a, b := strings.Split(entry, separator), strings.Split(dir, separator)
	if !slices.EqualFunc(a, b, maybeSameName) {
		return false
	}
	for i := range a {
		if a[i] != b[i] && !sameFile(strings.Join(a[:i+1], separator), strings.Join(b[:i+1], separator)) {
			return false
		}
	}
	return true
}

// maybeSameName reports whether a file system can take two names for one. Many
// ignore letter case. Outside ASCII there is more: an accent can be a part of
// the letter or a character of its own, and a Mac takes a sharp s for ss.
func maybeSameName(a, b string) bool {
	return strings.EqualFold(a, b) || !isASCII(a) || !isASCII(b)
}

func isASCII(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r > unicode.MaxASCII })
}

// sameFile reports whether two paths lead to one file or folder. A link counts
// as itself.
func sameFile(a, b string) bool {
	fa, errA := lstat(a)
	fb, errB := lstat(b)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}

// WorkspaceTrusted reports whether the user trusts projectDir. When the trust
// list cannot be read the answer is no, and the error says why.
func WorkspaceTrusted(projectDir string) (bool, error) {
	if projectDir == "" {
		return false, nil
	}
	st, err := LoadState()
	if err != nil {
		return false, fmt.Errorf("cannot read your trust list: %w", err)
	}
	dir, err := trustEntry(projectDir)
	if err != nil {
		return false, err
	}
	return st.trusts(dir), nil
}

// TrustWorkspace records projectDir in state.json. Idempotent.
func TrustWorkspace(projectDir string) error {
	if projectDir == "" {
		return fmt.Errorf("nothing to trust: no project folder was found here or in a folder above. A project folder has a .tallyfy folder in it. ~/.tallyfy holds your own settings and never counts as a project")
	}
	dir, err := trustEntry(projectDir)
	if err != nil {
		return err
	}
	return UpdateState(func(st *State) bool {
		if st.trusts(dir) {
			return false
		}
		st.TrustedWorkspaces = append(st.TrustedWorkspaces, dir)
		return true
	})
}

// UntrustWorkspace removes projectDir from state.json, under every name the
// folder has there, and also when an earlier version stored its path with the
// links in it. Removing a workspace that was never trusted is not an error.
func UntrustWorkspace(projectDir string) error {
	if projectDir == "" {
		return fmt.Errorf("no project directory to untrust")
	}
	dir, err := trustEntry(projectDir)
	if err != nil {
		return err
	}
	return UpdateState(func(st *State) bool {
		before := len(st.TrustedWorkspaces)
		st.TrustedWorkspaces = slices.DeleteFunc(st.TrustedWorkspaces, func(entry string) bool {
			return namesDir(entry, projectDir) || namesDir(entry, dir)
		})
		return len(st.TrustedWorkspaces) < before
	})
}

// withoutTrust returns the part of a workspace's settings that applies before
// the user trusts it: the settings that can only make the CLI stricter. Every
// other setting waits, and so does one that is added to Settings later.
// ownMode is the default mode from the user's own settings.
//
// Ask rules tighten under every default mode but "deny". The final mode is not
// known here, so merge takes them out in that case.
func (s Settings) withoutTrust(ownMode string) *Settings {
	out := &Settings{}
	if p := s.Permissions; p != nil {
		out.Permissions = &PermissionsBlock{Deny: p.Deny, Ask: p.Ask}
		if p.DefaultMode != nil && atLeastAsStrict(*p.DefaultMode, ownMode) {
			out.Permissions.DefaultMode = p.DefaultMode
		}
	}
	if s.MCP != nil {
		out.MCP = &MCPBlock{DisabledServers: s.MCP.DisabledServers}
	}
	if s.Telemetry != nil && isFalse(s.Telemetry.Enabled) {
		out.Telemetry = &TelemetryBlock{Enabled: s.Telemetry.Enabled}
	}
	if s.Update != nil && isFalse(s.Update.AutoUpdate) {
		out.Update = &UpdateBlock{AutoUpdate: s.Update.AutoUpdate}
	}
	return out
}

// atLeastAsStrict reports whether default mode a lets no more through than b.
// It is false for a mode that does not exist.
func atLeastAsStrict(a, b string) bool {
	order := []string{"allow", "ask", "deny"}
	return slices.Index(order, a) >= slices.Index(order, b)
}

func isFalse(b *bool) bool { return b != nil && !*b }

// heldValues returns the workspace's values that wait for trust: the ones that
// are in all, which is merged as if the workspace were trusted, and not in now.
func heldValues(now, all *Resolved) []SourceInfo {
	var held []SourceInfo
	for _, s := range all.Sources {
		value, known := Get(now, s.Key)
		inForce := known && sameValue(s.Key, value, s.Value) || slices.Contains(now.Sources, s)
		if s.Scope.FromWorkspace() && !inForce && !all.overruled(s.Key) {
			held = append(held, s)
		}
	}
	return held
}

// sameValue reports whether two values of key do the same. Two addresses do when
// the client sends requests to the same place with them.
func sameValue(key, a, b string) bool {
	if key == "baseUrl" {
		a, b = tallyfy.EffectiveBaseURL(a), tallyfy.EffectiveBaseURL(b)
	}
	return a == b
}

// overruled reports whether managed settings leave nothing of the workspace's
// value for key to wait for trust. A forced org replaces it. With managed rules
// only, trust adds no allow rule and no default mode, and the deny rules of a
// workspace apply without trust.
func (r *Resolved) overruled(key string) bool {
	return r.ForceOrg != "" && key == "org" ||
		r.AllowManagedRulesOnly && strings.HasPrefix(key, "permissions.")
}

// NotTrustedError stops a command when the workspace sets a value that the
// command needs, and that value waits for trust. Going on with the user's own
// value would act somewhere, or as someone, that the project does not mean.
type NotTrustedError struct {
	Held    SourceInfo
	Instead string // how the user names a value of their own
	Why     error  // why the trust list could not be read, or nil
}

func (e *NotTrustedError) Error() string {
	file := output.Printable(e.Held.File)
	if e.Why != nil {
		return fmt.Sprintf("%s sets %s to %q, and this workspace is not trusted: %s. To choose your own value, %s",
			file, e.Held.Key, e.Held.Value, output.Printable(e.Why.Error()), e.Instead)
	}
	return fmt.Sprintf("%s sets %s to %q, and this workspace is not trusted. Run `tallyfy trust` to use that value, or %s to choose your own",
		file, e.Held.Key, e.Held.Value, e.Instead)
}

// HeldValue returns the workspace's value for key, if it waits for trust.
func (r *Resolved) HeldValue(key string) (held SourceInfo, waits bool) {
	i := slices.IndexFunc(r.Held, func(s SourceInfo) bool { return s.Key == key })
	if i < 0 {
		return SourceInfo{}, false
	}
	return r.Held[i], true
}

// StopIfHeld returns a *NotTrustedError when the workspace's value for key
// waits for trust.
func (r *Resolved) StopIfHeld(key, instead string) error {
	if held, waits := r.HeldValue(key); waits {
		return &NotTrustedError{Held: held, Instead: instead, Why: r.TrustErr}
	}
	return nil
}

// HeldWarnings says once for each settings file which settings wait for trust.
func (r *Resolved) HeldWarnings() []string {
	names := map[string][]string{}
	for _, h := range r.Held {
		if name := settingName(h.Key); !slices.Contains(names[h.File], name) {
			names[h.File] = append(names[h.File], name)
		}
	}
	var out []string
	for _, file := range sortedKeys(names) {
		path, ignored := output.Printable(file), strings.Join(names[file], ", ")
		if r.TrustErr != nil {
			out = append(out, fmt.Sprintf("%s: ignored: %s (%s). To choose your own values, pass flags such as --org and --base-url", path, ignored, output.Printable(r.TrustErr.Error())))
			continue
		}
		out = append(out, fmt.Sprintf("%s: ignored until you run `tallyfy trust`: %s", path, ignored))
	}
	return out
}

// NextStep tells a user whose workspace is not trusted what to do, or why the
// workspace cannot be trusted now.
func (r *Resolved) NextStep() string {
	if r.TrustErr != nil {
		return output.Printable(r.TrustErr.Error())
	}
	return "run `tallyfy trust` to allow it"
}

// settingName leaves off the part of a key that the settings file made up: the
// variable of an env key and the event of a hooks key.
func settingName(key string) string {
	if name, _, _ := strings.Cut(key, "."); name == "env" || name == "hooks" {
		return name
	}
	return key
}
