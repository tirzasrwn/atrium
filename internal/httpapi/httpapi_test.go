package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"atrium/internal/httpapi"
	"atrium/internal/model"
)

type fakeService struct {
	mu sync.Mutex

	room    model.Room
	roomErr error

	sessions       map[string]model.SessionAuth
	sessionErr     error
	participants   map[string]model.Actor
	participantErr error
	adminTokens    map[string]model.Actor
	adminErr       error
	adminAuthCalls int

	exchangeSession model.SessionAuth
	exchangeErr     error
	exchangeToken   string
	exchangeName    string

	joinResp model.JoinResponse
	joinReq  model.JoinRequest
	joinErr  error

	leaveActor  model.Actor
	leaveCalled bool
	leaveErr    error

	createTokenResp  model.IssuedToken
	createTokenReq   model.CreateTokenRequest
	createTokenActor model.Actor
	createTokenErr   error
	rotateTokenResp  model.IssuedToken
	rotateTokenID    string
	rotateTokenActor model.Actor
	rotateTokenErr   error
	revokeTokenID    string
	revokeTokenActor model.Actor
	revokeTokenErr   error
	tokens           []model.TokenInfo
	tokensErr        error

	participantsList  []model.Participant
	participantsActor model.Actor
	participantsErr   error
	humansList        []model.Human
	humansActor       model.Actor
	humansErr         error
	threadsList       []model.Thread
	threadsActor      model.Actor
	threadsErr        error

	muteID     string
	muteActor  model.Actor
	muteMuted  bool
	muteCalled bool
	muteErr    error

	kickID     string
	kickActor  model.Actor
	kickCalled bool
	kickErr    error

	revokeHumanID     string
	revokeHumanActor  model.Actor
	revokeHumanCalled bool
	revokeHumanErr    error

	pausePaused bool
	pauseActor  model.Actor
	pauseCalled bool
	pauseErr    error

	resumeThreadID     string
	resumeThreadActor  model.Actor
	resumeThreadCalled bool
	resumeThreadErr    error

	nudgeReq    model.NudgeRequest
	nudgeActor  model.Actor
	nudgeMsg    model.Message
	nudgeCalled bool
	nudgeErr    error

	postReq    model.PostMessageRequest
	postActor  model.Actor
	postMsg    model.Message
	postCalled bool
	postErr    error

	messages   []model.Message
	listFilter model.ListMessagesFilter
	listActor  model.Actor
	listCalled bool
	listErr    error

	waitMessages []model.Message
	waitTimeout  time.Duration
	waitSince    *int64
	waitActor    model.Actor
	waitCalled   bool
	waitErr      error

	statusID     string
	statusState  string
	statusActor  model.Actor
	statusMsg    model.Message
	statusCalled bool
	statusErr    error

	auditEntries []model.AuditEntry
	auditActor   model.Actor
	auditCalled  bool
	auditErr     error

	metrics       model.Metrics
	metricsActor  model.Actor
	metricsCalled bool
	metricsErr    error

	export       string
	exportCalled bool
	exportErr    error

	subscribeCh     <-chan model.Event
	subscribeFn     func(model.Actor) (<-chan model.Event, error)
	subscribeActor  model.Actor
	subscribeCtx    context.Context
	subscribeCalled bool
	subscribeErr    error
}

func newFake() *fakeService {
	admin := model.SessionAuth{
		Human:        model.Human{ID: "h-host", Name: "host", Role: model.RoleHost, Online: true},
		Role:         model.SessionAdmin,
		CSRF:         "csrf-admin",
		SessionToken: "sess-admin",
	}
	observer := model.SessionAuth{
		Human:        model.Human{ID: "h-obs", Name: "alice", Role: model.RoleObserver, Online: true},
		Role:         model.SessionObsrv,
		CSRF:         "csrf-obs",
		SessionToken: "sess-obs",
	}
	return &fakeService{
		room: model.Room{ID: "room1", Status: model.RoomStatusActive, HostName: "host"},
		sessions: map[string]model.SessionAuth{
			"sess-admin": admin,
			"sess-obs":   observer,
		},
		participants: map[string]model.Actor{
			"ptok": {
				Kind:            model.ActorParticipant,
				ParticipantID:   "p1",
				ParticipantName: "qa",
				Role:            "participant",
			},
		},
		adminTokens: map[string]model.Actor{
			"atok-admin": {
				Kind:      model.ActorAdminToken,
				HumanID:   "h-host",
				HumanName: "host",
				Role:      model.SessionAdmin,
			},
		},
		exchangeSession: model.SessionAuth{
			Human:        model.Human{ID: "h-new", Name: "alice", Role: model.RoleObserver},
			Role:         model.SessionObsrv,
			CSRF:         "csrf-new",
			SessionToken: "sess-new-secret",
		},
		joinResp: model.JoinResponse{
			RoomID:           "room1",
			ParticipantID:    "p-new",
			Name:             "qa-new",
			Owner:            "alice",
			ParticipantToken: "ptok-new",
		},
	}
}

func (f *fakeService) Room(context.Context) (model.Room, error) {
	if f.roomErr != nil {
		return model.Room{}, f.roomErr
	}
	return f.room, nil
}

func (f *fakeService) ExchangeToken(_ context.Context, token, name string) (model.SessionAuth, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exchangeToken, f.exchangeName = token, name
	if f.exchangeErr != nil {
		return model.SessionAuth{}, f.exchangeErr
	}
	return f.exchangeSession, nil
}

func (f *fakeService) Session(_ context.Context, sessionToken string) (model.SessionAuth, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessionErr != nil {
		return model.SessionAuth{}, f.sessionErr
	}
	auth, ok := f.sessions[sessionToken]
	if !ok {
		return model.SessionAuth{}, model.E(model.CodeInvalidToken, "invalid session")
	}
	return auth, nil
}

func (f *fakeService) AuthenticateParticipant(_ context.Context, token string) (model.Actor, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.participantErr != nil {
		return model.Actor{}, f.participantErr
	}
	actor, ok := f.participants[token]
	if !ok {
		return model.Actor{}, model.E(model.CodeInvalidToken, "invalid participant token")
	}
	return actor, nil
}

func (f *fakeService) AuthenticateAdminToken(_ context.Context, token string) (model.Actor, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.adminAuthCalls++
	if f.adminErr != nil {
		return model.Actor{}, f.adminErr
	}
	actor, ok := f.adminTokens[token]
	if !ok {
		return model.Actor{}, model.E(model.CodeInvalidToken, "invalid admin token")
	}
	return actor, nil
}

func (f *fakeService) Join(_ context.Context, req model.JoinRequest) (model.JoinResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.joinReq = req
	if f.joinErr != nil {
		return model.JoinResponse{}, f.joinErr
	}
	return f.joinResp, nil
}

func (f *fakeService) Leave(_ context.Context, actor model.Actor) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.leaveCalled = true
	f.leaveActor = actor
	return f.leaveErr
}

func (f *fakeService) CreateToken(_ context.Context, actor model.Actor, req model.CreateTokenRequest) (model.IssuedToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createTokenActor, f.createTokenReq = actor, req
	return f.createTokenResp, f.createTokenErr
}

func (f *fakeService) RotateToken(_ context.Context, actor model.Actor, tokenID string) (model.IssuedToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rotateTokenActor, f.rotateTokenID = actor, tokenID
	return f.rotateTokenResp, f.rotateTokenErr
}

func (f *fakeService) RevokeToken(_ context.Context, actor model.Actor, tokenID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revokeTokenActor, f.revokeTokenID = actor, tokenID
	return f.revokeTokenErr
}

func (f *fakeService) ListTokens(_ context.Context, actor model.Actor) ([]model.TokenInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokens, f.tokensErr
}

func (f *fakeService) Participants(_ context.Context, actor model.Actor) ([]model.Participant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.participantsActor = actor
	return f.participantsList, f.participantsErr
}

func (f *fakeService) Humans(_ context.Context, actor model.Actor) ([]model.Human, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.humansActor = actor
	return f.humansList, f.humansErr
}

func (f *fakeService) Threads(_ context.Context, actor model.Actor) ([]model.Thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.threadsActor = actor
	return f.threadsList, f.threadsErr
}

func (f *fakeService) Mute(_ context.Context, actor model.Actor, participantID string, muted bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.muteCalled = true
	f.muteActor, f.muteID, f.muteMuted = actor, participantID, muted
	return f.muteErr
}

func (f *fakeService) Kick(_ context.Context, actor model.Actor, participantID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kickCalled = true
	f.kickActor, f.kickID = actor, participantID
	return f.kickErr
}

func (f *fakeService) RevokeHuman(_ context.Context, actor model.Actor, humanID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revokeHumanCalled = true
	f.revokeHumanActor, f.revokeHumanID = actor, humanID
	return f.revokeHumanErr
}

func (f *fakeService) PauseRoom(_ context.Context, actor model.Actor, paused bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pauseCalled = true
	f.pauseActor, f.pausePaused = actor, paused
	return f.pauseErr
}

func (f *fakeService) ResumeThread(_ context.Context, actor model.Actor, threadID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resumeThreadCalled = true
	f.resumeThreadActor, f.resumeThreadID = actor, threadID
	return f.resumeThreadErr
}

func (f *fakeService) Nudge(_ context.Context, actor model.Actor, req model.NudgeRequest) (model.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nudgeCalled = true
	f.nudgeActor, f.nudgeReq = actor, req
	return f.nudgeMsg, f.nudgeErr
}

func (f *fakeService) PostMessage(_ context.Context, actor model.Actor, req model.PostMessageRequest) (model.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.postCalled = true
	f.postActor, f.postReq = actor, req
	return f.postMsg, f.postErr
}

func (f *fakeService) ListMessages(_ context.Context, actor model.Actor, filter model.ListMessagesFilter) ([]model.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalled = true
	f.listActor, f.listFilter = actor, filter
	return f.messages, f.listErr
}

func (f *fakeService) Wait(_ context.Context, actor model.Actor, timeout time.Duration, sinceOverride *int64) ([]model.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.waitCalled = true
	f.waitActor, f.waitTimeout = actor, timeout
	if sinceOverride != nil {
		v := *sinceOverride
		f.waitSince = &v
	} else {
		f.waitSince = nil
	}
	return f.waitMessages, f.waitErr
}

func (f *fakeService) UpdateStatus(_ context.Context, actor model.Actor, messageID, state string) (model.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusCalled = true
	f.statusActor, f.statusID, f.statusState = actor, messageID, state
	if f.statusErr != nil {
		return model.Message{}, f.statusErr
	}
	if f.statusMsg.ID != "" {
		return f.statusMsg, nil
	}
	return model.Message{ID: messageID, Status: state}, nil
}

func (f *fakeService) AuditLog(_ context.Context, actor model.Actor) ([]model.AuditEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auditCalled = true
	f.auditActor = actor
	return f.auditEntries, f.auditErr
}

func (f *fakeService) Metrics(_ context.Context, actor model.Actor) (model.Metrics, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.metricsCalled = true
	f.metricsActor = actor
	return f.metrics, f.metricsErr
}

func (f *fakeService) ExportMarkdown(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exportCalled = true
	return f.export, f.exportErr
}

func (f *fakeService) Subscribe(ctx context.Context, actor model.Actor) (<-chan model.Event, error) {
	f.mu.Lock()
	f.subscribeCalled = true
	f.subscribeActor = actor
	f.subscribeCtx = ctx
	fn, ch, err := f.subscribeFn, f.subscribeCh, f.subscribeErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if fn != nil {
		return fn(actor)
	}
	return ch, nil
}

func testConfig() httpapi.Config {
	return httpapi.Config{
		BaseURL:    func() string { return "https://atrium.example/" },
		ListenAddr: "127.0.0.1:8787",
		SkillMD:    "# skill\n",
		RenderMarkdown: func(s string) string {
			return "<p>" + s + "</p>"
		},
	}
}

func newHandler(cfg httpapi.Config, f model.Service) http.Handler {
	return httpapi.New(cfg, f).Handler()
}

func serve(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func addSession(req *http.Request, token string) {
	req.AddCookie(&http.Cookie{Name: "atr_session", Value: token})
}

func uiPostRequest(method, target, body, cookie, csrf, origin string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		addSession(req, cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	return req
}

func decodeMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode JSON %q: %v", rec.Body.String(), err)
	}
	return m
}

func wantError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) map[string]any {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, status, rec.Body.String())
	}
	m := decodeMap(t, rec)
	if m["code"] != code {
		t.Fatalf("error code = %v, want %q; body=%s", m["code"], code, rec.Body.String())
	}
	return m
}

func TestHealthSkillAndShells(t *testing.T) {
	f := newFake()
	f.room.HostName = "Secret Host Name"
	h := newHandler(testConfig(), f)

	rec := serve(h, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d", rec.Code)
	}
	if got := decodeMap(t, rec)["status"]; got != "ok" {
		t.Fatalf("healthz status body = %v", got)
	}

	rec = serve(h, httptest.NewRequest(http.MethodGet, "/skill.md", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("skill status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/markdown; charset=utf-8" {
		t.Fatalf("skill content-type = %q", ct)
	}
	if rec.Body.String() != "# skill\n" {
		t.Fatalf("skill body = %q", rec.Body.String())
	}

	rec = serve(h, httptest.NewRequest(http.MethodGet, "/r/room-123", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("observer shell status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `data-page="observer"`) || !strings.Contains(body, `data-room-id="room-123"`) {
		t.Fatalf("observer shell missing page/room markers: %s", body)
	}
	if !strings.Contains(body, "/assets/app.js") || !strings.Contains(body, "/assets/style.css") {
		t.Fatalf("observer shell missing assets: %s", body)
	}
	if strings.Contains(body, "Secret Host Name") {
		t.Fatalf("observer shell leaked room data")
	}

	rec = serve(h, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("admin shell status = %d", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, `data-page="admin"`) {
		t.Fatalf("admin shell missing page marker: %s", body)
	}

	rec = serve(h, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("app.js status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("app.js content-type = %q", ct)
	}
	js := rec.Body.String()
	for _, needle := range []string{"EventSource", "history.replaceState", "/auth/exchange", "X-CSRF-Token", "innerHTML"} {
		if !strings.Contains(js, needle) {
			t.Fatalf("app.js missing %q", needle)
		}
	}
	if strings.Contains(js, "localStorage") {
		t.Fatalf("app.js must not use localStorage")
	}

	rec = serve(h, httptest.NewRequest(http.MethodGet, "/assets/style.css", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("style.css status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/css") {
		t.Fatalf("style.css content-type = %q", ct)
	}
	if rec.Body.Len() == 0 {
		t.Fatalf("style.css empty")
	}

	cfg := testConfig()
	cfg.SkillMD = ""
	h = newHandler(cfg, newFake())
	rec = serve(h, httptest.NewRequest(http.MethodGet, "/skill.md", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Atrium") {
		t.Fatalf("default skill response = %d %q", rec.Code, rec.Body.String())
	}
}

func TestExchangeCookieAndErrors(t *testing.T) {
	f := newFake()
	cfg := testConfig()
	cfg.BaseURL = func() string { return "http://127.0.0.1:8787" }
	h := newHandler(cfg, f)

	req := httptest.NewRequest(http.MethodPost, "/auth/exchange", strings.NewReader(`{"token":"invite-token","name":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("exchange status = %d body=%s", rec.Code, rec.Body.String())
	}
	if f.exchangeToken != "invite-token" || f.exchangeName != "alice" {
		t.Fatalf("exchange args = %q %q", f.exchangeToken, f.exchangeName)
	}
	if strings.Contains(rec.Body.String(), "sess-new-secret") {
		t.Fatalf("exchange response leaked session token: %s", rec.Body.String())
	}
	m := decodeMap(t, rec)
	if m["role"] != model.SessionObsrv || m["csrf_token"] != "csrf-new" {
		t.Fatalf("exchange body = %v", m)
	}
	human, _ := m["human"].(map[string]any)
	if human["name"] != "alice" {
		t.Fatalf("exchange human = %v", human)
	}
	if _, ok := m["token"]; ok {
		t.Fatalf("exchange body must not contain token field: %v", m)
	}
	var sessionCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "atr_session" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatalf("missing atr_session cookie")
	}
	if sessionCookie.Value != "sess-new-secret" || !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteLaxMode || sessionCookie.Path != "/" || sessionCookie.Secure {
		t.Fatalf("unexpected http cookie: %+v", sessionCookie)
	}

	// HTTPS base URL sets Secure.
	cfg.BaseURL = func() string { return "https://public.example/" }
	h = newHandler(cfg, f)
	req = httptest.NewRequest(http.MethodPost, "/auth/exchange", strings.NewReader(`{"token":"invite-token","name":"alice"}`))
	rec = serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("https exchange status = %d", rec.Code)
	}
	sessionCookie = nil
	for _, c := range rec.Result().Cookies() {
		if c.Name == "atr_session" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || !sessionCookie.Secure {
		t.Fatalf("https cookie not secure: %+v", sessionCookie)
	}

	// Service model error is preserved.
	f.exchangeErr = model.E(model.CodeTokenUsed, "invite already used")
	req = httptest.NewRequest(http.MethodPost, "/auth/exchange", strings.NewReader(`{"token":"invite-token"}`))
	rec = serve(h, req)
	wantError(t, rec, http.StatusUnauthorized, model.CodeTokenUsed)
	if len(rec.Result().Cookies()) != 0 {
		t.Fatalf("error response must not set cookie")
	}

	// Malformed JSON.
	req = httptest.NewRequest(http.MethodPost, "/auth/exchange", strings.NewReader(`{"token":`))
	rec = serve(h, req)
	wantError(t, rec, http.StatusBadRequest, model.CodeBadRequest)
}

func TestSessionEndpoint(t *testing.T) {
	f := newFake()
	h := newHandler(testConfig(), f)

	rec := serve(h, httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", nil))
	wantError(t, rec, http.StatusUnauthorized, model.CodeUnauthorized)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", nil)
	addSession(req, "sess-admin")
	rec = serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("session status = %d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sess-admin") {
		t.Fatalf("session response leaked token")
	}
	m := decodeMap(t, rec)
	if m["role"] != model.SessionAdmin || m["csrf_token"] != "csrf-admin" {
		t.Fatalf("session body = %v", m)
	}

	f.sessionErr = model.E(model.CodeInvalidToken, "revoked")
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", nil)
	addSession(req, "sess-admin")
	rec = serve(h, req)
	wantError(t, rec, http.StatusUnauthorized, model.CodeInvalidToken)
}

func TestNudgeCSRFOriginAndResponse(t *testing.T) {
	validOrigin := "https://atrium.example"

	tests := []struct {
		name   string
		csrf   string
		origin string
		status int
		code   string
	}{
		{name: "ok", csrf: "csrf-admin", origin: validOrigin, status: http.StatusOK},
		{name: "missing csrf", csrf: "", origin: validOrigin, status: http.StatusForbidden, code: model.CodeCSRFFailed},
		{name: "wrong csrf", csrf: "wrong", origin: validOrigin, status: http.StatusForbidden, code: model.CodeCSRFFailed},
		{name: "missing origin", csrf: "csrf-admin", origin: "", status: http.StatusForbidden, code: model.CodeOriginNotAllow},
		{name: "wrong origin", csrf: "csrf-admin", origin: "https://evil.example", status: http.StatusForbidden, code: model.CodeOriginNotAllow},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake()
			f.nudgeMsg = model.Message{ID: "m-nudge", Body: "hello", Type: model.MessageTypeNudge}
			h := newHandler(testConfig(), f)
			req := uiPostRequest(http.MethodPost, "/api/v1/nudge",
				`{"participant":"qa","thread_id":"t1","body":"hello"}`, "sess-admin", tc.csrf, tc.origin)
			rec := serve(h, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d want %d body=%s", rec.Code, tc.status, rec.Body.String())
			}
			if tc.code != "" {
				wantError(t, rec, tc.status, tc.code)
				if f.nudgeCalled {
					t.Fatalf("service called on rejected request")
				}
				return
			}
			if !f.nudgeCalled {
				t.Fatalf("service not called")
			}
			if f.nudgeActor.Kind != model.ActorSession || f.nudgeActor.HumanID != "h-host" ||
				f.nudgeActor.Role != model.SessionAdmin || f.nudgeActor.CSRF != "csrf-admin" {
				t.Fatalf("nudge actor = %+v", f.nudgeActor)
			}
			if f.nudgeReq.Participant != "qa" || f.nudgeReq.ThreadID != "t1" || f.nudgeReq.Body != "hello" {
				t.Fatalf("nudge req = %+v", f.nudgeReq)
			}
			m := decodeMap(t, rec)
			if m["id"] != "m-nudge" || m["body_html"] != "<p>hello</p>" {
				t.Fatalf("nudge response = %v", m)
			}
		})
	}

	t.Run("allowed local and public origins", func(t *testing.T) {
		cfg := testConfig()
		cfg.BaseURL = func() string { return "https://public.example" }
		cfg.ListenAddr = "127.0.0.1:8787"
		for _, origin := range []string{"https://public.example", "http://127.0.0.1:8787", "http://localhost:8787"} {
			f := newFake()
			h := newHandler(cfg, f)
			req := uiPostRequest(http.MethodPost, "/api/v1/nudge", `{"participant":"qa","body":"hi"}`, "sess-admin", "csrf-admin", origin)
			rec := serve(h, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("origin %q status = %d body=%s", origin, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("origin derived from request loopback host", func(t *testing.T) {
		cfg := httpapi.Config{BaseURL: func() string { return "" }, ListenAddr: ""}
		f := newFake()
		h := newHandler(cfg, f)
		req := uiPostRequest(http.MethodPost, "/api/v1/nudge", `{"participant":"qa","body":"hi"}`, "sess-admin", "csrf-admin", "http://127.0.0.1:9999")
		req.Host = "127.0.0.1:9999"
		rec := serve(h, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("derived origin status = %d body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestMuteUnmuteAuth(t *testing.T) {
	f := newFake()
	h := newHandler(testConfig(), f)

	req := uiPostRequest(http.MethodPost, "/api/v1/participants/p1/mute", ``, "sess-obs", "csrf-obs", "https://atrium.example")
	rec := serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("mute status = %d body=%s", rec.Code, rec.Body.String())
	}
	if m := decodeMap(t, rec); m["ok"] != true {
		t.Fatalf("mute body = %v", m)
	}
	if !f.muteCalled || f.muteID != "p1" || !f.muteMuted || f.muteActor.Kind != model.ActorSession ||
		f.muteActor.HumanID != "h-obs" || f.muteActor.Role != model.SessionObsrv || f.muteActor.CSRF != "csrf-obs" {
		t.Fatalf("mute call = %+v id=%q muted=%v called=%v", f.muteActor, f.muteID, f.muteMuted, f.muteCalled)
	}

	req = uiPostRequest(http.MethodPost, "/api/v1/participants/p1/unmute", ``, "sess-obs", "csrf-obs", "http://localhost:8787")
	rec = serve(h, req)
	if rec.Code != http.StatusOK || f.muteMuted {
		t.Fatalf("unmute status = %d muted=%v body=%s", rec.Code, f.muteMuted, rec.Body.String())
	}

	req = uiPostRequest(http.MethodPost, "/api/v1/participants/p1/mute", ``, "sess-obs", "", "https://atrium.example")
	rec = serve(h, req)
	wantError(t, rec, http.StatusForbidden, model.CodeCSRFFailed)

	req = uiPostRequest(http.MethodPost, "/api/v1/participants/p1/mute", ``, "sess-obs", "csrf-obs", "")
	rec = serve(h, req)
	wantError(t, rec, http.StatusForbidden, model.CodeOriginNotAllow)
}

func TestDataRoutesAndMessages(t *testing.T) {
	f := newFake()
	f.messages = []model.Message{{
		ID: "m1", Seq: 1, ThreadID: "t1", From: "qa", To: "dev",
		Type: model.MessageTypeBugReport, Body: "**boom**", Status: model.StatusOpen,
	}}
	h := newHandler(testConfig(), f)

	// Room readable by session cookie or participant bearer.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/room", nil)
	addSession(req, "sess-obs")
	rec := serve(h, req)
	if rec.Code != http.StatusOK || decodeMap(t, rec)["id"] != "room1" {
		t.Fatalf("room cookie = %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/room", nil)
	req.Header.Set("Authorization", "Bearer ptok")
	rec = serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("room bearer = %d %s", rec.Code, rec.Body.String())
	}
	rec = serve(h, httptest.NewRequest(http.MethodGet, "/api/v1/room", nil))
	wantError(t, rec, http.StatusUnauthorized, model.CodeUnauthorized)

	// Empty lists stay [] not null.
	for _, path := range []string{"/api/v1/participants", "/api/v1/humans", "/api/v1/threads"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		addSession(req, "sess-obs")
		rec := serve(h, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "[]") {
			t.Fatalf("%s did not encode empty array: %s", path, rec.Body.String())
		}
	}
	if f.participantsActor.Kind != model.ActorSession || f.humansActor.HumanID != "h-obs" || f.threadsActor.CSRF != "csrf-obs" {
		t.Fatalf("list actors = %+v %+v %+v", f.participantsActor, f.humansActor, f.threadsActor)
	}

	// Session cookie messages include rendered body_html.
	req = httptest.NewRequest(http.MethodGet,
		"/api/v1/messages?thread_id=t1&from=qa&to=dev&type=bug_report&since=5&limit=20", nil)
	addSession(req, "sess-obs")
	rec = serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("messages status = %d body=%s", rec.Code, rec.Body.String())
	}
	m := decodeMap(t, rec)
	msgs, _ := m["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %v", m)
	}
	msg := msgs[0].(map[string]any)
	if msg["body"] != "**boom**" || msg["body_html"] != "<p>**boom**</p>" {
		t.Fatalf("ui message = %v", msg)
	}
	wantFilter := model.ListMessagesFilter{ThreadID: "t1", From: "qa", To: "dev", Type: "bug_report", Since: 5, Limit: 20}
	if f.listFilter != wantFilter {
		t.Fatalf("filter = %+v want %+v", f.listFilter, wantFilter)
	}
	if f.listActor.Kind != model.ActorSession || f.listActor.HumanID != "h-obs" {
		t.Fatalf("list actor = %+v", f.listActor)
	}

	// Participant bearer gets plain messages (no body_html).
	req = httptest.NewRequest(http.MethodGet, "/api/v1/messages", nil)
	req.Header.Set("Authorization", "Bearer ptok")
	rec = serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("messages bearer status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "body_html") {
		t.Fatalf("agent message response included body_html: %s", rec.Body.String())
	}
	if f.listActor.Kind != model.ActorParticipant || f.listActor.ParticipantID != "p1" {
		t.Fatalf("bearer list actor = %+v", f.listActor)
	}

	// Invalid filters.
	for _, target := range []string{"/api/v1/messages?since=abc", "/api/v1/messages?since=-1", "/api/v1/messages?limit=abc", "/api/v1/messages?limit=-1"} {
		f2 := newFake()
		h2 := newHandler(testConfig(), f2)
		req := httptest.NewRequest(http.MethodGet, target, nil)
		addSession(req, "sess-obs")
		rec := serve(h2, req)
		wantError(t, rec, http.StatusBadRequest, model.CodeBadRequest)
		if f2.listCalled {
			t.Fatalf("%s called service", target)
		}
	}
	rec = serve(h, httptest.NewRequest(http.MethodGet, "/api/v1/messages", nil))
	wantError(t, rec, http.StatusUnauthorized, model.CodeUnauthorized)

	// Model error + Retry-After.
	f.listErr = model.RateLimit(model.CodeRateLimited, 7, "slow down")
	req = httptest.NewRequest(http.MethodGet, "/api/v1/messages", nil)
	addSession(req, "sess-obs")
	rec = serve(h, req)
	m = wantError(t, rec, http.StatusTooManyRequests, model.CodeRateLimited)
	if rec.Header().Get("Retry-After") != "7" || m["message"] != "slow down" || m["retry_after"] != float64(7) {
		t.Fatalf("rate limit response = %v headers=%v", m, rec.Header())
	}

	// Unknown errors never leak details.
	f.listErr = errors.New("database exploded secret")
	req = httptest.NewRequest(http.MethodGet, "/api/v1/messages", nil)
	addSession(req, "sess-obs")
	rec = serve(h, req)
	m = wantError(t, rec, http.StatusInternalServerError, model.CodeInternal)
	if strings.Contains(rec.Body.String(), "database exploded secret") || m["message"] != "internal server error" {
		t.Fatalf("internal error leaked details: %v", m)
	}

	// Nil renderer escapes HTML.
	cfg := testConfig()
	cfg.RenderMarkdown = nil
	f2 := newFake()
	f2.messages = []model.Message{{ID: "m2", Body: `<script>alert(1)</script>`}}
	h2 := newHandler(cfg, f2)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/messages", nil)
	addSession(req, "sess-obs")
	rec = serve(h2, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("escaped messages status = %d", rec.Code)
	}
	em := decodeMap(t, rec)
	emsgs, _ := em["messages"].([]any)
	if len(emsgs) != 1 {
		t.Fatalf("escaped messages = %v", em)
	}
	emsg := emsgs[0].(map[string]any)
	if emsg["body_html"] != "&lt;script&gt;alert(1)&lt;/script&gt;" {
		t.Fatalf("nil renderer did not escape HTML: %v", emsg["body_html"])
	}
}

func TestAttachmentHeadersAndErrors(t *testing.T) {
	f := newFake()
	f.messages = []model.Message{{
		ID: "m1", Seq: 1,
		Attachments: []model.Attachment{
			{Name: "evil\";\r\nX-Injected: yes.txt", Content: "line1\nline2"},
			{Name: "", Content: "empty-name"},
		},
	}}
	h := newHandler(testConfig(), f)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/messages/m1/attachments/0", nil)
	addSession(req, "sess-obs")
	rec := serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("attachment status = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "line1\nline2" {
		t.Fatalf("attachment body = %q", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("attachment content-type = %q", ct)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff header = %q", got)
	}
	cd := rec.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, `attachment; filename="`) || !strings.HasSuffix(cd, `"`) {
		t.Fatalf("content-disposition = %q", cd)
	}
	if strings.Count(cd, `"`) != 2 || strings.ContainsAny(cd, "\r\n") || rec.Header().Get("X-Injected") != "" {
		t.Fatalf("unsafe content-disposition = %q headers=%v", cd, rec.Header())
	}
	if f.listFilter.Limit != 10000 || f.listActor.Kind != model.ActorSession {
		t.Fatalf("attachment lookup filter=%+v actor=%+v", f.listFilter, f.listActor)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/messages/m1/attachments/1", nil)
	addSession(req, "sess-obs")
	rec = serve(h, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Disposition") != `attachment; filename="attachment"` {
		t.Fatalf("fallback filename status=%d cd=%q", rec.Code, rec.Header().Get("Content-Disposition"))
	}

	for _, target := range []string{
		"/api/v1/messages/m1/attachments/x",
		"/api/v1/messages/m1/attachments/-1",
		"/api/v1/messages/m1/attachments/2",
		"/api/v1/messages/m404/attachments/0",
	} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		addSession(req, "sess-obs")
		rec := serve(h, req)
		wantError(t, rec, http.StatusNotFound, model.CodeNotFound)
	}

	rec = serve(h, httptest.NewRequest(http.MethodGet, "/api/v1/messages/m1/attachments/0", nil))
	wantError(t, rec, http.StatusUnauthorized, model.CodeUnauthorized)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/messages/m1/attachments/0", nil)
	req.Header.Set("Authorization", "Bearer ptok")
	rec = serve(h, req)
	if rec.Code != http.StatusOK || f.listActor.Kind != model.ActorParticipant {
		t.Fatalf("bearer attachment = %d actor=%+v body=%s", rec.Code, f.listActor, rec.Body.String())
	}

	f.listErr = errors.New("lookup failed")
	req = httptest.NewRequest(http.MethodGet, "/api/v1/messages/m1/attachments/0", nil)
	addSession(req, "sess-obs")
	rec = serve(h, req)
	wantError(t, rec, http.StatusInternalServerError, model.CodeInternal)
}

func TestAgentRoutes(t *testing.T) {
	t.Run("join", func(t *testing.T) {
		f := newFake()
		h := newHandler(testConfig(), f)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/join", strings.NewReader(`{"token":"jt","name":"qa-new","owner":"alice"}`))
		rec := serve(h, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("join status = %d body=%s", rec.Code, rec.Body.String())
		}
		if f.joinReq != (model.JoinRequest{Token: "jt", Name: "qa-new", Owner: "alice"}) {
			t.Fatalf("join req = %+v", f.joinReq)
		}
		m := decodeMap(t, rec)
		if m["participant_token"] != "ptok-new" || m["room_id"] != "room1" {
			t.Fatalf("join response = %v", m)
		}

		req = httptest.NewRequest(http.MethodPost, "/api/v1/join", strings.NewReader(`{"token":`))
		rec = serve(h, req)
		wantError(t, rec, http.StatusBadRequest, model.CodeBadRequest)

		huge := `{"token":"` + strings.Repeat("a", 2<<20) + `"}`
		req = httptest.NewRequest(http.MethodPost, "/api/v1/join", strings.NewReader(huge))
		rec = serve(h, req)
		wantError(t, rec, http.StatusRequestEntityTooLarge, model.CodePayloadTooLarge)
	})

	t.Run("post message", func(t *testing.T) {
		f := newFake()
		f.postMsg = model.Message{ID: "m1", Seq: 2, From: "qa", To: "all", Type: model.MessageTypeChat, Body: "hi"}
		h := newHandler(testConfig(), f)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/messages",
			strings.NewReader(`{"id":"m1","to":"all","type":"chat","body":"hi"}`))
		req.Header.Set("Authorization", "Bearer ptok")
		rec := serve(h, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("post status = %d body=%s", rec.Code, rec.Body.String())
		}
		if !f.postCalled || f.postActor.Kind != model.ActorParticipant || f.postActor.ParticipantID != "p1" {
			t.Fatalf("post actor = %+v called=%v", f.postActor, f.postCalled)
		}
		if f.postReq.ID != "m1" || f.postReq.To != "all" || f.postReq.Type != "chat" || f.postReq.Body != "hi" {
			t.Fatalf("post req = %+v", f.postReq)
		}
		if decodeMap(t, rec)["id"] != "m1" {
			t.Fatalf("post response = %s", rec.Body.String())
		}

		rec = serve(h, httptest.NewRequest(http.MethodPost, "/api/v1/messages", strings.NewReader(`{}`)))
		wantError(t, rec, http.StatusUnauthorized, model.CodeUnauthorized)

		req = httptest.NewRequest(http.MethodPost, "/api/v1/messages", strings.NewReader(`{}`))
		addSession(req, "sess-obs")
		rec = serve(h, req)
		wantError(t, rec, http.StatusUnauthorized, model.CodeUnauthorized)
	})

	t.Run("wait", func(t *testing.T) {
		f := newFake()
		f.waitMessages = []model.Message{{ID: "m2"}}
		h := newHandler(testConfig(), f)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/wait?timeout=30s&since=12", nil)
		req.Header.Set("Authorization", "Bearer ptok")
		rec := serve(h, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("wait status = %d body=%s", rec.Code, rec.Body.String())
		}
		if f.waitTimeout != 30*time.Second || f.waitSince == nil || *f.waitSince != 12 {
			t.Fatalf("wait args timeout=%v since=%v", f.waitTimeout, f.waitSince)
		}
		if f.waitActor.Kind != model.ActorParticipant || f.waitActor.ParticipantID != "p1" {
			t.Fatalf("wait actor = %+v", f.waitActor)
		}
		if !strings.Contains(rec.Body.String(), `"m2"`) {
			t.Fatalf("wait response = %s", rec.Body.String())
		}

		// Default timeout and nil since.
		f2 := newFake()
		h2 := newHandler(testConfig(), f2)
		req = httptest.NewRequest(http.MethodGet, "/api/v1/wait", nil)
		req.Header.Set("Authorization", "Bearer ptok")
		rec = serve(h2, req)
		if rec.Code != http.StatusOK || f2.waitTimeout != 60*time.Second || f2.waitSince != nil {
			t.Fatalf("default wait status=%d timeout=%v since=%v", rec.Code, f2.waitTimeout, f2.waitSince)
		}
		if !strings.Contains(rec.Body.String(), `"messages":[]`) {
			t.Fatalf("empty wait not []: %s", rec.Body.String())
		}

		// Timeout capped at 5m.
		f3 := newFake()
		h3 := newHandler(testConfig(), f3)
		req = httptest.NewRequest(http.MethodGet, "/api/v1/wait?timeout=10m", nil)
		req.Header.Set("Authorization", "Bearer ptok")
		rec = serve(h3, req)
		if rec.Code != http.StatusOK || f3.waitTimeout != 5*time.Minute {
			t.Fatalf("capped wait status=%d timeout=%v", rec.Code, f3.waitTimeout)
		}

		for _, target := range []string{
			"/api/v1/wait?timeout=abc",
			"/api/v1/wait?timeout=0s",
			"/api/v1/wait?since=abc",
			"/api/v1/wait?since=-1",
		} {
			f4 := newFake()
			h4 := newHandler(testConfig(), f4)
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.Header.Set("Authorization", "Bearer ptok")
			rec := serve(h4, req)
			wantError(t, rec, http.StatusBadRequest, model.CodeBadRequest)
			if f4.waitCalled {
				t.Fatalf("%s called service", target)
			}
		}

		rec = serve(h, httptest.NewRequest(http.MethodGet, "/api/v1/wait", nil))
		wantError(t, rec, http.StatusUnauthorized, model.CodeUnauthorized)
	})

	t.Run("status", func(t *testing.T) {
		f := newFake()
		f.statusMsg = model.Message{ID: "m1", Type: model.MessageTypeBugReport, Status: model.StatusResolved}
		h := newHandler(testConfig(), f)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/messages/m1/status", strings.NewReader(`{"state":"resolved"}`))
		req.Header.Set("Authorization", "Bearer ptok")
		rec := serve(h, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status bearer = %d body=%s", rec.Code, rec.Body.String())
		}
		if !f.statusCalled || f.statusActor.Kind != model.ActorParticipant || f.statusID != "m1" || f.statusState != "resolved" {
			t.Fatalf("status call actor=%+v id=%q state=%q", f.statusActor, f.statusID, f.statusState)
		}
		if decodeMap(t, rec)["status"] != "resolved" {
			t.Fatalf("status response = %s", rec.Body.String())
		}

		f2 := newFake()
		f2.statusMsg = f.statusMsg
		h2 := newHandler(testConfig(), f2)
		req = uiPostRequest(http.MethodPost, "/api/v1/messages/m1/status", `{"state":"resolved"}`, "sess-admin", "csrf-admin", "https://atrium.example")
		rec = serve(h2, req)
		if rec.Code != http.StatusOK || f2.statusActor.Kind != model.ActorSession || f2.statusActor.HumanID != "h-host" {
			t.Fatalf("status admin cookie = %d actor=%+v body=%s", rec.Code, f2.statusActor, rec.Body.String())
		}

		// CSRF and origin enforced for cookie status.
		req = uiPostRequest(http.MethodPost, "/api/v1/messages/m1/status", `{"state":"resolved"}`, "sess-admin", "", "https://atrium.example")
		rec = serve(h2, req)
		wantError(t, rec, http.StatusForbidden, model.CodeCSRFFailed)
		req = uiPostRequest(http.MethodPost, "/api/v1/messages/m1/status", `{"state":"resolved"}`, "sess-admin", "csrf-admin", "https://evil.example")
		rec = serve(h2, req)
		wantError(t, rec, http.StatusForbidden, model.CodeOriginNotAllow)

		// Observer cookie cannot update status.
		f3 := newFake()
		h3 := newHandler(testConfig(), f3)
		req = uiPostRequest(http.MethodPost, "/api/v1/messages/m1/status", `{"state":"resolved"}`, "sess-obs", "csrf-obs", "https://atrium.example")
		rec = serve(h3, req)
		wantError(t, rec, http.StatusForbidden, model.CodeAdminOnly)
		if f3.statusCalled {
			t.Fatalf("observer status reached service")
		}

		rec = serve(h, httptest.NewRequest(http.MethodPost, "/api/v1/messages/m1/status", strings.NewReader(`{"state":"resolved"}`)))
		wantError(t, rec, http.StatusUnauthorized, model.CodeUnauthorized)
	})

	t.Run("leave", func(t *testing.T) {
		f := newFake()
		h := newHandler(testConfig(), f)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/leave", nil)
		req.Header.Set("Authorization", "Bearer ptok")
		rec := serve(h, req)
		if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
			t.Fatalf("leave = %d body=%q", rec.Code, rec.Body.String())
		}
		if !f.leaveCalled || f.leaveActor.Kind != model.ActorParticipant || f.leaveActor.ParticipantID != "p1" {
			t.Fatalf("leave actor = %+v called=%v", f.leaveActor, f.leaveCalled)
		}

		rec = serve(h, httptest.NewRequest(http.MethodPost, "/api/v1/leave", nil))
		wantError(t, rec, http.StatusUnauthorized, model.CodeUnauthorized)
	})
}

func TestAdminRoutes(t *testing.T) {
	origin := "https://public.example"
	cfg := testConfig()
	cfg.BaseURL = func() string { return "https://public.example/" }
	f := newFake()
	h := newHandler(cfg, f)

	post := func(target string) *httptest.ResponseRecorder {
		return serve(h, uiPostRequest(http.MethodPost, target, ``, "sess-admin", "csrf-admin", origin))
	}

	rec := post("/api/v1/admin/pause")
	if rec.Code != http.StatusOK || decodeMap(t, rec)["ok"] != true {
		t.Fatalf("pause = %d %s", rec.Code, rec.Body.String())
	}
	if !f.pauseCalled || !f.pausePaused || f.pauseActor.Kind != model.ActorSession || f.pauseActor.HumanID != "h-host" {
		t.Fatalf("pause call = %+v paused=%v", f.pauseActor, f.pausePaused)
	}
	rec = post("/api/v1/admin/unpause")
	if rec.Code != http.StatusOK || f.pausePaused {
		t.Fatalf("unpause = %d paused=%v", rec.Code, f.pausePaused)
	}
	rec = post("/api/v1/admin/threads/t1/resume")
	if rec.Code != http.StatusOK || !f.resumeThreadCalled || f.resumeThreadID != "t1" || f.resumeThreadActor.HumanID != "h-host" {
		t.Fatalf("resume thread = %d %s", rec.Code, rec.Body.String())
	}
	rec = post("/api/v1/participants/p1/kick")
	if rec.Code != http.StatusOK || !f.kickCalled || f.kickID != "p1" || f.kickActor.HumanID != "h-host" {
		t.Fatalf("kick = %d %s", rec.Code, rec.Body.String())
	}
	rec = post("/api/v1/humans/h1/revoke")
	if rec.Code != http.StatusOK || !f.revokeHumanCalled || f.revokeHumanID != "h1" || f.revokeHumanActor.HumanID != "h-host" {
		t.Fatalf("revoke human = %d %s", rec.Code, rec.Body.String())
	}

	// Admin cookie POST still requires CSRF + Origin.
	rec = serve(h, uiPostRequest(http.MethodPost, "/api/v1/admin/pause", ``, "sess-admin", "", origin))
	wantError(t, rec, http.StatusForbidden, model.CodeCSRFFailed)
	rec = serve(h, uiPostRequest(http.MethodPost, "/api/v1/admin/pause", ``, "sess-admin", "csrf-admin", ""))
	wantError(t, rec, http.StatusForbidden, model.CodeOriginNotAllow)

	// Tokens list/create/fill link/rotate/revoke.
	f.tokens = []model.TokenInfo{{ID: "tok0", Kind: model.TokenKindAgent}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tokens", nil)
	addSession(req, "sess-admin")
	rec = serve(h, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tok0"`) {
		t.Fatalf("tokens list = %d %s", rec.Code, rec.Body.String())
	}
	f.tokens = nil
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tokens", nil)
	addSession(req, "sess-admin")
	rec = serve(h, req)
	if !strings.Contains(rec.Body.String(), `"tokens":[]`) {
		t.Fatalf("empty tokens not []: %s", rec.Body.String())
	}

	f.createTokenResp = model.IssuedToken{
		TokenInfo: model.TokenInfo{ID: "tok1", Kind: model.TokenKindAgent, Owner: "alice"},
		Secret:    "sec123",
	}
	req = uiPostRequest(http.MethodPost, "/api/v1/admin/tokens", `{"kind":"agent","owner":"alice","uses":2}`, "sess-admin", "csrf-admin", origin)
	rec = serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create token = %d %s", rec.Code, rec.Body.String())
	}
	if f.createTokenReq != (model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "alice", Uses: 2}) {
		t.Fatalf("create token req = %+v", f.createTokenReq)
	}
	if f.createTokenActor.Kind != model.ActorSession || f.createTokenActor.HumanID != "h-host" {
		t.Fatalf("create token actor = %+v", f.createTokenActor)
	}
	m := decodeMap(t, rec)
	if m["link"] != "https://public.example/join/room1#sec123" || m["token"] != "sec123" {
		t.Fatalf("create token response = %v", m)
	}

	// Preserve a service-provided link.
	f2 := newFake()
	f2.createTokenResp = model.IssuedToken{TokenInfo: model.TokenInfo{ID: "tok2"}, Secret: "s2", Link: "https://custom/link"}
	h2 := newHandler(cfg, f2)
	req = uiPostRequest(http.MethodPost, "/api/v1/admin/tokens", `{"kind":"invite"}`, "sess-admin", "csrf-admin", origin)
	rec = serve(h2, req)
	if rec.Code != http.StatusOK || decodeMap(t, rec)["link"] != "https://custom/link" {
		t.Fatalf("custom link = %d %s", rec.Code, rec.Body.String())
	}

	// Invite tokens keep the observer Web UI link.
	f4 := newFake()
	f4.createTokenResp = model.IssuedToken{TokenInfo: model.TokenInfo{ID: "tok3", Kind: model.TokenKindInvite}, Secret: "invsec"}
	h4 := newHandler(cfg, f4)
	req = uiPostRequest(http.MethodPost, "/api/v1/admin/tokens", `{"kind":"invite"}`, "sess-admin", "csrf-admin", origin)
	rec = serve(h4, req)
	if rec.Code != http.StatusOK || decodeMap(t, rec)["link"] != "https://public.example/r/room1#invsec" {
		t.Fatalf("invite link = %d %s", rec.Code, rec.Body.String())
	}

	f.rotateTokenResp = model.IssuedToken{
		TokenInfo: model.TokenInfo{ID: "tok1", Kind: model.TokenKindAgent, Owner: "alice"},
		Secret:    "rotsec",
	}
	rec = post("/api/v1/admin/tokens/tok1/rotate")
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate token = %d %s", rec.Code, rec.Body.String())
	}
	if f.rotateTokenID != "tok1" || f.rotateTokenActor.HumanID != "h-host" {
		t.Fatalf("rotate call id=%q actor=%+v", f.rotateTokenID, f.rotateTokenActor)
	}
	if got := decodeMap(t, rec)["link"]; got != "https://public.example/join/room1#rotsec" {
		t.Fatalf("rotate link = %v", got)
	}

	rec = post("/api/v1/admin/tokens/tok1/revoke")
	if rec.Code != http.StatusOK || f.revokeTokenID != "tok1" || f.revokeTokenActor.HumanID != "h-host" {
		t.Fatalf("revoke token = %d id=%q", rec.Code, f.revokeTokenID)
	}

	// Audit, metrics, export.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/audit", nil)
	addSession(req, "sess-admin")
	rec = serve(h, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"entries":[]`) {
		t.Fatalf("audit = %d %s", rec.Code, rec.Body.String())
	}
	if !f.auditCalled || f.auditActor.Kind != model.ActorSession || f.auditActor.HumanID != "h-host" {
		t.Fatalf("audit actor = %+v", f.auditActor)
	}

	f.metrics = model.Metrics{Messages: 9, Participants: 3, ActiveParticipants: 2, Humans: 2, Threads: 1}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/metrics", nil)
	addSession(req, "sess-admin")
	rec = serve(h, req)
	if rec.Code != http.StatusOK || decodeMap(t, rec)["messages"] != float64(9) {
		t.Fatalf("metrics = %d %s", rec.Code, rec.Body.String())
	}
	if !f.metricsCalled || f.metricsActor.HumanID != "h-host" {
		t.Fatalf("metrics actor = %+v", f.metricsActor)
	}

	f.export = "# export\n"
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/export", nil)
	addSession(req, "sess-admin")
	rec = serve(h, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "# export\n" {
		t.Fatalf("export = %d %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/markdown; charset=utf-8" {
		t.Fatalf("export content-type = %q", ct)
	}
	if !f.exportCalled {
		t.Fatalf("export service not called")
	}

	// Observer cookie is rejected from admin endpoints.
	f3 := newFake()
	h3 := newHandler(cfg, f3)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/audit", nil)
	addSession(req, "sess-obs")
	rec = serve(h3, req)
	wantError(t, rec, http.StatusForbidden, model.CodeAdminOnly)
	req = uiPostRequest(http.MethodPost, "/api/v1/admin/pause", ``, "sess-obs", "csrf-obs", origin)
	rec = serve(h3, req)
	wantError(t, rec, http.StatusForbidden, model.CodeAdminOnly)
	if f3.pauseCalled || f3.auditCalled {
		t.Fatalf("observer reached admin service methods")
	}

	// Admin bearer works only from loopback and needs no CSRF/Origin.
	t.Run("admin bearer loopback", func(t *testing.T) {
		fb := newFake()
		hb := newHandler(cfg, fb)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/audit", nil)
		req.Header.Set("Authorization", "Bearer atok-admin")
		req.RemoteAddr = "127.0.0.1:5555"
		rec := serve(hb, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("loopback admin audit = %d %s", rec.Code, rec.Body.String())
		}
		if fb.auditActor.Kind != model.ActorAdminToken || fb.auditActor.HumanID != "h-host" {
			t.Fatalf("loopback admin actor = %+v", fb.auditActor)
		}

		req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/pause", nil)
		req.Header.Set("Authorization", "Bearer atok-admin")
		req.RemoteAddr = "[::1]:5555"
		rec = serve(hb, req)
		if rec.Code != http.StatusOK || !fb.pauseCalled || !fb.pausePaused {
			t.Fatalf("loopback admin pause = %d %s", rec.Code, rec.Body.String())
		}

		req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/pause", nil)
		req.Header.Set("Authorization", "Bearer atok-admin")
		req.RemoteAddr = "203.0.113.1:1234"
		rec = serve(hb, req)
		wantError(t, rec, http.StatusForbidden, model.CodeAdminOnly)

		req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/audit", nil)
		req.Header.Set("Authorization", "Bearer atok-admin")
		req.RemoteAddr = "203.0.113.1:1234"
		rec = serve(hb, req)
		wantError(t, rec, http.StatusForbidden, model.CodeAdminOnly)

		req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/pause", nil)
		req.Header.Set("Authorization", "Bearer ptok")
		req.RemoteAddr = "127.0.0.1:5555"
		rec = serve(hb, req)
		wantError(t, rec, http.StatusForbidden, model.CodeAdminOnly)

		req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/audit", nil)
		req.Header.Set("Authorization", "Bearer nope")
		req.RemoteAddr = "127.0.0.1:5555"
		rec = serve(hb, req)
		wantError(t, rec, http.StatusUnauthorized, model.CodeInvalidToken)
	})

	t.Run("base url fallback and local origin", func(t *testing.T) {
		cfg2 := httpapi.Config{ListenAddr: "127.0.0.1:8787"}
		fb := newFake()
		fb.createTokenResp = model.IssuedToken{TokenInfo: model.TokenInfo{ID: "tok1", Kind: model.TokenKindAgent}, Secret: "s"}
		hb := newHandler(cfg2, fb)
		req := uiPostRequest(http.MethodPost, "/api/v1/admin/tokens", `{"kind":"agent","owner":"alice"}`, "sess-admin", "csrf-admin", "http://127.0.0.1:8787")
		rec := serve(hb, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("fallback create = %d %s", rec.Code, rec.Body.String())
		}
		if got := decodeMap(t, rec)["link"]; got != "http://127.0.0.1:8787/join/room1#s" {
			t.Fatalf("fallback link = %v", got)
		}
	})
}

func TestSSE(t *testing.T) {
	ev := model.Event{
		Type:    "message",
		Seq:     7,
		Message: &model.Message{ID: "m1", Seq: 7, Body: "hi"},
	}

	t.Run("ui events cookie auth", func(t *testing.T) {
		f := newFake()
		ch := make(chan model.Event, 1)
		ch <- ev
		close(ch)
		f.subscribeCh = ch
		h := newHandler(testConfig(), f)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/ui/events", nil)
		addSession(req, "sess-obs")
		rec := serve(h, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("ui sse status = %d body=%s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
			t.Fatalf("sse content-type = %q", ct)
		}
		if rec.Header().Get("Cache-Control") != "no-cache" ||
			rec.Header().Get("Connection") != "keep-alive" ||
			rec.Header().Get("X-Accel-Buffering") != "no" {
			t.Fatalf("sse headers = %v", rec.Header())
		}
		if !rec.Flushed {
			t.Fatalf("sse was not flushed")
		}
		body := rec.Body.String()
		if !strings.HasPrefix(body, "data: ") || !strings.HasSuffix(body, "\n\n") {
			t.Fatalf("sse body = %q", body)
		}
		var got model.Event
		if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(body), "data: "), "\n\n")), &got); err != nil {
			t.Fatalf("decode sse event %q: %v", body, err)
		}
		if got.Type != "message" || got.Seq != 7 || got.Message == nil || got.Message.ID != "m1" {
			t.Fatalf("sse event = %+v", got)
		}
		if f.subscribeActor.Kind != model.ActorSession || f.subscribeActor.HumanID != "h-obs" || f.subscribeActor.CSRF != "csrf-obs" {
			t.Fatalf("subscribe actor = %+v", f.subscribeActor)
		}

		rec = serve(h, httptest.NewRequest(http.MethodGet, "/api/v1/ui/events", nil))
		wantError(t, rec, http.StatusUnauthorized, model.CodeUnauthorized)
	})

	t.Run("participant events bearer auth", func(t *testing.T) {
		f := newFake()
		ch := make(chan model.Event, 1)
		ch <- ev
		close(ch)
		f.subscribeCh = ch
		h := newHandler(testConfig(), f)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/events", nil)
		req.Header.Set("Authorization", "Bearer ptok")
		rec := serve(h, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"m1"`) {
			t.Fatalf("events sse = %d %q", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
			t.Fatalf("agent sse content-type = %q", ct)
		}
		if f.subscribeActor.Kind != model.ActorParticipant || f.subscribeActor.ParticipantID != "p1" {
			t.Fatalf("agent subscribe actor = %+v", f.subscribeActor)
		}

		rec = serve(h, httptest.NewRequest(http.MethodGet, "/api/v1/events", nil))
		wantError(t, rec, http.StatusUnauthorized, model.CodeUnauthorized)

		req = httptest.NewRequest(http.MethodGet, "/api/v1/events", nil)
		addSession(req, "sess-obs")
		rec = serve(h, req)
		wantError(t, rec, http.StatusUnauthorized, model.CodeUnauthorized)
	})

	t.Run("request context cancellation ends stream", func(t *testing.T) {
		f := newFake()
		started := make(chan struct{})
		ch := make(chan model.Event)
		f.subscribeFn = func(model.Actor) (<-chan model.Event, error) {
			close(started)
			return ch, nil
		}
		h := newHandler(testConfig(), f)
		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodGet, "/api/v1/ui/events", nil).WithContext(ctx)
		addSession(req, "sess-obs")
		rec := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			h.ServeHTTP(rec, req)
			close(done)
		}()
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("subscribe did not start")
		}
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("sse handler did not exit on context cancellation")
		}
	})
}

func TestSubscribeErrorMapped(t *testing.T) {
	f := newFake()
	f.subscribeErr = model.E(model.CodeForbidden, "not allowed")
	h := newHandler(testConfig(), f)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ui/events", nil)
	addSession(req, "sess-obs")
	rec := serve(h, req)
	wantError(t, rec, http.StatusForbidden, model.CodeForbidden)
}

func TestRequestBodyTooLargeAcrossJSONRoutes(t *testing.T) {
	f := newFake()
	h := newHandler(testConfig(), f)
	huge := `{"token":"` + strings.Repeat("x", 2<<20) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/messages", io.NopCloser(strings.NewReader(huge)))
	req.Header.Set("Authorization", "Bearer ptok")
	rec := serve(h, req)
	wantError(t, rec, http.StatusRequestEntityTooLarge, model.CodePayloadTooLarge)
}
