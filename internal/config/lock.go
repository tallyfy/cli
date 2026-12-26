package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// lockRetry is the pause between two tries to take a lock.
const lockRetry = 20 * time.Millisecond

// Variables, so that a test can wait for less and stand in for the system.
var (
	// lockWait is how long a command waits for its turn. A command holds a lock
	// for some milliseconds.
	lockWait = 20 * time.Second
	tryLock  = systemLock
)

// lockFile takes the lock on path, so that one command at a time changes the
// file, and returns the function that gives it back. It is a lock of the
// operating system on a file next to it, path.lock, so it ends with the command
// that holds it, also when that command is killed. The lock file stays where it
// is: after a removal, two commands could each lock a file of that name. On a file
// system without locks, such as some network drives, commands take no turns and
// each one goes on.
func lockFile(path string) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil { //nolint:gosec // G703: the folder of the CLI's own state.json, ~/.tallyfy
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // G304: a file next to the CLI's own state.json
	if err != nil {
		return nil, err
	}
	unlock = func() { _ = f.Close() }
	for deadline := time.Now().Add(lockWait); ; time.Sleep(lockRetry) {
		taken, err := tryLock(f)
		switch {
		case taken, noLocks(err):
			return unlock, nil
		case err != nil && !errors.Is(err, syscall.EINTR): // EINTR: a signal came first
			unlock()
			return nil, fmt.Errorf("cannot lock %s: %w", f.Name(), err)
		case time.Now().After(deadline):
			unlock()
			return nil, fmt.Errorf("another tallyfy command is changing %s", path)
		}
	}
}

// noLocks reports whether err says that the file system has no locks. NFS says
// ENOLCK when no lock service runs, and Go does not count that as unsupported.
func noLocks(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.ENOLCK)
}
