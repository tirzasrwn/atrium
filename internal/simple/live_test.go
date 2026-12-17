package simple

import (
	"context"
	"sync"
	"testing"
	"time"

	"atrium/internal/model"
)

// --- Wait (long-poll, cursor, override, timeout) ---

func drainEvents(ch <-chan Event, d time.Duration) []Event {
	var out []Event
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		select {
		case ev, open := <-ch:
			if !open {
				return out
			}
			out = append(out, ev)
		default:
			time.Sleep(2 * time.Millisecond)
		}
	}
	return out
}

func TestWaitTimeoutReturnsEmpty(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	msgs, err := s.Wait(h, 30*time.Millisecond, nil)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if msgs == nil {
		t.Fatal("timeout must return empty slice, not nil")
	}
	if len(msgs) != 0 {
		t.Fatalf("timeout returned messages: %+v", msgs)
	}
}

func TestWaitReturnsBacklogImmediately(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	for i := 0; i < 3; i++ {
		if _, err := s.PostMessage(a, "hello", ""); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	msgs, err := s.Wait(h, 10*time.Second, nil)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("backlog wait should return immediately")
	}
	if len(msgs) != 3 || msgs[0].Seq != 1 || msgs[2].Seq != 3 {
		t.Fatalf("backlog: %+v", msgs)
	}
}

func TestWaitCursorAdvancesOnlyOnDelivery(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	// Timeout first: cursor must stay at 0.
	msgs, err := s.Wait(h, 10*time.Millisecond, nil)
	if err != nil || len(msgs) != 0 {
		t.Fatalf("first wait: %v %+v", err, msgs)
	}
	if _, err := s.PostMessage(a, "one", ""); err != nil {
		t.Fatal(err)
	}
	msgs, err = s.Wait(h, time.Second, nil)
	if err != nil || len(msgs) != 1 || msgs[0].Seq != 1 {
		t.Fatalf("after post: %v %+v", err, msgs)
	}
	// Cursor advanced to 1: next wait sees only new messages.
	if _, err := s.PostMessage(a, "two", ""); err != nil {
		t.Fatal(err)
	}
	msgs, err = s.Wait(h, time.Second, nil)
	if err != nil || len(msgs) != 1 || msgs[0].Seq != 2 {
		t.Fatalf("cursor replay: %v %+v", err, msgs)
	}
}

func TestWaitSinceOverrideReplayOnly(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	for i := 0; i < 3; i++ {
		if _, err := s.PostMessage(a, "replay", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Wait(h, time.Second, nil); err != nil {
		t.Fatal(err)
	}
	override := int64(1)
	// Replay returns history after seq 1 without advancing the cursor.
	msgs, err := s.Wait(h, time.Second, &override)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if len(msgs) != 2 || msgs[0].Seq != 2 || msgs[1].Seq != 3 {
		t.Fatalf("replay messages: %+v", msgs)
	}
	// Cursor untouched: a plain wait has nothing new -> empty timeout.
	msgs, err = s.Wait(h, 10*time.Millisecond, nil)
	if err != nil || len(msgs) != 0 {
		t.Fatalf("cursor must be untouched by override: %v %+v", err, msgs)
	}
}

func TestWaitLongPollsForNewMessagesWithOverride(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	for i := 0; i < 3; i++ {
		if _, err := s.PostMessage(a, "backlog", ""); err != nil {
			t.Fatal(err)
		}
	}
	override := int64(3)
	done := make(chan []Message, 1)
	errCh := make(chan error, 1)
	go func() {
		msgs, err := s.Wait(h, 5*time.Second, &override)
		if err != nil {
			errCh <- err
			return
		}
		done <- msgs
	}()
	time.Sleep(30 * time.Millisecond)
	if _, err := s.PostMessage(a, "wake", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case msgs := <-done:
		if len(msgs) != 1 || msgs[0].Seq != 4 || msgs[0].Body != "wake" {
			t.Fatalf("override long poll: %+v", msgs)
		}
		// Override never advances the cursor: a plain wait replays all 4.
		all, err := s.Wait(h, time.Second, nil)
		if err != nil || len(all) != 4 || all[0].Seq != 1 {
			t.Fatalf("cursor must stay untouched by override: %v %+v", err, all)
		}
	case err := <-errCh:
		t.Fatalf("override long poll failed: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("override wait did not wake on new message")
	}
}

func TestWaitOverrideBeyondMaxTimesOutEmpty(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	override := int64(42)
	msgs, err := s.Wait(h, 20*time.Millisecond, &override)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if msgs == nil || len(msgs) != 0 {
		t.Fatalf("expected empty result after timeout, got %+v", msgs)
	}
}

func TestWaitAfterKickOrLeave(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]

	errCh := make(chan error, 1)
	go func() {
		_, err := s.Wait(a, 5*time.Second, nil)
		errCh <- err
	}()
	time.Sleep(20 * time.Millisecond)
	if _, err := s.Kick(h, a.ID); err != nil {
		t.Fatalf("Kick: %v", err)
	}
	select {
	case err := <-errCh:
		if errCode(t, err) != model.CodeInvalidToken {
			t.Fatalf("kicked waiter: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("kicked member's Wait did not return")
	}

	// Leave while waiting.
	quit := joinHumans(t, s, "quitter")[0]
	go func() {
		_, err := s.Wait(quit, 5*time.Second, nil)
		errCh <- err
	}()
	time.Sleep(20 * time.Millisecond)
	if err := s.Leave(quit); err != nil {
		t.Fatalf("Leave: %v", err)
	}
	select {
	case err := <-errCh:
		if errCode(t, err) != model.CodeInvalidToken {
			t.Fatalf("left waiter: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("left member's Wait did not return")
	}
}

// --- Members + online overlay ---

func TestMembersRequiresAuth(t *testing.T) {
	s, _ := testService(t, nil)
	if _, err := s.Members(Member{ID: "hum_nope"}); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("stale actor: %v", err)
	}
}

func TestMembersOnlineWindowAndSSEOverlay(t *testing.T) {
	s, clock := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	if _, err := s.Subscribe(context.Background(), h); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	clock.Advance(61 * time.Second)
	members, err := s.Members(a)
	if err != nil {
		t.Fatalf("Members: %v", err)
	}
	byID := map[string]Member{}
	for _, m := range members {
		byID[m.ID] = m
	}
	if !byID[h.ID].Online {
		t.Fatal("human has live SSE subscription, must be online (overlay)")
	}
	if byID[h.ID].LastSeenAt != nil && !byID[h.ID].LastSeenAt.Before(clock.t) {
		t.Fatal("human was unexpectedly touched during this window")
	}
	if !byID[a.ID].Online {
		t.Fatal("caller is active, must be online")
	}
}

func TestMembersOfflineAfterIdle(t *testing.T) {
	s, clock := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	clock.Advance(30 * time.Second)
	a := joinAgents(t, s, "bot")[0]
	clock.Advance(35 * time.Second)
	members, err := s.Members(a)
	if err != nil {
		t.Fatalf("Members: %v", err)
	}
	byID := map[string]Member{}
	for _, m := range members {
		byID[m.ID] = m
	}
	if byID[h.ID].Online {
		t.Fatal("idle human must be offline after 60s window")
	}
	if !byID[a.ID].Online {
		t.Fatal("caller (touched by this call) must be online")
	}
}

// --- Events over Subscribe ---

func TestSubscribeSeesJoinEvents(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	ch, err := s.Subscribe(context.Background(), h)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	joinHumans(t, s, "bob")
	found := drainEvents(ch, 100*time.Millisecond)
	types := map[string]bool{}
	for _, ev := range found {
		types[ev.Type] = true
		if ev.Type == EventNotice && ev.Notice != "bob joined" {
			t.Fatalf("join notice wrong: %q", ev.Notice)
		}
		if ev.Type == EventMember && ev.Member != nil && ev.Member.Name == "bob" {
			types["bob-member"] = true
		}
	}
	if !types[EventMember] || !types[EventNotice] || !types["bob-member"] {
		t.Fatalf("expected member+notice for bob, got %+v", found)
	}
}

func TestSubscribeSeesMessageEvents(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	ch, err := s.Subscribe(context.Background(), h)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	a := joinAgents(t, s, "bot")[0]
	sent, err := s.PostMessage(a, "beep", "cid-1")
	if err != nil {
		t.Fatal(err)
	}
	events := drainEvents(ch, 100*time.Millisecond)
	var got *Message
	for _, ev := range events {
		if ev.Type == EventMessage && ev.Message != nil {
			if ev.Message.ID != sent.ID {
				t.Fatalf("message event body mismatch: %+v", ev.Message)
			}
			if ev.Seq != sent.Seq {
				t.Fatalf("event seq mismatch: %d", ev.Seq)
			}
			got = ev.Message
		}
	}
	if got == nil {
		t.Fatal("no message event received")
	}
}

func TestSubscribeSlowReaderDrops(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	ch, err := s.Subscribe(context.Background(), h)
	if err != nil {
		t.Fatal(err)
	}
	a := joinAgents(t, s, "bot")[0]
	for i := 0; i < 200; i++ {
		if _, err := s.PostMessage(a, "flood", ""); err != nil {
			t.Fatal(err)
		}
	}
	// No deadlock; reader eventually sees a closed channel or events.
	time.Sleep(50 * time.Millisecond)
	_ = len(drainEvents(ch, 10*time.Millisecond))
}

func TestSubscribeAuthAndClosedRoom(t *testing.T) {
	s, _ := testService(t, nil)
	if _, err := s.Subscribe(context.Background(), Member{ID: "hum_nope"}); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("stale subscriber: %v", err)
	}
	h := joinHumans(t, s, "alice")[0]
	s.Close()
	if _, err := s.Subscribe(context.Background(), h); errCode(t, err) != model.CodeConflict {
		t.Fatalf("subscribe after close: %v", err)
	}
}

// --- Kick semantics ---

func TestKickHumanKicksAgent(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	agentCh, err := s.Subscribe(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	target, err := s.Kick(h, a.ID)
	if err != nil {
		t.Fatalf("Kick: %v", err)
	}
	if target.ID != a.ID || target.Name != "bot" {
		t.Fatalf("kick target mismatch: %+v", target)
	}
	agentEvents := drainEvents(agentCh, 100*time.Millisecond)
	sawClosed := false
	for _, ev := range agentEvents {
		if ev.Type == EventClosed {
			sawClosed = true
		}
	}
	if !sawClosed {
		t.Fatalf("agent SSE missing closed event: %+v", agentEvents)
	}
	select {
	case _, open := <-agentCh:
		if open {
			t.Fatal("agent channel must be closed after kick")
		}
	default:
		t.Fatal("agent channel should be closed promptly")
	}
}

func TestKickRevokesTokenAndMembership(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	token, a, err := s.JoinAgent(agentLinkToken, "bot")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Kick(h, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AuthorizeAgent(token); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("revoked token: %v", err)
	}
	if _, err := s.PostMessage(a, "still here?", ""); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("kicked member post: %v", err)
	}
	members, err := s.Members(h)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if m.ID == a.ID {
			t.Fatalf("kicked member still listed: %+v", members)
		}
	}
	// Name freed for reuse.
	if _, _, err := s.JoinAgent(agentLinkToken, "bot"); err != nil {
		t.Fatalf("name reuse after kick: %v", err)
	}
}

func TestKickBroadcastsNoticeAndMemberEvents(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	watcher := joinHumans(t, s, "watcher")[0]
	a := joinAgents(t, s, "bot")[0]
	ch, err := s.Subscribe(context.Background(), watcher)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Kick(h, a.ID); err != nil {
		t.Fatal(err)
	}
	events := drainEvents(ch, 100*time.Millisecond)
	var notice, member bool
	for _, ev := range events {
		switch {
		case ev.Type == EventNotice && ev.Notice == "alice kicked bot":
			notice = true
		case ev.Type == EventMember && ev.Member != nil && ev.Member.ID == a.ID:
			member = true
		}
	}
	if !notice || !member {
		t.Fatalf("kick events missing (notice=%v member=%v): %+v", notice, member, events)
	}
}

func TestKickRejections(t *testing.T) {
	s, _ := testService(t, nil)
	h1 := joinHumans(t, s, "alice")[0]
	h2 := joinHumans(t, s, "bob")[0]
	a := joinAgents(t, s, "bot")[0]
	if _, err := s.Kick(a, h1.ID); errCode(t, err) != model.CodeForbidden {
		t.Fatalf("agent kick: %v", err)
	}
	if _, err := s.Kick(h1, h2.ID); errCode(t, err) != model.CodeForbidden {
		t.Fatalf("human kicks human: %v", err)
	}
	if _, err := s.Kick(h1, h1.ID); errCode(t, err) != model.CodeForbidden {
		t.Fatalf("self kick: %v", err)
	}
	if _, err := s.Kick(h1, "agt_missing"); errCode(t, err) != model.CodeNotFound {
		t.Fatalf("unknown target: %v", err)
	}
}

// --- Leave ---

func TestLeaveRevokesTokenAndClosesOwnSSE(t *testing.T) {
	s, _ := testService(t, nil)
	agentToken, a, err := s.JoinAgent(agentLinkToken, "bot")
	if err != nil {
		t.Fatalf("JoinAgent: %v", err)
	}
	h := joinHumans(t, s, "alice")[0]
	watcherCh, err := s.Subscribe(context.Background(), h)
	if err != nil {
		t.Fatal(err)
	}
	agentCh, err := s.Subscribe(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Leave(a); err != nil {
		t.Fatalf("Leave: %v", err)
	}
	// Token revoked: agent can no longer authorize or post.
	if _, err := s.AuthorizeAgent(agentToken); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("revoked token: %v", err)
	}
	if _, err := s.PostMessage(a, "ghost", ""); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("left member post: %v", err)
	}
	waitChannelClosed(t, agentCh, "leave")
	events := drainEvents(watcherCh, 100*time.Millisecond)
	var notice, member bool
	for _, ev := range events {
		switch {
		case ev.Type == EventNotice && ev.Notice == "bot left":
			notice = true
		case ev.Type == EventMember && ev.Member != nil && ev.Member.ID == a.ID:
			member = true
		}
	}
	if !notice || !member {
		t.Fatalf("leave events missing (notice=%v member=%v): %+v", notice, member, events)
	}
	members, err := s.Members(h)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if m.ID == a.ID {
			t.Fatalf("left member still listed: %+v", members)
		}
	}
	// Name freed for reuse.
	if _, _, err := s.JoinAgent(agentLinkToken, "bot"); err != nil {
		t.Fatalf("name reuse after leave: %v", err)
	}
}

func TestLeaveUnknownMember(t *testing.T) {
	s, _ := testService(t, nil)
	if err := s.Leave(Member{ID: "hum_nope"}); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("leave unknown: %v", err)
	}
}

// --- Subscribe lifecycle ---

func TestSubscribeClosesOnKickLeaveCtxAndClose(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a1 := joinAgents(t, s, "a1")[0]
	a2 := joinAgents(t, s, "a2")[0]
	a3 := joinAgents(t, s, "a3")[0]
	ctx, cancel := context.WithCancel(context.Background())
	chKick, _ := s.Subscribe(context.Background(), a1)
	chLeave, _ := s.Subscribe(context.Background(), a2)
	chCtx, _ := s.Subscribe(ctx, a3)
	chClose, _ := s.Subscribe(context.Background(), h)

	if _, err := s.Kick(h, a1.ID); err != nil {
		t.Fatal(err)
	}
	waitChannelClosed(t, chKick, "kick")
	if err := s.Leave(a2); err != nil {
		t.Fatal(err)
	}
	waitChannelClosed(t, chLeave, "leave")
	cancel()
	waitChannelClosed(t, chCtx, "ctx-cancel")
	s.Close()
	waitChannelClosed(t, chClose, "close")
}

func waitChannelClosed(t *testing.T, ch <-chan Event, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case _, open := <-ch:
			if !open {
				return
			}
			continue
		default:
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("%s: channel never closed", what)
}

func TestWaitReturnsOnClose(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	errCh := make(chan error, 1)
	go func() {
		_, err := s.Wait(h, 5*time.Second, nil)
		errCh <- err
	}()
	time.Sleep(20 * time.Millisecond)
	s.Close()
	select {
	case err := <-errCh:
		if errCode(t, err) != model.CodeConflict {
			t.Fatalf("wait after close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Wait did not return on Close")
	}
	if _, _, err := s.JoinHuman(humanLinkToken, "newbie"); errCode(t, err) != model.CodeConflict {
		t.Fatalf("join after close: %v", err)
	}
	if _, err := s.ListMessages(ListFilter{}); errCode(t, err) != model.CodeConflict {
		t.Fatalf("list after close: %v", err)
	}
}

// --- Concurrency ---

func TestConcurrentPostWaitListSubscribe(t *testing.T) {
	s, _ := testService(t, func(c *Config) { c.MaxHistory = 50 })
	h := joinHumans(t, s, "alice")[0]
	ch, err := s.Subscribe(context.Background(), h)
	if err != nil {
		t.Fatal(err)
	}
	const workers = 8
	const perWorker = 25
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				if _, err := s.PostMessage(h, "concurrent", ""); err != nil {
					if errCode(t, err) == model.CodeConflict {
						return
					}
					t.Errorf("post: %v", err)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		// Bounded reader: never hangs the suite if a message is missed.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := s.ListMessages(ListFilter{Limit: 500}); err != nil {
				return
			}
			select {
			case _, open := <-ch:
				if !open {
					return
				}
			default:
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	wg.Wait()
	msgs, err := s.ListMessages(ListFilter{Limit: 500})
	s.Close()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	var last int64
	for _, m := range msgs {
		if seen[m.Seq] {
			t.Fatalf("duplicate seq %d", m.Seq)
		}
		seen[m.Seq] = true
		if m.Seq <= last {
			t.Fatalf("out of order seq %d after %d", m.Seq, last)
		}
		last = m.Seq
	}
}

func TestCloseWhilePosting(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 500; i++ {
			if _, err := s.PostMessage(h, "spam", ""); err != nil {
				return
			}
		}
	}()
	time.Sleep(10 * time.Millisecond)
	s.Close()
	<-done
	// Further activity must error, not panic.
	if _, err := s.PostMessage(h, "late", ""); errCode(t, err) != model.CodeConflict {
		t.Fatalf("post after close: %v", err)
	}
}

// --- claim / owner -----------------------------------------------------------

func TestClaimAgentSetsOwnerAndNotifies(t *testing.T) {
	s, _ := testService(t, nil)
	h1 := joinHumans(t, s, "alice")[0]
	h2 := joinHumans(t, s, "bob")[0]
	agentToken, agent, err := s.JoinAgent(agentLinkToken, "bot")
	if err != nil {
		t.Fatal(err)
	}
	if agent.Owner != nil {
		t.Fatalf("fresh agent owner = %+v, want nil", agent.Owner)
	}
	ch, err := s.Subscribe(context.Background(), agent)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.Claim(h1, agent.ID)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if claimed.Owner == nil || claimed.Owner.ID != h1.ID || claimed.Owner.Name != "alice" {
		t.Fatalf("claimed owner = %+v", claimed.Owner)
	}
	auth, err := s.AuthorizeAgent(agentToken)
	if err != nil {
		t.Fatal(err)
	}
	if auth.Owner == nil || auth.Owner.Name != "alice" {
		t.Fatalf("agent session owner = %+v", auth.Owner)
	}
	members, err := s.Members(h2)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range members {
		if m.ID == agent.ID {
			found = true
			if m.Owner == nil || m.Owner.Name != "alice" {
				t.Fatalf("members owner = %+v", m.Owner)
			}
		}
	}
	if !found {
		t.Fatal("agent not listed in members")
	}
	evs := drainEvents(ch, 100*time.Millisecond)
	var ownerEv, noticeEv bool
	for _, ev := range evs {
		if ev.Type == EventOwner && ev.Member != nil && ev.Member.ID == agent.ID &&
			ev.Member.Owner != nil && ev.Member.Owner.Name == "alice" {
			ownerEv = true
		}
		if ev.Type == EventNotice && ev.Notice == "alice claimed bot" {
			noticeEv = true
		}
	}
	if !ownerEv || !noticeEv {
		t.Fatalf("claim events missing owner=%v notice=%v: %+v", ownerEv, noticeEv, evs)
	}
}

func TestClaimRejectionsAndPersistenceAfterOwnerLeaves(t *testing.T) {
	s, _ := testService(t, nil)
	h1 := joinHumans(t, s, "alice")[0]
	h2 := joinHumans(t, s, "bob")[0]
	agent := joinAgents(t, s, "bot")[0]
	if _, err := s.Claim(h2, h1.ID); errCode(t, err) != model.CodeForbidden {
		t.Fatalf("claim human target: %v", err)
	}
	if _, err := s.Claim(h1, h1.ID); errCode(t, err) != model.CodeForbidden {
		t.Fatalf("claim self human: %v", err)
	}
	if _, err := s.Claim(agent, agent.ID); errCode(t, err) != model.CodeForbidden {
		t.Fatalf("agent claim: %v", err)
	}
	if _, err := s.Claim(h1, "agt_missing"); errCode(t, err) != model.CodeNotFound {
		t.Fatalf("claim unknown: %v", err)
	}
	if _, err := s.Claim(h1, agent.ID); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if _, err := s.Claim(h2, agent.ID); errCode(t, err) != model.CodeConflict {
		t.Fatalf("second claim: %v", err)
	}
	if err := s.Leave(h1); err != nil {
		t.Fatal(err)
	}
	members, err := s.Members(h2)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if m.ID == agent.ID {
			if m.Owner == nil || m.Owner.Name != "alice" {
				t.Fatalf("owner should persist after owner leaves: %+v", m.Owner)
			}
			return
		}
	}
	t.Fatal("agent missing after owner leave")
}
