package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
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

// Some file systems, such as the one on a Mac, know a folder by several names
// that hold other characters. Trust given with one name counts for each of them,
// and so does taking it away. A file system that tells the names apart has two
// folders, and trust in one says nothing about the other.
func TestTrustFollowsEveryNameOfAFolder(t *testing.T) {
	for _, names := range [][2]string{
		{"Caf\u00e9", "Cafe\u0301"}, // an accent as part of the letter, and as a character of its own
		{"stra\u00dfe", "STRASSE"},
		{"Caf\u00e9/repo", "Cafe\u0301/repo"},
	} {
		for _, swap := range []bool{false, true} {
			e := setupTestEnv(t)
			given, other := filepath.Join(e.home, names[0]), filepath.Join(e.home, names[1])
			if swap {
				given, other = other, given
			}
			if err := os.MkdirAll(given, 0o700); err != nil {
				t.Fatal(err)
			}
			_, err := os.Stat(other)
			oneFolder := err == nil
			if err := os.MkdirAll(other, 0o700); err != nil {
				t.Fatal(err)
			}

			if err := TrustWorkspace(given); err != nil {
				t.Fatal(err)
			}
			if !trusts(given) || trusts(other) != oneFolder {
				t.Errorf("%+q is trusted: %t. So is %+q: %t, want %t", given, trusts(given), other, trusts(other), oneFolder)
			}
			// Both names can be on the list, from a version that took them for two.
			if err := SaveState(&State{TrustedWorkspaces: []string{mustResolve(t, given), mustResolve(t, other)}}); err != nil {
				t.Fatal(err)
			}
			if err := UntrustWorkspace(other); err != nil {
				t.Fatal(err)
			}
			if trusts(other) || trusts(given) == oneFolder {
				t.Errorf("trust removed from %+q: it is trusted: %t. So is %+q: %t, want %t", other, trusts(other), given, trusts(given), !oneFolder)
			}
		}
	}
}

// A folder that is replaced by a link to another one does not pass its trust on,
// whatever characters its name has.
func TestTrustDoesNotFollowALinkWithAnotherName(t *testing.T) {
	e := setupTestEnv(t)
	old, other := filepath.Join(e.home, "B\u00fcro"), filepath.Join(e.home, "Caf\u00e9")
	for _, dir := range []string{old, other} {
		if err := os.MkdirAll(filepath.Join(dir, "repo"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := TrustWorkspace(filepath.Join(old, "repo")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(old); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, old); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	if trusts(filepath.Join(old, "repo")) || trusts(filepath.Join(other, "repo")) {
		t.Error("the trust moved along with the link")
	}
}

func mustResolve(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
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

// Changes at the same time each read the whole file and write it back. All of
// them are in it afterwards.
func TestStateKeepsChangesMadeAtOnce(t *testing.T) {
	e := setupTestEnv(t)
	const each = 12
	folder := func(name string, i int) string {
		dir := filepath.Join(filepath.Dir(e.home), fmt.Sprint(name, i))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	var stay, leave []string
	for i := range each {
		stay, leave = append(stay, folder("stay", i)), append(leave, folder("leave", i))
		if err := TrustWorkspace(leave[i]); err != nil {
			t.Fatal(err)
		}
	}

	var wg sync.WaitGroup
	do := func(change func() error) {
		wg.Go(func() {
			if err := change(); err != nil {
				t.Error(err)
			}
		})
	}
	for i := range each {
		do(func() error { return TrustWorkspace(stay[i]) })
		do(func() error { return UntrustWorkspace(leave[i]) })
	}
	do(func() error {
		return UpdateState(func(st *State) bool { st.CurrentOrg = "org_new"; return true })
	})
	wg.Wait()

	for i := range each {
		if !trusts(stay[i]) || trusts(leave[i]) {
			t.Errorf("round %d: trusted folder %t, removed folder %t, want true and false", i, trusts(stay[i]), trusts(leave[i]))
		}
	}
	st, err := LoadState()
	if err != nil || len(st.TrustedWorkspaces) != each || st.CurrentOrg != "org_new" {
		t.Errorf("state = %+v (%v), want %d folders and org_new", st, err, each)
	}
	if left, err := filepath.Glob(filepath.Join(e.home, ".tallyfy", ".*tmp*")); err != nil || len(left) != 0 {
		t.Errorf("left behind: %q (%v)", left, err)
	}
}

// A change waits while another command holds the lock. A lock file that no
// command holds is in nobody's way.
func TestStateLock(t *testing.T) {
	e := setupTestEnv(t)
	unlock, err := lockFile(filepath.Join(e.home, ".tallyfy", "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	const held = 300 * time.Millisecond
	start := time.Now()
	time.AfterFunc(held, unlock)
	if err := TrustWorkspace(e.project); err != nil || time.Since(start) < held {
		t.Errorf("done after %s (%v), want a wait of %s for the other command", time.Since(start), err, held)
	}
	start = time.Now()
	if err := UntrustWorkspace(e.project); err != nil || trusts(e.project) || time.Since(start) > lockWait/2 {
		t.Errorf("done after %s (%v), want no wait for the lock file alone", time.Since(start), err)
	}
}

// Nothing to change needs no lock and no write, so it also works where the home
// folder cannot be written to.
func TestTrustAgainWritesNothing(t *testing.T) {
	e := setupTestEnv(t)
	e.trust(t)
	dir := filepath.Join(e.home, ".tallyfy")
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // G302: the folder is made read-only on purpose
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // G302: puts the usual mode back
	if err := TrustWorkspace(e.project); err != nil {
		t.Errorf("trusting a trusted folder: %v", err)
	}
	if err := UntrustWorkspace(e.home); err != nil {
		t.Errorf("removing trust that was never given: %v", err)
	}
}

// The reason why no workspace can be trusted now names a path, so it is quoted
// where it goes into a message.
func TestTrustErrorIsPrintable(t *testing.T) {
	r := &Resolved{TrustErr: errors.New("/home\x1b[2K\nforged: is a directory"), Held: []SourceInfo{{Key: "org", Value: "org_ws", File: "settings.json"}}}
	for name, text := range map[string]string{
		"NextStep":     r.NextStep(),
		"HeldWarnings": strings.Join(r.HeldWarnings(), ""),
		"StopIfHeld":   r.StopIfHeld("org", "pass --org").Error(),
	} {
		if strings.ContainsAny(text, "\x1b\n") || !strings.Contains(text, `/home\x1b[2K\nforged: is a directory`) {
			t.Errorf("%s = %q, want the reason with escapes in it", name, text)
		}
	}
}
