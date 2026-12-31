// Package roomstate persists the small room link file (room.json) that keeps
// human/agent link tokens and the room id stable across restarts. Runtime
// chat state is persisted separately by internal/simple; link tokens are
// stored in plaintext so the server can reliably print the same links on restart.
package roomstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// FilePerm is the mode persisted room files are written with (owner rw).
const FilePerm os.FileMode = 0o600

// DirPerm is the mode directories are created/chmodded with (owner rwx).
const DirPerm os.FileMode = 0o700

// File is the on-disk room link state. Tokens are stored in plaintext so the
// server can print the exact reusable links on restart; runtime chat state is
// stored separately in the simple state snapshot.
type File struct {
	RoomID     string    `json:"room_id"`
	RoomName   string    `json:"room_name"`
	HumanToken string    `json:"human_token"`
	AgentToken string    `json:"agent_token"`
	CreatedAt  time.Time `json:"created_at"`
}

var safeRoomID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func validateFile(path string, f *File) error {
	if f.RoomID == "" || f.RoomName == "" || f.HumanToken == "" || f.AgentToken == "" || f.CreatedAt.IsZero() {
		return fmt.Errorf("roomstate: malformed room file %s: missing required fields", path)
	}
	if !safeRoomID.MatchString(f.RoomID) {
		return fmt.Errorf("roomstate: malformed room file %s: unsafe room_id %q", path, f.RoomID)
	}
	return nil
}

// Load reads the room file at path. A missing file returns (nil, false, nil).
// Corrupt or incomplete files return an error naming the path. Symlinks and
// non-regular files are rejected via os.Root (no final-component symlink
// traversal), and loose permissions are hardened to 0600 on the opened fd.
func Load(path string) (*File, bool, error) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	root, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("roomstate: load %s: %w", path, err)
	}
	fh, openErr := root.Open(base)
	_ = root.Close()
	if openErr != nil {
		if errors.Is(openErr, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("roomstate: load %s: %s is not a regular file or cannot be opened: %v", path, path, openErr)
	}
	defer fh.Close()
	info, err := fh.Stat()
	if err != nil {
		return nil, false, fmt.Errorf("roomstate: load %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("roomstate: load %s: %s is not a regular file", path, path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := fh.Chmod(FilePerm); err != nil {
			return nil, false, fmt.Errorf("roomstate: chmod %s: %w", path, err)
		}
	}
	data, err := io.ReadAll(fh)
	if err != nil {
		return nil, false, fmt.Errorf("roomstate: load %s: %w", path, err)
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, false, fmt.Errorf("roomstate: parse %s: %w", path, err)
	}
	if err := validateFile(path, &f); err != nil {
		return nil, false, err
	}
	return &f, true, nil
}

// Save writes f to path atomically (temp file + rename) with file perm 0600 in
// a directory kept at 0700. Existing parent dirs are chmodded back to 0700.
func Save(path string, f *File) error {
	if f == nil {
		return fmt.Errorf("roomstate: save %s: nil file", path)
	}
	if err := validateFile(path, f); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := mkdirAllPrivate(dir); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("roomstate: encode %s: %w", path, err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-")
	if err != nil {
		return fmt.Errorf("roomstate: create temp in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := func() { tmp.Close(); os.Remove(tmpName) }
	if err := tmp.Chmod(FilePerm); err != nil {
		cleanup()
		return fmt.Errorf("roomstate: chmod %s: %w", tmpName, err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("roomstate: write %s: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("roomstate: sync %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("roomstate: close %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("roomstate: rename into %s: %w", path, err)
	}
	syncDir(dir)
	return nil
}

// mkdirAllPrivate creates dir (and any missing parents) with perm 0700.
// The leaf dir is always chmodded to 0700 (it is the room file's own config
// dir); ancestor dirs are hardened only when this call created them.
func mkdirAllPrivate(dir string) error {
	clean := filepath.Clean(dir)
	existing := ""
	for p := clean; ; {
		if _, err := os.Lstat(p); err == nil {
			existing = p
			break
		}
		parent := filepath.Dir(p)
		if parent == p {
			break // filesystem root (or ".") reached without success
		}
		p = parent
	}
	if err := os.MkdirAll(clean, DirPerm); err != nil {
		return fmt.Errorf("roomstate: create dir %s: %w", clean, err)
	}
	if err := os.Chmod(clean, DirPerm); err != nil {
		return fmt.Errorf("roomstate: chmod dir %s: %w", clean, err)
	}
	// Harden ancestors only when this call created them: walk up while we are
	// strictly inside the deepest pre-existing ancestor's subtree.
	sep := string(os.PathSeparator)
	for p := filepath.Dir(clean); existing != "" && p != existing && strings.HasPrefix(p+sep, existing+sep); p = filepath.Dir(p) {
		if err := os.Chmod(p, DirPerm); err != nil {
			return fmt.Errorf("roomstate: chmod dir %s: %w", p, err)
		}
	}
	return nil
}

func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer d.Close()
	// Best effort only; not every filesystem supports directory fsync.
	_ = d.Sync()
}
