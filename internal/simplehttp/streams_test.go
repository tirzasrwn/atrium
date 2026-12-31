package simplehttp

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func newHTTPWithServer(t *testing.T, f *roomFixture, mutate func(*Config)) (*api, *Server) {
	t.Helper()
	srv := newServer(f, mutate)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &api{t: t, base: ts.URL}, srv
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestWSStreamCapPerMember(t *testing.T) {
	f := newRoom(t)
	a, _ := newHTTPWithServer(t, f, func(c *Config) {
		c.MaxStreamsPerMember = 2
	})
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)
	h := http.Header{}
	h.Set("Authorization", "Bearer "+atok)

	conn1, _, err := wsDial(t, a, "/api/v1/ws", h)
	if err != nil {
		t.Fatalf("first ws: %v", err)
	}
	defer conn1.Close()
	conn2, _, err := wsDial(t, a, "/api/v1/ws", h)
	if err != nil {
		t.Fatalf("second ws: %v", err)
	}
	defer conn2.Close()

	// A plain HTTP attempt shows the JSON 429 contract while at cap.
	over := a.get("/api/v1/ws", bearer(atok))
	if over.status != http.StatusTooManyRequests {
		t.Fatalf("over-cap ws status = %d, want 429: %s", over.status, over.body)
	}
	if code, _ := over.errCode(t); code != "rate_limited" {
		t.Fatalf("over-cap ws code = %q, want rate_limited", code)
	}
	if over.header("Retry-After") == "" {
		t.Fatal("over-cap ws missing Retry-After")
	}

	// A real third handshake must also be rejected before upgrade.
	conn3, resp, err := wsDial(t, a, "/api/v1/ws", h)
	if err == nil {
		conn3.Close()
		t.Fatal("third ws unexpectedly connected")
	}
	if resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third ws response = %v, err=%v", resp, err)
	}
	if resp.Body != nil {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !strings.Contains(string(body), `"rate_limited"`) {
			t.Fatalf("third ws body = %s, want rate_limited", body)
		}
	}

	// Closing one connection releases its slot.
	_ = conn2.Close()
	var conn4 *websocket.Conn
	var dialErr error
	waitFor(t, "WS slot release", func() bool {
		var resp4 *http.Response
		conn4, resp4, dialErr = wsDial(t, a, "/api/v1/ws", h)
		if dialErr == nil {
			return true
		}
		if resp4 != nil && resp4.Body != nil {
			resp4.Body.Close()
		}
		return false
	})
	defer conn4.Close()
	if dialErr != nil {
		t.Fatalf("dial after release: %v", dialErr)
	}
}

func TestWSStreamCapGlobal(t *testing.T) {
	f := newRoom(t)
	a, _ := newHTTPWithServer(t, f, func(c *Config) {
		c.MaxStreamsPerMember = 8
		c.MaxStreamsTotal = 1
	})
	tokA, _ := a.mustJoinAgent("Bee", f.agentLink)
	tokB, _ := a.mustJoinAgent("Cee", f.agentLink)
	hA := http.Header{"Authorization": []string{"Bearer " + tokA}}

	connA, _, err := wsDial(t, a, "/api/v1/ws", hA)
	if err != nil {
		t.Fatalf("agent A ws: %v", err)
	}
	defer connA.Close()

	over := a.get("/api/v1/ws", bearer(tokB))
	if over.status != http.StatusTooManyRequests {
		t.Fatalf("global over-cap ws status = %d, want 429: %s", over.status, over.body)
	}
	if code, _ := over.errCode(t); code != "rate_limited" {
		t.Fatalf("global over-cap ws code = %q, want rate_limited", code)
	}

	_ = connA.Close()
	waitFor(t, "global WS slot release", func() bool {
		resp := a.get("/api/v1/ws", bearer(tokB))
		return resp.status != http.StatusTooManyRequests
	})
}

func TestSSEStreamCapAndRelease(t *testing.T) {
	f := newRoom(t)
	a, srv := newHTTPWithServer(t, f, func(c *Config) {
		c.MaxStreamsPerMember = 1
	})
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)

	reader, resp, cancel := openSSE(t, a, bearer(atok))
	_ = reader
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first SSE status = %d", resp.StatusCode)
	}
	over := a.get("/api/v1/events", bearer(atok))
	if over.status != http.StatusTooManyRequests {
		t.Fatalf("over-cap SSE status = %d, want 429: %s", over.status, over.body)
	}
	if code, _ := over.errCode(t); code != "rate_limited" {
		t.Fatalf("over-cap SSE code = %q, want rate_limited", code)
	}
	if over.header("Retry-After") == "" {
		t.Fatal("over-cap SSE missing Retry-After")
	}

	cancel()
	_ = resp.Body.Close()
	waitFor(t, "SSE slot release", func() bool {
		srv.streams.mu.Lock()
		defer srv.streams.mu.Unlock()
		return srv.streams.total == 0
	})

	reader2, resp2, cancel2 := openSSE(t, a, bearer(atok))
	_ = reader2
	defer cancel2()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("SSE after release status = %d, want 200", resp2.StatusCode)
	}
	_ = resp2.Body.Close()
}
