package simplehttp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestWaitCancelledRequestDoesNotConsumeMessage(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	h, _ := a.mustJoinHuman("Ana", f.humanLink)
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/api/v1/wait?timeout=3s", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+atok)
	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}()
	time.Sleep(80 * time.Millisecond)
	cancel()
	<-clientDone

	if r := a.post("/api/v1/messages", a.humanHeaders(h, true), map[string]any{"body": "late", "client_id": "late-1"}); r.status != http.StatusOK {
		t.Fatalf("post late: %d %s", r.status, r.body)
	}
	time.Sleep(150 * time.Millisecond)

	r := a.get("/api/v1/wait?timeout=30ms", bearer(atok))
	if r.status != http.StatusOK {
		t.Fatalf("wait: %d %s", r.status, r.body)
	}
	var payload struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(r.body, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Messages) != 1 || field(payload.Messages[0], "body") != "late" {
		t.Fatalf("wait after cancelled request = %s, want the late message", r.body)
	}
}

func TestWaitSharesDeliveryCursorWithWS(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	h, human := a.mustJoinHuman("Ana", f.humanLink)
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)

	conn, _, err := wsDial(t, a, "/api/v1/ws", wsHeaders(h.cookie))
	if err != nil {
		t.Fatalf("dial human ws: %v", err)
	}
	defer conn.Close()
	awaitWSSubscribed(t, f, field(human, "id"))

	if r := a.post("/api/v1/messages", bearer(atok), map[string]any{"body": "seen on ws", "client_id": "ws-1"}); r.status != http.StatusOK {
		t.Fatalf("post: %d %s", r.status, r.body)
	}
	ev := wsReadEvent(t, conn)
	if field(ev, "type") != "message" {
		t.Fatalf("ws event = %v, want message", ev)
	}

	r := a.get("/api/v1/wait?timeout=20ms", a.humanHeaders(h, false))
	if r.status != http.StatusOK {
		t.Fatalf("wait: %d %s", r.status, r.body)
	}
	var payload struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(r.body, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Messages) != 0 {
		t.Fatalf("wait replayed messages already delivered over WS: %s", r.body)
	}
}
