// Package keep orchestrates moving a running chat between ephemeral storage
// and a permanent kept-chat directory.
package keep

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"atrium/internal/chats"
	"atrium/internal/model"
	"atrium/internal/roomstate"
	"atrium/internal/simple"
)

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

// Keep moves the running chat into <Root>/<name> and persists all future
// changes there.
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
	target := chats.Dir(m.Root, name)
	if _, err := os.Lstat(target); err == nil {
		return "", model.E(model.CodeNameTaken, "kept chat %q already exists", name)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", model.E(model.CodeInternal, "stat kept chat: %v", err)
	}
	if err := os.MkdirAll(m.Root, 0o700); err != nil {
		return "", model.E(model.CodeInternal, "create kept chat root: %v", err)
	}
	if err := os.Chmod(m.Root, 0o700); err != nil {
		return "", model.E(model.CodeInternal, "chmod kept chat root: %v", err)
	}
	if err := os.Mkdir(target, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", model.E(model.CodeNameTaken, "kept chat %q already exists", name)
		}
		return "", model.E(model.CodeInternal, "create kept chat dir: %v", err)
	}
	removeTarget := func() { _ = os.RemoveAll(target) }
	if err := roomstate.Save(filepath.Join(target, "room.json"), m.RoomFile); err != nil {
		removeTarget()
		return "", model.E(model.CodeInternal, "save kept room link: %v", err)
	}
	oldStatePath := statePathFor(m.StateDir, m.RoomFile.RoomID)
	if err := m.Svc.RehomeState(filepath.Join(target, "state.json")); err != nil {
		removeTarget()
		return "", model.E(model.CodeInternal, "keep chat state: %v", err)
	}
	if m.RoomConfigPath != "" && filepath.Clean(m.RoomConfigPath) != filepath.Clean(filepath.Join(target, "room.json")) {
		if err := os.Remove(m.RoomConfigPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			if rollbackErr := m.Svc.RehomeState(oldStatePath); rollbackErr == nil {
				removeTarget()
			}
			return "", model.E(model.CodeInternal, "remove ephemeral room link: %v", err)
		}
	}
	m.keptAs = name
	m.Svc.PublishKeepEvent(name)
	return name, nil
}

// Unkeep returns a kept chat to ephemeral storage and deletes the permanent
// copy after the new location is committed.
func (m *Manager) Unkeep() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.keptAs == "" {
		return model.E(model.CodeNotKept, "chat is not kept")
	}
	if m.Svc == nil || m.RoomFile == nil {
		return model.E(model.CodeInternal, "keep is not configured for this room")
	}
	target := chats.Dir(m.Root, m.keptAs)
	ephemeral := statePathFor(m.StateDir, m.RoomFile.RoomID)
	if err := m.Svc.RehomeState(ephemeral); err != nil {
		return model.E(model.CodeInternal, "unkeep chat state: %v", err)
	}
	if m.RoomConfigPath != "" {
		if err := roomstate.Save(m.RoomConfigPath, m.RoomFile); err != nil {
			_ = m.Svc.RehomeState(filepath.Join(target, "state.json"))
			return model.E(model.CodeInternal, "restore ephemeral room link: %v", err)
		}
	}
	if err := os.RemoveAll(target); err != nil {
		return model.E(model.CodeInternal, "remove kept chat dir: %v", err)
	}
	m.keptAs = ""
	m.Svc.PublishKeepEvent("")
	return nil
}
