package simple

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"atrium/internal/model"
)

func TestEditMessageUpdatesBodyAndEditedAt(t *testing.T) {
	s, clock := testService(t, nil)
	human := joinHumans(t, s, "alice")[0]
	agent := joinAgents(t, s, "bot")[0]

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.Subscribe(ctx, human)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	humanMsg, err := s.PostMessage(human, "original human body", "c1")
	if err != nil {
		t.Fatal(err)
	}
	if ev := waitEvent(t, ch, 2*time.Second); ev.Type != EventMessage || ev.Message == nil || ev.Message.ID != humanMsg.ID {
		t.Fatalf("unexpected post event: %+v", ev)
	}
	clock.Advance(time.Minute)
	editedAt := clock.Now()
	edited, err := s.EditMessage(human, humanMsg.ID, "  fixed human body  ")
	if err != nil {
		t.Fatalf("EditMessage human: %v", err)
	}
	if edited.Body != "fixed human body" {
		t.Fatalf("edited body = %q", edited.Body)
	}
	if edited.Seq != humanMsg.Seq || edited.ID != humanMsg.ID || edited.FromID != humanMsg.FromID ||
		edited.From != humanMsg.From || edited.FromKind != humanMsg.FromKind || !edited.CreatedAt.Equal(humanMsg.CreatedAt) {
		t.Fatalf("edit changed immutable fields: before=%+v after=%+v", humanMsg, edited)
	}
	if edited.EditedAt == nil || !edited.EditedAt.Equal(editedAt) {
		t.Fatalf("edited_at = %v, want %v", edited.EditedAt, editedAt)
	}
	if edited.DeletedAt != nil {
		t.Fatalf("edited deleted_at = %v, want nil", edited.DeletedAt)
	}
	ev := waitEvent(t, ch, 2*time.Second)
	if ev.Type != EventMessageUpdate || ev.Message == nil {
		t.Fatalf("edit event = %+v, want message_update", ev)
	}
	if ev.Message.ID != humanMsg.ID || ev.Message.Body != "fixed human body" || ev.Message.EditedAt == nil {
		t.Fatalf("edit event message = %+v", ev.Message)
	}
	if ev.Seq != 0 {
		t.Fatalf("edit event seq = %d, want 0", ev.Seq)
	}

	// Agent authors can edit too.
	agentMsg, err := s.PostMessage(agent, "original agent body", "c2")
	if err != nil {
		t.Fatal(err)
	}
	if ev := waitEvent(t, ch, 2*time.Second); ev.Type != EventMessage || ev.Message == nil || ev.Message.ID != agentMsg.ID {
		t.Fatalf("unexpected agent post event: %+v", ev)
	}
	clock.Advance(time.Minute)
	agentEdited, err := s.EditMessage(agent, agentMsg.ID, "fixed agent body")
	if err != nil {
		t.Fatalf("EditMessage agent: %v", err)
	}
	if agentEdited.Body != "fixed agent body" || agentEdited.EditedAt == nil || !agentEdited.EditedAt.Equal(clock.Now()) {
		t.Fatalf("agent edit = %+v", agentEdited)
	}
	if ev := waitEvent(t, ch, 2*time.Second); ev.Type != EventMessageUpdate || ev.Message == nil || ev.Message.Body != "fixed agent body" {
		t.Fatalf("agent edit event = %+v", ev)
	}

	hist, err := s.ListMessages(ListFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 2 {
		t.Fatalf("history length = %d, want 2", len(hist))
	}
	for _, m := range hist {
		if m.Body == "original human body" || m.Body == "original agent body" {
			t.Fatalf("old body still in history: %+v", hist)
		}
	}
	if hist[0].Body != "fixed human body" || hist[0].EditedAt == nil ||
		hist[1].Body != "fixed agent body" || hist[1].EditedAt == nil {
		t.Fatalf("history edit state missing: %+v", hist)
	}

	s.mu.Lock()
	snap := s.snapshotStateLocked()
	s.mu.Unlock()
	for _, m := range snap.History {
		if m.Body == "original human body" || m.Body == "original agent body" {
			t.Fatalf("old body still in state snapshot: %+v", snap.History)
		}
	}
	if snap.History[0].EditedAt == nil || snap.History[1].EditedAt == nil {
		t.Fatalf("state snapshot missing edited_at: %+v", snap.History)
	}
}

func TestEditMessageRejectsNonAuthorDeletedUnknownEmpty(t *testing.T) {
	s, _ := testService(t, nil)
	people := joinHumans(t, s, "alice", "bob")
	alice, bob := people[0], people[1]
	bot := joinAgents(t, s, "bot")[0]
	if _, err := s.Claim(alice, bot.ID); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	aliceMsg, err := s.PostMessage(alice, "alice original", "c1")
	if err != nil {
		t.Fatal(err)
	}
	botMsg, err := s.PostMessage(bot, "bot original", "c2")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.EditMessage(bob, aliceMsg.ID, "hijack"); errCode(t, err) != model.CodeForbidden {
		t.Fatalf("other member edit err = %v, want forbidden", err)
	}
	if _, err := s.EditMessage(alice, botMsg.ID, "owner hijack"); errCode(t, err) != model.CodeForbidden {
		t.Fatalf("claimed owner edit agent message err = %v, want forbidden", err)
	}
	if _, err := s.EditMessage(alice, "m_unknown", "nope"); errCode(t, err) != model.CodeNotFound {
		t.Fatalf("unknown edit err = %v, want not_found", err)
	}
	if _, err := s.EditMessage(alice, aliceMsg.ID, "   "); errCode(t, err) != model.CodeBadRequest {
		t.Fatalf("empty edit err = %v, want bad_request", err)
	}
	if _, err := s.EditMessage(alice, aliceMsg.ID, strings.Repeat("x", maxBodyBytes+1)); errCode(t, err) != model.CodeBadRequest {
		t.Fatalf("oversize edit err = %v, want bad_request", err)
	}
	hist, err := s.ListMessages(ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range hist {
		if m.ID == aliceMsg.ID && m.Body != "alice original" {
			t.Fatalf("failed edits changed alice message: %+v", m)
		}
		if m.ID == botMsg.ID && m.Body != "bot original" {
			t.Fatalf("failed edits changed bot message: %+v", m)
		}
	}
	if _, err := s.DeleteMessage(alice, aliceMsg.ID); err != nil {
		t.Fatalf("DeleteMessage: %v", err)
	}
	if _, err := s.EditMessage(alice, aliceMsg.ID, "after delete"); errCode(t, err) != model.CodeMessageDeleted {
		t.Fatalf("edit deleted err = %v, want message_deleted", err)
	}
}

func TestEditMessageUpdatesReplySnapshots(t *testing.T) {
	s, _ := testService(t, nil)
	people := joinHumans(t, s, "alice", "bob")
	alice, bob := people[0], people[1]
	parent, err := s.PostFileMessage(alice, "old caption", "c1", "", "notes.txt", []byte("file bytes"))
	if err != nil {
		t.Fatal(err)
	}
	reply, err := s.PostMessageReply(bob, "quoting", "c2", parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reply.ReplyTo == nil || reply.ReplyTo.Body != "old caption" || reply.ReplyTo.Attachment == nil {
		t.Fatalf("initial reply snapshot = %+v", reply.ReplyTo)
	}
	edited, err := s.EditMessage(alice, parent.ID, "new caption")
	if err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	if edited.Attachment == nil || edited.Attachment.ID != parent.Attachment.ID || edited.Attachment.Name != "notes.txt" {
		t.Fatalf("edit dropped attachment: %+v", edited.Attachment)
	}
	hist, err := s.ListMessages(ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 2 {
		t.Fatalf("history length = %d", len(hist))
	}
	if hist[0].Body != "new caption" || hist[0].Attachment == nil || hist[0].Attachment.ID != parent.Attachment.ID {
		t.Fatalf("parent after edit = %+v", hist[0])
	}
	ref := hist[1].ReplyTo
	if ref == nil || ref.Body != "new caption" || ref.Attachment == nil || ref.Attachment.ID != parent.Attachment.ID || ref.Deleted {
		t.Fatalf("reply snapshot after edit = %+v", ref)
	}
	replay, err := s.PostMessageReply(bob, "ignored", "c2", "")
	if err != nil {
		t.Fatalf("idempotent reply replay: %v", err)
	}
	if replay.ReplyTo == nil || replay.ReplyTo.Body != "new caption" || replay.ReplyTo.Attachment == nil {
		t.Fatalf("idempotent reply replay kept stale snapshot: %+v", replay.ReplyTo)
	}
}

func TestDeleteMessageTombstoneAndScrubs(t *testing.T) {
	data := []byte("secret attachment bytes")
	s, m := newFileTestService(t, func(c *Config) {
		c.MaxRoomFileBytes = len(data)
	})
	people := joinHumans(t, s, "bob")
	bob := people[0]
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.Subscribe(ctx, m)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	fileMsg, err := s.PostFileMessage(m, "secret caption", "c1", "", "secret.txt", data)
	if err != nil {
		t.Fatalf("PostFileMessage: %v", err)
	}
	if ev := waitEvent(t, ch, 2*time.Second); ev.Type != EventMessage || ev.Message == nil || ev.Message.ID != fileMsg.ID {
		t.Fatalf("unexpected post event: %+v", ev)
	}
	reply, err := s.PostMessageReply(bob, "quoting secret", "c2", fileMsg.ID)
	if err != nil {
		t.Fatalf("reply: %v", err)
	}
	if ev := waitEvent(t, ch, 2*time.Second); ev.Type != EventMessage || ev.Message == nil || ev.Message.ID != reply.ID {
		t.Fatalf("unexpected reply event: %+v", ev)
	}
	blobPath := s.blobPath(fileMsg.Attachment.ID)
	if _, err := os.Stat(blobPath); err != nil {
		t.Fatalf("blob missing before delete: %v", err)
	}

	del, err := s.DeleteMessage(m, fileMsg.ID)
	if err != nil {
		t.Fatalf("DeleteMessage: %v", err)
	}
	if del.DeletedAt == nil {
		t.Fatal("deleted_at is nil")
	}
	if del.Body != "" {
		t.Fatalf("deleted body = %q, want empty", del.Body)
	}
	if del.Attachment != nil {
		t.Fatalf("deleted attachment = %+v, want nil", del.Attachment)
	}
	if del.ID != fileMsg.ID || del.Seq != fileMsg.Seq || del.FromID != fileMsg.FromID ||
		del.From != fileMsg.From || del.FromKind != fileMsg.FromKind || !del.CreatedAt.Equal(fileMsg.CreatedAt) {
		t.Fatalf("delete changed immutable fields: before=%+v after=%+v", fileMsg, del)
	}
	ev := waitEvent(t, ch, 2*time.Second)
	if ev.Type != EventMessageUpdate || ev.Message == nil || ev.Message.ID != fileMsg.ID {
		t.Fatalf("delete event = %+v", ev)
	}
	if ev.Message.Body != "" || ev.Message.Attachment != nil || ev.Message.DeletedAt == nil {
		t.Fatalf("delete event message = %+v", ev.Message)
	}
	if _, err := os.Stat(blobPath); !os.IsNotExist(err) {
		t.Fatalf("blob still exists after committed delete: %v", err)
	}
	if _, _, err := s.OpenAttachment(m, fileMsg.Attachment.ID); errCode(t, err) != model.CodeNotFound {
		t.Fatalf("OpenAttachment deleted err = %v, want not_found", err)
	}
	hist, err := s.ListMessages(ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 2 {
		t.Fatalf("history length = %d, want 2", len(hist))
	}
	if hist[0].Body != "" || hist[0].Attachment != nil || hist[0].DeletedAt == nil || hist[0].Seq != fileMsg.Seq {
		t.Fatalf("tombstone history message = %+v", hist[0])
	}
	ref := hist[1].ReplyTo
	if ref == nil || ref.ID != fileMsg.ID {
		t.Fatalf("reply snapshot missing after delete: %+v", ref)
	}
	if ref.Body != "" || ref.Attachment != nil || !ref.Deleted {
		t.Fatalf("reply snapshot after delete = %+v", ref)
	}
	replayDeleted, err := s.PostMessageReply(m, "ignored", "c1", "")
	if err != nil {
		t.Fatalf("idempotent deleted message replay: %v", err)
	}
	if replayDeleted.ID != fileMsg.ID || replayDeleted.Body != "" || replayDeleted.Attachment != nil || replayDeleted.DeletedAt == nil {
		t.Fatalf("idempotent replay leaked deleted content: %+v", replayDeleted)
	}
	replayReply, err := s.PostMessageReply(bob, "ignored", "c2", "")
	if err != nil {
		t.Fatalf("idempotent reply replay after delete: %v", err)
	}
	if replayReply.ReplyTo == nil || replayReply.ReplyTo.Body != "" || replayReply.ReplyTo.Attachment != nil || !replayReply.ReplyTo.Deleted {
		t.Fatalf("idempotent reply replay kept stale snapshot: %+v", replayReply.ReplyTo)
	}
	// Quota is released once the attachment is gone.
	if _, err := s.PostFileMessage(m, "replacement", "c3", "", "again.txt", data); err != nil {
		t.Fatalf("quota not released after delete: %v", err)
	}
}

func TestDeleteMessageIdempotentNonAuthorUnknown(t *testing.T) {
	s, clock := testService(t, nil)
	people := joinHumans(t, s, "alice", "bob")
	alice, bob := people[0], people[1]
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.Subscribe(ctx, alice)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	msg, err := s.PostMessage(alice, "delete me", "c1")
	if err != nil {
		t.Fatal(err)
	}
	if ev := waitEvent(t, ch, 2*time.Second); ev.Type != EventMessage || ev.Message == nil || ev.Message.ID != msg.ID {
		t.Fatalf("unexpected post event: %+v", ev)
	}
	first, err := s.DeleteMessage(alice, msg.ID)
	if err != nil {
		t.Fatalf("first delete: %v", err)
	}
	if ev := waitEvent(t, ch, 2*time.Second); ev.Type != EventMessageUpdate {
		t.Fatalf("first delete event = %+v", ev)
	}
	clock.Advance(5 * time.Minute)
	second, err := s.DeleteMessage(alice, msg.ID)
	if err != nil {
		t.Fatalf("second delete: %v", err)
	}
	if second.DeletedAt == nil || first.DeletedAt == nil || !second.DeletedAt.Equal(*first.DeletedAt) {
		t.Fatalf("second delete changed deleted_at: first=%v second=%v", first.DeletedAt, second.DeletedAt)
	}
	if events := drainEvents(ch, 80*time.Millisecond); len(events) != 0 {
		t.Fatalf("second delete published events: %+v", events)
	}
	if _, err := s.DeleteMessage(bob, msg.ID); errCode(t, err) != model.CodeForbidden {
		t.Fatalf("non-author delete err = %v, want forbidden", err)
	}
	if _, err := s.DeleteMessage(alice, "m_unknown"); errCode(t, err) != model.CodeNotFound {
		t.Fatalf("unknown delete err = %v, want not_found", err)
	}
}

func TestEditDeletePersistRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	clock := newFakeClock()
	s, err := New(stateConfig(clock, path))
	if err != nil {
		t.Fatal(err)
	}
	alice, err := firstHuman(s, "alice")
	if err != nil {
		t.Fatal(err)
	}
	bot, err := firstAgent(s, "bot")
	if err != nil {
		t.Fatal(err)
	}
	editedMsg, err := s.PostMessage(alice, "before edit", "c1")
	if err != nil {
		t.Fatal(err)
	}
	reply, err := s.PostMessageReply(bot, "reply body", "c2", editedMsg.ID)
	if err != nil {
		t.Fatal(err)
	}
	deletedMsg, err := s.PostFileMessage(alice, "delete secret body", "c3", "", "secret.txt", []byte("secret file"))
	if err != nil {
		t.Fatal(err)
	}
	deletedAttID := deletedMsg.Attachment.ID
	clock.Advance(time.Minute)
	if _, err := s.EditMessage(alice, editedMsg.ID, "after edit"); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)
	deletedAt := clock.Now()
	if _, err := s.DeleteMessage(alice, deletedMsg.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.CloseWithError(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "delete secret body") {
		t.Fatalf("state file leaked deleted body: %s", text)
	}
	if strings.Contains(text, deletedAttID) {
		t.Fatalf("state file leaked deleted attachment id %q: %s", deletedAttID, text)
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.History) != 3 {
		t.Fatalf("persisted history length = %d, want 3", len(st.History))
	}
	if st.History[0].EditedAt == nil || st.History[0].Body != "after edit" {
		t.Fatalf("persisted edited message = %+v", st.History[0])
	}
	if st.History[0].DeletedAt != nil {
		t.Fatalf("persisted edited message has deleted_at: %+v", st.History[0])
	}
	if st.History[1].ReplyTo == nil || st.History[1].ReplyTo.Body != "after edit" {
		t.Fatalf("persisted reply snapshot = %+v", st.History[1].ReplyTo)
	}
	if st.History[2].DeletedAt == nil || !st.History[2].DeletedAt.Equal(deletedAt) ||
		st.History[2].Body != "" || st.History[2].Attachment != nil {
		t.Fatalf("persisted tombstone = %+v", st.History[2])
	}

	s2, err := New(stateConfig(clock, path))
	if err != nil {
		t.Fatalf("reload New: %v", err)
	}
	defer s2.Close()
	hist, err := s2.ListMessages(ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 3 {
		t.Fatalf("reloaded history length = %d, want 3", len(hist))
	}
	if hist[0].EditedAt == nil || hist[0].Body != "after edit" {
		t.Fatalf("reloaded edited message = %+v", hist[0])
	}
	if hist[1].ID != reply.ID || hist[1].ReplyTo == nil || hist[1].ReplyTo.Body != "after edit" {
		t.Fatalf("reloaded reply snapshot = %+v", hist[1])
	}
	if hist[2].DeletedAt == nil || !hist[2].DeletedAt.Equal(deletedAt) || hist[2].Body != "" || hist[2].Attachment != nil {
		t.Fatalf("reloaded tombstone = %+v", hist[2])
	}
}

func firstHuman(s *Service, name string) (Member, error) {
	_, m, err := s.JoinHuman(humanLinkToken, name)
	return m, err
}

func firstAgent(s *Service, name string) (Member, error) {
	_, m, err := s.JoinAgent(agentLinkToken, name)
	return m, err
}

func TestDeleteMessageRejectsClaimedOwner(t *testing.T) {
	s, _ := testService(t, nil)
	alice := joinHumans(t, s, "alice")[0]
	bot := joinAgents(t, s, "bot")[0]
	if _, err := s.Claim(alice, bot.ID); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	msg, err := s.PostMessage(bot, "agent message", "c1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteMessage(alice, msg.ID); errCode(t, err) != model.CodeForbidden {
		t.Fatalf("claimed owner delete err = %v, want forbidden", err)
	}
	if _, err := s.DeleteMessage(bot, msg.ID); err != nil {
		t.Fatalf("agent delete own message: %v", err)
	}
}

func TestEditAuthorizationPrecedence(t *testing.T) {
	s, _ := testService(t, nil)
	people := joinHumans(t, s, "alice", "bob")
	alice, bob := people[0], people[1]
	bot := joinAgents(t, s, "bot")[0]
	if _, err := s.Claim(alice, bot.ID); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	aliceMsg, err := s.PostMessage(alice, "alice original", "c1")
	if err != nil {
		t.Fatal(err)
	}
	botMsg, err := s.PostMessage(bot, "bot original", "c2")
	if err != nil {
		t.Fatal(err)
	}
	invalidBodies := []string{"", "   ", strings.Repeat("x", maxBodyBytes+1)}
	for _, body := range invalidBodies {
		if _, err := s.EditMessage(bob, aliceMsg.ID, body); errCode(t, err) != model.CodeForbidden {
			t.Fatalf("non-author invalid body %q err = %v, want forbidden", body, err)
		}
		if _, err := s.EditMessage(alice, botMsg.ID, body); errCode(t, err) != model.CodeForbidden {
			t.Fatalf("claimed owner invalid body %q err = %v, want forbidden", body, err)
		}
		if _, err := s.EditMessage(alice, "m_unknown", body); errCode(t, err) != model.CodeNotFound {
			t.Fatalf("unknown invalid body %q err = %v, want not_found", body, err)
		}
	}
	if _, err := s.DeleteMessage(alice, aliceMsg.ID); err != nil {
		t.Fatalf("DeleteMessage: %v", err)
	}
	for _, body := range invalidBodies {
		if _, err := s.EditMessage(alice, aliceMsg.ID, body); errCode(t, err) != model.CodeMessageDeleted {
			t.Fatalf("deleted invalid body %q err = %v, want message_deleted", body, err)
		}
	}
	ownMsg, err := s.PostMessage(alice, "own second", "c3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EditMessage(alice, ownMsg.ID, "   "); errCode(t, err) != model.CodeBadRequest {
		t.Fatalf("author own invalid body err = %v, want bad_request", err)
	}
	_ = botMsg
}

func TestConcurrentListWaitAndEditDeleteReplySnapshots(t *testing.T) {
	s, _ := testService(t, nil)
	people := joinHumans(t, s, "alice", "bob")
	alice, bob := people[0], people[1]
	parents := make([]Message, 0, 2)
	for i := 0; i < 2; i++ {
		parent, err := s.PostFileMessage(alice, fmt.Sprintf("parent %d", i), fmt.Sprintf("p%d", i), "", fmt.Sprintf("f%d.txt", i), []byte("file bytes"))
		if err != nil {
			t.Fatalf("PostFileMessage %d: %v", i, err)
		}
		parents = append(parents, parent)
		if _, err := s.PostMessageReply(bob, fmt.Sprintf("reply %d", i), fmt.Sprintf("r%d", i), parent.ID); err != nil {
			t.Fatalf("PostMessageReply %d: %v", i, err)
		}
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	readMessages := func(msgs []Message) {
		for _, m := range msgs {
			_ = m.Body
			if m.ReplyTo != nil {
				_ = m.ReplyTo.Body
				_ = m.ReplyTo.Deleted
				if m.ReplyTo.Attachment != nil {
					_ = m.ReplyTo.Attachment.Name
					_ = m.ReplyTo.Attachment.ID
				}
			}
		}
	}
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				msgs, err := s.ListMessages(ListFilter{Limit: 100})
				if err != nil {
					return
				}
				readMessages(msgs)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		zero := int64(0)
		for {
			select {
			case <-done:
				return
			default:
			}
			msgs, err := s.Wait(alice, time.Second, &zero)
			if err != nil {
				return
			}
			readMessages(msgs)
		}
	}()
	for i, parent := range parents {
		for j := 0; j < 120; j++ {
			if _, err := s.EditMessage(alice, parent.ID, fmt.Sprintf("edited %d %d", i, j)); err != nil {
				t.Fatalf("EditMessage %d/%d: %v", i, j, err)
			}
		}
		if _, err := s.DeleteMessage(alice, parent.ID); err != nil {
			t.Fatalf("DeleteMessage %d: %v", i, err)
		}
	}
	close(done)
	wg.Wait()
}

func TestStateLoadRejectsInvalidEditDeleteFields(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	edited := now.Add(time.Minute)
	deleted := now.Add(2 * time.Minute)
	cases := []struct {
		name string
		mut  func(*Message)
	}{
		{"deleted with body", func(m *Message) {
			m.DeletedAt = &deleted
			m.Body = "stale body"
		}},
		{"deleted with attachment", func(m *Message) {
			m.DeletedAt = &deleted
			m.Body = ""
			m.Attachment = &Attachment{ID: "f_ok", Name: "x.txt", Size: 5, MIME: "text/plain"}
		}},
		{"edited before created", func(m *Message) {
			m.CreatedAt = now
			m.EditedAt = &now
			earlier := now.Add(-time.Second)
			m.EditedAt = &earlier
		}},
		{"deleted before created", func(m *Message) {
			m.CreatedAt = now
			m.Body = ""
			earlier := now.Add(-time.Second)
			m.DeletedAt = &earlier
		}},
		{"deleted reply snapshot with body", func(m *Message) {
			m.ReplyTo = &ReplyRef{ID: "m_parent", From: "alice", FromKind: "human", Body: "stale", Deleted: true}
		}},
		{"deleted reply snapshot with attachment", func(m *Message) {
			m.ReplyTo = &ReplyRef{
				ID: "m_parent", From: "alice", FromKind: "human", Deleted: true,
				Attachment: &Attachment{ID: "f_ok", Name: "x.txt", Size: 5, MIME: "text/plain"},
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			st := validPersistedState("room_test0001")
			st.Seq = 1
			m := validLoadedMessage(1)
			m.CreatedAt = now
			tc.mut(&m)
			st.History = []Message{m}
			writePersistedState(t, path, st)
			if _, err := New(stateConfig(newFakeClock(), path)); err == nil {
				t.Fatalf("New accepted state with %s", tc.name)
			}
		})
	}
	// A valid tombstone and edit load cleanly.
	path := filepath.Join(t.TempDir(), "state.json")
	st := validPersistedState("room_test0001")
	st.Seq = 2
	editedMsg := validLoadedMessage(1)
	editedMsg.CreatedAt = now
	editedMsg.EditedAt = &edited
	tomb := validLoadedMessage(2)
	tomb.CreatedAt = now
	tomb.Body = ""
	tomb.DeletedAt = &deleted
	st.History = []Message{editedMsg, tomb}
	writePersistedState(t, path, st)
	s, err := New(stateConfig(newFakeClock(), path))
	if err != nil {
		t.Fatalf("valid edit/delete state rejected: %v", err)
	}
	defer s.Close()
}

func TestDeletedAttachmentBlobUnreadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	cfg := stateConfig(newFakeClock(), path)
	cfg.OnPersistenceError = func(error) {}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	human, err := firstHuman(s, "alice")
	if err != nil {
		t.Fatal(err)
	}
	msg, err := s.PostFileMessage(human, "attachment body", "c1", "", "secret.txt", []byte("secret bytes"))
	if err != nil {
		t.Fatal(err)
	}
	attID := msg.Attachment.ID
	blob := s.blobPath(attID)
	orig := writeStateFileFunc
	defer func() { writeStateFileFunc = orig }()
	writeStateFileFunc = func(string, persistedState) error { return os.ErrPermission }

	if _, err := s.DeleteMessage(human, msg.ID); err != nil {
		t.Fatalf("DeleteMessage: %v", err)
	}
	if _, _, err := s.OpenAttachment(human, attID); errCode(t, err) != model.CodeNotFound {
		t.Fatalf("OpenAttachment after delete err = %v, want not_found", err)
	}
	if _, err := os.Stat(blob); err != nil {
		t.Fatalf("blob removed before state commit succeeded: %v", err)
	}
	if s.PersistenceError() == nil {
		t.Fatal("delete failure was not reported as persistence error")
	}

	writeStateFileFunc = orig
	if _, err := s.PostMessage(human, "triggers flush", "c2"); err != nil {
		t.Fatalf("PostMessage: %v", err)
	}
	if _, err := os.Stat(blob); !os.IsNotExist(err) {
		t.Fatalf("blob still exists after later successful flush: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), attID) || strings.Contains(string(raw), "attachment body") {
		t.Fatalf("state file leaked deleted content after flush: %s", raw)
	}
}

func TestDeletedMessageRoundTripHasNoBodyOrBlob(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	clock := newFakeClock()
	s, err := New(stateConfig(clock, path))
	if err != nil {
		t.Fatal(err)
	}
	human, err := firstHuman(s, "alice")
	if err != nil {
		t.Fatal(err)
	}
	msg, err := s.PostFileMessage(human, "top secret deleted body", "c1", "", "secret.dat", []byte("secret bytes"))
	if err != nil {
		t.Fatal(err)
	}
	attID := msg.Attachment.ID
	if _, err := s.DeleteMessage(human, msg.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.CloseWithError(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "top secret deleted body") {
		t.Fatalf("state leaked deleted body: %s", raw)
	}
	if strings.Contains(string(raw), attID) {
		t.Fatalf("state leaked deleted attachment id %q: %s", attID, raw)
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.History) != 1 || st.History[0].ID != msg.ID || st.History[0].DeletedAt == nil ||
		st.History[0].Body != "" || st.History[0].Attachment != nil {
		t.Fatalf("persisted tombstone = %+v", st.History)
	}
	s2, err := New(stateConfig(clock, path))
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	defer s2.Close()
	hist, err := s2.ListMessages(ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 1 || hist[0].Body != "" || hist[0].Attachment != nil || hist[0].DeletedAt == nil {
		t.Fatalf("reloaded tombstone = %+v", hist)
	}
}

func TestQuotaReleasedAfterDelete(t *testing.T) {
	s, m := newFileTestService(t, func(c *Config) {
		c.MaxRoomFileBytes = MaxFileBytes
	})
	data := make([]byte, MaxFileBytes)
	first, err := s.PostFileMessage(m, "full quota", "q1", "", "first.bin", data)
	if err != nil {
		t.Fatalf("first upload: %v", err)
	}
	if _, err := s.PostFileMessage(m, "over quota", "q2", "", "second.bin", data); errCode(t, err) != model.CodePayloadTooLarge {
		t.Fatalf("second upload before delete err = %v, want payload_too_large", err)
	}
	if _, err := s.DeleteMessage(m, first.ID); err != nil {
		t.Fatalf("delete first: %v", err)
	}
	second, err := s.PostFileMessage(m, "after delete", "q3", "", "second.bin", data)
	if err != nil {
		t.Fatalf("upload after delete should succeed: %v", err)
	}
	if second.Attachment == nil || second.Attachment.Size != int64(len(data)) {
		t.Fatalf("second attachment = %+v", second.Attachment)
	}
}

func TestPostReplyToDeletedRejected(t *testing.T) {
	s, _ := testService(t, nil)
	people := joinHumans(t, s, "alice", "bob")
	alice, bob := people[0], people[1]
	root, err := s.PostMessage(alice, "root", "c1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteMessage(alice, root.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostMessageReply(bob, "reply to dead", "c2", root.ID); errCode(t, err) != model.CodeNotFound {
		t.Fatalf("reply to deleted err = %v, want not_found", err)
	}
	if _, err := s.PostFileMessage(bob, "file reply to dead", "c3", root.ID, "x.txt", []byte("data")); errCode(t, err) != model.CodeNotFound {
		t.Fatalf("file reply to deleted err = %v, want not_found", err)
	}
	hist, err := s.ListMessages(ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 1 || hist[0].ID != root.ID {
		t.Fatalf("history after rejected replies = %+v", hist)
	}
}
