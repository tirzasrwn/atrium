package keep

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"atrium/internal/model"
	"atrium/internal/roomstate"
	"atrium/internal/security"
	"atrium/internal/simple"
)

const (
	testHumanToken = "human-link-token"
	testAgentToken = "agent-link-token"
)

type keepFixture struct {
	svc        *simple.Service
	mgr        *Manager
	human      simple.Member
	root       string
	stateDir   string
	configDir  string
	roomID     string
	statePath  string
	roomConfig string
	roomFile   *roomstate.File
}

func newKeepFixture(t *testing.T, stateDir string, mutateSvc func(*simple.Config)) *keepFixture {
	t.Helper()
	roomID := "room_keeptest1"
	configDir := t.TempDir()
	root := filepath.Join(t.TempDir(), "chats")
	roomFile := &roomstate.File{
		RoomID:     roomID,
		RoomName:   "keep-room",
		HumanToken: testHumanToken,
		AgentToken: testAgentToken,
		CreatedAt:  time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC),
	}
	roomConfig := filepath.Join(configDir, "rooms", roomID+".json")
	if err := roomstate.Save(roomConfig, roomFile); err != nil {
		t.Fatalf("save room config: %v", err)
	}
	statePath := ""
	if stateDir != "" {
		statePath = filepath.Join(stateDir, roomID+".json")
	}
	cfg := simple.Config{
		Room:           simple.Room{ID: roomID, Name: roomFile.RoomName, CreatedAt: roomFile.CreatedAt},
		HumanTokenHash: security.HashToken(testHumanToken),
		AgentTokenHash: security.HashToken(testAgentToken),
		StatePath:      statePath,
		LockPath:       filepath.Join(configDir, "rooms", roomID+".lock"),
	}
	if mutateSvc != nil {
		mutateSvc(&cfg)
	}
	svc, err := simple.New(cfg)
	if err != nil {
		t.Fatalf("simple.New: %v", err)
	}
	t.Cleanup(svc.Close)
	_, human, err := svc.JoinHuman(testHumanToken, "alice")
	if err != nil {
		t.Fatalf("JoinHuman: %v", err)
	}
	mgr := &Manager{
		Svc:            svc,
		Root:           root,
		ConfigDir:      configDir,
		StateDir:       stateDir,
		RoomFile:       roomFile,
		RoomConfigPath: roomConfig,
	}
	return &keepFixture{
		svc:        svc,
		mgr:        mgr,
		human:      human,
		root:       root,
		stateDir:   stateDir,
		configDir:  configDir,
		roomID:     roomID,
		statePath:  statePath,
		roomConfig: roomConfig,
		roomFile:   roomFile,
	}
}

func errCodeOf(t *testing.T, err error) string {
	t.Helper()
	var me *model.Error
	if !errors.As(err, &me) {
		t.Fatalf("expected *model.Error, got %T: %v", err, err)
	}
	return me.Code
}

func readHistoryBodies(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var st struct {
		History []struct {
			Body string `json:"body"`
		} `json:"history"`
	}
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	out := make([]string, 0, len(st.History))
	for _, m := range st.History {
		out = append(out, m.Body)
	}
	return out
}

func TestKeepMovesRoomAndPersistsFutureMessages(t *testing.T) {
	stateDir := t.TempDir()
	f := newKeepFixture(t, stateDir, nil)
	msg, err := f.svc.PostFileMessage(f.human, "with file", "cid-1", "", "notes.txt", []byte("attachment bytes"))
	if err != nil {
		t.Fatalf("PostFileMessage: %v", err)
	}
	oldBlob := filepath.Join(stateDir, f.roomID+"-files", msg.Attachment.ID)
	if _, err := os.Stat(oldBlob); err != nil {
		t.Fatalf("old blob missing: %v", err)
	}

	slug, err := f.mgr.Keep("my-chat")
	if err != nil {
		t.Fatalf("Keep: %v", err)
	}
	if slug != "my-chat" || f.mgr.KeptAs() != "my-chat" {
		t.Fatalf("slug=%q KeptAs=%q", slug, f.mgr.KeptAs())
	}
	keptDir := filepath.Join(f.root, "my-chat")
	if info, err := os.Stat(keptDir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("kept dir info=%v err=%v", info, err)
	}
	if _, err := os.Stat(filepath.Join(keptDir, "room.json")); err != nil {
		t.Fatalf("kept room.json missing: %v", err)
	}
	keptState := filepath.Join(keptDir, "state.json")
	if info, err := os.Stat(keptState); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("kept state info=%v err=%v", info, err)
	}
	keptBlob := filepath.Join(keptDir, f.roomID+"-files", msg.Attachment.ID)
	if data, err := os.ReadFile(keptBlob); err != nil || string(data) != "attachment bytes" {
		t.Fatalf("kept blob = %q err=%v", data, err)
	}
	if _, err := os.Stat(f.statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old state still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, f.roomID+"-files")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old blob dir still present: %v", err)
	}
	if _, err := os.Stat(f.roomConfig); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old room config still present: %v", err)
	}
	// Attachment still readable through the service after Keep.
	if _, file, err := f.svc.OpenAttachment(f.human, msg.Attachment.ID); err != nil {
		t.Fatalf("OpenAttachment after Keep: %v", err)
	} else {
		file.Close()
	}

	if _, err := f.svc.PostMessage(f.human, "after keep", "cid-2"); err != nil {
		t.Fatalf("PostMessage: %v", err)
	}
	bodies := readHistoryBodies(t, keptState)
	if len(bodies) != 2 || bodies[0] != "with file" || bodies[1] != "after keep" {
		t.Fatalf("kept history = %v", bodies)
	}
}

func TestKeepRejectsInvalidDuplicateAndAlreadyKept(t *testing.T) {
	stateDir := t.TempDir()
	f := newKeepFixture(t, stateDir, nil)

	if _, err := f.mgr.Keep("Bad_Name"); err == nil || errCodeOf(t, err) != model.CodeInvalidName {
		t.Fatalf("invalid name error = %v, want invalid_name", err)
	}
	if f.mgr.KeptAs() != "" {
		t.Fatalf("KeptAs after invalid = %q", f.mgr.KeptAs())
	}
	if err := os.MkdirAll(filepath.Join(f.root, "taken"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := f.mgr.Keep("taken"); err == nil || errCodeOf(t, err) != model.CodeNameTaken {
		t.Fatalf("duplicate name error = %v, want name_taken", err)
	}
	if f.mgr.KeptAs() != "" {
		t.Fatalf("KeptAs after taken = %q", f.mgr.KeptAs())
	}
	if _, err := f.mgr.Keep("ok-one"); err != nil {
		t.Fatalf("Keep ok-one: %v", err)
	}
	if _, err := f.mgr.Keep("ok-two"); err == nil || errCodeOf(t, err) != model.CodeAlreadyKept {
		t.Fatalf("already kept error = %v, want already_kept", err)
	}
	if f.mgr.KeptAs() != "ok-one" {
		t.Fatalf("KeptAs changed: %q", f.mgr.KeptAs())
	}
}

func TestUnkeepRestoresEphemeral(t *testing.T) {
	stateDir := t.TempDir()
	f := newKeepFixture(t, stateDir, nil)
	if _, err := f.svc.PostMessage(f.human, "before keep", "cid-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.mgr.Keep("my-chat"); err != nil {
		t.Fatalf("Keep: %v", err)
	}
	if _, err := f.svc.PostMessage(f.human, "while kept", "cid-2"); err != nil {
		t.Fatal(err)
	}
	if err := f.mgr.Unkeep(); err != nil {
		t.Fatalf("Unkeep: %v", err)
	}
	if f.mgr.KeptAs() != "" {
		t.Fatalf("KeptAs after unkeep = %q", f.mgr.KeptAs())
	}
	if _, err := os.Stat(filepath.Join(f.root, "my-chat")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("kept dir still present: %v", err)
	}
	gotFile, ok, err := roomstate.Load(f.roomConfig)
	if err != nil || !ok {
		t.Fatalf("room config restore: ok=%v err=%v", ok, err)
	}
	if *gotFile != *f.roomFile {
		t.Fatalf("room config mismatch: got %+v want %+v", gotFile, f.roomFile)
	}
	bodies := readHistoryBodies(t, f.statePath)
	if len(bodies) != 2 || bodies[0] != "before keep" || bodies[1] != "while kept" {
		t.Fatalf("ephemeral history = %v", bodies)
	}
	if _, err := f.svc.PostMessage(f.human, "after unkeep", "cid-3"); err != nil {
		t.Fatal(err)
	}
	bodies = readHistoryBodies(t, f.statePath)
	if len(bodies) != 3 || bodies[2] != "after unkeep" {
		t.Fatalf("ephemeral history after message = %v", bodies)
	}
	if err := f.mgr.Unkeep(); err == nil || errCodeOf(t, err) != model.CodeNotKept {
		t.Fatalf("second unkeep error = %v, want not_kept", err)
	}
}

func TestUnkeepWithEmptyStateDir(t *testing.T) {
	f := newKeepFixture(t, "", nil)
	msg, err := f.svc.PostFileMessage(f.human, "file", "cid-1", "", "a.txt", []byte("keep me"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.mgr.Keep("no-state"); err != nil {
		t.Fatalf("Keep: %v", err)
	}
	if err := f.mgr.Unkeep(); err != nil {
		t.Fatalf("Unkeep: %v", err)
	}
	if f.mgr.KeptAs() != "" {
		t.Fatalf("KeptAs after unkeep = %q", f.mgr.KeptAs())
	}
	if _, err := os.Stat(filepath.Join(f.root, "no-state")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("kept dir still present: %v", err)
	}
	if _, _, err := f.svc.OpenAttachment(f.human, msg.Attachment.ID); err != nil {
		t.Fatalf("attachment lost after unkeep: %v", err)
	}
	if _, err := f.svc.PostMessage(f.human, "memory", "cid-2"); err != nil {
		t.Fatalf("PostMessage: %v", err)
	}
	if _, err := os.Stat(f.roomConfig); err != nil {
		t.Fatalf("room config not restored: %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(f.roomConfig))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" && e.Name() != filepath.Base(f.roomConfig) {
			t.Fatalf("unexpected room/state json after unkeep with empty state dir: %s", e.Name())
		}
	}
}

func TestKeepFailureLeavesEphemeral(t *testing.T) {
	stateDir := t.TempDir()
	f := newKeepFixture(t, stateDir, nil)
	if _, err := f.svc.PostMessage(f.human, "still here", "cid-1"); err != nil {
		t.Fatal(err)
	}
	// A regular file as the kept-chat root makes directory creation fail.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.mgr.Root = blocker
	if _, err := f.mgr.Keep("broken"); err == nil {
		t.Fatal("expected Keep failure")
	}
	if f.mgr.KeptAs() != "" {
		t.Fatalf("KeptAs changed on failure: %q", f.mgr.KeptAs())
	}
	if _, err := os.Stat(f.statePath); err != nil {
		t.Fatalf("old state removed on failure: %v", err)
	}
	if _, err := os.Stat(f.roomConfig); err != nil {
		t.Fatalf("old room config removed on failure: %v", err)
	}
	if _, err := f.svc.PostMessage(f.human, "after failure", "cid-2"); err != nil {
		t.Fatal(err)
	}
	bodies := readHistoryBodies(t, f.statePath)
	if len(bodies) != 2 || bodies[1] != "after failure" {
		t.Fatalf("old state history = %v", bodies)
	}
}

func TestKeepPartialFailureCleansTarget(t *testing.T) {
	stateDir := t.TempDir()
	f := newKeepFixture(t, stateDir, nil)
	// Invalid room file makes roomstate.Save fail after the target dir exists.
	f.mgr.RoomFile = &roomstate.File{RoomID: f.roomID}
	if _, err := f.mgr.Keep("clean-me"); err == nil {
		t.Fatal("expected Keep failure")
	}
	if _, err := os.Stat(filepath.Join(f.root, "clean-me")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial kept dir left behind: %v", err)
	}
	if f.mgr.KeptAs() != "" {
		t.Fatalf("KeptAs changed: %q", f.mgr.KeptAs())
	}
	if _, err := os.Stat(f.statePath); err != nil {
		t.Fatalf("old state removed: %v", err)
	}
}

func stagingNames(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read root %s: %v", root, err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".staging-") || strings.HasPrefix(e.Name(), ".atrium-staging-") {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestKeepRenameFailureCleansStagingAndLeavesEphemeral(t *testing.T) {
	stateDir := t.TempDir()
	f := newKeepFixture(t, stateDir, nil)
	if _, err := f.svc.PostMessage(f.human, "before failure", "cid-1"); err != nil {
		t.Fatal(err)
	}
	origRename := renameFunc
	target := filepath.Join(f.root, "my-chat")
	renameFunc = func(from, to string) error {
		if to == target {
			return errors.New("rename blocked")
		}
		return origRename(from, to)
	}
	defer func() { renameFunc = origRename }()

	if _, err := f.mgr.Keep("my-chat"); err == nil {
		t.Fatal("expected Keep failure")
	}
	if f.mgr.KeptAs() != "" {
		t.Fatalf("KeptAs changed on failure: %q", f.mgr.KeptAs())
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target dir left behind: %v", err)
	}
	if names := stagingNames(t, f.root); len(names) != 0 {
		t.Fatalf("staging dirs left behind: %v", names)
	}
	if _, err := os.Stat(f.statePath); err != nil {
		t.Fatalf("old state removed on failure: %v", err)
	}
	if _, err := os.Stat(f.roomConfig); err != nil {
		t.Fatalf("old room config removed on failure: %v", err)
	}
	if _, err := f.svc.PostMessage(f.human, "after failure", "cid-2"); err != nil {
		t.Fatal(err)
	}
	bodies := readHistoryBodies(t, f.statePath)
	if len(bodies) != 2 || bodies[1] != "after failure" {
		t.Fatalf("old state history = %v", bodies)
	}
}

func TestUnkeepRoomConfigFailureRollsBackAndKeepsState(t *testing.T) {
	stateDir := t.TempDir()
	f := newKeepFixture(t, stateDir, nil)
	if _, err := f.svc.PostMessage(f.human, "kept message", "cid-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.mgr.Keep("my-chat"); err != nil {
		t.Fatal(err)
	}
	keptDir := filepath.Join(f.root, "my-chat")
	originalConfig := f.roomConfig
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.mgr.RoomConfigPath = filepath.Join(blocker, "room.json")

	err := f.mgr.Unkeep()
	if err == nil {
		t.Fatal("expected Unkeep failure")
	}
	if !strings.Contains(err.Error(), "restore ephemeral room link") {
		t.Fatalf("error = %v, want restore ephemeral room link", err)
	}
	if f.mgr.KeptAs() != "my-chat" {
		t.Fatalf("KeptAs after failed unkeep = %q", f.mgr.KeptAs())
	}
	if _, err := os.Stat(filepath.Join(keptDir, "state.json")); err != nil {
		t.Fatalf("kept state missing after rollback: %v", err)
	}
	if _, err := os.Stat(filepath.Join(keptDir, "room.json")); err != nil {
		t.Fatalf("kept room.json missing after rollback: %v", err)
	}
	if _, err := os.Stat(f.statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ephemeral state left after rollback: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, f.roomID+"-files")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ephemeral blobs left after rollback: %v", err)
	}
	if names := stagingNames(t, stateDir); len(names) != 0 {
		t.Fatalf("staging dirs left after rollback: %v", names)
	}
	// The room is still running on the kept state.
	if _, err := f.svc.PostMessage(f.human, "still kept", "cid-2"); err != nil {
		t.Fatal(err)
	}
	bodies := readHistoryBodies(t, filepath.Join(keptDir, "state.json"))
	if len(bodies) != 2 || bodies[1] != "still kept" {
		t.Fatalf("kept history after failed unkeep = %v", bodies)
	}
	f.mgr.RoomConfigPath = originalConfig
	if err := f.mgr.Unkeep(); err != nil {
		t.Fatalf("Unkeep after restoring config: %v", err)
	}
}

func TestUnkeepRollbackFailureIsVisible(t *testing.T) {
	stateDir := t.TempDir()
	f := newKeepFixture(t, stateDir, nil)
	if _, err := f.mgr.Keep("my-chat"); err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.mgr.RoomConfigPath = filepath.Join(blocker, "room.json")
	ephemeralBlobDir := filepath.Join(stateDir, f.roomID+"-files")
	origRemoveAll := removeAllFunc
	removeAllFunc = func(path string) error {
		if path == ephemeralBlobDir {
			return errors.New("rollback remove blocked")
		}
		return origRemoveAll(path)
	}
	defer func() { removeAllFunc = origRemoveAll }()

	err := f.mgr.Unkeep()
	if err == nil {
		t.Fatal("expected Unkeep failure")
	}
	if !strings.Contains(err.Error(), "rollback failed") {
		t.Fatalf("error = %v, want rollback failure detail", err)
	}
	if f.mgr.KeptAs() != "my-chat" {
		t.Fatalf("KeptAs after rollback failure = %q", f.mgr.KeptAs())
	}
	if _, err := os.Stat(filepath.Join(f.root, "my-chat", "state.json")); err != nil {
		t.Fatalf("kept state missing: %v", err)
	}
}

func TestUnkeepCleanupFailureStillClearsKeptState(t *testing.T) {
	stateDir := t.TempDir()
	f := newKeepFixture(t, stateDir, nil)
	if _, err := f.svc.PostMessage(f.human, "before keep", "cid-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.mgr.Keep("my-chat"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := f.svc.Subscribe(ctx, f.human)
	if err != nil {
		t.Fatal(err)
	}
	origRemoveAll := removeAllFunc
	removeAllFunc = func(path string) error {
		if strings.Contains(path, ".orphan-") {
			return errors.New("orphan cleanup blocked")
		}
		return origRemoveAll(path)
	}
	defer func() { removeAllFunc = origRemoveAll }()

	if err := f.mgr.Unkeep(); err != nil {
		t.Fatalf("Unkeep returned error after committed transition: %v", err)
	}
	if f.mgr.KeptAs() != "" {
		t.Fatalf("KeptAs after cleanup failure = %q, want empty", f.mgr.KeptAs())
	}
	select {
	case ev := <-events:
		if ev.Type != "keep" || ev.KeptAs != "" {
			t.Fatalf("event = %+v, want empty keep", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for unkeep event")
	}
	if _, err := os.Stat(filepath.Join(f.root, "my-chat")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("kept target still visible after cleanup failure: %v", err)
	}
	entries, err := os.ReadDir(f.root)
	if err != nil {
		t.Fatal(err)
	}
	sawOrphan := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".orphan-") {
			sawOrphan = true
		}
	}
	if !sawOrphan {
		t.Fatalf("expected hidden orphan kept dir, entries=%v", entries)
	}
	if _, err := os.Stat(f.statePath); err != nil {
		t.Fatalf("ephemeral state missing: %v", err)
	}
	if _, ok, err := roomstate.Load(f.roomConfig); err != nil || !ok {
		t.Fatalf("room config not restored: ok=%v err=%v", ok, err)
	}
	if _, err := f.svc.PostMessage(f.human, "after unkeep", "cid-2"); err != nil {
		t.Fatal(err)
	}
	bodies := readHistoryBodies(t, f.statePath)
	if len(bodies) != 2 || bodies[1] != "after unkeep" {
		t.Fatalf("ephemeral history after cleanup failure = %v", bodies)
	}
}

func TestConcurrentUploadDuringKeepAndUnkeep(t *testing.T) {
	stateDir := t.TempDir()
	f := newKeepFixture(t, stateDir, nil)
	const uploads = 12
	type result struct {
		msg simple.Message
		err error
	}
	results := make(chan result, uploads)
	start := make(chan struct{})
	for i := 0; i < uploads; i++ {
		go func(i int) {
			<-start
			msg, err := f.svc.PostFileMessage(f.human, "concurrent", "cid-"+string(rune('a'+i)), "", "f.txt", []byte("payload"))
			results <- result{msg: msg, err: err}
		}(i)
	}
	close(start)
	if _, err := f.mgr.Keep("race-chat"); err != nil {
		t.Fatalf("Keep: %v", err)
	}
	posted := make([]simple.Message, 0, uploads)
	for i := 0; i < uploads; i++ {
		r := <-results
		if r.err != nil {
			t.Fatalf("upload %d: %v", i, r.err)
		}
		posted = append(posted, r.msg)
	}
	if err := f.mgr.Unkeep(); err != nil {
		t.Fatalf("Unkeep: %v", err)
	}
	for _, msg := range posted {
		if _, file, err := f.svc.OpenAttachment(f.human, msg.Attachment.ID); err != nil {
			t.Fatalf("attachment %s unreadable after keep/unkeep: %v", msg.Attachment.ID, err)
		} else {
			file.Close()
		}
	}
}

func TestKeepCleanupFailureStillCommitsKeptState(t *testing.T) {
	stateDir := t.TempDir()
	f := newKeepFixture(t, stateDir, nil)
	if _, err := f.svc.PostMessage(f.human, "before keep", "cid-1"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := f.svc.Subscribe(ctx, f.human)
	if err != nil {
		t.Fatal(err)
	}
	origRemoveFile := removeFileFunc
	removeFileFunc = func(path string) error {
		if path == f.roomConfig {
			return errors.New("room config remove blocked")
		}
		return origRemoveFile(path)
	}
	defer func() { removeFileFunc = origRemoveFile }()

	if _, err := f.mgr.Keep("cleanup-fail"); err != nil {
		t.Fatalf("Keep returned error after commit: %v", err)
	}
	if f.mgr.KeptAs() != "cleanup-fail" {
		t.Fatalf("KeptAs = %q", f.mgr.KeptAs())
	}
	select {
	case ev := <-events:
		if ev.Type != "keep" || ev.KeptAs != "cleanup-fail" {
			t.Fatalf("event = %+v, want keep cleanup-fail", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for keep event")
	}
	keptState := filepath.Join(f.root, "cleanup-fail", "state.json")
	if _, err := os.Stat(keptState); err != nil {
		t.Fatalf("kept state missing: %v", err)
	}
	if _, err := os.Stat(f.roomConfig); err != nil {
		t.Fatalf("expected blocked room config cleanup to leave file: %v", err)
	}
	if _, err := f.svc.PostMessage(f.human, "after keep", "cid-2"); err != nil {
		t.Fatal(err)
	}
	bodies := readHistoryBodies(t, keptState)
	if len(bodies) != 2 || bodies[1] != "after keep" {
		t.Fatalf("kept history = %v", bodies)
	}
}
