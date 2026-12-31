// Package chats owns the on-disk layout of permanently kept chats under the
// user's data directory: one directory per slug containing room.json,
// state.json, and the attachment blob directory.
package chats

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

var validNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,46}[a-z0-9])?$`)

// ValidName reports whether name is a valid kept-chat slug: 1 to 48 lowercase
// ASCII letters, digits, or hyphens, starting and ending with a letter or digit.
func ValidName(name string) bool {
	return validNamePattern.MatchString(name)
}

// DefaultRoot returns the kept-chat root directory:
// ${XDG_DATA_HOME:-$HOME/.local/share}/atrium/chats.
func DefaultRoot() (string, error) {
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "atrium", "chats"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "atrium", "chats"), nil
}

// Dir returns the directory for one kept chat.
func Dir(root, name string) string {
	return filepath.Join(root, name)
}

// Info describes one kept chat found on disk.
type Info struct {
	Name     string
	Messages int
	Updated  time.Time
}

type stateMeta struct {
	History []json.RawMessage `json:"history"`
}

// List reads kept-chat metadata without taking any room lock. Missing root
// returns an empty slice; non-directories and invalid or malformed chat
// directories are skipped.
func List(root string) ([]Info, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return []Info{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]Info, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !ValidName(name) {
			continue
		}
		dir := filepath.Join(root, name)
		data, err := os.ReadFile(filepath.Join(dir, "state.json"))
		if err != nil {
			continue
		}
		var meta stateMeta
		if err := json.Unmarshal(data, &meta); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		out = append(out, Info{
			Name:     name,
			Messages: len(meta.History),
			Updated:  info.ModTime(),
		})
	}
	return out, nil
}
