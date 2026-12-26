//go:build unix

package config

import (
	"errors"
	"os"
	"syscall"
)

// systemLock takes the lock on f, unless another command holds it. Closing f gives
// the lock back.
func systemLock(f *os.File) (taken bool, err error) {
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}
