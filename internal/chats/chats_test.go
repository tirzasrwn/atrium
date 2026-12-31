package chats

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidName(t *testing.T) {
	long48 := strings.Repeat("a", 48)
	valid := []string{"a", "refactor-auth", "0", "a1-b2", long48}
	for _, name := range valid {
		if !ValidName(name) {
			t.Errorf("ValidName(%q) = false, want true", name)
		}
	}
	invalid := []string{"", "A", "-a", "a-", "a_b", strings.Repeat("a", 49), "a b", "a/b", "é"}
	for _, name := range invalid {
		if ValidName(name) {
			t.Errorf("ValidName(%q) = true, want false", name)
		}
	}
}

func TestDefaultRootXDG(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	got, err := DefaultRoot()
	if err != nil {
		t.Fatalf("DefaultRoot: %v", err)
	}
	want := filepath.Join(dir, "atrium", "chats")
	if got != want {
		t.Fatalf("DefaultRoot = %q, want %q", got, want)
	}
}

func TestDir(t *testing.T) {
	if got := Dir("/root", "my-chat"); got != filepath.Join("/root", "my-chat") {
		t.Fatalf("Dir = %q", got)
	}
}

func TestListReadsMetadata(t *testing.T) {
	root := t.TempDir()
	writeChat := func(name, history string) {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		content := `{"version":1,"room_id":"room_x","seq":0,"history":` + history + `,"members":[]}`
		if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeChat("beta", `[{"seq":1},{"seq":2}]`)
	writeChat("alpha", `[{"seq":1}]`)
	// Invalid name directory.
	writeChat("Bad_Name", `[]`)
	// Malformed state file directory.
	if err := os.MkdirAll(filepath.Join(root, "broken"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "broken", "state.json"), []byte(`not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Non-directory entry.
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	infos, err := List(root)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(infos) != 2 {
		t.Fatalf("List returned %d entries, want 2: %+v", len(infos), infos)
	}
	if infos[0].Name != "alpha" || infos[1].Name != "beta" {
		t.Fatalf("List not sorted by name: %+v", infos)
	}
	if infos[0].Messages != 1 || infos[1].Messages != 2 {
		t.Fatalf("message counts = %d, %d; want 1, 2", infos[0].Messages, infos[1].Messages)
	}
	if infos[0].Updated.IsZero() {
		t.Fatalf("Updated is zero")
	}
	dirInfo, err := os.Stat(filepath.Join(root, "alpha"))
	if err != nil {
		t.Fatal(err)
	}
	if !infos[0].Updated.Equal(dirInfo.ModTime()) {
		t.Fatalf("Updated = %v, want dir mtime %v", infos[0].Updated, dirInfo.ModTime())
	}
}

func TestListMissingRootReturnsEmpty(t *testing.T) {
	infos, err := List(filepath.Join(t.TempDir(), "missing"))
	if err != nil {
		t.Fatalf("List missing: %v", err)
	}
	if len(infos) != 0 {
		t.Fatalf("List missing = %+v, want empty", infos)
	}
}
