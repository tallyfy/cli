package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStateSaveLoadRoundTrip(t *testing.T) {
	e := setupTestEnv(t)
	in := &State{CurrentOrg: "org_abc", TrustedWorkspaces: []string{"/x/y", "/a/b"}}
	if err := SaveState(in); err != nil {
		t.Fatalf("SaveState: %v", err)
	}

	out, err := LoadState()
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if out.CurrentOrg != in.CurrentOrg {
		t.Errorf("CurrentOrg = %q, want %q", out.CurrentOrg, in.CurrentOrg)
	}
	if len(out.TrustedWorkspaces) != 2 || out.TrustedWorkspaces[0] != "/x/y" || out.TrustedWorkspaces[1] != "/a/b" {
		t.Errorf("TrustedWorkspaces = %v, want %v", out.TrustedWorkspaces, in.TrustedWorkspaces)
	}

	p := filepath.Join(e.home, ".tallyfy", "state.json")
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat state.json: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("state.json mode = %v, want 0600", fi.Mode().Perm())
	}
	di, err := os.Stat(filepath.Dir(p))
	if err != nil {
		t.Fatalf("stat ~/.tallyfy: %v", err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Errorf("~/.tallyfy mode = %v, want 0700", di.Mode().Perm())
	}
}

func TestLoadStateMissingFile(t *testing.T) {
	setupTestEnv(t)
	st, err := LoadState()
	if err != nil {
		t.Fatalf("LoadState on missing file: %v", err)
	}
	if st.CurrentOrg != "" || len(st.TrustedWorkspaces) != 0 {
		t.Errorf("expected empty state, got %+v", st)
	}
}

func TestLoadStateCorruptFile(t *testing.T) {
	e := setupTestEnv(t)
	writeFileT(t, filepath.Join(e.home, ".tallyfy", "state.json"), `{ broken`)
	st, err := LoadState()
	if err == nil {
		t.Error("LoadState on corrupt file: want error")
	}
	if st == nil {
		t.Fatal("LoadState must still return a usable empty state")
	}
}

// trusts is WorkspaceTrusted for a test that expects no error. An error counts
// as no.
func trusts(dir string) bool {
	trusted, err := WorkspaceTrusted(dir)
	return trusted && err == nil
}

func TestTrustUntrustWorkspace(t *testing.T) {
	e := setupTestEnv(t)
	dir := e.project

	if trusts(dir) {
		t.Error("workspace trusted before TrustWorkspace")
	}
	if err := TrustWorkspace(dir); err != nil {
		t.Fatalf("TrustWorkspace: %v", err)
	}
	if !trusts(dir) {
		t.Error("workspace not trusted after TrustWorkspace")
	}

	// Idempotent: trusting again must not duplicate the entry.
	if err := TrustWorkspace(dir); err != nil {
		t.Fatalf("TrustWorkspace (repeat): %v", err)
	}
	st, err := LoadState()
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if len(st.TrustedWorkspaces) != 1 {
		t.Errorf("TrustedWorkspaces = %v, want exactly 1 entry", st.TrustedWorkspaces)
	}

	if err := UntrustWorkspace(dir); err != nil {
		t.Fatalf("UntrustWorkspace: %v", err)
	}
	if trusts(dir) {
		t.Error("workspace still trusted after UntrustWorkspace")
	}
	// Untrusting a never-trusted dir is not an error.
	if err := UntrustWorkspace(dir); err != nil {
		t.Errorf("UntrustWorkspace (repeat): %v", err)
	}
}

func TestTrustExactPathMatchOnly(t *testing.T) {
	e := setupTestEnv(t)
	if err := TrustWorkspace(e.project); err != nil {
		t.Fatalf("TrustWorkspace: %v", err)
	}
	child := filepath.Join(e.project, "sub")
	if trusts(child) {
		t.Error("child dir trusted via parent; trust must be an exact path match")
	}
	if trusts(filepath.Dir(e.project)) {
		t.Error("parent dir trusted via child; trust must be an exact path match")
	}
	// Unclean spellings of the same path still match.
	if !trusts(e.project + string(filepath.Separator)) {
		t.Error("trailing separator broke the exact-path match")
	}
}

// A folder keeps its trust however its path is spelled, and the list has one
// entry for it.
func TestTrustFollowsTheFolderNotTheSpelling(t *testing.T) {
	e := setupTestEnv(t)
	link := filepath.Join(filepath.Dir(e.home), "link")
	if err := os.Symlink(e.project, link); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	spellings := []string{e.project, link, e.project + "/../proj"}
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.project), "PROJ")); err == nil {
		spellings = append(spellings, filepath.Join(filepath.Dir(e.project), "PROJ")) // the file system ignores case
	}
	for _, trusted := range spellings {
		if err := TrustWorkspace(trusted); err != nil {
			t.Fatal(err)
		}
		for _, dir := range spellings {
			if !trusts(dir) {
				t.Errorf("%s was trusted, but %s is not", trusted, dir)
			}
			if err := TrustWorkspace(dir); err != nil {
				t.Fatal(err)
			}
		}
		if st, err := LoadState(); err != nil || len(st.TrustedWorkspaces) != 1 {
			t.Errorf("trusted folders = %v (%v), want the one entry", st.TrustedWorkspaces, err)
		}
		if err := UntrustWorkspace(e.project); err != nil || trusts(link) {
			t.Errorf("%s is still trusted after its trust was removed (%v)", link, err)
		}
	}
}

// Trust stays with the folder that the user looked at. An entry that is a link
// or a relative path, which only an earlier version or an edit by hand can have
// written, trusts nothing.
func TestTrustDoesNotMoveWithALink(t *testing.T) {
	e := setupTestEnv(t)
	root := filepath.Dir(e.home)
	link, other := filepath.Join(root, "link"), filepath.Join(root, "other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(e.project, link); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	if err := TrustWorkspace(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	if trusts(link) || trusts(other) || !trusts(e.project) {
		t.Errorf("after the link moved: link %t, new target %t, trusted folder %t, want only the last", trusts(link), trusts(other), trusts(e.project))
	}

	t.Chdir(e.project)
	for _, entry := range []string{link, "."} {
		if err := SaveState(&State{TrustedWorkspaces: []string{entry}}); err != nil {
			t.Fatal(err)
		}
		if trusts(e.project) || trusts(other) {
			t.Errorf("the entry %q trusts a folder", entry)
		}
	}
	if err := SaveState(&State{TrustedWorkspaces: []string{link}}); err != nil {
		t.Fatal(err)
	}
	if err := UntrustWorkspace(link); err != nil {
		t.Fatal(err)
	}
	if st, err := LoadState(); err != nil || len(st.TrustedWorkspaces) != 0 {
		t.Errorf("trusted folders = %v (%v), want the old entry gone", st.TrustedWorkspaces, err)
	}
}

// The check looks up no other trusted folder. One of them may be on a network
// drive that is gone, and every command would wait for it.
func TestTrustCheckLeavesOtherFoldersAlone(t *testing.T) {
	e := setupTestEnv(t)
	dir, err := filepath.EvalSymlinks(e.project)
	if err != nil {
		t.Fatal(err)
	}
	otherCase := filepath.Join(filepath.Dir(dir), "PROJ")
	others := []string{"/net/gone/repo", dir + "-2", filepath.Dir(dir), filepath.Join(dir, "sub")}
	if err := SaveState(&State{TrustedWorkspaces: append(others, otherCase)}); err != nil {
		t.Fatal(err)
	}
	var seen []string
	original := lstat
	t.Cleanup(func() { lstat = original })
	lstat = func(name string) (fs.FileInfo, error) {
		seen = append(seen, name)
		return original(name)
	}

	_, statErr := os.Stat(otherCase)
	if ignoresCase := statErr == nil; trusts(dir) != ignoresCase {
		t.Errorf("trusted through an entry in another case: %t, want %t on this file system", !ignoresCase, ignoresCase)
	}
	for _, name := range seen {
		if name != dir && name != otherCase {
			t.Errorf("the check looked up %s", name)
		}
	}
	if len(seen) == 0 {
		t.Error("the check never confirmed the entry in another case")
	}
}

func TestWorkspaceTrustedEmptyAndErrors(t *testing.T) {
	setupTestEnv(t)
	if trusts("") {
		t.Error(`WorkspaceTrusted("") = true, want false`)
	}
	if err := TrustWorkspace(""); err == nil {
		t.Error(`TrustWorkspace("") succeeded, want error`)
	}
	if err := UntrustWorkspace(""); err == nil {
		t.Error(`UntrustWorkspace("") succeeded, want error`)
	}
}

func TestWorkspaceTrustedCorruptStateFailsClosed(t *testing.T) {
	e := setupTestEnv(t)
	if err := TrustWorkspace(e.project); err != nil {
		t.Fatalf("TrustWorkspace: %v", err)
	}
	writeFileT(t, filepath.Join(e.home, ".tallyfy", "state.json"), `{ broken`)
	if trusted, err := WorkspaceTrusted(e.project); trusted || err == nil || !strings.Contains(err.Error(), "cannot read your trust list") {
		t.Errorf("corrupt state: trusted = %t, err = %v, want false and an error that says why", trusted, err)
	}
}
