package simplehttp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"atrium/internal/model"
	"atrium/internal/security"
	"atrium/internal/simple"
	"atrium/internal/simpleweb"
)

// --- fixtures ---------------------------------------------------------------

const (
	testBase     = "http://127.0.0.1:8787"
	testListen   = "127.0.0.1:8787"
	testRoomID   = "room_test0001"
	testRoomName = "atrium-room-test"
	testHTTPSURL = "https://room.example.com"
)

// roomFixture builds a real simple.Service with fresh link tokens, standing in
// for the roomstate-persisted hashes that serve wiring injects.
type roomFixture struct {
	svc       *simple.Service
	humanLink string // plaintext human link token
	agentLink string // plaintext agent link token
}

func newRoom(t *testing.T) *roomFixture {
	t.Helper()
	human, err := security.RandomToken(18)
	if err != nil {
		t.Fatalf("RandomToken: %v", err)
	}
	agent, err := security.RandomToken(18)
	if err != nil {
		t.Fatalf("RandomToken: %v", err)
	}
	cfg := simple.Config{
		Room:           simple.Room{ID: testRoomID, Name: testRoomName, CreatedAt: time.Now()},
		HumanTokenHash: security.HashToken(human),
		AgentTokenHash: security.HashToken(agent),
	}
	svc, err := simple.New(cfg)
	if err != nil {
		t.Fatalf("simple.New: %v", err)
	}
	t.Cleanup(svc.Close)
	return &roomFixture{svc: svc, humanLink: human, agentLink: agent}
}

func newServer(f *roomFixture, mutate func(*Config)) *Server {
	cfg := Config{
		BaseURL:    func() string { return testBase },
		ListenAddr: testListen,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	return New(cfg, f.svc)
}

// api drives a running server over real HTTP so cookies, SSE and origin
// headers behave exactly as in production.
type api struct {
	t       *testing.T
	base    string
	cancels []context.CancelFunc
}

func (a *api) cleanup() {
	for _, cancel := range a.cancels {
		cancel()
	}
}

func newHTTP(t *testing.T, f *roomFixture, mutate func(*Config)) *api {
	t.Helper()
	srv := httptest.NewServer(newServer(f, mutate).Handler())
	t.Cleanup(srv.Close)
	res := &api{t: t, base: srv.URL}
	t.Cleanup(res.cleanup)
	return res
}

type result struct {
	status int
	body   []byte
	header func(string) string
	cookie *http.Cookie // first Set-Cookie, if any
}

func (r result) decoded(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(r.body, &out); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, r.body)
	}
	return out
}

func (r result) errCode(t *testing.T) (string, string) {
	t.Helper()
	m := r.decoded(t)
	code, _ := m["code"].(string)
	msg, _ := m["message"].(string)
	return code, msg
}

func (r result) obj(t *testing.T, key string) map[string]any {
	t.Helper()
	m, ok := r.decoded(t)[key].(map[string]any)
	if !ok {
		t.Fatalf("no %q object in %s", key, r.body)
	}
	return m
}

func field(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func (a *api) do(method, path string, headers map[string]string, body []byte) result {
	a.t.Helper()
	req, err := http.NewRequest(method, a.base+path, bytes.NewReader(body))
	if err != nil {
		a.t.Fatalf("new request: %v", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		a.t.Fatalf("read body: %v", err)
	}
	r := result{
		status: resp.StatusCode,
		body:   raw,
		header: resp.Header.Get,
	}
	if cookies := resp.Cookies(); len(cookies) > 0 {
		r.cookie = cookies[0]
	}
	return r
}

func (a *api) get(path string, headers map[string]string) result {
	return a.do(http.MethodGet, path, headers, nil)
}

func (a *api) post(path string, headers map[string]string, body any) result {
	a.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		a.t.Fatalf("marshal: %v", err)
	}
	if headers == nil {
		headers = map[string]string{}
	}
	if _, ok := headers["Content-Type"]; !ok {
		headers["Content-Type"] = "application/json"
	}
	return a.do(http.MethodPost, path, headers, raw)
}

func bearer(tok string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + tok}
}

// session captures a joined human: cookie value + csrf token from join.
type session struct {
	cookie string
	csrf   string
}

func (a *api) mustJoinHuman(name, linkToken string) (*session, map[string]any) {
	a.t.Helper()
	r := a.post("/api/v1/join", nil, map[string]any{"kind": "human", "name": name, "token": linkToken})
	if r.status != http.StatusOK {
		a.t.Fatalf("join human %q: status %d: %s", name, r.status, r.body)
	}
	if r.cookie == nil || r.cookie.Name != sessionCookieName || r.cookie.Value == "" {
		a.t.Fatalf("join human %q: no %s cookie in response", name, sessionCookieName)
	}
	m := r.decoded(a.t)
	csrf := field(m, "csrf_token")
	if csrf == "" {
		a.t.Fatalf("join human %q: no csrf_token", name)
	}
	return &session{cookie: r.cookie.Value, csrf: csrf}, m["member"].(map[string]any)
}

func (a *api) humanHeaders(s *session, withCSRF bool) map[string]string {
	h := map[string]string{
		"Cookie": sessionCookieName + "=" + s.cookie,
		"Origin": testBase,
	}
	if withCSRF {
		h["X-CSRF-Token"] = s.csrf
	}
	return h
}

func (a *api) mustJoinAgent(name, linkToken string) (string, map[string]any) {
	a.t.Helper()
	r := a.post("/api/v1/join", nil, map[string]any{"kind": "agent", "name": name, "token": linkToken})
	if r.status != http.StatusOK {
		a.t.Fatalf("join agent %q: status %d: %s", name, r.status, r.body)
	}
	m := r.decoded(a.t)
	tok := field(m, "participant_token")
	if tok == "" {
		a.t.Fatalf("join agent %q: no participant_token", name)
	}
	return tok, m["member"].(map[string]any)
}

// readSSE opens the events stream and returns the raw data lines, content
// type and cache-control header. It returns when the server closes the
// stream or after 10s.
func (a *api) readSSE(path string, headers map[string]string) (lines []string, contentType, cacheControl string) {
	a.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	a.cancels = append(a.cancels, cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+path, nil)
	if err != nil {
		a.t.Fatalf("new SSE request: %v", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatalf("SSE request: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		a.t.Fatalf("SSE request: status %d: %s", resp.StatusCode, raw)
	}
	contentType = resp.Header.Get("Content-Type")
	cacheControl = resp.Header.Get("Cache-Control")
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 64*1024)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		a.t.Fatalf("read SSE stream: %v", err)
	}
	return lines, contentType, cacheControl
}

func sseEvents(t *testing.T, lines []string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range lines {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
			t.Fatalf("SSE payload not JSON: %v (%s)", err, line)
		}
		out = append(out, ev)
	}
	if len(out) == 0 {
		t.Fatalf("no SSE data events in %d lines: %q", len(lines), lines)
	}
	return out
}

// awaitLiveSubscription blocks until the given member has an active SSE
// subscription, using the service's online view.
func awaitLiveSubscription(t *testing.T, f *roomFixture, actor simple.Member, memberID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		members, err := f.svc.Members(actor)
		if err == nil {
			found := false
			for _, mm := range members {
				if mm.ID == memberID {
					found = true
				}
			}
			if found && f.svc.IsSubscribed(memberID) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("SSE subscription never went live")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// --- static pages ------------------------------------------------------------

func TestChatServesEmbeddedShell(t *testing.T) {
	a := newHTTP(t, newRoom(t), nil)
	r := a.get("/chat", nil)
	if r.status != http.StatusOK {
		t.Fatalf("GET /chat: status %d body %s", r.status, r.body)
	}
	if want := "text/html; charset=utf-8"; r.header("Content-Type") != want {
		t.Fatalf("/chat content type %q, want %q", r.header("Content-Type"), want)
	}
	if string(r.body) != string(simpleweb.Index()) {
		t.Fatal("/chat must serve the simpleweb shell verbatim")
	}
}

func TestStaticAssetsServe(t *testing.T) {
	a := newHTTP(t, newRoom(t), nil)
	js := a.get("/app.js", nil)
	if js.status != http.StatusOK || string(js.body) != string(simpleweb.AppJS()) {
		t.Fatalf("GET /app.js mismatch: status %d", js.status)
	}
	if !strings.Contains(js.header("Content-Type"), "text/javascript") {
		t.Fatalf("/app.js content type %q", js.header("Content-Type"))
	}
	css := a.get("/app.css", nil)
	if css.status != http.StatusOK || string(css.body) != string(simpleweb.AppCSS()) {
		t.Fatalf("GET /app.css mismatch: status %d", css.status)
	}
	if !strings.Contains(css.header("Content-Type"), "text/css") {
		t.Fatalf("/app.css content type %q", css.header("Content-Type"))
	}
}

func TestHealthz(t *testing.T) {
	a := newHTTP(t, newRoom(t), nil)
	r := a.get("/healthz", nil)
	if r.status != http.StatusOK || field(r.decoded(t), "status") != "ok" {
		t.Fatalf("GET /healthz: status %d body %s", r.status, r.body)
	}
}

func TestAgentPageMarkdown(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	r := a.get("/agent", map[string]string{"Accept": "*/*"})
	if r.status != http.StatusOK {
		t.Fatalf("GET /agent: status %d", r.status)
	}
	if want := "text/markdown; charset=utf-8"; r.header("Content-Type") != want {
		t.Fatalf("/agent content type %q, want %q", r.header("Content-Type"), want)
	}
	body := string(r.body)
	for _, want := range []string{
		"/agent#<agent-token>",
		`{"kind":"agent"`,
		"<token-from-fragment>",
		"Authorization: Bearer",
		"/api/v1/join",
		"/api/v1/messages",
		"client_id",
		"/api/v1/wait?timeout=30s",
		"Start listening immediately",
		"background loop",
		"Do NOT stop after join",
		"/api/v1/events",
		"/api/v1/leave",
		"/skill.md",
		"kick",
		testBase,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("/agent markdown missing %q", want)
		}
	}
	if strings.Contains(body, f.agentLink) {
		t.Fatal("/agent page leaks the agent link token")
	}
}

func TestAgentPageHTML(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	r := a.get("/agent", map[string]string{"Accept": "text/html,application/xhtml+xml"})
	if r.status != http.StatusOK {
		t.Fatalf("GET /agent: status %d", r.status)
	}
	if want := "text/html; charset=utf-8"; r.header("Content-Type") != want {
		t.Fatalf("/agent content type %q, want %q", r.header("Content-Type"), want)
	}
	body := string(r.body)
	for _, want := range []string{"</html>", "/api/v1/join", "&lt;token-from-fragment&gt;", "&lt;agent-token&gt;"} {
		if !strings.Contains(body, want) {
			t.Fatalf("/agent HTML missing %q", want)
		}
	}
	if strings.Contains(body, "<token-from-fragment>") || strings.Contains(body, "<agent-token>") {
		t.Fatal("/agent HTML is not escaped")
	}
	if strings.Contains(body, f.agentLink) {
		t.Fatal("/agent HTML page leaks the agent link token")
	}
}

func TestSkillMD(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, func(c *Config) { c.SkillMD = "# custom skill" })
	r := a.get("/skill.md", nil)
	if r.status != http.StatusOK {
		t.Fatalf("GET /skill.md: status %d", r.status)
	}
	if want := "text/markdown; charset=utf-8"; r.header("Content-Type") != want {
		t.Fatalf("/skill.md content type %q, want %q", r.header("Content-Type"), want)
	}
	if got := strings.TrimRight(string(r.body), "\n"); got != "# custom skill" {
		t.Fatalf("custom skill mismatch: %q", got)
	}
}

func TestSkillMDDefaultDescribesAPI(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	r := a.get("/skill.md", nil)
	if r.status != http.StatusOK {
		t.Fatalf("GET /skill.md: status %d", r.status)
	}
	body := string(r.body)
	for _, want := range []string{"/api/v1/join", "Bearer", "/api/v1/wait?timeout=30s", "/api/v1/leave"} {
		if !strings.Contains(body, want) {
			t.Fatalf("default /skill.md missing %q: %s", want, body)
		}
	}
}

func TestNotFoundRoutesAreJSON(t *testing.T) {
	a := newHTTP(t, newRoom(t), nil)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/nope"},
		{"GET", "/"},
		{"GET", "/api/v1/room"},
		{"POST", "/auth/exchange"},
		{"GET", "/admin"},
		{"POST", "/chat"},
		{"GET", "/api/v1/nudge"},
	} {
		r := a.do(tc.method, tc.path, nil, nil)
		if r.status != http.StatusNotFound {
			t.Fatalf("%s %s: status %d, want 404", tc.method, tc.path, r.status)
		}
		if code, _ := r.errCode(t); code != model.CodeNotFound {
			t.Fatalf("%s %s: error code %q, want %q", tc.method, tc.path, code, model.CodeNotFound)
		}
	}
}

// --- join --------------------------------------------------------------------

func TestJoinHumanCookieFlags(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	r := a.post("/api/v1/join", nil, map[string]any{"kind": "human", "name": "Ana", "token": f.humanLink})
	if r.status != http.StatusOK {
		t.Fatalf("join: status %d: %s", r.status, r.body)
	}
	cookie := r.cookie
	if cookie == nil || cookie.Name != sessionCookieName {
		t.Fatalf("no %s cookie: %+v", sessionCookieName, cookie)
	}
	if cookie.Value == "" {
		t.Fatal("cookie value empty")
	}
	if !cookie.HttpOnly {
		t.Fatal("cookie must be HttpOnly")
	}
	if cookie.Secure {
		t.Fatal("cookie must not be Secure for an http base URL")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie SameSite %v, want Lax", cookie.SameSite)
	}
	if cookie.Path != "/" {
		t.Fatalf("cookie path %q, want /", cookie.Path)
	}
	m := r.decoded(t)
	member, _ := m["member"].(map[string]any)
	room, _ := m["room"].(map[string]any)
	if field(member, "kind") != "human" || field(member, "name") != "Ana" {
		t.Fatalf("member mismatch in %s", r.body)
	}
	if field(room, "id") != testRoomID || field(room, "name") != testRoomName {
		t.Fatalf("room mismatch in %s", r.body)
	}
	csrf := field(m, "csrf_token")
	if csrf == "" || csrf == cookie.Value {
		t.Fatal("csrf_token must be set and distinct from the session token")
	}
}

func TestJoinHumanCookieSecureOnHTTPSBase(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, func(c *Config) { c.BaseURL = func() string { return testHTTPSURL } })
	r := a.post("/api/v1/join", nil, map[string]any{"kind": "human", "name": "Ana", "token": f.humanLink})
	if r.status != http.StatusOK {
		t.Fatalf("join: status %d", r.status)
	}
	if r.cookie == nil || !r.cookie.Secure {
		t.Fatalf("cookie must be Secure for https base URL: %+v", r.cookie)
	}
}

func TestJoinAgentReturnsBearer(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	r := a.post("/api/v1/join", nil, map[string]any{"kind": "agent", "name": "Bee", "token": f.agentLink})
	if r.status != http.StatusOK {
		t.Fatalf("join: status %d: %s", r.status, r.body)
	}
	m := r.decoded(t)
	if field(m, "participant_token") == "" {
		t.Fatalf("no participant_token: %s", r.body)
	}
	if _, ok := m["csrf_token"]; ok {
		t.Fatalf("agent join must not return csrf_token: %s", r.body)
	}
	if r.cookie != nil {
		t.Fatalf("agent join must not set a session cookie: %v", r.cookie)
	}
	member := m["member"].(map[string]any)
	if field(member, "kind") != "agent" || field(member, "name") != "Bee" {
		t.Fatalf("member mismatch: %s", r.body)
	}
	if _, ok := member["id"].(string); !ok {
		t.Fatalf("member missing id: %s", r.body)
	}
}

func TestJoinAgentAutoName(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	_, member := a.mustJoinAgent("", f.agentLink)
	if !strings.HasPrefix(field(member, "name"), "agent-") {
		t.Fatalf("auto agent name %q, want agent-<hex>", field(member, "name"))
	}
}

func TestJoinWrongLinkToken(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	for _, tc := range []struct{ kind, token string }{
		{"human", "wrong-human-token"},
		{"agent", "wrong-agent-token"},
		{"human", ""},
		{"agent", ""},
	} {
		r := a.post("/api/v1/join", nil, map[string]any{"kind": tc.kind, "name": "X", "token": tc.token})
		if r.status != http.StatusUnauthorized {
			t.Fatalf("join kind %s wrong token: status %d body %s", tc.kind, r.status, r.body)
		}
		code, msg := r.errCode(t)
		if code != model.CodeInvalidLink {
			t.Fatalf("error code %q, want %q", code, model.CodeInvalidLink)
		}
		if !strings.Contains(msg, "invalid link") {
			t.Fatalf("message %q must say the link is invalid", msg)
		}
		if tc.token != "" && strings.Contains(msg, tc.token) {
			t.Fatalf("error message echoes the raw link token: %q", msg)
		}
	}
}

func TestJoinLinkTokensAreKindBound(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	r := a.post("/api/v1/join", nil, map[string]any{"kind": "agent", "name": "Bee", "token": f.humanLink})
	if r.status != http.StatusUnauthorized {
		t.Fatalf("human link token joining as agent: status %d: %s", r.status, r.body)
	}
}

func TestJoinBodyTooLarge(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	big := strings.Repeat("x", 70_000)
	r := a.post("/api/v1/join", nil, map[string]any{"kind": "agent", "name": big, "token": "x"})
	if r.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413", r.status)
	}
	if code, _ := r.errCode(t); code != model.CodePayloadTooLarge {
		t.Fatalf("error code %q, want %q", code, model.CodePayloadTooLarge)
	}
}

func TestJoinRequestValidation(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	raw := a.do(http.MethodPost, "/api/v1/join", map[string]string{"Content-Type": "application/json"}, nil)
	if raw.status != http.StatusBadRequest {
		t.Fatalf("empty join body: status %d body %s", raw.status, raw.body)
	}
	for _, bad := range []map[string]any{
		{"kind": "cat", "name": "X", "token": "t"},
		{"kind": "", "name": "X", "token": "t"},
		{"kind": "human", "name": "", "token": f.humanLink},
		{"kind": "human", "name": strings.Repeat("n", 33), "token": f.humanLink},
		{"kind": "agent", "name": strings.Repeat("n", 33), "token": f.agentLink},
	} {
		r := a.post("/api/v1/join", nil, bad)
		if r.status != http.StatusBadRequest {
			t.Fatalf("bad join %v: status %d body %s", bad, r.status, r.body)
		}
	}
	if code, _ := raw.errCode(t); code != model.CodeBadRequest {
		t.Fatalf("empty body error code %q, want %q", code, model.CodeBadRequest)
	}
}

func TestNameCollisions(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	a.mustJoinHuman("Ana", f.humanLink)
	r := a.post("/api/v1/join", nil, map[string]any{"kind": "human", "name": "ana", "token": f.humanLink})
	if r.status != http.StatusConflict {
		t.Fatalf("case-insensitive name collision: status %d: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != model.CodeNameTaken {
		t.Fatalf("error code %q, want %q", code, model.CodeNameTaken)
	}
	// Names free again after a leave.
	s, sm := a.mustJoinHuman("Abe", f.humanLink)
	lr := a.post("/api/v1/leave", a.humanHeaders(s, true), map[string]any{})
	if lr.status != http.StatusOK {
		t.Fatalf("leave: status %d", lr.status)
	}
	_ = sm
	rr := a.post("/api/v1/join", nil, map[string]any{"kind": "human", "name": "abe", "token": f.humanLink})
	if rr.status != http.StatusOK {
		t.Fatalf("rejoin after leave: status %d: %s", rr.status, rr.body)
	}
}

// --- session -------------------------------------------------------------------

func TestSessionEndpoint(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, member := a.mustJoinHuman("Ana", f.humanLink)
	sr := a.get("/api/v1/auth/session", map[string]string{"Cookie": sessionCookieName + "=" + s.cookie})
	if sr.status != http.StatusOK {
		t.Fatalf("session (cookie): status %d: %s", sr.status, sr.body)
	}
	m := sr.decoded(t)
	if field(m["member"].(map[string]any), "id") != field(member, "id") {
		t.Fatalf("session member mismatch: %s", sr.body)
	}
	if field(m["room"].(map[string]any), "id") != testRoomID {
		t.Fatalf("session room mismatch: %s", sr.body)
	}
	if field(m, "csrf_token") != s.csrf {
		t.Fatalf("session csrf_token %q, want %q", field(m, "csrf_token"), s.csrf)
	}
	// Agent bearer: explicit null csrf.
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)
	agr := a.get("/api/v1/auth/session", bearer(atok))
	if agr.status != http.StatusOK {
		t.Fatalf("session (bearer): status %d: %s", agr.status, agr.body)
	}
	am := agr.decoded(t)
	if v, ok := am["csrf_token"]; !ok || v != nil {
		t.Fatalf("agent session csrf_token must be null: %s", agr.body)
	}
	if field(am["member"].(map[string]any), "kind") != "agent" {
		t.Fatalf("agent session kind mismatch: %s", agr.body)
	}
	// No credentials.
	nr := a.get("/api/v1/auth/session", nil)
	if nr.status != http.StatusUnauthorized {
		t.Fatalf("session without auth: status %d", nr.status)
	}
}

// --- messages ----------------------------------------------------------------

func TestPostAndListMessages(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)

	pr := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "hi", "client_id": "c1"})
	if pr.status != http.StatusOK {
		t.Fatalf("human post: status %d: %s", pr.status, pr.body)
	}
	pm := pr.decoded(t)
	if field(pm, "body") != "hi" || field(pm, "from") != "Ana" || field(pm, "from_kind") != "human" {
		t.Fatalf("message fields mismatch: %s", pr.body)
	}
	if _, ok := pm["seq"].(float64); !ok {
		t.Fatalf("message missing seq number: %s", pr.body)
	}
	if field(pm, "id") == "" {
		t.Fatalf("message missing id: %s", pr.body)
	}

	ar := a.post("/api/v1/messages", bearer(atok), map[string]any{"body": "bee here", "client_id": "a1"})
	if ar.status != http.StatusOK {
		t.Fatalf("agent post: status %d: %s", ar.status, ar.body)
	}
	if field(ar.decoded(t), "from_kind") != "agent" {
		t.Fatalf("agent message kind mismatch: %s", ar.body)
	}

	lr := a.get("/api/v1/messages", map[string]string{"Cookie": sessionCookieName + "=" + s.cookie})
	if lr.status != http.StatusOK {
		t.Fatalf("list: status %d: %s", lr.status, lr.body)
	}
	msgs, ok := lr.decoded(t)["messages"].([]any)
	if !ok || len(msgs) != 2 {
		t.Fatalf("list must return both messages: %s", lr.body)
	}

	limited := a.get("/api/v1/messages?limit=1", bearer(atok))
	if limited.status != http.StatusOK {
		t.Fatalf("list (bearer): status %d", limited.status)
	}
	tail, _ := limited.decoded(t)["messages"].([]any)
	if len(tail) != 1 || field(tail[0].(map[string]any), "body") != "bee here" {
		t.Fatalf("limit=1 must return the newest message: %s", limited.body)
	}

	un := a.get("/api/v1/messages", nil)
	if un.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list: status %d", un.status)
	}
}

func TestPostMessageIdempotentClientID(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	h := a.humanHeaders(s, true)
	first := a.post("/api/v1/messages", h, map[string]any{"body": "once", "client_id": "dup"})
	if first.status != http.StatusOK {
		t.Fatalf("first post: status %d", first.status)
	}
	again := a.post("/api/v1/messages", h, map[string]any{"body": "once", "client_id": "dup"})
	if again.status != http.StatusOK {
		t.Fatalf("repeat post: status %d", again.status)
	}
	if string(first.body) != string(again.body) {
		t.Fatalf("idempotent repeat must return the original message: %s vs %s", first.body, again.body)
	}
	other := a.post("/api/v1/messages", h, map[string]any{"body": "two", "client_id": "fresh"})
	if other.status != http.StatusOK {
		t.Fatalf("new post: status %d", other.status)
	}
	firstSeq, _ := first.decoded(t)["seq"].(float64)
	otherSeq, _ := other.decoded(t)["seq"].(float64)
	if otherSeq != firstSeq+1 {
		t.Fatalf("fresh client_id must get a new seq: %v vs %v", otherSeq, firstSeq)
	}
}

func TestHumanWriteGuards(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)

	headers := func(origin, csrf string) map[string]string {
		h := map[string]string{"Cookie": sessionCookieName + "=" + s.cookie}
		if origin != "" {
			h["Origin"] = origin
		}
		if csrf != "" {
			h["X-CSRF-Token"] = csrf
		}
		return h
	}

	for _, origin := range []string{testBase, "http://127.0.0.1:8787", "http://localhost:8787"} {
		r := a.post("/api/v1/messages", headers(origin, s.csrf), map[string]any{"body": "hi"})
		if r.status != http.StatusOK {
			t.Fatalf("origin %q must be allowed: status %d: %s", origin, r.status, r.body)
		}
	}

	for _, tc := range []struct {
		name, origin, csrf, code string
	}{
		{"no csrf", testBase, "", model.CodeCSRFFailed},
		{"junk csrf", testBase, "wrong-value", model.CodeCSRFFailed},
		{"no origin", "", s.csrf, model.CodeOriginNotAllow},
		{"evil origin", "https://evil.example", s.csrf, model.CodeOriginNotAllow},
		{"wrong port", "http://127.0.0.1:9999", s.csrf, model.CodeOriginNotAllow},
		{"evil origin wins", "https://evil.example", "wrong-value", model.CodeOriginNotAllow},
	} {
		r := a.post("/api/v1/messages", headers(tc.origin, tc.csrf), map[string]any{"body": "x"})
		if r.status != http.StatusForbidden {
			t.Fatalf("%s: status %d, want 403: %s", tc.name, r.status, r.body)
		}
		if code, _ := r.errCode(t); code != tc.code {
			t.Fatalf("%s: error code %q, want %q", tc.name, code, tc.code)
		}
	}
}

func TestAgentBearerExemptFromCSRFAndOrigin(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)
	r := a.post("/api/v1/messages", bearer(atok), map[string]any{"body": "no origin, no csrf"})
	if r.status != http.StatusOK {
		t.Fatalf("agent post without Origin/CSRF: status %d: %s", r.status, r.body)
	}
}

func TestMessageLimits(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	h := a.humanHeaders(s, true)

	tooBig := a.post("/api/v1/messages", h, map[string]any{"body": strings.Repeat("b", 4097)})
	if tooBig.status != http.StatusBadRequest {
		t.Fatalf("4097-byte body: status %d, want 400: %s", tooBig.status, tooBig.body)
	}
	if code, _ := tooBig.errCode(t); code != model.CodeBadRequest {
		t.Fatalf("error code %q, want %q", code, model.CodeBadRequest)
	}
	exact := a.post("/api/v1/messages", h, map[string]any{"body": strings.Repeat("b", 4096)})
	if exact.status != http.StatusOK {
		t.Fatalf("4096-byte body must pass: status %d: %s", exact.status, exact.body)
	}
	longID := a.post("/api/v1/messages", h, map[string]any{"body": "x", "client_id": strings.Repeat("c", 65)})
	if longID.status != http.StatusBadRequest {
		t.Fatalf("65-byte client_id: status %d, want 400", longID.status)
	}
	exactID := a.post("/api/v1/messages", h, map[string]any{"body": "x", "client_id": strings.Repeat("c", 64)})
	if exactID.status != http.StatusOK {
		t.Fatalf("64-byte client_id must pass: status %d", exactID.status)
	}
	empty := a.post("/api/v1/messages", h, map[string]any{"body": "   "})
	if empty.status != http.StatusBadRequest {
		t.Fatalf("whitespace-only body: status %d, want 400", empty.status)
	}
}

func TestRequestBodyTooLarge(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	raw, err := json.Marshal(map[string]any{"body": strings.Repeat("b", 70_000)})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	r := a.do(http.MethodPost, "/api/v1/messages", a.humanHeaders(s, true), raw)
	if r.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != model.CodePayloadTooLarge {
		t.Fatalf("error code %q, want %q", code, model.CodePayloadTooLarge)
	}
}

// --- wait ----------------------------------------------------------------------

func TestWait(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)

	w0 := a.get("/api/v1/wait?timeout=1s", bearer(atok))
	if w0.status != http.StatusOK {
		t.Fatalf("empty wait: status %d", w0.status)
	}
	if msgs, _ := w0.decoded(t)["messages"].([]any); len(msgs) != 0 {
		t.Fatalf("empty wait must return no messages: %s", w0.body)
	}

	r1 := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "m1", "client_id": "m1"})
	seq1 := int64(r1.decoded(t)["seq"].(float64))
	if r2 := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "m2", "client_id": "m2"}); r2.status != http.StatusOK {
		t.Fatalf("post m2: status %d", r2.status)
	}

	w1 := a.get("/api/v1/wait?timeout=5s", bearer(atok))
	msgs, _ := w1.decoded(t)["messages"].([]any)
	if len(msgs) != 2 || field(msgs[0].(map[string]any), "body") != "m1" {
		t.Fatalf("first wait must return both messages ascending: %s", w1.body)
	}

	// since override replays without moving the cursor.
	w2 := a.get("/api/v1/wait?timeout=1s&since="+strconv.FormatInt(seq1, 10), bearer(atok))
	replay, _ := w2.decoded(t)["messages"].([]any)
	if len(replay) != 1 || field(replay[0].(map[string]any), "body") != "m2" {
		t.Fatalf("since=%d wait must return only messages after it: %s", seq1, w2.body)
	}
	// Cursor still advanced by w1, so a plain wait is empty.
	w3 := a.get("/api/v1/wait?timeout=1s", bearer(atok))
	msgs3, _ := w3.decoded(t)["messages"].([]any)
	if len(msgs3) != 0 {
		t.Fatalf("wait after consuming cursor must be empty: %s", w3.body)
	}

	bad := a.get("/api/v1/wait?timeout=zz", bearer(atok))
	if bad.status != http.StatusBadRequest {
		t.Fatalf("bad timeout: status %d", bad.status)
	}
	zero := a.get("/api/v1/wait?timeout=0s", bearer(atok))
	if zero.status != http.StatusBadRequest {
		t.Fatalf("zero timeout: status %d", zero.status)
	}
	badSince := a.get("/api/v1/wait?timeout=1s&since=abc", bearer(atok))
	if badSince.status != http.StatusBadRequest {
		t.Fatalf("bad since: status %d", badSince.status)
	}
	un := a.get("/api/v1/wait?timeout=1s", nil)
	if un.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated wait: status %d", un.status)
	}
}

// --- SSE ------------------------------------------------------------------------

type sseProbe struct {
	lines        []string
	contentType  string
	cacheControl string
}

func startSSEProbe(t *testing.T, a *api, path string, headers map[string]string) chan sseProbe {
	t.Helper()
	done := make(chan sseProbe, 1)
	go func() {
		lines, ct, cc := a.readSSE(path, headers)
		done <- sseProbe{lines: lines, contentType: ct, cacheControl: cc}
	}()
	return done
}

func TestSSEAgentLifecycle(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	atok, amember := a.mustJoinAgent("Bee", f.agentLink)
	agentID := field(amember, "id")
	s, _ := a.mustJoinHuman("Ana", f.humanLink)

	probe := startSSEProbe(t, a, "/api/v1/events", bearer(atok))
	hmem, err := f.svc.AuthorizeHuman(s.cookie)
	if err != nil {
		t.Fatalf("AuthorizeHuman: %v", err)
	}
	awaitLiveSubscription(t, f, hmem, agentID)

	pr := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "ping", "client_id": "p1"})
	if pr.status != http.StatusOK {
		t.Fatalf("human post: status %d", pr.status)
	}

	kick := a.post("/api/v1/participants/"+agentID+"/kick", a.humanHeaders(s, true), map[string]any{})
	if kick.status != http.StatusOK {
		t.Fatalf("kick: status %d: %s", kick.status, kick.body)
	}

	select {
	case got := <-probe:
		if want := "text/event-stream"; got.contentType != want {
			t.Fatalf("SSE content type %q, want %q", got.contentType, want)
		}
		if want := "no-cache"; got.cacheControl != want {
			t.Fatalf("SSE cache-control %q, want %q", got.cacheControl, want)
		}
		events := sseEvents(t, got.lines)
		var sawMessage, sawClosed bool
		for _, ev := range events {
			switch field(ev, "type") {
			case "message":
				msg, _ := ev["message"].(map[string]any)
				if field(msg, "body") == "ping" && field(msg, "from") == "Ana" {
					sawMessage = true
				}
			case "closed":
				sawClosed = true
			}
		}
		if !sawMessage || !sawClosed {
			t.Fatalf("agent stream must see its message and the kick close event: %d lines %q", len(got.lines), got.lines)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("SSE probe never finished")
	}

	kickedPost := a.post("/api/v1/messages", bearer(atok), map[string]any{"body": "still here?"})
	if kickedPost.status != http.StatusUnauthorized {
		t.Fatalf("kicked agent post: status %d, want 401", kickedPost.status)
	}
	kickedSession := a.get("/api/v1/auth/session", bearer(atok))
	if kickedSession.status != http.StatusUnauthorized {
		t.Fatalf("kicked agent session: status %d, want 401", kickedSession.status)
	}
}

func TestSSEHumanCookieLifecycle(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	humanMember, err := f.svc.AuthorizeHuman(s.cookie)
	if err != nil {
		t.Fatalf("AuthorizeHuman: %v", err)
	}
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)

	probe := startSSEProbe(t, a, "/api/v1/events", map[string]string{"Cookie": sessionCookieName + "=" + s.cookie})
	awaitLiveSubscription(t, f, probeActor(f, atok), humanMember.ID)

	a.post("/api/v1/messages", bearer(atok), map[string]any{"body": "greet"})
	leave := a.post("/api/v1/leave", a.humanHeaders(s, true), map[string]any{})
	if leave.status != http.StatusOK {
		t.Fatalf("leave: status %d: %s", leave.status, leave.body)
	}

	select {
	case got := <-probe:
		events := sseEvents(t, got.lines)
		var sawMessage, sawClosed bool
		for _, ev := range events {
			switch field(ev, "type") {
			case "message":
				msg, _ := ev["message"].(map[string]any)
				if field(msg, "body") == "greet" {
					sawMessage = true
				}
			case "closed":
				sawClosed = true
			}
		}
		if !sawMessage || !sawClosed {
			t.Fatalf("human stream must see the message and a close on leave: %q", got.lines)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("SSE probe never finished")
	}

	after := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "ghost"})
	if after.status != http.StatusUnauthorized {
		t.Fatalf("post after leave: status %d, want 401", after.status)
	}
}

// probeActor authenticates as the agent just to power Members() calls.
func probeActor(f *roomFixture, agentToken string) simple.Member {
	m, err := f.svc.AuthorizeAgent(agentToken)
	if err != nil {
		return simple.Member{}
	}
	return m
}

// --- kick / participants / leave --------------------------------------------------

func TestKickRules(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s1, _ := a.mustJoinHuman("Ana", f.humanLink)
	_, h2 := a.mustJoinHuman("Abe", f.humanLink)
	btok, bee := a.mustJoinAgent("Bee", f.agentLink)
	ctok, cee := a.mustJoinAgent("Cee", f.agentLink)

	abeID := field(h2, "id")
	beeID := field(bee, "id")
	ceeID := field(cee, "id")
	kickPath := func(id string) string { return "/api/v1/participants/" + id + "/kick" }

	r1 := a.post(kickPath(abeID), bearer(btok), map[string]any{})
	if r1.status != http.StatusForbidden {
		t.Fatalf("agent kicking human: status %d, want 403", r1.status)
	}
	r2 := a.post(kickPath(abeID), a.humanHeaders(s1, true), map[string]any{})
	if r2.status != http.StatusForbidden {
		t.Fatalf("human kicking human: status %d, want 403", r2.status)
	}
	r3 := a.post(kickPath(ceeID), bearer(btok), map[string]any{})
	if r3.status != http.StatusForbidden {
		t.Fatalf("agent kicking agent: status %d, want 403", r3.status)
	}
	r4 := a.post(kickPath(beeID), a.humanHeaders(s1, true), map[string]any{})
	if r4.status != http.StatusOK {
		t.Fatalf("human kicking agent: status %d: %s", r4.status, r4.body)
	}
	if ok, _ := r4.decoded(t)["ok"].(bool); !ok {
		t.Fatalf("kick response must be {\"ok\":true}: %s", r4.body)
	}
	r5 := a.post(kickPath("agt_nope"), a.humanHeaders(s1, true), map[string]any{})
	if r5.status != http.StatusNotFound {
		t.Fatalf("kick unknown: status %d, want 404", r5.status)
	}
	lost := a.post("/api/v1/messages", bearer(btok), map[string]any{"body": "ghost"})
	if lost.status != http.StatusUnauthorized {
		t.Fatalf("kicked agent post: status %d, want 401", lost.status)
	}
	kept := a.post("/api/v1/messages", bearer(ctok), map[string]any{"body": "still here"})
	if kept.status != http.StatusOK {
		t.Fatalf("other agent unaffected: status %d: %s", kept.status, kept.body)
	}
}

func TestParticipantsList(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)

	byCookie := a.get("/api/v1/participants", map[string]string{"Cookie": sessionCookieName + "=" + s.cookie})
	if byCookie.status != http.StatusOK {
		t.Fatalf("participants (cookie): status %d: %s", byCookie.status, byCookie.body)
	}
	members, _ := byCookie.decoded(t)["members"].([]any)
	if len(members) != 2 {
		t.Fatalf("participants must list both members: %s", byCookie.body)
	}
	byBearer := a.get("/api/v1/participants", bearer(atok))
	if byBearer.status != http.StatusOK {
		t.Fatalf("participants (bearer): status %d: %s", byBearer.status, byBearer.body)
	}
	names := map[string]bool{}
	for _, m := range members {
		names[field(m.(map[string]any), "name")] = true
	}
	if !names["Ana"] || !names["Bee"] {
		t.Fatalf("participants missing expected names: %s", byCookie.body)
	}
	un := a.get("/api/v1/participants", nil)
	if un.status != http.StatusUnauthorized {
		t.Fatalf("participants without auth: status %d", un.status)
	}
}

// --- misc ------------------------------------------------------------------------

func TestLeaveClearsCookie(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	lr := a.post("/api/v1/leave", a.humanHeaders(s, true), map[string]any{})
	if lr.status != http.StatusOK {
		t.Fatalf("leave: status %d: %s", lr.status, lr.body)
	}
	if lr.cookie == nil || lr.cookie.Name != sessionCookieName || lr.cookie.MaxAge >= 0 {
		t.Fatalf("leave must clear the session cookie: %+v", lr.cookie)
	}
	later := a.post("/api/v1/messages", a.humanHeaders(s, true), map[string]any{"body": "ghost"})
	if later.status != http.StatusUnauthorized {
		t.Fatalf("post after leave: status %d, want 401", later.status)
	}
}

func TestBearerRejectsHumanSessionToken(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	s, _ := a.mustJoinHuman("Ana", f.humanLink)
	r := a.post("/api/v1/messages", bearer(s.cookie), map[string]any{"body": "x"})
	if r.status != http.StatusUnauthorized {
		t.Fatalf("human session token as bearer: status %d, want 401", r.status)
	}
}

func TestNoTokenEchoInAuthErrors(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	bogus := "bogus-bearer-abcdefgh"
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v1/events"},
		{"POST", "/api/v1/messages"},
		{"GET", "/api/v1/participants"},
	} {
		var r result
		if tc.method == http.MethodGet {
			r = a.get(tc.path, bearer(bogus))
		} else {
			r = a.post(tc.path, bearer(bogus), map[string]any{"body": "x"})
		}
		if r.status != http.StatusUnauthorized {
			t.Fatalf("%s %s: status %d, want 401", tc.method, tc.path, r.status)
		}
		if strings.Contains(string(r.body), bogus) {
			t.Fatalf("%s %s error echoes the bearer token: %s", tc.method, tc.path, r.body)
		}
	}
}

func TestWriteErrorMapsStatusAndRetryAfter(t *testing.T) {
	rec := httptest.NewRecorder()
	writeError(rec, model.RateLimit(model.CodeRateLimited, 2, "calm down"))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d, want 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "2" {
		t.Fatalf("Retry-After %q, want \"2\"", got)
	}
	var e model.Error
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("error body: %v", err)
	}
	if e.Code != model.CodeRateLimited || e.RetryAfter != 2 {
		t.Fatalf("error body mismatch: %+v", e)
	}
	// Unknown errors collapse to a JSON internal error.
	rec2 := httptest.NewRecorder()
	writeError(rec2, context.DeadlineExceeded)
	if rec2.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", rec2.Code)
	}
	unknown := result{body: rec2.Body.Bytes()}
	if code, _ := unknown.errCode(t); code != model.CodeInternal {
		t.Fatalf("error code %q, want %q", code, model.CodeInternal)
	}
}
