package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const (
	lockRetry = 20 * time.Millisecond
	// lockStale is the age at which a lock counts as left behind by a command
	// that was killed. A command holds one for some milliseconds.
	lockStale = 10 * time.Second
	// lockWait is how long a command waits for its turn. It is longer than
	// lockStale, so that a lock that was left behind stops nobody.
	lockWait = 2 * lockStale
)

// lockFile takes the lock on path, so that one command at a time changes the
// file, and returns the function that gives it back. The lock is a file next to
// it, path.lock, which only one command can create.
func lockFile(path string) (unlock func(), err error) {
	lock := path + ".lock"
	if err := os.MkdirAll(filepath.Dir(lock), 0o700); err != nil {
		return nil, err
	}
	for deadline := time.Now().Add(lockWait); ; time.Sleep(lockRetry) {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // G304: a file next to the CLI's own state.json
		if err == nil {
			_ = f.Close()
			return func() { _ = os.Remove(lock) }, nil
		}
		// Windows says "access denied" for a file that is being deleted.
		taken := errors.Is(err, fs.ErrExist) || runtime.GOOS == "windows" && errors.Is(err, fs.ErrPermission)
		if !taken {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("another tallyfy command is changing %s. If none is running, delete %s: %w", path, lock, err)
		}
		if fi, err := os.Stat(lock); err == nil && time.Since(fi.ModTime()) > lockStale {
			_ = os.Remove(lock)
		}
	}
}
