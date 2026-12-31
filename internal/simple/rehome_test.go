package simple

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRehomeStateMovesStateAndBlobs(t *testing.T) {
	dir := t.TempDir()
	oldState := filepath.Join(dir, "old", "room.json")
	s, clock := testService(t, func(c *Config) {
		c.StatePath = oldState
	})
	_, human, err := s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatal(err)
	}
	msg, err := s.PostFileMessage(human, "file", "cid-1", "", "notes.txt", []byte("hello blob"))
	if err != nil {
		t.Fatal(err)
	}
	oldBlobDir := blobDirFor(s.Room().ID, oldState)
	blobPath := filepath.Join(oldBlobDir, msg.Attachment.ID)
	if _, err := os.Stat(blobPath); err != nil {
		t.Fatalf("old blob missing: %v", err)
	}
	histBefore, err := s.ListMessages(ListFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}

	newState := filepath.Join(dir, "kept", "state.json")
	if err := s.RehomeState(newState); err != nil {
		t.Fatalf("RehomeState: %v", err)
	}

	data, err := os.ReadFile(newState)
	if err != nil {
		t.Fatalf("new state missing: %v", err)
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("parse new state: %v", err)
	}
	if st.Seq != histBefore[len(histBefore)-1].Seq || len(st.History) != len(histBefore) {
		t.Fatalf("new state seq/history mismatch: seq=%d hist=%d", st.Seq, len(st.History))
	}
	if st.RoomID != s.Room().ID {
		t.Fatalf("new state room id = %q", st.RoomID)
	}
	newBlobDir := blobDirFor(s.Room().ID, newState)
	if got, err := os.ReadFile(filepath.Join(newBlobDir, msg.Attachment.ID)); err != nil || string(got) != "hello blob" {
		t.Fatalf("new blob = %q, err=%v", got, err)
	}
	if _, err := os.Stat(oldState); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old state still present: %v", err)
	}
	if _, err := os.Stat(oldBlobDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old blob dir still present: %v", err)
	}

	clock.Advance(time.Second)
	if _, err := s.PostMessage(human, "after rehome", "cid-2"); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(newState)
	if err != nil {
		t.Fatalf("read new state after message: %v", err)
	}
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range st.History {
		if m.Body == "after rehome" {
			found = true
		}
	}
	if !found {
		t.Fatalf("new message not persisted to new state: %+v", st.History)
	}
}

func TestRehomeStateEmptyDisablesPersistence(t *testing.T) {
	dir := t.TempDir()
	oldState := filepath.Join(dir, "old.json")
	s, _ := testService(t, func(c *Config) {
		c.StatePath = oldState
	})
	_, human, err := s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatal(err)
	}
	msg, err := s.PostFileMessage(human, "file", "cid-1", "", "notes.txt", []byte("blob data"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RehomeState(""); err != nil {
		t.Fatalf("RehomeState empty: %v", err)
	}
	if _, err := os.Stat(oldState); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old state still present: %v", err)
	}
	if _, err := os.Stat(blobDirFor(s.Room().ID, oldState)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old blob dir still present: %v", err)
	}
	att, f, err := s.OpenAttachment(human, msg.Attachment.ID)
	if err != nil {
		t.Fatalf("OpenAttachment after rehome: %v", err)
	}
	f.Close()
	if att.Name != "notes.txt" {
		t.Fatalf("attachment = %+v", att)
	}
	if _, err := s.PostMessage(human, "memory only", "cid-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldState); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state file created after empty rehome: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "memory.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected state file: %v", err)
	}
}

func TestRehomeStateFailureKeepsOldPath(t *testing.T) {
	dir := t.TempDir()
	oldState := filepath.Join(dir, "old.json")
	s, _ := testService(t, func(c *Config) {
		c.StatePath = oldState
	})
	_, human, err := s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostMessage(human, "kept in old", "cid-1"); err != nil {
		t.Fatal(err)
	}
	oldBlobDir := s.blobDir
	orig := writeStateFileFunc
	writeStateFileFunc = func(string, persistedState) error { return errors.New("disk full") }
	defer func() { writeStateFileFunc = orig }()

	newState := filepath.Join(dir, "kept", "state.json")
	if err := s.RehomeState(newState); err == nil {
		t.Fatal("expected RehomeState error")
	}
	writeStateFileFunc = orig

	s.mu.Lock()
	gotState, gotBlob := s.statePath, s.blobDir
	s.mu.Unlock()
	if gotState != oldState || gotBlob != oldBlobDir {
		t.Fatalf("active paths changed on failure: state=%q blob=%q", gotState, gotBlob)
	}
	if _, err := os.Stat(oldState); err != nil {
		t.Fatalf("old state removed: %v", err)
	}
	if _, err := os.Stat(newState); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("new state left behind: %v", err)
	}
	// Old path stays active for later writes.
	if _, err := s.PostMessage(human, "still old", "cid-2"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(oldState)
	if err != nil {
		t.Fatal(err)
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.History) != 2 {
		t.Fatalf("old state history len = %d, want 2", len(st.History))
	}
}

func TestPublishKeepEvent(t *testing.T) {
	s, _ := testService(t, nil)
	_, human, err := s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.Subscribe(ctx, human)
	if err != nil {
		t.Fatal(err)
	}
	s.PublishKeepEvent("my-chat")
	select {
	case ev := <-ch:
		if ev.Type != EventKeep || ev.KeptAs != "my-chat" {
			t.Fatalf("event = %+v, want keep my-chat", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for keep event")
	}
	s.PublishKeepEvent("")
	select {
	case ev := <-ch:
		if ev.Type != EventKeep || ev.KeptAs != "" {
			t.Fatalf("event = %+v, want empty keep", ev)
		}
		raw, _ := json.Marshal(ev)
		if string(raw) != `{"type":"keep"}` {
			t.Fatalf("empty keep event JSON = %s, want {\"type\":\"keep\"}", raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for unkeep event")
	}
}
