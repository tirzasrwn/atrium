// Package chats owns the on-disk layout of permanently kept chats under the
// user's data directory: one directory per slug containing room.json,
// state.json, and the attachment blob directory.
package chats

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"atrium/internal/roomstate"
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
	infos, _, err := ListWithWarnings(root)
	return infos, err
}

// ListWithWarnings is List plus human-readable warnings for malformed kept
// directories (entries with a valid slug name whose contents are incomplete or
// corrupt). Missing root returns an empty slice with no warnings.
func ListWithWarnings(root string) ([]Info, []string, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return []Info{}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	out := make([]Info, 0, len(entries))
	var warnings []string
	for _, entry := range entries {
		name := entry.Name()
		if !ValidName(name) {
			continue
		}
		dir := filepath.Join(root, name)
		if !entry.IsDir() {
			warnings = append(warnings, fmt.Sprintf("%s: not a directory", dir))
			continue
		}
		if _, ok, err := roomstate.Load(filepath.Join(dir, "room.json")); err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: %v", dir, err))
			continue
		} else if !ok {
			warnings = append(warnings, fmt.Sprintf("%s: missing room.json", dir))
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, "state.json"))
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: %v", dir, err))
			continue
		}
		var meta stateMeta
		if err := json.Unmarshal(data, &meta); err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: invalid state.json: %v", dir, err))
			continue
		}
		info, err := entry.Info()
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: %v", dir, err))
			continue
		}
		out = append(out, Info{
			Name:     name,
			Messages: len(meta.History),
			Updated:  info.ModTime(),
		})
	}
	return out, warnings, nil
}
