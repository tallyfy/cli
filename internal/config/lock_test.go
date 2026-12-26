package config

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// One command at a time holds the lock. That also holds when a killed command
// left its file behind, and when the file of the one that holds it is old,
// because that command was suspended for a while.
func TestOneLockAtATime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	makeOld := func() {
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(path+".lock", old, old); err != nil {
			t.Error(err)
		}
	}
	writeFileT(t, path+".lock", "")
	makeOld()

	const commands, rounds = 8, 10
	var holders, turns atomic.Int32
	var wg sync.WaitGroup
	for range commands {
		wg.Go(func() {
			for range rounds {
				unlock, err := lockFile(path)
				if err != nil {
					t.Error(err)
					return
				}
				if n := holders.Add(1); n != 1 {
					t.Errorf("%d commands hold the lock at once", n)
				}
				makeOld()
				time.Sleep(time.Millisecond)
				turns.Add(1)
				holders.Add(-1)
				unlock()
			}
		})
	}
	wg.Wait()
	if n := turns.Load(); n != commands*rounds {
		t.Errorf("%d turns, want %d", n, commands*rounds)
	}
}

// A command that cannot take the lock says why. It waits only while another
// command holds it, and goes on where the file system has no locks.
func TestLockThatCannotBeTaken(t *testing.T) {
	e := setupTestEnv(t)
	oldWait, oldTry := lockWait, tryLock
	t.Cleanup(func() { lockWait, tryLock = oldWait, oldTry })

	unlock, err := lockFile(filepath.Join(e.home, ".tallyfy", "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	lockWait = 50 * time.Millisecond
	if err := TrustWorkspace(e.project); err == nil || !strings.Contains(err.Error(), "another tallyfy command is changing") {
		t.Errorf("the lock is taken: %v, want an error that says so", err)
	}
	unlock()

	lockWait = oldWait
	for _, tc := range []struct {
		system error
		goesOn bool
	}{
		{syscall.EACCES, false},
		{syscall.ENOSYS, true},
		{syscall.ENOLCK, true}, // NFS on Linux, when no lock service runs
	} {
		if err := SaveState(&State{}); err != nil { // without trust there is something to change
			t.Fatal(err)
		}
		tryLock = func(*os.File) (bool, error) { return false, tc.system }
		start := time.Now()
		err := TrustWorkspace(e.project)
		if time.Since(start) > lockWait/2 {
			t.Errorf("the system says %q: done after %s, want no wait", tc.system, time.Since(start))
		}
		if trusts(e.project) != tc.goesOn || errors.Is(err, tc.system) == tc.goesOn {
			t.Errorf("the system says %q: trusted = %t (%v), want %t", tc.system, trusts(e.project), err, tc.goesOn)
		}
	}
}

// A signal can end a try before it has an answer. Then the lock is tried again.
func TestLockIsTriedAgainAfterASignal(t *testing.T) {
	oldTry := tryLock
	t.Cleanup(func() { tryLock = oldTry })
	tries := 0
	tryLock = func(f *os.File) (bool, error) {
		if tries++; tries == 1 {
			return false, syscall.EINTR
		}
		return oldTry(f)
	}
	unlock, err := lockFile(filepath.Join(t.TempDir(), "file"))
	if err != nil || tries != 2 {
		t.Fatalf("%d tries (%v), want 2 and the lock", tries, err)
	}
	unlock()
}

// The lock ends with the command that holds it, also when that one is killed.
// The test starts itself as the other command.
func TestLockEndsWithItsCommand(t *testing.T) {
	const variable = "TEST_HOLD_LOCK_ON"
	if path := os.Getenv(variable); path != "" {
		unlock, err := lockFile(path)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		_, _ = os.Stdout.WriteString("locked\n")
		time.Sleep(time.Minute)
		return
	}
	path := filepath.Join(t.TempDir(), "file")
	other := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	other.Env = append(os.Environ(), variable+"="+path)
	out, err := other.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	if line, err := bufio.NewReader(out).ReadString('\n'); !strings.Contains(line, "locked") {
		t.Fatalf("the other command says %q (%v)", line, err)
	}

	taken := make(chan error, 1)
	go func() {
		unlock, err := lockFile(path)
		if err == nil {
			unlock()
		}
		taken <- err
	}()
	select {
	case err := <-taken:
		t.Fatalf("did not wait for the other command (%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := other.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-taken:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the lock is still in the way 5 seconds after its command was killed")
	}
}
