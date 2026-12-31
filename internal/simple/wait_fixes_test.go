package simple

import (
	"context"
	"errors"
	"testing"
	"time"

	"atrium/internal/model"
)

func TestWaitContextDoesNotAdvanceCursorUntilCommitted(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	msg, err := s.PostMessage(h, "pending", "")
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.WaitContext(context.Background(), a, 100*time.Millisecond, nil)
	if err != nil {
		t.Fatalf("WaitContext: %v", err)
	}
	if len(res.Messages) != 1 || res.Messages[0].ID != msg.ID || res.HighestSeq < msg.Seq {
		t.Fatalf("WaitContext result = %+v, want message %s and highest seq >= %d", res, msg.ID, msg.Seq)
	}
	// No commit yet: the same message must still be pending for the next caller.
	if pending := s.PendingMessages(a.ID); len(pending) != 1 || pending[0].ID != msg.ID {
		t.Fatalf("PendingMessages before commit = %+v, want pending message", pending)
	}
	res2, err := s.WaitContext(context.Background(), a, 30*time.Millisecond, nil)
	if err != nil {
		t.Fatalf("second WaitContext: %v", err)
	}
	if len(res2.Messages) != 1 || res2.Messages[0].ID != msg.ID {
		t.Fatalf("message was consumed before commit: %+v", res2.Messages)
	}

	s.MarkDelivered(a.ID, res2.HighestSeq)
	res3, err := s.WaitContext(context.Background(), a, 30*time.Millisecond, nil)
	if err != nil {
		t.Fatalf("third WaitContext: %v", err)
	}
	if len(res3.Messages) != 0 {
		t.Fatalf("message still delivered after commit: %+v", res3.Messages)
	}
}

func TestWaitContextReportsHighestSeqForOwnAgentMessage(t *testing.T) {
	s, _ := testService(t, nil)
	a := joinAgents(t, s, "bot")[0]
	own, err := s.PostMessage(a, "own", "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.WaitContext(context.Background(), a, 30*time.Millisecond, nil)
	if err != nil {
		t.Fatalf("WaitContext: %v", err)
	}
	if len(res.Messages) != 0 {
		t.Fatalf("agent own message returned: %+v", res.Messages)
	}
	if res.HighestSeq != own.Seq {
		t.Fatalf("HighestSeq = %d, want %d so caller can advance past own message", res.HighestSeq, own.Seq)
	}
}

func TestWaitContextPerMemberConcurrentCap(t *testing.T) {
	s, _ := testService(t, nil)
	a := joinAgents(t, s, "bot")[0]

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	firstDone := make(chan error, 1)
	go func() {
		_, err := s.WaitContext(ctx, a, 5*time.Second, nil)
		firstDone <- err
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		n := s.activeWaits[a.ID]
		s.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first wait did not become active")
		}
		time.Sleep(time.Millisecond)
	}

	_, err := s.WaitContext(context.Background(), a, 30*time.Millisecond, nil)
	var me *model.Error
	if !errors.As(err, &me) || me.Code != model.CodeRateLimited || me.RetryAfter <= 0 {
		t.Fatalf("second concurrent wait error = %v, want rate_limited with Retry-After", err)
	}

	cancel()
	select {
	case err := <-firstDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("first wait error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first wait did not return on cancel")
	}
	// Cap must be released after the first waiter exits.
	if _, err := s.WaitContext(context.Background(), a, 20*time.Millisecond, nil); err != nil {
		t.Fatalf("wait after release: %v", err)
	}
}
