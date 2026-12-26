package config

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// systemLock takes the lock on f, unless another command holds it. Closing f gives
// the lock back.
func systemLock(f *os.File) (taken bool, err error) {
	const flags = windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY
	err = windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
	switch {
	case errors.Is(err, windows.ERROR_LOCK_VIOLATION), errors.Is(err, windows.ERROR_IO_PENDING):
		return false, nil
	case errors.Is(err, windows.ERROR_INVALID_FUNCTION): // a drive without locks says this
		return false, errors.ErrUnsupported
	}
	return err == nil, err
}
