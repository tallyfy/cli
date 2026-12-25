package config

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// canonicalWorkspace returns the cleaned absolute form of projectDir used for
// trust comparisons.
func canonicalWorkspace(projectDir string) (string, error) {
	abs, err := filepath.Abs(projectDir)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

// WorkspaceTrusted reports whether projectDir was trusted via `tallyfy trust`
// (an exact absolute-path match against state.json). Empty, unknown, or
// unreadable state all resolve to untrusted.
func WorkspaceTrusted(projectDir string) bool {
	if projectDir == "" {
		return false
	}
	want, err := canonicalWorkspace(projectDir)
	if err != nil {
		return false
	}
	st, err := LoadState()
	if err != nil {
		return false
	}
	for _, w := range st.TrustedWorkspaces {
		if filepath.Clean(w) == want {
			return true
		}
	}
	return false
}

// TrustWorkspace records projectDir (absolute) in state.json. Idempotent.
func TrustWorkspace(projectDir string) error {
	if projectDir == "" {
		return fmt.Errorf("no project directory to trust (no .tallyfy directory found)")
	}
	want, err := canonicalWorkspace(projectDir)
	if err != nil {
		return err
	}
	st, err := LoadState()
	if err != nil {
		return err
	}
	for _, w := range st.TrustedWorkspaces {
		if filepath.Clean(w) == want {
			return nil // already trusted
		}
	}
	st.TrustedWorkspaces = append(st.TrustedWorkspaces, want)
	return SaveState(st)
}

// UntrustWorkspace removes projectDir from state.json. Removing a workspace
// that was never trusted is not an error.
func UntrustWorkspace(projectDir string) error {
	if projectDir == "" {
		return fmt.Errorf("no project directory to untrust")
	}
	want, err := canonicalWorkspace(projectDir)
	if err != nil {
		return err
	}
	st, err := LoadState()
	if err != nil {
		return err
	}
	kept := st.TrustedWorkspaces[:0]
	changed := false
	for _, w := range st.TrustedWorkspaces {
		if filepath.Clean(w) == want {
			changed = true
			continue
		}
		kept = append(kept, w)
	}
	if !changed {
		return nil
	}
	st.TrustedWorkspaces = kept
	return SaveState(st)
}

// withoutTrust returns the part of a workspace's settings that applies before
// the user trusts it. Until then its files may only make the CLI stricter. They
// never loosen a guard, start a program, or change where a request goes or who
// it goes as. ownMode is the default mode from the user's own settings.
//
// Ask rules are not handled here, because they depend on the final default
// mode: see merge.
func (s Settings) withoutTrust(ownMode string) *Settings {
	s.Org, s.BaseURL, s.Hooks, s.Env = nil, nil, nil, nil
	if s.Permissions != nil {
		p := *s.Permissions
		p.Allow = nil
		if p.DefaultMode != nil && looserMode(*p.DefaultMode, ownMode) {
			p.DefaultMode = nil
		}
		s.Permissions = &p
	}
	if s.Auth != nil {
		a := *s.Auth
		a.APIKeyHelper = nil
		s.Auth = &a
	}
	if s.Telemetry != nil {
		t := *s.Telemetry
		t.Endpoint = nil
		if t.Enabled != nil && *t.Enabled {
			t.Enabled = nil
		}
		s.Telemetry = &t
	}
	if s.Update != nil {
		u := *s.Update
		u.Channel = nil
		s.Update = &u
	}
	return &s
}

// looserMode reports whether default mode a lets more through than b. It is
// false for a mode that does not exist, which the loader warns about.
func looserMode(a, b string) bool {
	order := []string{"allow", "ask", "deny"}
	i := slices.Index(order, a)
	return i >= 0 && i < slices.Index(order, b)
}

// heldValues returns the workspace's values that wait for trust: the ones that
// are in all, which is merged as if the workspace were trusted, and not in now.
func heldValues(now, all *Resolved) []SourceInfo {
	var held []SourceInfo
	for _, s := range all.Sources {
		value, known := Get(now, s.Key)
		inForce := known && value == s.Value || slices.Contains(now.Sources, s)
		if s.Scope.FromWorkspace() && !inForce {
			held = append(held, s)
		}
	}
	return held
}

// NotTrustedError stops a command when the workspace sets a value that the
// command needs, and that value waits for trust. Going on with the user's own
// value would act somewhere, or as someone, that the project does not mean.
type NotTrustedError struct {
	Held    SourceInfo
	Instead string // how the user names a value of their own
}

func (e *NotTrustedError) Error() string {
	return fmt.Sprintf("%s sets %s to %q, and this workspace is not trusted. Run `tallyfy trust` to use that value, or %s to choose your own",
		e.Held.File, e.Held.Key, e.Held.Value, e.Instead)
}

// StopIfHeld returns a *NotTrustedError when the workspace's value for key
// waits for trust.
func (r *Resolved) StopIfHeld(key, instead string) error {
	for _, h := range r.Held {
		if h.Key == key {
			return &NotTrustedError{Held: h, Instead: instead}
		}
	}
	return nil
}

// heldWarnings says once for each settings file which settings wait for trust.
func heldWarnings(held []SourceInfo) []string {
	names := map[string][]string{}
	for _, h := range held {
		if name := settingName(h.Key); !slices.Contains(names[h.File], name) {
			names[h.File] = append(names[h.File], name)
		}
	}
	var out []string
	for _, file := range sortedKeys(names) {
		out = append(out, fmt.Sprintf("%s: ignored until you run `tallyfy trust`: %s", file, strings.Join(names[file], ", ")))
	}
	return out
}

// settingName leaves off the part of a key that the settings file made up: the
// variable of an env key and the event of a hooks key.
func settingName(key string) string {
	if name, _, _ := strings.Cut(key, "."); name == "env" || name == "hooks" {
		return name
	}
	return key
}
