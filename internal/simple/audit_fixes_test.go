package simple

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"atrium/internal/model"
)

func TestSubscribeRacingKickDoesNotLeakLiveStream(t *testing.T) {
	s, clock := testService(t, nil)
	a := joinAgents(t, s, "bot")[0]

	var once sync.Once
	s.now = func() time.Time {
		once.Do(func() {
			// Simulate a Kick's hub eviction running while Subscribe is in its
			// critical section, before Subscribe returns.
			s.hub.closeMember(a.ID)
		})
		return clock.t
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.Subscribe(ctx, a)
	s.now = clock.Now
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	closed := false
	deadline := time.NewTimer(100 * time.Millisecond)
	defer deadline.Stop()
	for !closed {
		select {
		case _, open := <-ch:
			if !open {
				closed = true
			}
		case <-deadline.C:
			t.Fatal("subscription remained open after Kick-style close during Subscribe")
		}
	}
}

func TestSubscribeDoesNotMissConcurrentPublish(t *testing.T) {
	s, clock := testService(t, nil)
	a := joinAgents(t, s, "bot")[0]

	var once sync.Once
	s.now = func() time.Time {
		once.Do(func() {
			// Publish after Subscribe captured its start order but before it
			// returns; the subscriber must be registered to receive this.
			s.publishLocked(Event{Type: EventNotice, Notice: "during subscribe"})
			time.Sleep(5 * time.Millisecond)
		})
		return clock.t
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.Subscribe(ctx, a)
	s.now = clock.Now
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	deadline := time.NewTimer(100 * time.Millisecond)
	defer deadline.Stop()
	for {
		select {
		case ev, open := <-ch:
			if !open {
				t.Fatal("subscriber channel closed unexpectedly")
			}
			if ev.Type == EventNotice && ev.Notice == "during subscribe" {
				return
			}
		case <-deadline.C:
			t.Fatal("missed event published during Subscribe")
		}
	}
}

func TestWaitSkipsPreJoinHistory(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	before, err := s.PostMessage(h, "before join", "")
	if err != nil {
		t.Fatal(err)
	}
	a := joinAgents(t, s, "bot")[0]
	after, err := s.PostMessage(h, "after join", "")
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := s.Wait(a, 50*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Seq != after.Seq || msgs[0].Seq == before.Seq {
		t.Fatalf("wait after join = %+v, want only seq %d", msgs, after.Seq)
	}
}

func TestWaitSkipsAgentOwnMessages(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	if _, err := s.PostMessage(a, "own message", "own-1"); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.Wait(a, 20*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Fatalf("agent wait returned own messages: %+v", msgs)
	}
	other, err := s.PostMessage(h, "from human", "")
	if err != nil {
		t.Fatal(err)
	}
	msgs, err = s.Wait(a, time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Seq != other.Seq {
		t.Fatalf("agent wait after own message = %+v, want only seq %d", msgs, other.Seq)
	}
}

func TestWaitHumanReceivesOwnMessage(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	own, err := s.PostMessage(h, "human own", "")
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := s.Wait(h, 50*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Seq != own.Seq {
		t.Fatalf("human wait own = %+v, want seq %d", msgs, own.Seq)
	}
}

func TestWaitSharesDeliveryCursorWithWS(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	m1, err := s.PostMessage(h, "one", "")
	if err != nil {
		t.Fatal(err)
	}
	m2, err := s.PostMessage(h, "two", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostMessage(h, "three", ""); err != nil {
		t.Fatal(err)
	}
	// Simulate WS/SSE delivering seq 1..2.
	s.MarkDelivered(a.ID, m2.Seq)
	msgs, err := s.Wait(a, 20*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Seq != 3 {
		t.Fatalf("wait after WS delivery = %+v, want only seq 3", msgs)
	}

	// Reverse direction: Wait advances the same cursor WS backlog uses.
	b := joinAgents(t, s, "bot2")[0]
	m4, err := s.PostMessage(h, "four", "")
	if err != nil {
		t.Fatal(err)
	}
	msgs, err = s.Wait(b, 20*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Seq != m4.Seq {
		t.Fatalf("wait for new member = %+v, want only seq %d", msgs, m4.Seq)
	}
	if pending := s.PendingMessages(b.ID); len(pending) != 0 {
		t.Fatalf("WS pending after Wait delivery = %+v, want empty", pending)
	}
	_ = m1
}

func TestWaitContextCancelDoesNotConsume(t *testing.T) {
	s, clock := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]

	entered := make(chan struct{})
	var once sync.Once
	s.now = func() time.Time {
		once.Do(func() { close(entered) })
		return clock.t
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := s.WaitContext(ctx, a, 5*time.Second, nil)
		errCh <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("WaitContext did not start")
	}
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("WaitContext error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitContext did not return on cancel")
	}
	s.now = clock.Now

	msg, err := s.PostMessage(h, "after cancel", "")
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := s.Wait(a, 100*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Seq != msg.Seq {
		t.Fatalf("wait after canceled wait = %+v, want seq %d", msgs, msg.Seq)
	}
}

func TestWaitSinceOverrideReplaysAllHistory(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	humanMsg, err := s.PostMessage(h, "from human", "")
	if err != nil {
		t.Fatal(err)
	}
	ownMsg, err := s.PostMessage(a, "from agent", "")
	if err != nil {
		t.Fatal(err)
	}
	zero := int64(0)
	msgs, err := s.Wait(a, 50*time.Millisecond, &zero)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Seq != humanMsg.Seq || msgs[1].Seq != ownMsg.Seq {
		t.Fatalf("since override replay = %+v, want both messages", msgs)
	}
	if pending := s.PendingMessages(a.ID); len(pending) == 0 {
		t.Fatal("since override must not advance delivery cursor")
	}
}

func TestIdempotencyEvictedWithHistory(t *testing.T) {
	s, _ := testService(t, func(c *Config) { c.MaxHistory = 2 })
	h := joinHumans(t, s, "alice")[0]
	m1, err := s.PostMessage(h, "one", "c1")
	if err != nil {
		t.Fatal(err)
	}
	m2, err := s.PostMessage(h, "two", "c2")
	if err != nil {
		t.Fatal(err)
	}
	dup, err := s.PostMessage(h, "changed", "c1")
	if err != nil || dup.ID != m1.ID {
		t.Fatalf("in-window duplicate = %+v err=%v, want %s", dup, err, m1.ID)
	}
	if _, err := s.PostMessage(h, "three", "c3"); err != nil {
		t.Fatal(err)
	}
	dup2, err := s.PostMessage(h, "changed too", "c2")
	if err != nil || dup2.ID != m2.ID {
		t.Fatalf("c2 should still be cached: %+v err=%v", dup2, err)
	}
	// c1's message was evicted from history, so its idempotency entry is gone.
	retry, err := s.PostMessage(h, "one again", "c1")
	if err != nil {
		t.Fatal(err)
	}
	if retry.ID == m1.ID || retry.Seq == m1.Seq {
		t.Fatalf("evicted client_id returned stale message: %+v", retry)
	}
	s.mu.Lock()
	entries := len(s.idempotency[h.ID])
	s.mu.Unlock()
	if entries > s.maxHistory {
		t.Fatalf("idempotency entries = %d, want <= maxHistory %d", entries, s.maxHistory)
	}
}

func TestOfflineMemberCleanupTTLRevokesTokenAndFreesName(t *testing.T) {
	s, clock := testService(t, nil)
	token, aged, err := s.JoinAgent(agentLinkToken, "stale-bot")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostMessage(aged, "aged msg", "aged-c1"); err != nil {
		t.Fatal(err)
	}
	clock.Advance(25 * time.Hour)

	freshToken, fresh, err := s.JoinHuman(humanLinkToken, "fresh")
	if err != nil {
		t.Fatal(err)
	}
	_ = freshToken
	if _, err := s.AuthorizeAgent(token); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("aged token should be revoked, got %v", err)
	}
	members, err := s.Members(fresh)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if m.ID == aged.ID {
			t.Fatalf("aged member still listed: %+v", members)
		}
	}
	if _, _, err := s.JoinAgent(agentLinkToken, "stale-bot"); err != nil {
		t.Fatalf("freed name should be reusable: %v", err)
	}
	s.mu.Lock()
	_, idemStill := s.idempotency[aged.ID]
	s.mu.Unlock()
	if idemStill {
		t.Fatal("evicted member idempotency entries should be cleaned up")
	}
	if _, err := s.Wait(aged, 10*time.Millisecond, nil); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("aged member wait after cleanup = %v, want invalid token", err)
	}
}

func TestOfflineMemberCapEvictsOldestOffline(t *testing.T) {
	s, clock := testService(t, nil)
	firstID := ""
	lastID := ""
	const created = 300
	for i := 0; i < created; i++ {
		_, m, err := s.JoinAgent(agentLinkToken, "cap-"+itoa3(i))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			firstID = m.ID
		}
		lastID = m.ID
		clock.Advance(time.Second)
	}
	clock.Advance(61 * time.Second)
	freshToken, fresh, err := s.JoinHuman(humanLinkToken, "fresh")
	if err != nil {
		t.Fatal(err)
	}
	_ = freshToken
	_ = fresh
	s.mu.Lock()
	n := len(s.members)
	_, firstStill := s.members[firstID]
	_, lastStill := s.members[lastID]
	s.mu.Unlock()
	if n != maxOfflineMembers+1 {
		t.Fatalf("member table = %d after offline cleanup, want %d", n, maxOfflineMembers+1)
	}
	if firstStill {
		t.Fatal("oldest offline member should have been evicted")
	}
	if !lastStill {
		t.Fatal("newest offline member should be retained before TTL expiry")
	}
}

func TestSubscribedMemberNotEvictedByOfflineCleanup(t *testing.T) {
	s, clock := testService(t, nil)
	token, a, err := s.JoinAgent(agentLinkToken, "live-bot")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.Subscribe(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(25 * time.Hour)
	freshToken, fresh, err := s.JoinHuman(humanLinkToken, "fresh")
	if err != nil {
		t.Fatal(err)
	}
	_ = freshToken
	if _, err := s.AuthorizeAgent(token); err != nil {
		t.Fatalf("subscribed member should survive cleanup: %v", err)
	}
	members, err := s.Members(fresh)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range members {
		if m.ID == a.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("subscribed member missing from Members: %+v", members)
	}
	_ = ch
}

func itoa3(n int) string {
	var b [3]byte
	for i := 2; i >= 0; i-- {
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[:])
}

func TestConcurrentSubscribeKickAndLeave(t *testing.T) {
	cases := []struct {
		name string
		run  func(*Service, Member, Member) error
	}{
		{name: "kick", run: func(s *Service, actor, target Member) error {
			_, err := s.Kick(actor, target.ID)
			return err
		}},
		{name: "leave", run: func(s *Service, _, target Member) error {
			return s.Leave(target)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := testService(t, nil)
			actor := joinHumans(t, s, "alice")[0]
			const trials = 200
			for i := 0; i < trials; i++ {
				a := joinAgents(t, s, "bot")[0]
				start := make(chan struct{})
				var ch <-chan Event
				var subErr error
				var mutErr error
				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					<-start
					ch, subErr = s.Subscribe(context.Background(), a)
				}()
				go func() {
					defer wg.Done()
					<-start
					mutErr = tc.run(s, actor, a)
				}()
				close(start)
				wg.Wait()
				if mutErr != nil {
					t.Fatalf("trial %d: %s: %v", i, tc.name, mutErr)
				}
				if subErr != nil {
					continue // %s won before Subscribe checked membership.
				}
				closed := false
				deadline := time.NewTimer(50 * time.Millisecond)
				for !closed {
					select {
					case _, open := <-ch:
						if !open {
							closed = true
						}
					case <-deadline.C:
						deadline.Stop()
						t.Fatalf("trial %d: subscription remained open after concurrent %s", i, tc.name)
					}
				}
				deadline.Stop()
			}
		})
	}
}
