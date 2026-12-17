package simplehttp

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHeartbeatBearerAndCookie(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)

	ar := a.post("/api/v1/heartbeat", bearer(atok), map[string]any{})
	if ar.status != http.StatusOK {
		t.Fatalf("heartbeat bearer: %d %s", ar.status, ar.body)
	}
	am := ar.decoded(t)
	if ok, _ := am["ok"].(bool); !ok {
		t.Fatalf("heartbeat bearer missing ok: %s", ar.body)
	}
	if m, _ := am["member"].(map[string]any); m == nil || field(m, "name") != "Bee" || m["online"] != true {
		t.Fatalf("heartbeat bearer member: %s", ar.body)
	}

	cr := a.post("/api/v1/heartbeat", a.humanHeaders(s, true), map[string]any{})
	if cr.status != http.StatusOK {
		t.Fatalf("heartbeat cookie: %d %s", cr.status, cr.body)
	}
	if m, _ := cr.decoded(t)["member"].(map[string]any); field(m, "name") != "Ana" || m["online"] != true {
		t.Fatalf("heartbeat cookie member: %s", cr.body)
	}

	// Cookie requires CSRF + Origin.
	if bad := a.post("/api/v1/heartbeat", a.humanHeaders(s, false), map[string]any{}); bad.status != http.StatusForbidden {
		t.Fatalf("heartbeat missing csrf: %d, want 403", bad.status)
	}
	evil := map[string]string{
		"Cookie":       sessionCookieName + "=" + s.cookie,
		"Origin":       "https://evil.example",
		"X-CSRF-Token": s.csrf,
	}
	if bad := a.post("/api/v1/heartbeat", evil, map[string]any{}); bad.status != http.StatusForbidden {
		t.Fatalf("heartbeat evil origin: %d, want 403", bad.status)
	}
	if unauth := a.post("/api/v1/heartbeat", nil, map[string]any{}); unauth.status != http.StatusUnauthorized {
		t.Fatalf("heartbeat unauth: %d, want 401", unauth.status)
	}
}

func TestTypingHTTPBroadcastAndGuards(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)

	conn, _, err := wsDial(t, a, "/api/v1/ws", wsHeaders(s.cookie))
	if err != nil {
		t.Fatalf("dial human ws: %v", err)
	}
	defer conn.Close()
	awaitWSSubscribed(t, f, field(mustAuthorizeHuman(t, f, s.cookie), "id"))

	if r := a.post("/api/v1/typing", bearer(atok), map[string]any{"text": "waiting for tool approval"}); r.status != http.StatusOK {
		t.Fatalf("typing bearer: %d %s", r.status, r.body)
	}
	if ok, _ := a.post("/api/v1/typing", bearer(atok), map[string]any{"text": ""}).decoded(t)["ok"].(bool); !ok {
		t.Fatal("typing clear response missing ok")
	}
	ev := wsReadEvent(t, conn)
	if field(ev, "type") != "typing" || field(ev, "text") != "waiting for tool approval" {
		t.Fatalf("typing event: %v", ev)
	}
	ev = wsReadEvent(t, conn)
	if m, _ := ev["member"].(map[string]any); field(m, "name") != "Bee" || ev["text"] != nil {
		t.Fatalf("typing clear event: %v", ev)
	}

	if r := a.post("/api/v1/typing", a.humanHeaders(s, true), map[string]any{"text": "hi"}); r.status != http.StatusOK {
		t.Fatalf("typing cookie: %d %s", r.status, r.body)
	}
	ev = wsReadEvent(t, conn)
	if field(ev, "type") != "typing" || field(ev, "text") != "hi" {
		t.Fatalf("human typing event: %v", ev)
	}

	tooLong := strings.Repeat("é", 81)
	if r := a.post("/api/v1/typing", bearer(atok), map[string]any{"text": tooLong}); r.status != http.StatusBadRequest {
		t.Fatalf("typing >80 runes: %d, want 400: %s", r.status, r.body)
	}
	if r := a.post("/api/v1/typing", a.humanHeaders(s, false), map[string]any{"text": "hi"}); r.status != http.StatusForbidden {
		t.Fatalf("typing missing csrf: %d, want 403", r.status)
	}
	evil := map[string]string{
		"Cookie":       sessionCookieName + "=" + s.cookie,
		"Origin":       "https://evil.example",
		"X-CSRF-Token": s.csrf,
	}
	if r := a.post("/api/v1/typing", evil, map[string]any{"text": "hi"}); r.status != http.StatusForbidden {
		t.Fatalf("typing evil origin: %d, want 403", r.status)
	}
	if r := a.post("/api/v1/typing", nil, map[string]any{"text": "hi"}); r.status != http.StatusUnauthorized {
		t.Fatalf("typing unauth: %d, want 401", r.status)
	}
}

func TestAckHTTPResponseBroadcastAndValidation(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)

	if r := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "one", "client_id": "m1"}); r.status != http.StatusOK {
		t.Fatalf("post: %d %s", r.status, r.body)
	}
	conn, _, err := wsDial(t, a, "/api/v1/ws", wsHeaders(s.cookie))
	if err != nil {
		t.Fatalf("dial human ws: %v", err)
	}
	defer conn.Close()
	awaitWSSubscribed(t, f, field(mustAuthorizeHuman(t, f, s.cookie), "id"))

	r := a.post("/api/v1/ack", bearer(atok), map[string]any{"seq": 1})
	if r.status != http.StatusOK {
		t.Fatalf("ack bearer: %d %s", r.status, r.body)
	}
	decoded := r.decoded(t)
	if ok, _ := decoded["ok"].(bool); !ok {
		t.Fatalf("ack response missing ok: %s", r.body)
	}
	if m, _ := decoded["member"].(map[string]any); m["last_read_seq"] != float64(1) {
		t.Fatalf("ack response last_read_seq: %s", r.body)
	}
	ev := wsReadEvent(t, conn)
	if field(ev, "type") != "ack" {
		t.Fatalf("ack ws event: %v", ev)
	}
	if m, _ := ev["member"].(map[string]any); m["last_read_seq"] != float64(1) {
		t.Fatalf("ack event last_read_seq: %v", ev)
	}

	// Cookie path works with CSRF/Origin.
	cr := a.post("/api/v1/ack", a.humanHeaders(s, true), map[string]any{"seq": 1})
	if cr.status != http.StatusOK {
		t.Fatalf("ack cookie: %d %s", cr.status, cr.body)
	}
	if m, _ := cr.decoded(t)["member"].(map[string]any); m["last_read_seq"] != float64(1) {
		t.Fatalf("ack cookie last_read_seq: %s", cr.body)
	}

	if bad := a.post("/api/v1/ack", bearer(atok), map[string]any{"seq": -1}); bad.status != http.StatusBadRequest {
		t.Fatalf("ack negative seq: %d, want 400: %s", bad.status, bad.body)
	}
	if bad := a.post("/api/v1/ack", a.humanHeaders(s, false), map[string]any{"seq": 1}); bad.status != http.StatusForbidden {
		t.Fatalf("ack missing csrf: %d, want 403", bad.status)
	}
	if bad := a.post("/api/v1/ack", nil, map[string]any{"seq": 1}); bad.status != http.StatusUnauthorized {
		t.Fatalf("ack unauth: %d, want 401", bad.status)
	}
}

func TestWSInboundTypingAndAckFrames(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	atok, agent := a.mustJoinAgent("Bee", f.agentLink)

	humanConn, _, err := wsDial(t, a, "/api/v1/ws", wsHeaders(s.cookie))
	if err != nil {
		t.Fatalf("dial human ws: %v", err)
	}
	defer humanConn.Close()
	awaitWSSubscribed(t, f, field(mustAuthorizeHuman(t, f, s.cookie), "id"))

	agentHeaders := http.Header{}
	agentHeaders.Set("Authorization", "Bearer "+atok)
	agentConn, _, err := wsDial(t, a, "/api/v1/ws", agentHeaders)
	if err != nil {
		t.Fatalf("dial agent ws: %v", err)
	}
	defer agentConn.Close()
	awaitWSSubscribed(t, f, field(agent, "id"))

	// Invalid frames and frames with domain errors are ignored; stream survives.
	for _, raw := range []string{"not json", `{"type":"nope"}`, `{"type":"typing","text":"` + strings.Repeat("x", 81) + `"}`, `{"type":"ack","seq":-5}`} {
		if err := agentConn.WriteMessage(websocketText, []byte(raw)); err != nil {
			t.Fatalf("write invalid frame: %v", err)
		}
	}
	if err := agentConn.WriteMessage(websocketBinary, []byte(`{"type":"typing","text":"binary ignored"}`)); err != nil {
		t.Fatalf("write binary frame: %v", err)
	}
	if err := agentConn.WriteJSON(map[string]any{"type": "typing", "text": "waiting for tool approval"}); err != nil {
		t.Fatalf("write typing frame: %v", err)
	}
	ev := wsReadEvent(t, humanConn)
	if field(ev, "type") != "typing" || field(ev, "text") != "waiting for tool approval" {
		t.Fatalf("human did not get typing event: %v", ev)
	}
	if m, _ := ev["member"].(map[string]any); field(m, "name") != "Bee" {
		t.Fatalf("typing event member: %v", ev)
	}

	if r := a.post("/api/v1/messages", bearer(atok), map[string]any{"body": "hi", "client_id": "ws-c1"}); r.status != http.StatusOK {
		t.Fatalf("post: %d %s", r.status, r.body)
	}
	if err := agentConn.WriteJSON(map[string]any{"type": "ack", "seq": 1}); err != nil {
		t.Fatalf("write ack frame: %v", err)
	}
	sawAck := false
	for i := 0; i < 6; i++ {
		ev = wsReadEvent(t, humanConn)
		if field(ev, "type") != "ack" {
			continue
		}
		if m, _ := ev["member"].(map[string]any); m["last_read_seq"] != float64(1) {
			t.Fatalf("ack event last_read_seq: %v", ev)
		}
		sawAck = true
		break
	}
	if !sawAck {
		t.Fatal("human never received ack event from agent WS inbound frame")
	}
}

const websocketText = 1
const websocketBinary = 2

func wsHeaders(cookie string) http.Header {
	h := http.Header{}
	h.Set("Cookie", sessionCookieName+"="+cookie)
	h.Set("Origin", testBase)
	return h
}

func mustAuthorizeHuman(t *testing.T, f *roomFixture, cookie string) map[string]any {
	t.Helper()
	m, err := f.svc.AuthorizeHuman(cookie)
	if err != nil {
		t.Fatalf("AuthorizeHuman: %v", err)
	}
	return map[string]any{"id": m.ID, "name": m.Name}
}

// openSSE starts an SSE request and returns a line scanner plus cancel.
func openSSE(t *testing.T, a *api, headers map[string]string) (*bufio.Reader, *http.Response, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/api/v1/events", nil)
	if err != nil {
		cancel()
		t.Fatalf("new sse request: %v", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("open sse: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		resp.Body.Close()
	})
	return bufio.NewReader(resp.Body), resp, cancel
}

func sseReadEvent(t *testing.T, r *bufio.Reader) map[string]any {
	t.Helper()
	type lineRes struct {
		line string
		err  error
	}
	ch := make(chan lineRes, 1)
	go func() {
		line, err := r.ReadString('\n')
		ch <- lineRes{line, err}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("sse read: %v", res.err)
		}
		if !strings.HasPrefix(res.line, "data: ") || !strings.HasSuffix(res.line, "\n") {
			t.Fatalf("sse frame format %q", res.line)
		}
		blank, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("sse blank line read: %v", err)
		}
		if blank != "\n" {
			t.Fatalf("sse frame missing blank terminator: %q", blank)
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(res.line, "data: "), "\n")), &ev); err != nil {
			t.Fatalf("sse event json: %v (%q)", err, res.line)
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("timed out reading sse event")
		return nil
	}
}

func TestSSEFallbackHeadersAgentBacklogAndLive(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	atok, agent := a.mustJoinAgent("Bee", f.agentLink)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)

	if un := a.get("/api/v1/events", nil); un.status != http.StatusUnauthorized {
		t.Fatalf("sse unauth: %d, want 401", un.status)
	}
	if r := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "missed", "client_id": "miss1"}); r.status != http.StatusOK {
		t.Fatalf("post missed: %d %s", r.status, r.body)
	}
	if r := a.post("/api/v1/messages", bearer(atok), map[string]any{"body": "own", "client_id": "own1"}); r.status != http.StatusOK {
		t.Fatalf("post own: %d %s", r.status, r.body)
	}

	reader, resp, _ := openSSE(t, a, bearer(atok))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sse status %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("sse content-type %q", got)
	}
	if resp.Header.Get("Cache-Control") != "no-cache" || resp.Header.Get("Connection") != "keep-alive" || resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("sse headers: %+v", resp.Header)
	}
	ev := sseReadEvent(t, reader)
	if field(ev, "type") != "backlog" {
		t.Fatalf("sse first event = %v, want backlog", ev)
	}
	msgs, _ := ev["messages"].([]any)
	if len(msgs) != 1 || field(msgs[0].(map[string]any), "body") != "missed" {
		t.Fatalf("sse backlog = %v", ev)
	}

	// Live message arrives after subscription.
	deadline := time.Now().Add(5 * time.Second)
	for !f.svc.IsSubscribed(field(agent, "id")) {
		if time.Now().After(deadline) {
			t.Fatal("sse subscription never went live")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if r := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "live", "client_id": "live1"}); r.status != http.StatusOK {
		t.Fatalf("post live: %d %s", r.status, r.body)
	}
	sawLive := false
	for i := 0; i < 6; i++ {
		ev = sseReadEvent(t, reader)
		if field(ev, "type") != "message" {
			continue
		}
		msg, _ := ev["message"].(map[string]any)
		if field(msg, "body") == "live" {
			sawLive = true
			break
		}
	}
	if !sawLive {
		t.Fatal("sse stream never delivered live message")
	}

	// Kick closes the stream.
	_ = a.post("/api/v1/participants/"+field(agent, "id")+"/kick", a.humanHeaders(s, true), map[string]any{})
	closed := make(chan error, 1)
	go func() {
		for {
			_, err := reader.ReadString('\n')
			if err != nil {
				closed <- err
				return
			}
		}
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("sse stream did not close after kick")
	}
}

func TestSSEFallbackHumanNoBacklogAndBearerCookie(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, human := a.mustJoinHuman("Ana", f.humanLink)
	_, _ = a.mustJoinAgent("Bee", f.agentLink)

	// Pending message from before the human connects must not produce backlog.
	if r := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "earlier", "client_id": "e1"}); r.status != http.StatusOK {
		t.Fatalf("post: %d %s", r.status, r.body)
	}
	headers := map[string]string{
		"Cookie": sessionCookieName + "=" + s.cookie,
		"Origin": testBase,
	}
	reader, resp, _ := openSSE(t, a, headers)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("human sse status %d", resp.StatusCode)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !f.svc.IsSubscribed(field(human, "id")) {
		if time.Now().After(deadline) {
			t.Fatal("human sse subscription never went live")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if r := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "after", "client_id": "a1"}); r.status != http.StatusOK {
		t.Fatalf("post after: %d %s", r.status, r.body)
	}
	ev := sseReadEvent(t, reader)
	if field(ev, "type") == "backlog" {
		t.Fatalf("human sse must not receive backlog: %v", ev)
	}
	if field(ev, "type") != "message" {
		t.Fatalf("human sse first event = %v, want live message (no backlog)", ev)
	}

	// Leave closes stream.
	_ = a.post("/api/v1/leave", a.humanHeaders(s, true), map[string]any{})
	done := make(chan struct{})
	go func() {
		for {
			if _, err := reader.ReadString('\n'); err != nil {
				close(done)
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("human sse stream did not close after leave")
	}
}

func TestWaitFallbackLongPoll(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)

	if un := a.get("/api/v1/wait?timeout=10ms", nil); un.status != http.StatusUnauthorized {
		t.Fatalf("wait unauth: %d, want 401", un.status)
	}

	// Empty timeout -> []. No prior messages for this agent? Join then wait.
	r := a.get("/api/v1/wait?timeout=20ms", bearer(atok))
	if r.status != http.StatusOK {
		t.Fatalf("wait timeout: %d %s", r.status, r.body)
	}
	if msgs, ok := r.decoded(t)["messages"].([]any); !ok || len(msgs) != 0 {
		t.Fatalf("wait timeout messages must be []: %s", r.body)
	}

	// Messages before a cursor-advanced wait are returned by since override.
	if p := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "one", "client_id": "w1"}); p.status != http.StatusOK {
		t.Fatalf("post: %d %s", p.status, p.body)
	}
	if p := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "two", "client_id": "w2"}); p.status != http.StatusOK {
		t.Fatalf("post: %d %s", p.status, p.body)
	}
	// since=0 returns both and does not advance the member cursor.
	r = a.get("/api/v1/wait?timeout=20ms&since=0", bearer(atok))
	if r.status != http.StatusOK {
		t.Fatalf("wait since: %d %s", r.status, r.body)
	}
	msgs, _ := r.decoded(t)["messages"].([]any)
	if len(msgs) != 2 || field(msgs[0].(map[string]any), "body") != "one" || field(msgs[1].(map[string]any), "body") != "two" {
		t.Fatalf("wait since=0 messages: %s", r.body)
	}
	// since=1 returns only seq > 1.
	r = a.get("/api/v1/wait?timeout=20ms&since=1", bearer(atok))
	if msgs, _ := r.decoded(t)["messages"].([]any); len(msgs) != 1 || field(msgs[0].(map[string]any), "body") != "two" {
		t.Fatalf("wait since=1 messages: %s", r.body)
	}
	// Cursor still at 0 because overrides never advance it: no-since wait drains both.
	r = a.get("/api/v1/wait?timeout=20ms", bearer(atok))
	if msgs, _ := r.decoded(t)["messages"].([]any); len(msgs) != 2 {
		t.Fatalf("wait no-since messages after overrides: %s", r.body)
	}
	// Cursor advanced: next wait times out empty.
	r = a.get("/api/v1/wait?timeout=20ms", bearer(atok))
	if msgs, _ := r.decoded(t)["messages"].([]any); len(msgs) != 0 {
		t.Fatalf("wait after cursor advance must be empty: %s", r.body)
	}

	// A waiter wakes when a message is posted concurrently.
	got := make(chan result, 1)
	go func() {
		// 2s wait should return as soon as the live post lands.
		got <- a.get("/api/v1/wait?timeout=2s", bearer(atok))
	}()
	time.Sleep(50 * time.Millisecond)
	if p := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "wake", "client_id": "w3"}); p.status != http.StatusOK {
		t.Fatalf("post wake: %d %s", p.status, p.body)
	}
	select {
	case wr := <-got:
		if wr.status != http.StatusOK {
			t.Fatalf("wait live: %d %s", wr.status, wr.body)
		}
		msgs, _ := wr.decoded(t)["messages"].([]any)
		if len(msgs) != 1 || field(msgs[0].(map[string]any), "body") != "wake" {
			t.Fatalf("wait live messages: %s", wr.body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("wait did not return after message posted")
	}

	// Cookie auth works too.
	cr := a.get("/api/v1/wait?timeout=20ms&since=0", a.humanHeaders(s, false))
	if cr.status != http.StatusOK {
		t.Fatalf("wait cookie: %d %s", cr.status, cr.body)
	}

	// Invalid timeout/since -> 400.
	for _, path := range []string{
		"/api/v1/wait?timeout=abc",
		"/api/v1/wait?timeout=0s",
		"/api/v1/wait?timeout=-1s",
		"/api/v1/wait?since=-1",
		"/api/v1/wait?since=abc",
	} {
		bad := a.get(path, bearer(atok))
		if bad.status != http.StatusBadRequest {
			t.Fatalf("%s status %d, want 400: %s", path, bad.status, bad.body)
		}
	}
}

func TestJoinNameTakenIncludesSuggestions(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	a.mustJoinHuman("ana", f.humanLink)
	a.mustJoinAgent("bee", f.agentLink)

	for _, tc := range []struct{ kind, name, link string }{
		{"human", "Ana", f.humanLink},
		{"agent", "Bee", f.agentLink},
	} {
		r := a.post("/api/v1/join", nil, map[string]any{"kind": tc.kind, "name": tc.name, "token": tc.link})
		if r.status != http.StatusConflict {
			t.Fatalf("%s duplicate status = %d, want 409: %s", tc.kind, r.status, r.body)
		}
		if code, _ := r.errCode(t); code != "name_taken" {
			t.Fatalf("%s duplicate code = %q, want name_taken", tc.kind, code)
		}
		suggestions, ok := r.decoded(t)["suggestions"].([]any)
		if !ok || len(suggestions) == 0 {
			t.Fatalf("%s duplicate missing suggestions: %s", tc.kind, r.body)
		}
		first, _ := suggestions[0].(string)
		if first == "" {
			t.Fatalf("%s first suggestion empty: %s", tc.kind, r.body)
		}
		retry := a.post("/api/v1/join", nil, map[string]any{"kind": tc.kind, "name": first, "token": tc.link})
		if retry.status != http.StatusOK {
			t.Fatalf("%s retry with suggestion %q: %d %s", tc.kind, first, retry.status, retry.body)
		}
	}
}
