package chats

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"atrium/internal/roomstate"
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
	writeRoom := func(dir, name string) {
		rf := &roomstate.File{
			RoomID:     "room_" + strings.ReplaceAll(name, "-", "_"),
			RoomName:   "room-" + name,
			HumanToken: "h",
			AgentToken: "a",
			CreatedAt:  time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC),
		}
		if err := roomstate.Save(filepath.Join(dir, "room.json"), rf); err != nil {
			t.Fatal(err)
		}
	}
	writeChat := func(name, history string) {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeRoom(dir, name)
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
	writeRoom(filepath.Join(root, "broken"), "broken")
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

func TestListWarningsForMalformedDirs(t *testing.T) {
	root := t.TempDir()
	valid := filepath.Join(root, "valid")
	if err := os.MkdirAll(valid, 0o700); err != nil {
		t.Fatal(err)
	}
	rf := &roomstate.File{RoomID: "room_valid", RoomName: "valid", HumanToken: "h", AgentToken: "a", CreatedAt: time.Now().UTC()}
	if err := roomstate.Save(filepath.Join(valid, "room.json"), rf); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(valid, "state.json"), []byte(`{"history":[{"seq":1}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Valid slug, corrupt state.json, valid room.json.
	corrupt := filepath.Join(root, "corrupt")
	if err := os.MkdirAll(corrupt, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := roomstate.Save(filepath.Join(corrupt, "room.json"), rf); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corrupt, "state.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Valid slug, state only, missing room.json.
	missingRoom := filepath.Join(root, "missing-room")
	if err := os.MkdirAll(missingRoom, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(missingRoom, "state.json"), []byte(`{"history":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Valid slug non-directory.
	if err := os.WriteFile(filepath.Join(root, "file-chat"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Hidden staging and invalid slug names are ignored silently.
	if err := os.MkdirAll(filepath.Join(root, ".staging-hidden"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "Bad_Name"), 0o700); err != nil {
		t.Fatal(err)
	}

	infos, warnings, err := ListWithWarnings(root)
	if err != nil {
		t.Fatalf("ListWithWarnings: %v", err)
	}
	if len(infos) != 1 || infos[0].Name != "valid" {
		t.Fatalf("infos = %+v, want only valid", infos)
	}
	if len(warnings) != 3 {
		t.Fatalf("warnings = %v, want 3", warnings)
	}
	joined := strings.Join(warnings, "\n")
	for _, want := range []string{"corrupt", "missing-room", "file-chat"} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings missing %q: %v", want, warnings)
		}
	}
	if strings.Contains(joined, ".staging") || strings.Contains(joined, "Bad_Name") {
		t.Errorf("warnings should ignore hidden/invalid names: %v", warnings)
	}
}
