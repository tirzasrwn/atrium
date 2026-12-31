package simplehttp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type failingResponseWriter struct {
	header http.Header
	code   int
}

func (w *failingResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *failingResponseWriter) WriteHeader(code int) { w.code = code }

func (w *failingResponseWriter) Write([]byte) (int, error) {
	return 0, errors.New("simulated write failure")
}

func TestWaitFailedWriteDoesNotAdvanceCursor(t *testing.T) {
	f := newRoom(t)
	srv := newServer(f, nil)
	_, human, err := f.svc.JoinHuman(f.humanLink, "Ana")
	if err != nil {
		t.Fatal(err)
	}
	agentToken, _, err := f.svc.JoinAgent(f.agentLink, "Bee")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PostMessage(human, "must survive failed write", ""); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/wait?timeout=200ms", nil)
	req.Header.Set("Authorization", "Bearer "+agentToken)
	fw := &failingResponseWriter{}
	srv.handleWait(fw, req)
	if fw.code != http.StatusOK {
		t.Fatalf("failing writer status = %d, want 200 before write failure", fw.code)
	}

	// The failed response must not have advanced the shared delivery cursor.
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/wait?timeout=200ms", nil)
	req2.Header.Set("Authorization", "Bearer "+agentToken)
	rec := httptest.NewRecorder()
	srv.handleWait(rec, req2)
	if rec.Code != http.StatusOK {
		t.Fatalf("second wait status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "must survive failed write") {
		t.Fatalf("second wait did not replay message after failed write: %s", rec.Body.String())
	}

	// A successful response does advance the cursor.
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/wait?timeout=30ms", nil)
	req3.Header.Set("Authorization", "Bearer "+agentToken)
	rec3 := httptest.NewRecorder()
	srv.handleWait(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("third wait status = %d, body=%s", rec3.Code, rec3.Body.String())
	}
	var payload struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(rec3.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Messages) != 0 {
		t.Fatalf("successful wait did not advance cursor: %s", rec3.Body.String())
	}
}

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

type flushFailingResponseWriter struct {
	header http.Header
	body   strings.Builder
	code   int
}

func (w *flushFailingResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *flushFailingResponseWriter) WriteHeader(code int) { w.code = code }

func (w *flushFailingResponseWriter) Write(p []byte) (int, error) {
	return w.body.Write(p)
}

func (w *flushFailingResponseWriter) FlushError() error {
	return errors.New("simulated flush failure")
}

func TestWaitFlushErrorDoesNotAdvanceCursor(t *testing.T) {
	f := newRoom(t)
	srv := newServer(f, nil)
	_, human, err := f.svc.JoinHuman(f.humanLink, "Ana")
	if err != nil {
		t.Fatal(err)
	}
	agentToken, _, err := f.svc.JoinAgent(f.agentLink, "Bee")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PostMessage(human, "must survive failed flush", ""); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/wait?timeout=200ms", nil)
	req.Header.Set("Authorization", "Bearer "+agentToken)
	fw := &flushFailingResponseWriter{}
	srv.handleWait(fw, req)
	if fw.code != http.StatusOK || !strings.Contains(fw.body.String(), "must survive failed flush") {
		t.Fatalf("flush-failing writer did not receive JSON body: code=%d body=%s", fw.code, fw.body.String())
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/wait?timeout=200ms", nil)
	req2.Header.Set("Authorization", "Bearer "+agentToken)
	rec := httptest.NewRecorder()
	srv.handleWait(rec, req2)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "must survive failed flush") {
		t.Fatalf("cursor advanced despite flush failure: status=%d body=%s", rec.Code, rec.Body.String())
	}
}
