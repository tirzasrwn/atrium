package simplehttp

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func requireRateLimited(t *testing.T, r result) {
	t.Helper()
	if r.status != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "rate_limited" {
		t.Fatalf("code = %q, want rate_limited", code)
	}
	ra := r.header("Retry-After")
	if ra == "" {
		t.Fatal("missing Retry-After header")
	}
	n, err := strconv.Atoi(ra)
	if err != nil || n < 1 {
		t.Fatalf("Retry-After = %q, want positive integer", ra)
	}
}

func TestJoinRateLimited(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	payload := map[string]any{"kind": "agent", "name": "Repeat", "token": f.agentLink}
	first := a.post("/api/v1/join", nil, payload)
	if first.status != http.StatusOK {
		t.Fatalf("first join status = %d: %s", first.status, first.body)
	}
	// A valid link token gets a burst of 100 attempts (rejected duplicate
	// names remain valid-link attempts and consume the same token bucket).
	for i := 1; i < 100; i++ {
		r := a.post("/api/v1/join", nil, payload)
		if r.status == http.StatusTooManyRequests {
			t.Fatalf("valid join attempt %d unexpectedly rate limited: %s", i+1, r.body)
		}
		if r.status != http.StatusConflict {
			t.Fatalf("duplicate join attempt %d status = %d: %s", i+1, r.status, r.body)
		}
	}
	requireRateLimited(t, a.post("/api/v1/join", nil, payload))
}

func TestJoinRateLimitIsPerLinkToken(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	humanPayload := map[string]any{"kind": "human", "name": "RepeatHuman", "token": f.humanLink}
	first := a.post("/api/v1/join", nil, humanPayload)
	if first.status != http.StatusOK {
		t.Fatalf("first human join status = %d: %s", first.status, first.body)
	}
	for i := 1; i < 100; i++ {
		r := a.post("/api/v1/join", nil, humanPayload)
		if r.status == http.StatusTooManyRequests {
			t.Fatalf("human join attempt %d unexpectedly rate limited", i+1)
		}
	}
	requireRateLimited(t, a.post("/api/v1/join", nil, humanPayload))

	// The agent link is a distinct token from the same loopback peer IP and
	// must keep its own bucket.
	r := a.post("/api/v1/join", nil, map[string]any{
		"kind": "agent", "name": "AgentAfterHumanLimit", "token": f.agentLink,
	})
	if r.status != http.StatusOK {
		t.Fatalf("distinct-token join status = %d, want 200: %s", r.status, r.body)
	}
}

func TestJoinRateLimitInvalidFloodDoesNotBlockValid(t *testing.T) {
	f := newRoom(t)
	a, srv := newHTTPWithServer(t, f, nil)
	for i := 0; i < 60; i++ {
		r := a.post("/api/v1/join", nil, map[string]any{
			"kind": "agent", "name": "Bad", "token": fmt.Sprintf("bogus-invalid-%d", i),
		})
		if r.status != http.StatusUnauthorized {
			t.Fatalf("invalid join %d status = %d, want 401: %s", i, r.status, r.body)
		}
		if code, _ := r.errCode(t); code != "invalid_link" {
			t.Fatalf("invalid join %d code = %q, want invalid_link", i, code)
		}
	}
	requireRateLimited(t, a.post("/api/v1/join", nil, map[string]any{
		"kind": "agent", "name": "Bad", "token": "bogus-invalid-over",
	}))

	// Invalid-token attempts must not leave per-token buckets behind.
	srv.limits.mu.Lock()
	for key := range srv.limits.buckets {
		if strings.HasPrefix(key, "join\x00") {
			srv.limits.mu.Unlock()
			t.Fatalf("invalid-token join left bucket %q", key)
		}
	}
	srv.limits.mu.Unlock()

	// A valid link token still works from the same loopback IP even though the
	// invalid-token IP bucket is exhausted.
	r := a.post("/api/v1/join", nil, map[string]any{
		"kind": "agent", "name": "ValidAfterInvalidFlood", "token": f.agentLink,
	})
	if r.status != http.StatusOK {
		t.Fatalf("valid join after invalid flood status = %d, want 200: %s", r.status, r.body)
	}
}

func TestMessageRateLimited(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	tok, _ := a.mustJoinAgent("Bot", f.agentLink)
	for i := 0; i < 20; i++ {
		r := a.post("/api/v1/messages", bearer(tok), map[string]any{
			"body": "msg", "client_id": fmt.Sprintf("msg-%d", i),
		})
		if r.status != http.StatusOK {
			t.Fatalf("message %d status = %d: %s", i, r.status, r.body)
		}
	}
	requireRateLimited(t, a.post("/api/v1/messages", bearer(tok), map[string]any{
		"body": "over", "client_id": "msg-over",
	}))
}

func TestUploadRateLimited(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	tok, _ := a.mustJoinAgent("Bot", f.agentLink)
	for i := 0; i < 10; i++ {
		r := postMultipart(a, bearer(tok), map[string]string{
			"client_id": fmt.Sprintf("up-%d", i),
		}, map[string]uploadFile{"file": {name: "a.txt", data: []byte("x")}})
		if r.status != http.StatusOK {
			t.Fatalf("upload %d status = %d: %s", i, r.status, r.body)
		}
	}
	requireRateLimited(t, postMultipart(a, bearer(tok), map[string]string{
		"client_id": "up-over",
	}, map[string]uploadFile{"file": {name: "a.txt", data: []byte("x")}}))
}

func TestTypingRateLimited(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	tok, _ := a.mustJoinAgent("Bot", f.agentLink)
	for i := 0; i < 30; i++ {
		r := a.post("/api/v1/typing", bearer(tok), map[string]any{"text": ""})
		if r.status != http.StatusOK {
			t.Fatalf("typing %d status = %d: %s", i, r.status, r.body)
		}
	}
	requireRateLimited(t, a.post("/api/v1/typing", bearer(tok), map[string]any{"text": ""}))
}

func TestClaimRateLimited(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	human, _ := a.mustJoinHuman("Ana", f.humanLink)
	_, agent := a.mustJoinAgent("Bee", f.agentLink)
	path := "/api/v1/participants/" + field(agent, "id") + "/claim"
	for i := 0; i < 10; i++ {
		r := a.post(path, a.humanHeaders(human, true), map[string]any{})
		if r.status == http.StatusTooManyRequests {
			t.Fatalf("claim %d unexpectedly rate limited", i)
		}
	}
	requireRateLimited(t, a.post(path, a.humanHeaders(human, true), map[string]any{}))
}

func TestWSInboundTypingRateLimited(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	tok, _ := a.mustJoinAgent("Bee", f.agentLink)
	h := http.Header{}
	h.Set("Authorization", "Bearer "+tok)
	conn, _, err := wsDial(t, a, "/api/v1/ws", h)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close()
	for i := 0; i < 30; i++ {
		if err := conn.WriteJSON(map[string]any{"type": "typing", "text": "typing"}); err != nil {
			t.Fatalf("write typing frame %d: %v", i, err)
		}
	}
	// The 31st frame exceeds the typing bucket and must close with a policy
	// violation carrying the rate-limit reason.
	if err := conn.WriteJSON(map[string]any{"type": "typing", "text": "typing"}); err != nil {
		t.Fatalf("write over-limit typing frame: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var readErr error
	for i := 0; i < 80; i++ {
		if _, _, readErr = conn.ReadMessage(); readErr != nil {
			break
		}
	}
	var ce *websocket.CloseError
	if !errors.As(readErr, &ce) {
		t.Fatalf("read error = %v, want websocket CloseError", readErr)
	}
	if ce.Code != websocket.ClosePolicyViolation {
		t.Fatalf("close code = %d, want %d", ce.Code, websocket.ClosePolicyViolation)
	}
	if !strings.Contains(ce.Text, "rate_limited") {
		t.Fatalf("close text = %q, want rate_limited", ce.Text)
	}
}

func TestRateLimiterRefills(t *testing.T) {
	lim := newRateLimiter(map[string]rateRule{"test": {perMin: 60, burst: 1}})
	now := time.Unix(1000, 0)
	lim.now = func() time.Time { return now }
	if ok, _ := lim.allow("test", "k"); !ok {
		t.Fatal("first token should be allowed")
	}
	if ok, _ := lim.allow("test", "k"); ok {
		t.Fatal("second immediate token should be denied")
	}
	now = now.Add(time.Second)
	if ok, _ := lim.allow("test", "k"); !ok {
		t.Fatal("token should refill after one second")
	}
}

func TestHeartbeatAckAndKickRateLimited(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	tok, _ := a.mustJoinAgent("Bot", f.agentLink)
	for i := 0; i < 20; i++ {
		r := a.post("/api/v1/heartbeat", bearer(tok), map[string]any{})
		if r.status != http.StatusOK {
			t.Fatalf("heartbeat %d status = %d: %s", i, r.status, r.body)
		}
	}
	requireRateLimited(t, a.post("/api/v1/heartbeat", bearer(tok), map[string]any{}))

	for i := 0; i < 60; i++ {
		r := a.post("/api/v1/ack", bearer(tok), map[string]any{"seq": 0})
		if r.status != http.StatusOK {
			t.Fatalf("ack %d status = %d: %s", i, r.status, r.body)
		}
	}
	requireRateLimited(t, a.post("/api/v1/ack", bearer(tok), map[string]any{"seq": 0}))

	human, _ := a.mustJoinHuman("Ana", f.humanLink)
	for i := 0; i < 10; i++ {
		r := a.post("/api/v1/participants/agt_missing/kick", a.humanHeaders(human, true), map[string]any{})
		if r.status == http.StatusTooManyRequests {
			t.Fatalf("kick %d unexpectedly rate limited", i)
		}
	}
	requireRateLimited(t, a.post("/api/v1/participants/agt_missing/kick", a.humanHeaders(human, true), map[string]any{}))
}
