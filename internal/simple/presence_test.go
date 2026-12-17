package simple

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"atrium/internal/model"
)

func waitEvent(t *testing.T, ch <-chan Event, d time.Duration) Event {
	t.Helper()
	select {
	case ev, open := <-ch:
		if !open {
			t.Fatal("event channel closed")
		}
		return ev
	case <-time.After(d):
		t.Fatal("timed out waiting for event")
		return Event{}
	}
}

func expectNoEvent(t *testing.T, ch <-chan Event, d time.Duration) {
	t.Helper()
	select {
	case ev, open := <-ch:
		if !open {
			t.Fatal("event channel closed")
		}
		t.Fatalf("unexpected event: %+v", ev)
	case <-time.After(d):
	}
}

func TestHeartbeatTransition(t *testing.T) {
	s, clock := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	ch, err := s.Subscribe(context.Background(), h)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	// Still inside the online window: returns online, does not publish.
	clock.Advance(30 * time.Second)
	got, err := s.Heartbeat(h)
	if err != nil {
		t.Fatalf("Heartbeat online: %v", err)
	}
	if !got.Online || got.LastSeenAt == nil || !got.LastSeenAt.Equal(clock.t) {
		t.Fatalf("online heartbeat view: %+v", got)
	}
	expectNoEvent(t, ch, 50*time.Millisecond)

	// Previously offline: touches lastSeen and publishes updated member.
	clock.Advance(61 * time.Second)
	got, err = s.Heartbeat(h)
	if err != nil {
		t.Fatalf("Heartbeat offline: %v", err)
	}
	if !got.Online || got.LastSeenAt == nil || !got.LastSeenAt.Equal(clock.t) {
		t.Fatalf("offline heartbeat view: %+v", got)
	}
	ev := waitEvent(t, ch, time.Second)
	if ev.Type != EventMember || ev.Member == nil || ev.Member.ID != h.ID || !ev.Member.Online {
		t.Fatalf("offline heartbeat event: %+v", ev)
	}
	if ev.Member.LastSeenAt == nil || !ev.Member.LastSeenAt.Equal(clock.t) {
		t.Fatalf("event last_seen_at: %+v", ev.Member)
	}

	// Already back online: no duplicate member event.
	clock.Advance(time.Second)
	if _, err := s.Heartbeat(h); err != nil {
		t.Fatalf("Heartbeat again: %v", err)
	}
	expectNoEvent(t, ch, 50*time.Millisecond)
}

func TestHeartbeatErrors(t *testing.T) {
	s, _ := testService(t, nil)
	if _, err := s.Heartbeat(Member{ID: "hum_missing"}); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("unknown member: %v", err)
	}
	h := joinHumans(t, s, "alice")[0]
	s.Close()
	if _, err := s.Heartbeat(h); errCode(t, err) != model.CodeConflict {
		t.Fatalf("closed room: %v", err)
	}
}

func TestTypingPublishesText(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	ch, err := s.Subscribe(context.Background(), h)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if err := s.Typing(h, "  waiting for approval  "); err != nil {
		t.Fatalf("Typing: %v", err)
	}
	ev := waitEvent(t, ch, time.Second)
	if ev.Type != EventTyping || ev.Text != "waiting for approval" || ev.Notice != "" {
		t.Fatalf("typing event: %+v", ev)
	}
	if ev.Member == nil || ev.Member.ID != h.ID {
		t.Fatalf("typing member: %+v", ev.Member)
	}

	// Empty (or whitespace-only) clears the indicator and is allowed.
	if err := s.Typing(h, "   "); err != nil {
		t.Fatalf("Typing empty: %v", err)
	}
	ev = waitEvent(t, ch, time.Second)
	if ev.Type != EventTyping || ev.Text != "" {
		t.Fatalf("empty typing event: %+v", ev)
	}
}

func TestTypingLimitAndErrors(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	ch, err := s.Subscribe(context.Background(), h)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if err := s.Typing(h, strings.Repeat("é", 80)); err != nil {
		t.Fatalf("80 runes should pass: %v", err)
	}
	ev := waitEvent(t, ch, time.Second)
	if utf8.RuneCountInString(ev.Text) != 80 {
		t.Fatalf("typing text runes = %d, want 80", utf8.RuneCountInString(ev.Text))
	}
	if err := s.Typing(h, strings.Repeat("x", 81)); errCode(t, err) != model.CodeBadRequest {
		t.Fatalf("81 runes: %v", err)
	}
	expectNoEvent(t, ch, 50*time.Millisecond)

	if err := s.Typing(Member{ID: "hum_missing"}, "hi"); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("unknown member: %v", err)
	}
	s.Close()
	if err := s.Typing(h, "hi"); errCode(t, err) != model.CodeConflict {
		t.Fatalf("closed room: %v", err)
	}
}

func TestAckClampMonotonicAndEvent(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	for i := 0; i < 3; i++ {
		if _, err := s.PostMessage(a, "msg", ""); err != nil {
			t.Fatalf("PostMessage: %v", err)
		}
	}
	ch, err := s.Subscribe(context.Background(), h)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	got, err := s.Ack(h, 2)
	if err != nil {
		t.Fatalf("Ack 2: %v", err)
	}
	if got.LastReadSeq != 2 {
		t.Fatalf("last_read_seq = %d, want 2", got.LastReadSeq)
	}
	ev := waitEvent(t, ch, time.Second)
	if ev.Type != EventAck || ev.Member == nil || ev.Member.ID != h.ID || ev.Member.LastReadSeq != 2 {
		t.Fatalf("ack event: %+v", ev)
	}

	// Lower seq is ignored (monotonic) and publishes nothing.
	got, err = s.Ack(h, 1)
	if err != nil {
		t.Fatalf("Ack 1: %v", err)
	}
	if got.LastReadSeq != 2 {
		t.Fatalf("monotonic last_read_seq = %d, want 2", got.LastReadSeq)
	}
	expectNoEvent(t, ch, 50*time.Millisecond)

	// Higher than room seq is clamped to s.seq.
	got, err = s.Ack(h, 99)
	if err != nil {
		t.Fatalf("Ack 99: %v", err)
	}
	if got.LastReadSeq != 3 {
		t.Fatalf("clamped last_read_seq = %d, want 3", got.LastReadSeq)
	}
	ev = waitEvent(t, ch, time.Second)
	if ev.Type != EventAck || ev.Member == nil || ev.Member.LastReadSeq != 3 {
		t.Fatalf("clamped ack event: %+v", ev)
	}
}

func TestAckErrors(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	if _, err := s.Ack(h, -1); errCode(t, err) != model.CodeBadRequest {
		t.Fatalf("negative seq: %v", err)
	}
	if _, err := s.Ack(Member{ID: "hum_missing"}, 1); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("unknown member: %v", err)
	}
	s.Close()
	if _, err := s.Ack(h, 1); errCode(t, err) != model.CodeConflict {
		t.Fatalf("closed room: %v", err)
	}
}

func TestNameTakenSuggestions(t *testing.T) {
	s, _ := testService(t, nil)
	joinHumans(t, s, "bob")

	_, _, err := s.JoinHuman(humanLinkToken, "bob")
	var me *model.Error
	if !errors.As(err, &me) || me.Code != model.CodeNameTaken {
		t.Fatalf("want name_taken, got %v", err)
	}
	want := []string{"bob-2", "bob-3", "bob-4"}
	if strings.Join(me.Suggestions, ",") != strings.Join(want, ",") {
		t.Fatalf("suggestions = %v, want %v", me.Suggestions, want)
	}

	// Agent join uses the same path.
	_, _, err = s.JoinAgent(agentLinkToken, "bob")
	if !errors.As(err, &me) || me.Code != model.CodeNameTaken {
		t.Fatalf("agent want name_taken, got %v", err)
	}
	if strings.Join(me.Suggestions, ",") != strings.Join(want, ",") {
		t.Fatalf("agent suggestions = %v, want %v", me.Suggestions, want)
	}
}

func TestNameSuggestionsSkipTakenCaseInsensitive(t *testing.T) {
	s, _ := testService(t, nil)
	joinHumans(t, s, "Bob", "Bob-2")
	_, _, err := s.JoinHuman(humanLinkToken, "bob")
	var me *model.Error
	if !errors.As(err, &me) || me.Code != model.CodeNameTaken {
		t.Fatalf("want name_taken, got %v", err)
	}
	want := []string{"bob-3", "bob-4", "bob-5"}
	if strings.Join(me.Suggestions, ",") != strings.Join(want, ",") {
		t.Fatalf("suggestions = %v, want %v", me.Suggestions, want)
	}
}

func TestNameSuggestionsTruncateToMaxRunes(t *testing.T) {
	s, _ := testService(t, nil)
	base := strings.Repeat("é", maxNameRunes)
	joinHumans(t, s, base)
	_, _, err := s.JoinHuman(humanLinkToken, base)
	var me *model.Error
	if !errors.As(err, &me) || me.Code != model.CodeNameTaken {
		t.Fatalf("want name_taken, got %v", err)
	}
	if len(me.Suggestions) != 3 {
		t.Fatalf("suggestions = %v, want 3", me.Suggestions)
	}
	for i, sug := range me.Suggestions {
		if utf8.RuneCountInString(sug) > maxNameRunes {
			t.Fatalf("suggestion %q has %d runes, max %d", sug, utf8.RuneCountInString(sug), maxNameRunes)
		}
		wantSuffix := "-" + string(rune('2'+i))
		if !strings.HasSuffix(sug, wantSuffix) {
			t.Fatalf("suggestion %q missing suffix %q", sug, wantSuffix)
		}
		if utf8.RuneCountInString(sug) != maxNameRunes {
			t.Fatalf("suggestion %q has %d runes, want %d", sug, utf8.RuneCountInString(sug), maxNameRunes)
		}
	}
	// First suggestion is actually usable.
	if _, _, err := s.JoinHuman(humanLinkToken, me.Suggestions[0]); err != nil {
		t.Fatalf("joining suggestion %q: %v", me.Suggestions[0], err)
	}
}
