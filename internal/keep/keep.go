// Package keep orchestrates moving a running chat between ephemeral storage
// and a permanent kept-chat directory.
package keep

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"atrium/internal/chats"
	"atrium/internal/model"
	"atrium/internal/roomstate"
	"atrium/internal/simple"
)

// Filesystem helpers are replaceable in package tests for failure injection.
var (
	renameFunc     = os.Rename
	removeAllFunc  = os.RemoveAll
	removeFileFunc = os.Remove
	syncDirFunc    = syncDirectory
)

var errTargetExists = errors.New("kept chat target already exists")

// Manager owns the Keep/Unkeep transitions for one running room.
type Manager struct {
	Svc            *simple.Service
	Root           string
	ConfigDir      string
	StateDir       string
	RoomFile       *roomstate.File
	RoomConfigPath string
	mu             sync.Mutex
	keptAs         string
}

// KeptAs returns the kept slug, or "" when the chat is ephemeral.
func (m *Manager) KeptAs() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.keptAs
}

// SetKeptAs records the slug of a chat loaded from a kept directory at startup.
func (m *Manager) SetKeptAs(name string) {
	m.mu.Lock()
	m.keptAs = name
	m.mu.Unlock()
}

func statePathFor(stateDir, roomID string) string {
	if strings.TrimSpace(stateDir) == "" {
		return ""
	}
	return filepath.Join(stateDir, roomID+".json")
}

func (m *Manager) rootDir() (string, error) {
	if strings.TrimSpace(m.Root) != "" {
		return m.Root, nil
	}
	return chats.DefaultRoot()
}

func syncDirectory(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	errSync := d.Sync()
	errClose := d.Close()
	return errors.Join(errSync, errClose)
}

func cleanupStaging(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	if err := removeAllFunc(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func joinError(primary, secondary error) error {
	if secondary == nil {
		return primary
	}
	if primary == nil {
		return secondary
	}
	return fmt.Errorf("%v (cleanup failed: %v)", primary, secondary)
}

// Keep moves the running chat into <Root>/<name> and persists all future
// changes there. The kept directory is staged under a hidden temp directory,
// made durable, atomically renamed into place, and only then are the old
// ephemeral copies removed.
func (m *Manager) Keep(name string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.keptAs != "" {
		return "", model.E(model.CodeAlreadyKept, "chat is already kept as %q", m.keptAs)
	}
	if !chats.ValidName(name) {
		return "", model.E(model.CodeInvalidName, "invalid chat name %q", name)
	}
	if m.Svc == nil || m.RoomFile == nil {
		return "", model.E(model.CodeInternal, "keep is not configured for this room")
	}
	root, err := m.rootDir()
	if err != nil {
		return "", model.E(model.CodeInternal, "resolve kept chats root: %v", err)
	}
	target := chats.Dir(root, name)
	if _, err := os.Lstat(target); err == nil {
		return "", model.E(model.CodeNameTaken, "kept chat %q already exists", name)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", model.E(model.CodeInternal, "stat kept chat: %v", err)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", model.E(model.CodeInternal, "create kept chat root: %v", err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return "", model.E(model.CodeInternal, "chmod kept chat root: %v", err)
	}
	stagingDir, err := os.MkdirTemp(root, ".staging-")
	if err != nil {
		return "", model.E(model.CodeInternal, "create kept chat staging dir: %v", err)
	}
	if err := roomstate.Save(filepath.Join(stagingDir, "room.json"), m.RoomFile); err != nil {
		cleanErr := cleanupStaging(stagingDir)
		return "", model.E(model.CodeInternal, "save kept room link: %v", joinError(err, cleanErr))
	}
	committed := false
	finalStatePath := filepath.Join(target, "state.json")
	result, err := m.Svc.RehomeStateStaged(stagingDir, finalStatePath, func(stagedStatePath, stagedBlobDir, finalBlobDir string) error {
		if err := syncDirFunc(stagingDir); err != nil {
			return fmt.Errorf("sync kept chat staging dir: %w", err)
		}
		if _, err := os.Lstat(target); err == nil {
			return errTargetExists
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("stat kept chat target: %w", err)
		}
		if err := renameFunc(stagingDir, target); err != nil {
			return fmt.Errorf("rename kept chat into place: %w", err)
		}
		if err := syncDirFunc(root); err != nil {
			rbErr := renameFunc(target, stagingDir)
			if rbErr != nil {
				return fmt.Errorf("sync kept chats root: %v (rollback rename failed: %v)", err, rbErr)
			}
			return fmt.Errorf("sync kept chats root: %w", err)
		}
		committed = true
		return nil
	})
	if err != nil {
		var cleanErr error
		if !committed {
			cleanErr = cleanupStaging(stagingDir)
		}
		if errors.Is(err, errTargetExists) {
			return "", model.E(model.CodeNameTaken, "kept chat %q already exists", name)
		}
		return "", model.E(model.CodeInternal, "keep chat state: %v", joinError(err, cleanErr))
	}

	m.keptAs = name
	m.Svc.PublishKeepEvent(name)

	var cleanErrs []error
	if m.RoomConfigPath != "" && filepath.Clean(m.RoomConfigPath) != filepath.Clean(filepath.Join(target, "room.json")) {
		if err := removeFileFunc(m.RoomConfigPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanErrs = append(cleanErrs, fmt.Errorf("remove ephemeral room link %s: %w", m.RoomConfigPath, err))
		}
	}
	if result.OldStatePath != "" {
		if err := removeFileFunc(result.OldStatePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanErrs = append(cleanErrs, fmt.Errorf("remove ephemeral state %s: %w", result.OldStatePath, err))
		}
	}
	if result.OldBlobDir != "" {
		if err := removeAllFunc(result.OldBlobDir); err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanErrs = append(cleanErrs, fmt.Errorf("remove ephemeral blobs %s: %w", result.OldBlobDir, err))
		}
	}
	if len(cleanErrs) > 0 {
		log.Printf("atrium: keep cleanup warning: %v", errors.Join(cleanErrs...))
	}
	return name, nil
}

// Unkeep returns a kept chat to ephemeral storage and deletes the permanent
// copy. The ephemeral state, blobs, and room config are fully committed before
// the kept directory is removed; cleanup failure after commit leaves the
// manager and session on the committed ephemeral location.
func (m *Manager) Unkeep() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.keptAs == "" {
		return model.E(model.CodeNotKept, "chat is not kept")
	}
	if m.Svc == nil || m.RoomFile == nil {
		return model.E(model.CodeInternal, "keep is not configured for this room")
	}
	root, err := m.rootDir()
	if err != nil {
		return model.E(model.CodeInternal, "resolve kept chats root: %v", err)
	}
	target := chats.Dir(root, m.keptAs)
	ephemeral := statePathFor(m.StateDir, m.RoomFile.RoomID)
	stagingParent := filepath.Join(os.TempDir(), "atrium-files", m.RoomFile.RoomID)
	if ephemeral != "" {
		stagingParent = filepath.Dir(ephemeral)
	}
	if err := os.MkdirAll(stagingParent, 0o700); err != nil {
		return model.E(model.CodeInternal, "create staging parent: %v", err)
	}
	if err := os.Chmod(stagingParent, 0o700); err != nil {
		return model.E(model.CodeInternal, "chmod staging parent: %v", err)
	}
	stagingDir, err := os.MkdirTemp(stagingParent, ".atrium-staging-")
	if err != nil {
		return model.E(model.CodeInternal, "create unkeep staging dir: %v", err)
	}

	var movedState, movedBlob string
	rollbackNew := func() error {
		var errs []error
		if movedState != "" {
			if err := removeFileFunc(movedState); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, fmt.Errorf("remove ephemeral state %s: %w", movedState, err))
			}
		}
		if movedBlob != "" {
			if err := removeAllFunc(movedBlob); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, fmt.Errorf("remove ephemeral blobs %s: %w", movedBlob, err))
			}
		}
		return errors.Join(errs...)
	}

	result, err := m.Svc.RehomeStateStaged(stagingDir, ephemeral, func(stagedStatePath, stagedBlobDir, finalBlobDir string) error {
		if _, err := os.Lstat(finalBlobDir); err == nil {
			if err := removeAllFunc(finalBlobDir); err != nil {
				return fmt.Errorf("remove stale ephemeral blobs: %w", err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("stat ephemeral blob dir: %w", err)
		}
		if err := renameFunc(stagedBlobDir, finalBlobDir); err != nil {
			return fmt.Errorf("move ephemeral blobs into place: %w", err)
		}
		movedBlob = finalBlobDir
		if err := syncDirFunc(filepath.Dir(finalBlobDir)); err != nil {
			rbErr := rollbackNew()
			return fmt.Errorf("sync ephemeral blob parent: %v (rollback failed: %v)", err, rbErr)
		}
		if ephemeral != "" {
			if err := os.MkdirAll(filepath.Dir(ephemeral), 0o700); err != nil {
				rbErr := rollbackNew()
				return fmt.Errorf("create ephemeral state dir: %v (rollback failed: %v)", err, rbErr)
			}
			if err := renameFunc(stagedStatePath, ephemeral); err != nil {
				rbErr := rollbackNew()
				return fmt.Errorf("move ephemeral state into place: %v (rollback failed: %v)", err, rbErr)
			}
			movedState = ephemeral
			if err := syncDirFunc(filepath.Dir(ephemeral)); err != nil {
				rbErr := rollbackNew()
				return fmt.Errorf("sync ephemeral state parent: %v (rollback failed: %v)", err, rbErr)
			}
		}
		if m.RoomConfigPath != "" {
			if err := roomstate.Save(m.RoomConfigPath, m.RoomFile); err != nil {
				rbErr := rollbackNew()
				if rbErr != nil {
					return fmt.Errorf("restore ephemeral room link: %v (rollback failed: %v)", err, rbErr)
				}
				return fmt.Errorf("restore ephemeral room link: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		cleanErr := cleanupStaging(stagingDir)
		return model.E(model.CodeInternal, "unkeep chat state: %v", joinError(err, cleanErr))
	}
	_ = result
	if err := cleanupStaging(stagingDir); err != nil {
		log.Printf("atrium: unkeep staging cleanup warning: %v", err)
	}
	m.keptAs = ""
	m.Svc.PublishKeepEvent("")
	if err := cleanupKeptDir(root, target); err != nil {
		log.Printf("atrium: unkeep cleanup warning: %v", err)
	}
	return nil
}

func cleanupKeptDir(root, target string) error {
	if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat kept chat dir: %w", err)
	}
	orphan, err := os.MkdirTemp(root, ".orphan-")
	if err != nil {
		if rmErr := removeAllFunc(target); rmErr == nil {
			return nil
		} else {
			return fmt.Errorf("create orphan name: %v (direct remove failed: %v)", err, rmErr)
		}
	}
	if err := os.Remove(orphan); err != nil {
		if rmErr := removeAllFunc(target); rmErr == nil {
			return nil
		} else {
			return fmt.Errorf("prepare orphan name: %v (direct remove failed: %v)", err, rmErr)
		}
	}
	if err := renameFunc(target, orphan); err != nil {
		if rmErr := removeAllFunc(target); rmErr == nil {
			return nil
		} else {
			return fmt.Errorf("move kept chat to orphan: %v (direct remove failed: %v)", err, rmErr)
		}
	}
	var errs []error
	if err := syncDirFunc(root); err != nil {
		errs = append(errs, fmt.Errorf("sync kept chats root: %w", err))
	}
	if err := removeAllFunc(orphan); err != nil {
		errs = append(errs, fmt.Errorf("remove orphan kept chat %s: %w", orphan, err))
	}
	return errors.Join(errs...)
}
