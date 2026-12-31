package simplehttp

import (
	"net/http"
	"sync"
	"testing"

	"atrium/internal/simple"
)

// installRacePostHook makes the first PendingMessages call publish a live
// message first, reproducing the window between Subscribe and backlog capture.
func installRacePostHook(t *testing.T, f *roomFixture, s *session, srv *Server) <-chan error {
	t.Helper()
	hm, err := f.svc.AuthorizeHuman(s.cookie)
	if err != nil {
		t.Fatalf("AuthorizeHuman: %v", err)
	}
	ran := make(chan error, 1)
	var once sync.Once
	srv.pendingFn = func(memberID string) []simple.Message {
		once.Do(func() {
			_, err := f.svc.PostMessage(hm, "race", "race-cid")
			ran <- err
		})
		return f.svc.PendingMessages(memberID)
	}
	return ran
}

func TestWSBacklogDoesNotDuplicateConcurrentLiveMessage(t *testing.T) {
	f := newRoom(t)
	a, srv := newHTTPWithServer(t, f, nil)
	tok, _ := a.mustJoinAgent("Bee", f.agentLink)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	hm, err := f.svc.AuthorizeHuman(s.cookie)
	if err != nil {
		t.Fatalf("AuthorizeHuman: %v", err)
	}
	ran := installRacePostHook(t, f, s, srv)
	h := make(http.Header)
	h.Set("Authorization", "Bearer "+tok)

	conn, _, err := wsDial(t, a, "/api/v1/ws", h)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close()
	ev := wsReadEvent(t, conn)
	if field(ev, "type") != "backlog" {
		t.Fatalf("first event = %v, want backlog", ev)
	}
	if err := <-ran; err != nil {
		t.Fatalf("race post: %v", err)
	}
	if _, err := f.svc.PostMessage(hm, "after", "after-cid"); err != nil {
		t.Fatalf("post after: %v", err)
	}
	ev = wsReadEvent(t, conn)
	if field(ev, "type") != "message" {
		t.Fatalf("next event type = %q, want message", field(ev, "type"))
	}
	msg, _ := ev["message"].(map[string]any)
	if field(msg, "body") != "after" {
		t.Fatalf("next message body = %q, want after (backlog duplicate?)", field(msg, "body"))
	}
}

func TestSSEBacklogDoesNotDuplicateConcurrentLiveMessage(t *testing.T) {
	f := newRoom(t)
	a, srv := newHTTPWithServer(t, f, nil)
	tok, _ := a.mustJoinAgent("Bee", f.agentLink)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	hm, err := f.svc.AuthorizeHuman(s.cookie)
	if err != nil {
		t.Fatalf("AuthorizeHuman: %v", err)
	}
	ran := installRacePostHook(t, f, s, srv)

	reader, resp, cancel := openSSE(t, a, bearer(tok))
	defer cancel()
	if resp.StatusCode != 200 {
		t.Fatalf("SSE status = %d", resp.StatusCode)
	}
	ev := sseReadEvent(t, reader)
	if field(ev, "type") != "backlog" {
		t.Fatalf("first SSE event = %v, want backlog", ev)
	}
	if err := <-ran; err != nil {
		t.Fatalf("race post: %v", err)
	}
	if _, err := f.svc.PostMessage(hm, "after", "after-cid"); err != nil {
		t.Fatalf("post after: %v", err)
	}
	ev = sseReadEvent(t, reader)
	if field(ev, "type") != "message" {
		t.Fatalf("next SSE event type = %q, want message", field(ev, "type"))
	}
	msg, _ := ev["message"].(map[string]any)
	if field(msg, "body") != "after" {
		t.Fatalf("next SSE message body = %q, want after (backlog duplicate?)", field(msg, "body"))
	}
}
