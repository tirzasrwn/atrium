//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package simple

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
)

type stateLock struct {
	file *os.File
}

func openLockFile(path string) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("state: lock %s is not a regular file", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("state: stat lock %s: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("state: open lock %s: %w", path, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("state: chmod lock %s: %w", path, err)
	}
	return f, nil
}

func tryAcquireStateLock(path string) (*stateLock, bool, error) {
	f, err := openLockFile(path)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return nil, false, nil
		}
		_ = f.Close()
		return nil, false, fmt.Errorf("state: lock %s: %w", path, err)
	}
	return &stateLock{file: f}, true, nil
}

func acquireStateLock(path string) (*stateLock, error) {
	lock, ok, err := tryAcquireStateLock(path)
	if err != nil {
		return nil, err
	}
	if !ok {
		owner := ""
		if data, err := os.ReadFile(path); err == nil {
			owner = strings.TrimSpace(string(data))
		}
		if len(owner) > 512 {
			owner = owner[:512]
		}
		if owner == "" {
			owner = "owner info unavailable"
		}
		return nil, fmt.Errorf("state: %s is already locked by another process (%s)", path, owner)
	}
	f := lock.file
	if err := f.Truncate(0); err != nil {
		_ = lock.release()
		return nil, fmt.Errorf("state: truncate lock %s: %w", path, err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = lock.release()
		return nil, fmt.Errorf("state: seek lock %s: %w", path, err)
	}
	host, _ := os.Hostname()
	if _, err := fmt.Fprintf(f, "pid=%d host=%s started=%s\n", os.Getpid(), host, time.Now().UTC().Format(time.RFC3339)); err != nil {
		_ = lock.release()
		return nil, fmt.Errorf("state: write lock %s: %w", path, err)
	}
	_ = f.Sync()
	return lock, nil
}

func (l *stateLock) release() error {
	if l == nil || l.file == nil {
		return nil
	}
	errUnlock := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	errClose := l.file.Close()
	l.file = nil
	return errors.Join(errUnlock, errClose)
}

// TryLockStatePath attempts to lock a room state path without blocking. It is
// used by startup GC to avoid touching active rooms.
func TryLockStatePath(statePath string) (release func(), acquired bool, err error) {
	lock, ok, err := tryAcquireStateLock(statePath + ".lock")
	if err != nil || !ok {
		return nil, ok, err
	}
	return func() { _ = lock.release() }, true, nil
}
