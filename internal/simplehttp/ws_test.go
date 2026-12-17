package simplehttp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func wsDial(t *testing.T, a *api, path string, headers http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	u := "ws" + strings.TrimPrefix(a.base, "http") + path
	return websocket.DefaultDialer.Dial(u, headers)
}

func wsReadEvent(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("websocket read: %v", err)
	}
	var ev map[string]any
	if err := json.Unmarshal(data, &ev); err != nil {
		t.Fatalf("websocket event JSON: %v (%s)", err, data)
	}
	return ev
}

func awaitWSSubscribed(t *testing.T, f *roomFixture, memberID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !f.svc.IsSubscribed(memberID) {
		if time.Now().After(deadline) {
			t.Fatal("websocket subscription never went live")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWSRealtimeAgentLifecycle(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	atok, amember := a.mustJoinAgent("Bee", f.agentLink)
	agentID := field(amember, "id")
	s, _ := a.mustJoinHuman("Ana", f.humanLink)

	h := http.Header{}
	h.Set("Authorization", "Bearer "+atok)
	conn, resp, err := wsDial(t, a, "/api/v1/ws", h)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial agent ws: %v (status %d)", err, status)
	}
	defer conn.Close()
	awaitWSSubscribed(t, f, agentID)

	if pr := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "ping", "client_id": "p1"}); pr.status != http.StatusOK {
		t.Fatalf("human post: %d %s", pr.status, pr.body)
	}
	ev := wsReadEvent(t, conn)
	if field(ev, "type") != "message" {
		t.Fatalf("first ws event type = %q, want message: %v", field(ev, "type"), ev)
	}
	msg, _ := ev["message"].(map[string]any)
	if field(msg, "body") != "ping" || field(msg, "from") != "Ana" {
		t.Fatalf("ws message event unexpected: %v", ev)
	}

	kick := a.post("/api/v1/participants/"+agentID+"/kick", a.humanHeaders(s, true), map[string]any{})
	if kick.status != http.StatusOK {
		t.Fatalf("kick: %d %s", kick.status, kick.body)
	}
	sawClosed := false
	for i := 0; i < 6; i++ {
		ev = wsReadEvent(t, conn)
		if field(ev, "type") == "closed" {
			sawClosed = true
			break
		}
	}
	if !sawClosed {
		t.Fatal("kicked agent websocket never received closed event")
	}
	if got := a.post("/api/v1/messages", bearer(atok), map[string]any{"body": "still here?", "client_id": "x"}); got.status != http.StatusUnauthorized {
		t.Fatalf("kicked agent post status = %d, want 401", got.status)
	}
	if got := a.get("/api/v1/auth/session", bearer(atok)); got.status != http.StatusUnauthorized {
		t.Fatalf("kicked agent session status = %d, want 401", got.status)
	}
}

func TestWSRealtimeHumanCookieLifecycle(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	humanMember, err := f.svc.AuthorizeHuman(s.cookie)
	if err != nil {
		t.Fatalf("AuthorizeHuman: %v", err)
	}
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)

	h := http.Header{}
	h.Set("Cookie", sessionCookieName+"="+s.cookie)
	h.Set("Origin", testBase)
	conn, resp, err := wsDial(t, a, "/api/v1/ws", h)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial human ws: %v (status %d)", err, status)
	}
	defer conn.Close()
	awaitWSSubscribed(t, f, humanMember.ID)

	a.post("/api/v1/messages", bearer(atok), map[string]any{"body": "greet", "client_id": "g1"})
	ev := wsReadEvent(t, conn)
	if field(ev, "type") != "message" {
		t.Fatalf("human ws first event = %v, want message", ev)
	}
	leave := a.post("/api/v1/leave", a.humanHeaders(s, true), map[string]any{})
	if leave.status != http.StatusOK {
		t.Fatalf("leave: %d %s", leave.status, leave.body)
	}
	sawClosed := false
	for i := 0; i < 6; i++ {
		ev = wsReadEvent(t, conn)
		if field(ev, "type") == "closed" {
			sawClosed = true
			break
		}
	}
	if !sawClosed {
		t.Fatal("human websocket never received closed event on leave")
	}
	if got := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "ghost"}); got.status != http.StatusUnauthorized {
		t.Fatalf("post after leave status = %d, want 401", got.status)
	}
}

func TestWSAuthOriginAndLegacyRoutes(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	_ = s

	if _, resp, err := wsDial(t, a, "/api/v1/ws", nil); err == nil {
		t.Fatal("unauthenticated ws dial should fail")
	} else if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated ws status = %v err=%v", resp, err)
	}

	h := http.Header{}
	h.Set("Cookie", sessionCookieName+"="+s.cookie)
	h.Set("Origin", "http://evil.example")
	if _, resp, err := wsDial(t, a, "/api/v1/ws", h); err == nil {
		t.Fatal("cross-origin cookie ws should fail")
	} else if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin ws status = %v err=%v", resp, err)
	}

	// Fallback transport routes exist; unauthenticated calls hit auth, not 404.
	for _, path := range []string{"/api/v1/events", "/api/v1/wait"} {
		if got := a.get(path, nil); got.status != http.StatusUnauthorized {
			t.Fatalf("%s status = %d, want 401 (auth required)", path, got.status)
		}
	}
}

func TestWSBacklogReplayForOfflineAgent(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)

	// Agent is offline while these messages arrive.
	if r := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "missed-1", "client_id": "m1"}); r.status != http.StatusOK {
		t.Fatalf("post missed-1: %d %s", r.status, r.body)
	}
	if r := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "missed-2", "client_id": "m2"}); r.status != http.StatusOK {
		t.Fatalf("post missed-2: %d %s", r.status, r.body)
	}
	// Own message should not be replayed to the agent.
	if r := a.post("/api/v1/messages", bearer(atok), map[string]any{"body": "mine", "client_id": "own"}); r.status != http.StatusOK {
		t.Fatalf("post own: %d %s", r.status, r.body)
	}

	h := http.Header{}
	h.Set("Authorization", "Bearer "+atok)
	conn, _, err := wsDial(t, a, "/api/v1/ws", h)
	if err != nil {
		t.Fatalf("dial agent ws: %v", err)
	}
	defer conn.Close()
	ev := wsReadEvent(t, conn)
	if field(ev, "type") != "backlog" {
		t.Fatalf("first event for offline agent = %v, want backlog", ev)
	}
	msgs, _ := ev["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("backlog messages = %d, want 2: %v", len(msgs), ev)
	}
	b1, _ := msgs[0].(map[string]any)
	b2, _ := msgs[1].(map[string]any)
	if field(b1, "body") != "missed-1" || field(b2, "body") != "missed-2" {
		t.Fatalf("backlog order/content wrong: %v", msgs)
	}

	// A second connection (or reconnect) must not replay the already-delivered
	// backlog; next event is the next live message.
	conn2, _, err := wsDial(t, a, "/api/v1/ws", h)
	if err != nil {
		t.Fatalf("dial second agent ws: %v", err)
	}
	defer conn2.Close()
	time.Sleep(100 * time.Millisecond)
	if r := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "after-reconnect", "client_id": "m3"}); r.status != http.StatusOK {
		t.Fatalf("post after: %d %s", r.status, r.body)
	}
	ev = wsReadEvent(t, conn2)
	if field(ev, "type") != "message" {
		t.Fatalf("reconnect first event = %v, want live message (no backlog replay)", ev)
	}
	msg, _ := ev["message"].(map[string]any)
	if field(msg, "body") != "after-reconnect" {
		t.Fatalf("reconnect event body = %q, want after-reconnect", field(msg, "body"))
	}
}
