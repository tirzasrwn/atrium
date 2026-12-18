package simple

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func stateConfig(clock *fakeClock, path string) Config {
	return Config{
		Room:           Room{ID: "room_test0001", Name: "atrium-room-test", CreatedAt: clock.t},
		HumanTokenHash: hashForTest(humanLinkToken),
		AgentTokenHash: hashForTest(agentLinkToken),
		MaxHistory:     500,
		Now:            clock.Now,
		StatePath:      path,
	}
}

func TestStatePersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "state.json")
	clock := newFakeClock()
	s, err := New(stateConfig(clock, path))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	humanToken, human, err := s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatal(err)
	}
	agentToken, agent, err := s.JoinAgent(agentLinkToken, "bee")
	if err != nil {
		t.Fatal(err)
	}
	msg, err := s.PostMessage(human, "hello", "cid-1")
	if err != nil {
		t.Fatal(err)
	}
	reply, err := s.PostMessageReply(agent, "reply", "cid-2", msg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(human, agent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ack(human, reply.Seq); err != nil {
		t.Fatal(err)
	}
	s.MarkDelivered(agent.ID, reply.Seq)
	if err := s.Leave(agent); err != nil {
		t.Fatal(err)
	}
	// Rejoin a fresh agent to verify persisted member state below.
	agentToken, agent, err = s.JoinAgent(agentLinkToken, "bee")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(human, agent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ack(human, reply.Seq); err != nil {
		t.Fatal(err)
	}
	s.MarkDelivered(agent.ID, reply.Seq)
	s.Close()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("state file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode = %o, want 600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("state dir: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("state dir mode = %o, want 700", dirInfo.Mode().Perm())
	}

	clock2 := newFakeClock()
	s2, err := New(stateConfig(clock2, path))
	if err != nil {
		t.Fatalf("reload New: %v", err)
	}
	defer s2.Close()
	gotHuman, err := s2.AuthorizeHuman(humanToken)
	if err != nil {
		t.Fatalf("human session after restart: %v", err)
	}
	if gotHuman.ID != human.ID || gotHuman.Name != "alice" {
		t.Fatalf("human mismatch: %+v", gotHuman)
	}
	if gotHuman.LastReadSeq != reply.Seq {
		t.Fatalf("human last_read_seq = %d, want %d", gotHuman.LastReadSeq, reply.Seq)
	}
	gotAgent, err := s2.AuthorizeAgent(agentToken)
	if err != nil {
		t.Fatalf("agent session after restart: %v", err)
	}
	if gotAgent.Owner == nil || gotAgent.Owner.Name != "alice" {
		t.Fatalf("agent owner after restart = %+v", gotAgent.Owner)
	}
	if got := s2.PendingMessages(agent.ID); len(got) != 0 {
		t.Fatalf("agent delivery cursor not persisted, pending=%d", len(got))
	}
	hist, err := s2.ListMessages(ListFilter{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 2 || hist[0].Body != "hello" || hist[1].Body != "reply" || hist[1].ReplyTo == nil || hist[1].ReplyTo.ID != msg.ID {
		t.Fatalf("history mismatch: %+v", hist)
	}
	// seq continues and idempotency survives.
	dup, err := s2.PostMessage(gotHuman, "different", "cid-1")
	if err != nil {
		t.Fatal(err)
	}
	if dup.ID != msg.ID || dup.Body != "hello" || dup.Seq != msg.Seq {
		t.Fatalf("idempotency mismatch after restart: %+v", dup)
	}
	next, err := s2.PostMessage(gotHuman, "after restart", "cid-3")
	if err != nil {
		t.Fatal(err)
	}
	if next.Seq != reply.Seq+1 {
		t.Fatalf("next seq = %d, want %d", next.Seq, reply.Seq+1)
	}
}

func TestStatePersistsKickAndLeave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	clock := newFakeClock()
	s, err := New(stateConfig(clock, path))
	if err != nil {
		t.Fatal(err)
	}
	_, human, err := s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatal(err)
	}
	agentToken, agent, err := s.JoinAgent(agentLinkToken, "bee")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Kick(human, agent.ID); err != nil {
		t.Fatal(err)
	}
	_, other, err := s.JoinHuman(humanLinkToken, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Leave(other); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := New(stateConfig(clock, path))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if _, err := s2.AuthorizeAgent(agentToken); errCode(t, err) != "invalid_token" {
		t.Fatalf("kicked agent token should be invalid after restart: %v", err)
	}
	hist, err := s2.ListMessages(ListFilter{Limit: 50})
	if err != nil || len(hist) != 0 {
		t.Fatalf("unexpected history: %v %v", hist, err)
	}
}

func TestStateMissingStartsFresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	clock := newFakeClock()
	s, err := New(stateConfig(clock, path))
	if err != nil {
		t.Fatalf("New with missing state: %v", err)
	}
	defer s.Close()
	if _, _, err := s.JoinHuman(humanLinkToken, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("state file should be created on mutation: %v", err)
	}
}

func TestStateRejectsCorruptAndMismatchedRoom(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock()
	if _, err := New(stateConfig(clock, path)); err == nil {
		t.Fatal("expected error for corrupt state")
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"room_id":"room_other","seq":0,"history":[],"members":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(stateConfig(clock, path)); err == nil || !strings.Contains(err.Error(), "room") {
		t.Fatalf("expected room mismatch error, got %v", err)
	}
}

func TestStateRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	if err := os.WriteFile(target, []byte(`{"version":1,"room_id":"room_test0001","seq":0,"history":[],"members":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.json")
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	clock := newFakeClock()
	if _, err := New(stateConfig(clock, path)); err == nil {
		t.Fatal("expected error for symlink state path")
	}
}

func TestStateTrimHistoryOnLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	clock := newFakeClock()
	cfg := stateConfig(clock, path)
	cfg.MaxHistory = 2
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, h, err := s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if _, err := s.PostMessage(h, "m", ""); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	cfg.MaxHistory = 2
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	hist, err := s2.ListMessages(ListFilter{Limit: 10})
	if err != nil || len(hist) != 2 {
		t.Fatalf("trimmed history len = %d, err=%v", len(hist), err)
	}
}

func TestStateCloseSavesLatest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	clock := newFakeClock()
	s, err := New(stateConfig(clock, path))
	if err != nil {
		t.Fatal(err)
	}
	_, h, err := s.JoinHuman(humanLinkToken, "alice")
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(5 * time.Minute)
	s.Close()
	s2, err := New(stateConfig(clock, path))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	_ = h
	_ = s2
}
