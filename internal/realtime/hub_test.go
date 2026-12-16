package realtime

import (
	"context"
	"testing"
	"time"

	"atrium/internal/model"
)

func recv(t *testing.T, ch <-chan model.Event) model.Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("channel closed unexpectedly")
		}
		return ev
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
	}
	return model.Event{}
}

func expectClosed(t *testing.T, ch <-chan model.Event) {
	t.Helper()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("expected channel closed, got event")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for channel close")
	}
}

func TestHubFanout(t *testing.T) {
	h := NewHub()
	defer h.Close()

	ctx := context.Background()
	a := h.Subscribe(ctx, Subscriber{Kind: model.ActorSession, HumanID: "h1"})
	b := h.Subscribe(ctx, Subscriber{Kind: model.ActorParticipant, ParticipantID: "p1", HumanID: "h2"})

	h.Publish(model.Event{Type: "message", Seq: 1, Notice: "hello"})
	if ev := recv(t, a); ev.Type != "message" || ev.Seq != 1 || ev.Notice != "hello" {
		t.Fatalf("unexpected event: %#v", ev)
	}
	if ev := recv(t, b); ev.Type != "message" || ev.Seq != 1 {
		t.Fatalf("unexpected event: %#v", ev)
	}
}

func TestHubCloseParticipant(t *testing.T) {
	h := NewHub()
	defer h.Close()

	ctx := context.Background()
	agent := h.Subscribe(ctx, Subscriber{Kind: model.ActorParticipant, ParticipantID: "p1", HumanID: "h1"})
	ui := h.Subscribe(ctx, Subscriber{Kind: model.ActorSession, HumanID: "h1"})

	h.CloseParticipant("p1")
	expectClosed(t, agent)

	h.Publish(model.Event{Type: "room"})
	if ev := recv(t, ui); ev.Type != "room" {
		t.Fatalf("unexpected event: %#v", ev)
	}
}

func TestHubCloseHuman(t *testing.T) {
	h := NewHub()
	defer h.Close()

	ctx := context.Background()
	ui := h.Subscribe(ctx, Subscriber{Kind: model.ActorSession, HumanID: "h1"})
	other := h.Subscribe(ctx, Subscriber{Kind: model.ActorSession, HumanID: "h2"})
	agent := h.Subscribe(ctx, Subscriber{Kind: model.ActorParticipant, ParticipantID: "p1", HumanID: "h1"})

	h.CloseHuman("h1")
	expectClosed(t, ui)

	h.Publish(model.Event{Type: "room"})
	if ev := recv(t, agent); ev.Type != "room" {
		t.Fatalf("agent stream should stay open, got %#v", ev)
	}
	if ev := recv(t, other); ev.Type != "room" {
		t.Fatalf("unexpected event: %#v", ev)
	}
}

func TestHubContextCancelUnregisters(t *testing.T) {
	h := NewHub()
	defer h.Close()

	ctx, cancel := context.WithCancel(context.Background())
	ch := h.Subscribe(ctx, Subscriber{Kind: model.ActorSession, HumanID: "h1"})
	cancel()
	expectClosed(t, ch)

	// A later publish must not block or panic.
	h.Publish(model.Event{Type: "room"})
}

func TestHubOnlineQueries(t *testing.T) {
	h := NewHub()
	defer h.Close()

	if h.HasParticipant("p1") || h.HasHuman("h1") {
		t.Fatal("expected no subscribers online")
	}
	ctx := context.Background()
	_ = h.Subscribe(ctx, Subscriber{Kind: model.ActorParticipant, ParticipantID: "p1", HumanID: "h1"})
	_ = h.Subscribe(ctx, Subscriber{Kind: model.ActorSession, HumanID: "h1"})

	if !h.HasParticipant("p1") {
		t.Fatal("expected participant online")
	}
	if !h.HasHuman("h1") {
		t.Fatal("expected human online")
	}
	if h.HasParticipant("p2") {
		t.Fatal("expected p2 offline")
	}

	h2 := NewHub()
	defer h2.Close()
	_ = h2.Subscribe(ctx, Subscriber{Kind: model.ActorParticipant, ParticipantID: "p9", HumanID: "h9"})
	if h2.HasHuman("h9") {
		t.Fatal("participant stream must not mark its owner human online")
	}
	if !h2.HasParticipant("p9") {
		t.Fatal("participant stream should be online")
	}
}

func TestHubCloseClosesAllAndStops(t *testing.T) {
	h := NewHub()
	ch := h.Subscribe(context.Background(), Subscriber{Kind: model.ActorSession, HumanID: "h1"})
	h.Publish(model.Event{Type: "room"})
	recv(t, ch)

	h.Close()
	expectClosed(t, ch)
	h.Close() // idempotent

	if h.HasParticipant("p1") || h.HasHuman("h1") {
		t.Fatal("closed hub should report offline")
	}
	late := h.Subscribe(context.Background(), Subscriber{Kind: model.ActorSession, HumanID: "h1"})
	expectClosed(t, late)
	h.Publish(model.Event{Type: "room"}) // no panic
}

func TestHubSlowSubscriberDoesNotBlock(t *testing.T) {
	h := NewHub()
	defer h.Close()

	slow := h.Subscribe(context.Background(), Subscriber{Kind: model.ActorSession, HumanID: "slow"})
	fast := h.Subscribe(context.Background(), Subscriber{Kind: model.ActorSession, HumanID: "fast"})

	done := make(chan struct{})
	go func() {
		for i := 0; i < 500; i++ {
			h.Publish(model.Event{Type: "message", Seq: int64(i)})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Publish blocked on slow subscriber")
	}

	// Drain fast until the hub catches up; it must be able to receive events.
	deadline := time.After(time.Second)
	for {
		select {
		case ev, ok := <-fast:
			if !ok {
				t.Fatal("fast subscriber closed")
			}
			if ev.Type == "message" {
				goto drained
			}
		case <-deadline:
			t.Fatal("fast subscriber received nothing")
		}
	}
drained:
	// slow remains open; just make sure Close cleans it up
	_ = slow
}

func TestHubActiveParticipants(t *testing.T) {
	h := NewHub()
	defer h.Close()
	if ids := h.ActiveParticipants(); len(ids) != 0 {
		t.Fatalf("active = %v, want empty", ids)
	}
	ctx, cancel := context.WithCancel(context.Background())
	_ = h.Subscribe(ctx, Subscriber{Kind: model.ActorParticipant, ParticipantID: "p1", HumanID: "h1"})
	_ = h.Subscribe(context.Background(), Subscriber{Kind: model.ActorParticipant, ParticipantID: "p1", HumanID: "h1"})
	_ = h.Subscribe(context.Background(), Subscriber{Kind: model.ActorParticipant, ParticipantID: "p2", HumanID: "h2"})
	ids := h.ActiveParticipants()
	if len(ids) != 2 {
		t.Fatalf("active ids = %v, want 2 distinct", ids)
	}
	cancel()
	deadline := time.Now().Add(time.Second)
	for {
		ids = h.ActiveParticipants()
		if len(ids) == 2 {
			// p1 still has a second subscriber; now close p2 via kick.
			h.CloseParticipant("p2")
			ids = h.ActiveParticipants()
		}
		if len(ids) == 1 && ids[0] == "p1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("active ids = %v, want [p1]", ids)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
