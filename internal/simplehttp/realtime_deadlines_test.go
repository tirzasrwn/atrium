package simplehttp

import (
	"bytes"
	"net/http"
	"testing"
	"time"
)

func TestWSClosesWhenPongIsWithheld(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, func(c *Config) {
		c.WSPongWait = 150 * time.Millisecond
		c.WSPingPeriod = 50 * time.Millisecond
	})
	tok, _ := a.mustJoinAgent("Bee", f.agentLink)
	h := http.Header{}
	h.Set("Authorization", "Bearer "+tok)
	conn, _, err := wsDial(t, a, "/api/v1/ws", h)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close()
	conn.SetPingHandler(func(string) error { return nil })
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	start := time.Now()
	_, _, err = conn.ReadMessage()
	if err == nil {
		t.Fatal("ReadMessage succeeded, want connection closed after missed pong")
	}
	if ne, ok := err.(interface{ Timeout() bool }); ok && ne.Timeout() {
		t.Fatalf("connection stayed open past client deadline after %v; pong deadline not enforced: %v", time.Since(start), err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("connection closed too slowly (%v) after missed pong", time.Since(start))
	}
}

func TestSSEHeartbeatIsSent(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, func(c *Config) {
		c.SSEHeartbeatInterval = 30 * time.Millisecond
		c.SSEWriteTimeout = time.Second
	})
	tok, _ := a.mustJoinAgent("Bee", f.agentLink)
	reader, resp, cancel := openSSE(t, a, bearer(tok))
	defer cancel()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d", resp.StatusCode)
	}
	done := make(chan string, 1)
	go func() {
		line, err := reader.ReadString('\n')
		if err != nil {
			done <- "ERR:" + err.Error()
			return
		}
		done <- line
	}()
	select {
	case line := <-done:
		if line != ": ping\n" {
			t.Fatalf("heartbeat line = %q, want %q", line, ": ping\n")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for SSE heartbeat")
	}
}

type fakeSSEWriter struct {
	header      http.Header
	body        bytes.Buffer
	deadline    time.Time
	deadlineSet bool
}

func (f *fakeSSEWriter) Header() http.Header         { return f.header }
func (f *fakeSSEWriter) WriteHeader(int)             {}
func (f *fakeSSEWriter) Write(p []byte) (int, error) { return f.body.Write(p) }
func (f *fakeSSEWriter) Flush()                      {}
func (f *fakeSSEWriter) SetWriteDeadline(t time.Time) error {
	f.deadline = t
	f.deadlineSet = true
	return nil
}

func TestSSEWriteFrameSetsDeadline(t *testing.T) {
	fw := &fakeSSEWriter{header: http.Header{}}
	stream := newSSEStream(fw, 2*time.Second)
	start := time.Now()
	if err := stream.writeFrame([]byte("data: {}\n\n")); err != nil {
		t.Fatalf("writeFrame: %v", err)
	}
	if !fw.deadlineSet {
		t.Fatal("writeFrame did not set a write deadline")
	}
	if fw.deadline.Before(start.Add(time.Second)) {
		t.Fatalf("write deadline %v too early (start %v)", fw.deadline, start)
	}
	if got := fw.body.String(); got != "data: {}\n\n" {
		t.Fatalf("body = %q", got)
	}
}
