package roomstate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sampleFile() *File {
	return &File{
		RoomID:     "room_abcd12345678",
		RoomName:   "atrium-room-abcd1234",
		HumanToken: "aaaa",
		AgentToken: "bbbb",
		CreatedAt:  time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC),
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "deep", "room.json")
	in := sampleFile()
	if err := Save(path, in); err != nil {
		t.Fatalf("Save: %v", err)
	}
	out, ok, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !ok {
		t.Fatal("Load: file not found after Save")
	}
	if *out != *in {
		t.Fatalf("round trip mismatch:\n got %+v\nwant %+v", out, in)
	}
}

func TestSaveOverwritesExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "room.json")
	first := sampleFile()
	if err := Save(path, first); err != nil {
		t.Fatalf("Save first: %v", err)
	}
	second := sampleFile()
	second.RoomID = "room_other"
	second.RoomName = "atrium-other"
	second.HumanToken = "cccc"
	if err := Save(path, second); err != nil {
		t.Fatalf("Save second: %v", err)
	}
	out, ok, err := Load(path)
	if err != nil || !ok {
		t.Fatalf("Load: ok=%v err=%v", ok, err)
	}
	if *out != *second {
		t.Fatalf("expected overwritten contents, got %+v", out)
	}
}

func TestLoadMissing(t *testing.T) {
	out, ok, err := Load(filepath.Join(t.TempDir(), "absent", "room.json"))
	if err != nil {
		t.Fatalf("Load missing: %v", err)
	}
	if ok || out != nil {
		t.Fatalf("expected (nil,false,nil), got (%v,%v)", out, ok)
	}
}

func TestLoadRejectsGarbage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "room.json")
	if err := os.WriteFile(path, []byte("this is not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, ok, err := Load(path)
	if ok {
		t.Fatal("corrupt file reported as found")
	}
	if err == nil {
		t.Fatal("corrupt file must return error")
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error must mention path %s: %v", path, err)
	}
}

func TestLoadRejectsValidJSONMissingFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "room.json")
	if err := os.WriteFile(path, []byte(`{"room_id":"room_x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, ok, err := Load(path)
	if ok || err == nil {
		t.Fatalf("expected malformed error, got ok=%v err=%v", ok, err)
	}
}

func TestSaveFileAndDirPerms(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg", "room.json")
	if err := Save(path, sampleFile()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Fatalf("file perm = %o, want 600", got)
	}
	di, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if got := di.Mode().Perm(); got != 0o700 {
		t.Fatalf("dir perm = %o, want 700", got)
	}
}

func TestSaveHardensExistingDirPerms(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "room.json")
	if err := Save(path, sampleFile()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	di, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := di.Mode().Perm(); got != 0o700 {
		t.Fatalf("dir perm = %o, want 700", got)
	}
}

func TestSaveNilFile(t *testing.T) {
	if err := Save(filepath.Join(t.TempDir(), "room.json"), nil); err == nil {
		t.Fatal("Save(nil) must error")
	}
}

func TestSaveNoTempLeftover(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "room.json")
	for i := 0; i < 3; i++ {
		if err := Save(path, sampleFile()); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("leftover temp files: %v", names)
	}
}

func TestSaveStoresPlaintextLinks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "room.json")
	in := sampleFile()
	if err := Save(path, in); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"human_token": "`) || !strings.Contains(string(data), `"agent_token": "`) {
		t.Fatalf("room.json must contain reusable plaintext link tokens: %s", data)
	}
}
