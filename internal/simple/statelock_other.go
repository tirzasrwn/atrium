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

func acquireStateLock(path string) (*stateLock, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("state: lock %s is not a regular file", path)
		}
		if data, err := os.ReadFile(path); err == nil {
			owner := strings.TrimSpace(string(data))
			if owner == "" {
				owner = "owner info unavailable"
			}
			return nil, fmt.Errorf("state: %s is already locked by another process (%s)", path, owner)
		}
		return nil, fmt.Errorf("state: %s is already locked by another process", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("state: stat lock %s: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("state: lock %s: %w", path, err)
	}
	host, _ := os.Hostname()
	_, _ = fmt.Fprintf(f, "pid=%d host=%s started=%s\n", os.Getpid(), host, time.Now().UTC().Format(time.RFC3339))
	_ = f.Close()
	return &stateLock{path: path}, nil
}

func (l *stateLock) release() error {
	if l == nil || l.path == "" {
		return nil
	}
	err := os.Remove(l.path)
	l.path = ""
	return err
}

// TryLockStatePath attempts to lock a room state path without blocking. It is
// used by startup GC to avoid touching active rooms.
func TryLockStatePath(statePath string) (release func(), acquired bool, err error) {
	lock, err := acquireStateLock(statePath + ".lock")
	if err != nil {
		return nil, false, nil
	}
	return func() { _ = lock.release() }, true, nil
}
