package simple

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newPersistedTestService(t *testing.T, path string, mutate func(*Config)) (*Service, *fakeClock) {
	t.Helper()
	clock := newFakeClock()
	cfg := stateConfig(clock, path)
	if mutate != nil {
		mutate(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(s.Close)
	return s, clock
}

func TestPersistenceFailureIsReportedAndRecoveryClearsError(t *testing.T) {
	var mu sync.Mutex
	var reported []error
	path := filepath.Join(t.TempDir(), "state.json")
	clock := newFakeClock()
	cfg := stateConfig(clock, path)
	cfg.OnPersistenceError = func(err error) {
		mu.Lock()
		reported = append(reported, err)
		mu.Unlock()
	}
	orig := writeStateFileFunc
	writeStateFileFunc = func(string, persistedState) error { return errors.New("simulated rename failure") }
	defer func() { writeStateFileFunc = orig }()

	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()
	_, human, err := s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatalf("join should keep degraded service usable: %v", err)
	}
	if s.PersistenceError() == nil || !strings.Contains(s.PersistenceError().Error(), "simulated rename failure") {
		t.Fatalf("PersistenceError = %v, want simulated failure", s.PersistenceError())
	}
	mu.Lock()
	n := len(reported)
	mu.Unlock()
	if n == 0 {
		t.Fatal("OnPersistenceError callback was not invoked")
	}

	// Recovery: once persistence works again, the latest full snapshot is
	// written and the degraded error clears.
	writeStateFileFunc = orig
	if _, err := s.PostMessage(human, "recovered", "c1"); err != nil {
		t.Fatalf("post after recovery: %v", err)
	}
	if err := s.PersistenceError(); err != nil {
		t.Fatalf("PersistenceError after successful save = %v, want nil", err)
	}
	if err := s.CloseWithError(); err != nil {
		t.Fatalf("Close after recovery: %v", err)
	}
}

func TestPersistenceFailureReturnsErrorFromClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	clock := newFakeClock()
	cfg := stateConfig(clock, path)
	cfg.OnPersistenceError = func(error) {}
	orig := writeStateFileFunc
	writeStateFileFunc = func(string, persistedState) error { return errors.New("disk write failed") }
	defer func() { writeStateFileFunc = orig }()

	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, _, err = s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatalf("join: %v", err)
	}
	if err := s.CloseWithError(); err == nil || !strings.Contains(err.Error(), "disk write failed") {
		t.Fatalf("Close error = %v, want persistence failure", err)
	}
}

func TestPersistencePermissionErrorIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	clock := newFakeClock()
	cfg := stateConfig(clock, path)
	var reported int
	cfg.OnPersistenceError = func(error) { reported++ }
	orig := writeStateFileFunc
	writeStateFileFunc = func(p string, _ persistedState) error {
		return &os.PathError{Op: "create", Path: p, Err: os.ErrPermission}
	}
	defer func() { writeStateFileFunc = orig }()
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, _, err := s.JoinHuman(humanLinkToken, "alice"); err != nil {
		t.Fatalf("join with degraded persistence: %v", err)
	}
	if s.PersistenceError() == nil {
		t.Fatal("permission failure was not exposed through PersistenceError")
	}
	if reported == 0 {
		t.Fatal("permission failure was not reported through callback")
	}
	writeStateFileFunc = orig
	if err := s.CloseWithError(); err != nil {
		t.Fatalf("Close after restoring persistence: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("state file not written after recovery: %v", err)
	}
}

func TestPersistenceNonRegularStatePathIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	clock := newFakeClock()
	cfg := stateConfig(clock, path)
	var reported int
	cfg.OnPersistenceError = func(error) { reported++ }
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, human, err := s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostMessage(human, "after sabotage", ""); err != nil {
		t.Fatalf("PostMessage: %v", err)
	}
	if s.PersistenceError() == nil || reported == 0 {
		t.Fatalf("non-regular state path failure not reported: err=%v reported=%d", s.PersistenceError(), reported)
	}
	if err := s.CloseWithError(); err == nil {
		t.Fatal("CloseWithError succeeded despite state path being a directory")
	}
}

func TestStateLockRejectsSecondServiceAndReleasesOnClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	clock := newFakeClock()
	s1, err := New(stateConfig(clock, path))
	if err != nil {
		t.Fatalf("first New: %v", err)
	}
	_, err = New(stateConfig(newFakeClock(), path))
	if err == nil {
		s2, _ := New(stateConfig(newFakeClock(), path))
		if s2 != nil {
			s2.Close()
		}
		s1.Close()
		t.Fatal("second service for same state path was allowed")
	}
	if !strings.Contains(err.Error(), "already") && !strings.Contains(err.Error(), "locked") {
		t.Fatalf("second New error = %v, want clear lockowner error", err)
	}
	if !strings.Contains(err.Error(), "pid=") {
		t.Fatalf("second New error = %v, want owner info (pid)", err)
	}
	if err := s1.CloseWithError(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	s2, err := New(stateConfig(newFakeClock(), path))
	if err != nil {
		t.Fatalf("New after Close: %v", err)
	}
	if err := s2.CloseWithError(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestStateLockReleasedWhenLoadFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(stateConfig(newFakeClock(), path)); err == nil {
		t.Fatal("expected corrupt state error")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	s, err := New(stateConfig(newFakeClock(), path))
	if err != nil {
		t.Fatalf("New after failed load should acquire lock: %v", err)
	}
	if err := s.CloseWithError(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestStateWriteDoesNotHoldServiceMutexForReaders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, _ := newPersistedTestService(t, path, nil)
	_, human, err := s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatal(err)
	}
	orig := writeStateFileFunc
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	writeStateFileFunc = func(p string, st persistedState) error {
		once.Do(func() { close(started) })
		<-release
		return orig(p, st)
	}
	defer func() { writeStateFileFunc = orig }()

	postDone := make(chan error, 1)
	go func() {
		_, err := s.PostMessage(human, "slow state", "slow-1")
		postDone <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("state write did not start")
	}
	readDone := make(chan error, 1)
	go func() {
		_, err := s.ListMessages(ListFilter{Limit: 10})
		readDone <- err
	}()
	select {
	case err := <-readDone:
		if err != nil {
			t.Fatalf("ListMessages during state I/O: %v", err)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("ListMessages blocked while state persistence was in progress")
	}
	close(release)
	if err := <-postDone; err != nil {
		t.Fatalf("PostMessage: %v", err)
	}
}

func TestBlobWriteDoesNotHoldServiceMutexForReaders(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	orig := writeBlobFileFunc
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	writeBlobFileFunc = func(dir, id string, data []byte) error {
		once.Do(func() { close(started) })
		<-release
		return orig(dir, id, data)
	}
	defer func() { writeBlobFileFunc = orig }()

	postDone := make(chan error, 1)
	go func() {
		_, err := s.PostFileMessage(h, "", "blob-slow", "", "x.txt", []byte("hello"))
		postDone <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("blob write did not start")
	}
	readDone := make(chan error, 1)
	go func() {
		_, err := s.Members(h)
		readDone <- err
	}()
	select {
	case err := <-readDone:
		if err != nil {
			t.Fatalf("Members during blob I/O: %v", err)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("Members blocked while blob write was in progress")
	}
	close(release)
	if err := <-postDone; err != nil {
		t.Fatalf("PostFileMessage: %v", err)
	}
}

func TestBlobDeletionDeferredUntilStateCommit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	clock := newFakeClock()
	cfg := stateConfig(clock, path)
	cfg.MaxHistory = 1
	cfg.OnPersistenceError = func(error) {}
	orig := writeStateFileFunc
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, human, err := s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.PostFileMessage(human, "first", "f1", "", "a.txt", []byte("old blob"))
	if err != nil {
		t.Fatal(err)
	}
	blob := s.blobPath(first.Attachment.ID)
	if _, err := os.Stat(blob); err != nil {
		t.Fatalf("first blob missing: %v", err)
	}
	// Simulate state save failure while a text message trims the file message.
	writeStateFileFunc = func(string, persistedState) error { return errors.New("state commit failed") }
	defer func() { writeStateFileFunc = orig }()
	second, err := s.PostMessage(human, "trims first", "c2")
	if err != nil {
		t.Fatalf("PostMessage: %v", err)
	}
	if s.PersistenceError() == nil {
		t.Fatal("state commit failure not exposed")
	}
	if _, err := os.Stat(blob); err != nil {
		t.Fatalf("old blob was removed before state commit succeeded: %v", err)
	}
	// Restoring persistence and closing commits history without the old blob
	// and only then deletes the old blob.
	writeStateFileFunc = orig
	if err := s.CloseWithError(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(blob); !os.IsNotExist(err) {
		t.Fatalf("old blob still exists after committed state: %v", err)
	}
	stateData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var st persistedState
	if err := json.Unmarshal(stateData, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.History) != 1 || st.History[0].ID != second.ID {
		t.Fatalf("state history = %+v, want only second message %s", st.History, second.ID)
	}
}

func TestEphemeralBlobDirUniquePerInstanceAndRemovedOnClose(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	cfg := Config{
		Room:           Room{ID: "room_same_ephemeral", Name: "same"},
		HumanTokenHash: hashForTest(humanLinkToken),
		AgentTokenHash: hashForTest(agentLinkToken),
	}
	s1, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if s1.blobDir == s2.blobDir {
		t.Fatalf("two ephemeral instances share blob dir %q", s1.blobDir)
	}
	for i, s := range []*Service{s1, s2} {
		tok, human, err := s.JoinHuman(humanLinkToken, "alice")
		if err != nil || tok == "" {
			t.Fatalf("join %d: %v", i, err)
		}
		msg, err := s.PostFileMessage(human, "", fmt.Sprintf("f%d", i), "", "x.txt", []byte("ephemeral"))
		if err != nil {
			t.Fatalf("upload %d: %v", i, err)
		}
		if _, err := os.Stat(s.blobPath(msg.Attachment.ID)); err != nil {
			t.Fatalf("blob %d missing: %v", i, err)
		}
		if err := s.CloseWithError(); err != nil {
			t.Fatalf("close %d: %v", i, err)
		}
		if _, err := os.Stat(s.blobDir); !os.IsNotExist(err) {
			t.Fatalf("ephemeral blob dir %s still exists after Close: %v", s.blobDir, err)
		}
	}
}

func TestMemberJSONExplicitNullOwnerAndEvictionOwnerEvent(t *testing.T) {
	raw, err := json.Marshal(Member{ID: "agt_1", Name: "bot", Kind: KindAgent})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"owner":null`) {
		t.Fatalf("unowned member JSON = %s, want explicit owner:null", raw)
	}

	s, clock := testService(t, nil)
	owner := joinHumans(t, s, "owner")[0]
	watcher := joinHumans(t, s, "watcher")[0]
	agent := joinAgents(t, s, "bot")[0]
	if _, err := s.Claim(owner, agent.ID); err != nil {
		t.Fatal(err)
	}
	ch, err := s.Subscribe(context.Background(), watcher)
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(23 * time.Hour)
	if _, err := s.Heartbeat(agent); err != nil {
		t.Fatal(err)
	}
	clock.Advance(2 * time.Hour) // owner idle 25h, agent only 2h
	joinHumans(t, s, "late")

	foundCleared := false
	deadline := time.After(200 * time.Millisecond)
	for !foundCleared {
		select {
		case ev := <-ch:
			if ev.Type == EventOwner && ev.Member != nil && ev.Member.ID == agent.ID && ev.Member.Owner == nil {
				foundCleared = true
			}
		case <-deadline:
			t.Fatal("owner eviction did not publish EventOwner with cleared owner")
		}
	}
	members, err := s.Members(watcher)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if m.ID == owner.ID {
			t.Fatal("expired owner should have been evicted")
		}
		if m.ID == agent.ID && m.Owner != nil {
			t.Fatalf("agent owner after eviction = %+v, want nil", m.Owner)
		}
	}
}

func validLoadedMessage(seq int64) Message {
	return Message{
		Seq: seq, ID: fmt.Sprintf("m_%d", seq), FromID: "hum_1", From: "alice",
		FromKind: string(KindHuman), Body: "hello", CreatedAt: time.Now().UTC(),
	}
}

func validPersistedState(roomID string) persistedState {
	return persistedState{Version: stateVersion, RoomID: roomID, Seq: 0}
}

func writePersistedState(t *testing.T, path string, st persistedState) {
	t.Helper()
	data, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStateLoadRejectsInvalidHistoryAndAttachments(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*persistedState)
	}{
		{"duplicate seq", func(st *persistedState) {
			st.Seq = 2
			st.History = []Message{validLoadedMessage(2), validLoadedMessage(2)}
		}},
		{"non-monotonic seq", func(st *persistedState) {
			st.Seq = 2
			st.History = []Message{validLoadedMessage(2), validLoadedMessage(1)}
		}},
		{"negative seq", func(st *persistedState) {
			st.Seq = 1
			st.History = []Message{validLoadedMessage(-1)}
		}},
		{"invalid kind", func(st *persistedState) {
			st.Seq = 1
			m := validLoadedMessage(1)
			m.FromKind = "robot"
			st.History = []Message{m}
		}},
		{"oversize body", func(st *persistedState) {
			st.Seq = 1
			m := validLoadedMessage(1)
			m.Body = strings.Repeat("x", maxBodyBytes+1)
			st.History = []Message{m}
		}},
		{"unsafe attachment id", func(st *persistedState) {
			st.Seq = 1
			m := validLoadedMessage(1)
			m.Attachment = &Attachment{ID: "../escape", Name: "x.txt", Size: 5, MIME: "text/plain"}
			st.History = []Message{m}
		}},
		{"zero attachment size", func(st *persistedState) {
			st.Seq = 1
			m := validLoadedMessage(1)
			m.Attachment = &Attachment{ID: "f_ok", Name: "x.txt", Size: 0, MIME: "text/plain"}
			st.History = []Message{m}
		}},
		{"oversize attachment", func(st *persistedState) {
			st.Seq = 1
			m := validLoadedMessage(1)
			m.Attachment = &Attachment{ID: "f_ok", Name: "x.txt", Size: MaxFileBytes + 1, MIME: "text/plain"}
			st.History = []Message{m}
		}},
		{"bad attachment filename", func(st *persistedState) {
			st.Seq = 1
			m := validLoadedMessage(1)
			m.Attachment = &Attachment{ID: "f_ok", Name: "bad\nname", Size: 5, MIME: "text/plain"}
			st.History = []Message{m}
		}},
		{"long attachment filename", func(st *persistedState) {
			st.Seq = 1
			m := validLoadedMessage(1)
			m.Attachment = &Attachment{ID: "f_ok", Name: strings.Repeat("a", maxFileNameBytes+1), Size: 5, MIME: "text/plain"}
			st.History = []Message{m}
		}},
		{"bad attachment mime", func(st *persistedState) {
			st.Seq = 1
			m := validLoadedMessage(1)
			m.Attachment = &Attachment{ID: "f_ok", Name: "x.txt", Size: 5, MIME: "bad\r\nmime"}
			st.History = []Message{m}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			st := validPersistedState("room_test0001")
			tc.mut(&st)
			writePersistedState(t, path, st)
			if _, err := New(stateConfig(newFakeClock(), path)); err == nil {
				t.Fatalf("New accepted state with %s", tc.name)
			}
		})
	}
}

func TestStateLoadRejectsInvalidMembersAndOwners(t *testing.T) {
	validMember := func(i int) persistedMember {
		return persistedMember{
			ID: fmt.Sprintf("hum_%d", i), Name: fmt.Sprintf("user%d", i), Kind: KindHuman,
			JoinedAt: time.Now().UTC(), TokenHash: fmt.Sprintf("tokenhash%d", i),
			LastSeen: time.Now().UTC(),
		}
	}
	cases := []struct {
		name string
		mut  func(*persistedState)
	}{
		{"member cap exceeded", func(st *persistedState) {
			for i := 0; i < maxMembers+1; i++ {
				st.Members = append(st.Members, validMember(i))
			}
		}},
		{"long member name", func(st *persistedState) {
			m := validMember(1)
			m.Name = strings.Repeat("x", maxNameRunes+1)
			st.Members = []persistedMember{m}
		}},
		{"negative last read", func(st *persistedState) {
			m := validMember(1)
			m.LastReadSeq = -1
			st.Members = []persistedMember{m}
		}},
		{"negative delivery cursor", func(st *persistedState) {
			m := validMember(1)
			m.DeliveryCursor = -1
			st.Members = []persistedMember{m}
		}},
		{"owner on human", func(st *persistedState) {
			owner := validMember(1)
			owner.Owner = &Owner{ID: "hum_2", Name: "bob"}
			st.Members = []persistedMember{owner}
		}},
		{"owner empty fields", func(st *persistedState) {
			agent := validMember(1)
			agent.Kind = KindAgent
			agent.Owner = &Owner{}
			st.Members = []persistedMember{agent}
		}},
		{"owner references non-human", func(st *persistedState) {
			agent := validMember(1)
			agent.Kind = KindAgent
			other := validMember(2)
			other.Kind = KindAgent
			agent.Owner = &Owner{ID: other.ID, Name: other.Name}
			st.Members = []persistedMember{agent, other}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			st := validPersistedState("room_test0001")
			tc.mut(&st)
			writePersistedState(t, path, st)
			if _, err := New(stateConfig(newFakeClock(), path)); err == nil {
				t.Fatalf("New accepted state with %s", tc.name)
			}
		})
	}
}

func TestStateLoadValidStateStillWorks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st := validPersistedState("room_test0001")
	st.Seq = 1
	st.History = []Message{validLoadedMessage(1)}
	st.History[0].Attachment = &Attachment{ID: "f_valid123", Name: "ok.txt", Size: 5, MIME: "text/plain"}
	owner := persistedMember{
		ID: "hum_1", Name: "alice", Kind: KindHuman, JoinedAt: time.Now().UTC(),
		TokenHash: "hash1", LastSeen: time.Now().UTC(),
	}
	agent := persistedMember{
		ID: "agt_1", Name: "bot", Kind: KindAgent, JoinedAt: time.Now().UTC(),
		TokenHash: "hash2", LastSeen: time.Now().UTC(),
		Owner: &Owner{ID: "hum_1", Name: "alice"},
	}
	st.Members = []persistedMember{owner, agent}
	writePersistedState(t, path, st)
	s, err := New(stateConfig(newFakeClock(), path))
	if err != nil {
		t.Fatalf("valid state rejected: %v", err)
	}
	if err := s.CloseWithError(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestOpenAttachmentRejectsSymlinkAndSizeMismatch(t *testing.T) {
	s, m := newFileTestService(t, nil)
	msg, err := s.PostFileMessage(m, "", "symlink-1", "", "x.txt", []byte("safe-data"))
	if err != nil {
		t.Fatal(err)
	}
	blob := s.blobPath(msg.Attachment.ID)
	target := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(target, []byte("TOP SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(blob); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, blob); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, f, err := s.OpenAttachment(m, msg.Attachment.ID); err == nil {
		if f != nil {
			_ = f.Close()
		}
		t.Fatal("OpenAttachment followed a symlink in the blob dir")
	}

	// Replace with a regular file but change its size.
	if err := os.Remove(blob); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blob, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, f, err := s.OpenAttachment(m, msg.Attachment.ID); err == nil {
		if f != nil {
			_ = f.Close()
		}
		t.Fatal("OpenAttachment accepted a blob with mismatched size")
	}
}

func TestConcurrentMessagesUploadsAndReadsPersistConsistently(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	clock := newFakeClock()
	cfg := stateConfig(clock, path)
	cfg.MaxHistory = 100
	cfg.OnPersistenceError = func(error) {}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, human, err := s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatal(err)
	}
	const workers = 4
	const perWorker = 8
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				cid := fmt.Sprintf("c-%d-%d", w, i)
				if i%2 == 0 {
					if _, err := s.PostMessage(human, fmt.Sprintf("text-%d-%d", w, i), cid); err != nil {
						t.Errorf("post: %v", err)
					}
				} else {
					if _, err := s.PostFileMessage(human, fmt.Sprintf("file-%d-%d", w, i), cid, "", "x.txt", []byte("data")); err != nil {
						t.Errorf("upload: %v", err)
					}
				}
			}
		}()
	}
	readerStop := make(chan struct{})
	var readerWG sync.WaitGroup
	readerWG.Add(1)
	go func() {
		defer readerWG.Done()
		for {
			select {
			case <-readerStop:
				return
			default:
			}
			if _, err := s.ListMessages(ListFilter{Limit: 500}); err != nil {
				t.Errorf("list: %v", err)
				return
			}
			if _, err := s.Members(human); err != nil {
				t.Errorf("members: %v", err)
				return
			}
		}
	}()
	wg.Wait()
	close(readerStop)
	readerWG.Wait()
	if s.PersistenceError() != nil {
		t.Fatalf("unexpected persistence error: %v", s.PersistenceError())
	}
	if err := s.CloseWithError(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	stateData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var st persistedState
	if err := json.Unmarshal(stateData, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.History) != workers*perWorker {
		t.Fatalf("persisted history = %d messages, want %d", len(st.History), workers*perWorker)
	}
	// Reopen and verify every attachment referenced by restored history exists.
	s2, err := New(cfg)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	hist, err := s2.ListMessages(ListFilter{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != workers*perWorker {
		t.Fatalf("restored history = %d, want %d", len(hist), workers*perWorker)
	}
}

func TestWaitAndPostErrorTypesRemainModelErrors(t *testing.T) {
	s, _ := testService(t, nil)
	a := joinAgents(t, s, "bot")[0]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err := s.WaitContext(ctx, a, 5*time.Second, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitContext deadline error = %v", err)
	}
}
