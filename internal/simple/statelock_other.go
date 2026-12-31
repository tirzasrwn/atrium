//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package simple

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

type stateLock struct {
	path string
}

func staleLockError(path, owner string) error {
	if owner == "" {
		owner = "owner info unavailable"
	}
	return fmt.Errorf("state: %s is already locked (%s); if no Atrium process is running this is a stale lock file, remove it and retry", path, owner)
}

func acquireStateLock(path string) (*stateLock, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("state: lock %s is not a regular file", path)
		}
		if data, err := os.ReadFile(path); err == nil {
			return nil, staleLockError(path, strings.TrimSpace(string(data)))
		}
		return nil, staleLockError(path, "")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("state: stat lock %s: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("state: lock %s: %w", path, err)
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		_ = os.Remove(path)
		if err == nil {
			err = fmt.Errorf("not a regular file")
		}
		return nil, fmt.Errorf("state: lock %s: %w", path, err)
	}
	host, _ := os.Hostname()
	_, _ = fmt.Fprintf(f, "pid=%d host=%s started=%s\n", os.Getpid(), host, time.Now().UTC().Format(time.RFC3339))
	_ = f.Close()
	return &stateLock{path: path}, nil
}

func (l *stateLock) release() error {
	if l == nil {
		return nil
	}
	// Leave the lockfile in place; the non-Unix fallback uses exclusive-create
	// ownership and stale lockfiles require explicit removal with the error
	// guidance from staleLockError.
	l.path = ""
	return nil
}

// TryLockFile attempts to lock an explicit lockfile path without blocking.
func TryLockFile(path string) (release func(), acquired bool, err error) {
	lock, err := acquireStateLock(path)
	if err != nil {
		return nil, false, nil
	}
	return func() { _ = lock.release() }, true, nil
}

// TryLockStatePath attempts to lock a room state path without blocking. It is
// used by startup GC to avoid touching active rooms.
func TryLockStatePath(statePath string) (release func(), acquired bool, err error) {
	return TryLockFile(statePath + ".lock")
}
