package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// State is the persisted session/auth context (~/.tallyfy/state.json):
// current org and per-project trust decisions. Actual secrets live in the
// keychain, never here (spec §6.2).
type State struct {
	CurrentOrg        string   `json:"current_org"`
	TrustedWorkspaces []string `json:"trusted_workspaces"`
}

// statePath returns the state.json location. It derives from the
// test-overridable userHomeDir, so tests redirect it via that hook.
func statePath() (string, error) {
	home, err := userHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".tallyfy", "state.json"), nil
}

// LoadState reads ~/.tallyfy/state.json. A missing file yields an empty state
// and no error; a corrupt file yields an empty state and an error.
func LoadState() (*State, error) {
	p, err := statePath()
	if err != nil {
		return &State{}, err
	}
	data, err := os.ReadFile(p) //nolint:gosec // G304: reads the CLI's own state.json under ~/.tallyfy
	if err != nil {
		if os.IsNotExist(err) {
			return &State{}, nil
		}
		return &State{}, err
	}
	st := &State{}
	if err := json.Unmarshal(data, st); err != nil {
		return &State{}, fmt.Errorf("%s: invalid JSON: %v", p, err)
	}
	return st, nil
}

// SaveState writes state.json atomically (temp file + rename) with 0600
// permissions, creating ~/.tallyfy (0700) as needed. To change what is there,
// use UpdateState.
func SaveState(s *State) error {
	p, err := statePath()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p, append(data, '\n'), 0o600)
}

// UpdateState changes state.json. change gets the state that is in the file now
// and reports whether it changed it. Commands that run at the same time take
// turns, so that none of them undoes the change of another.
func UpdateState(change func(*State) bool) error {
	// With nothing to change there is nothing to lock or write, so this also
	// works where the home folder cannot be written to.
	if st, err := LoadState(); err != nil || !change(st) {
		return err
	}
	p, err := statePath()
	if err != nil {
		return err
	}
	unlock, err := lockFile(p)
	if err != nil {
		return err
	}
	defer unlock()
	st, err := LoadState()
	if err != nil || !change(st) {
		return err
	}
	return SaveState(st)
}

// writeFileAtomic writes data to path via a same-directory temp file followed
// by rename, creating the parent directory (0700) as needed.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // no-op after a successful rename
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
