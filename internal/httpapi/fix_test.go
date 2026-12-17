package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"atrium/internal/model"
)

func TestStatusAdminBearer(t *testing.T) {
	f := newFake()
	f.statusMsg = model.Message{ID: "m1", Type: model.MessageTypeBugReport, Status: model.StatusResolved}
	h := newHandler(testConfig(), f)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/messages/m1/status", strings.NewReader(`{"state":"resolved"}`))
	req.Header.Set("Authorization", "Bearer atok-admin")
	req.RemoteAddr = "127.0.0.1:5555"
	rec := serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("local admin bearer status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !f.statusCalled || f.statusActor.Kind != model.ActorAdminToken {
		t.Fatalf("status actor = %+v", f.statusActor)
	}

	// Non-local admin bearer rejected.
	f2 := newFake()
	h2 := newHandler(testConfig(), f2)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/messages/m1/status", strings.NewReader(`{"state":"resolved"}`))
	req.Header.Set("Authorization", "Bearer atok-admin")
	req.RemoteAddr = "203.0.113.1:1234"
	rec = serve(h2, req)
	wantError(t, rec, http.StatusUnauthorized, model.CodeInvalidToken)

	// Local with tunnel forwarding header rejected.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/messages/m1/status", strings.NewReader(`{"state":"resolved"}`))
	req.Header.Set("Authorization", "Bearer atok-admin")
	req.Header.Set("X-Forwarded-For", "203.0.113.1")
	req.RemoteAddr = "127.0.0.1:5555"
	rec = serve(h2, req)
	wantError(t, rec, http.StatusUnauthorized, model.CodeInvalidToken)
}

func TestAdminBearerTunnelHeaderRejected(t *testing.T) {
	cfg := testConfig()
	f := newFake()
	h := newHandler(cfg, f)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/audit", nil)
	req.Header.Set("Authorization", "Bearer atok-admin")
	req.Header.Set("Cf-Connecting-Ip", "203.0.113.9")
	req.RemoteAddr = "127.0.0.1:5555"
	rec := serve(h, req)
	wantError(t, rec, http.StatusForbidden, model.CodeAdminOnly)
	if f.auditCalled {
		t.Fatalf("service called for tunneled admin bearer")
	}
}

func TestExchangeAdminLocalOnly(t *testing.T) {
	cfg := testConfig()
	cfg.IsAdminToken = func(s string) bool { return s == "admin-secret" }
	f := newFake()
	h := newHandler(cfg, f)

	// Local admin exchange succeeds.
	req := httptest.NewRequest(http.MethodPost, "/auth/exchange", strings.NewReader(`{"token":"admin-secret"}`))
	req.RemoteAddr = "127.0.0.1:5555"
	rec := serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("local admin exchange = %d %s", rec.Code, rec.Body.String())
	}

	// Localhost through tunnel forwarding header rejected, service not called, no cookie.
	f.exchangeToken = ""
	req = httptest.NewRequest(http.MethodPost, "/auth/exchange", strings.NewReader(`{"token":"admin-secret"}`))
	req.RemoteAddr = "127.0.0.1:5555"
	req.Header.Set("X-Forwarded-For", "203.0.113.1")
	rec = serve(h, req)
	wantError(t, rec, http.StatusForbidden, model.CodeAdminOnly)
	if f.exchangeToken != "" {
		t.Fatalf("service called for non-local admin exchange")
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatalf("non-local admin exchange set cookie")
	}

	// Public remote rejected.
	req = httptest.NewRequest(http.MethodPost, "/auth/exchange", strings.NewReader(`{"token":"admin-secret"}`))
	req.RemoteAddr = "203.0.113.1:1234"
	rec = serve(h, req)
	wantError(t, rec, http.StatusForbidden, model.CodeAdminOnly)

	// Invite through tunnel still works.
	req = httptest.NewRequest(http.MethodPost, "/auth/exchange", strings.NewReader(`{"token":"invite-token","name":"alice"}`))
	req.RemoteAddr = "127.0.0.1:5555"
	req.Header.Set("X-Forwarded-For", "203.0.113.1")
	rec = serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("tunneled invite exchange = %d %s", rec.Code, rec.Body.String())
	}
}

func TestMessagesDescAndFilters(t *testing.T) {
	f := newFake()
	h := newHandler(testConfig(), f)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/messages?order=desc&from=qa&to=dev&type=chat&thread_id=t1&since=5&before=42&limit=20", nil)
	addSession(req, "sess-obs")
	rec := serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("messages status = %d body=%s", rec.Code, rec.Body.String())
	}
	want := model.ListMessagesFilter{ThreadID: "t1", From: "qa", To: "dev", Type: "chat", Since: 5, Before: 42, Limit: 20, Desc: true}
	if f.listFilter != want {
		t.Fatalf("filter = %+v want %+v", f.listFilter, want)
	}

	f2 := newFake()
	h2 := newHandler(testConfig(), f2)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/messages?desc=1", nil)
	addSession(req, "sess-obs")
	serve(h2, req)
	if !f2.listFilter.Desc {
		t.Fatalf("desc=1 did not set Desc")
	}

	for _, raw := range []string{"0", "-5", "abc"} {
		f3 := newFake()
		h3 := newHandler(testConfig(), f3)
		req = httptest.NewRequest(http.MethodGet, "/api/v1/messages?before="+raw, nil)
		addSession(req, "sess-obs")
		rec = serve(h3, req)
		wantError(t, rec, http.StatusBadRequest, model.CodeBadRequest)
		if f3.listCalled {
			t.Fatalf("invalid before=%q still called ListMessages", raw)
		}
	}
}

type getMessageFake struct {
	*fakeService
	getCalled bool
	getActor  model.Actor
	getID     string
	getErr    error
	getMsg    model.Message
	listCalls int
}

func (g *getMessageFake) ListMessages(ctx context.Context, actor model.Actor, filter model.ListMessagesFilter) ([]model.Message, error) {
	g.listCalls++
	return g.fakeService.ListMessages(ctx, actor, filter)
}

func (g *getMessageFake) GetMessage(_ context.Context, actor model.Actor, id string) (model.Message, error) {
	g.getCalled = true
	g.getActor = actor
	g.getID = id
	if g.getErr != nil {
		return model.Message{}, g.getErr
	}
	return g.getMsg, nil
}

func TestAttachmentUsesGetMessage(t *testing.T) {
	base := newFake()
	g := &getMessageFake{
		fakeService: base,
		getMsg:      model.Message{ID: "m9", Attachments: []model.Attachment{{Name: "a.txt", Content: "hello"}}},
	}
	h := newHandler(testConfig(), g)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/messages/m9/attachments/0", nil)
	addSession(req, "sess-obs")
	rec := serve(h, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello" {
		t.Fatalf("attachment = %d %q", rec.Code, rec.Body.String())
	}
	if !g.getCalled || g.getID != "m9" || g.getActor.HumanID != "h-obs" {
		t.Fatalf("GetMessage not used: called=%v id=%q actor=%+v", g.getCalled, g.getID, g.getActor)
	}
	if g.listCalls != 0 {
		t.Fatalf("ListMessages called %d times", g.listCalls)
	}

	// not found mapping
	g.getMsg = model.Message{}
	g.getCalled = false
	req = httptest.NewRequest(http.MethodGet, "/api/v1/messages/m9/attachments/0", nil)
	addSession(req, "sess-obs")
	rec = serve(h, req)
	wantError(t, rec, http.StatusNotFound, model.CodeNotFound)

	g.getErr = errors.New("boom")
	req = httptest.NewRequest(http.MethodGet, "/api/v1/messages/m9/attachments/0", nil)
	addSession(req, "sess-obs")
	rec = serve(h, req)
	wantError(t, rec, http.StatusInternalServerError, model.CodeInternal)
}

func TestCookieSecureLocalHTTPOverHTTPSBase(t *testing.T) {
	f := newFake()
	cfg := testConfig()

	cases := []struct {
		name      string
		base      string
		host      string
		remote    string
		forwarded bool
		secure    bool
	}{
		{"https base localhost loopback", "https://tunnel.example", "127.0.0.1:8787", "127.0.0.1:5555", false, false},
		{"https base localhost name loopback", "https://tunnel.example", "localhost:8787", "127.0.0.1:5555", false, false},
		{"https base ipv6 loopback", "https://tunnel.example", "[::1]:8787", "[::1]:5555", false, false},
		{"https base loopback host forwarded", "https://tunnel.example", "127.0.0.1:8787", "127.0.0.1:5555", true, true},
		{"https base public", "https://tunnel.example", "public.example", "203.0.113.1:1234", false, true},
		{"https base public host direct loopback", "https://tunnel.example", "public.example", "127.0.0.1:5555", false, false},
		{"http base forwarded", "http://tunnel.example", "127.0.0.1:8787", "127.0.0.1:5555", true, false},
		{"http base public", "http://tunnel.example", "public.example", "203.0.113.1:1234", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg.BaseURL = func() string { return tc.base }
			h := newHandler(cfg, f)
			req := httptest.NewRequest(http.MethodPost, "/auth/exchange", strings.NewReader(`{"token":"invite-token","name":"alice"}`))
			req.Host = tc.host
			req.RemoteAddr = tc.remote
			if tc.forwarded {
				req.Header.Set("X-Forwarded-For", "203.0.113.1")
			}
			rec := serve(h, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("exchange = %d %s", rec.Code, rec.Body.String())
			}
			var c *http.Cookie
			for _, got := range rec.Result().Cookies() {
				if got.Name == "atr_session" {
					c = got
				}
			}
			if c == nil || c.Secure != tc.secure {
				t.Fatalf("cookie = %+v, want secure=%v", c, tc.secure)
			}
		})
	}
}

func TestSSERevocationRevalidation(t *testing.T) {
	t.Run("ui second auth failure returns 401 and cancels subscribe ctx", func(t *testing.T) {
		f := newFake()
		f.subscribeFn = func(model.Actor) (<-chan model.Event, error) {
			delete(f.sessions, "sess-obs")
			return make(chan model.Event), nil
		}
		h := newHandler(testConfig(), f)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/ui/events", nil)
		addSession(req, "sess-obs")
		rec := serve(h, req)
		wantError(t, rec, http.StatusUnauthorized, model.CodeInvalidToken)
		if !f.subscribeCalled {
			t.Fatalf("Subscribe was not called")
		}
		if f.subscribeCtx == nil || f.subscribeCtx.Err() == nil {
			t.Fatalf("subscribe ctx was not canceled")
		}
	})

	t.Run("agent second auth failure returns 401 and cancels subscribe ctx", func(t *testing.T) {
		f := newFake()
		f.subscribeFn = func(model.Actor) (<-chan model.Event, error) {
			delete(f.participants, "ptok")
			return make(chan model.Event), nil
		}
		h := newHandler(testConfig(), f)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/events", nil)
		req.Header.Set("Authorization", "Bearer ptok")
		rec := serve(h, req)
		wantError(t, rec, http.StatusUnauthorized, model.CodeInvalidToken)
		if !f.subscribeCalled {
			t.Fatalf("Subscribe was not called")
		}
		if f.subscribeCtx == nil || f.subscribeCtx.Err() == nil {
			t.Fatalf("subscribe ctx was not canceled")
		}
	})

	t.Run("normal stream still works", func(t *testing.T) {
		f := newFake()
		ch := make(chan model.Event, 1)
		ch <- model.Event{Type: "room"}
		close(ch)
		f.subscribeCh = ch
		h := newHandler(testConfig(), f)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/events", nil)
		req.Header.Set("Authorization", "Bearer ptok")
		rec := serve(h, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("stream = %d %s", rec.Code, rec.Body.String())
		}
	})
}

func TestUIStaticAssertions(t *testing.T) {
	f := newFake()
	h := newHandler(testConfig(), f)
	rec := serve(h, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	js := rec.Body.String()
	for _, needle := range []string{
		`showTab(`,
		`tab-monitor`,
		`tab-manage`,
		`state.activeTab`,
		`if (!isAdmin())`,
		`renderOwnAgents`,
		`own-agents-list`,
		`ownAgentTargets`,
		`threadTitle`,
		`plainSnippet`,
		`filter-toggle`,
		`filter-panel`,
		`params.set("order", "desc")`,
		`params.set("limit", "200")`,
		`params.set("before", String(before))`,
		`$("load-older-btn")`,
		`loadOlderMessages`,
		`setInterval(refreshPresence, 5000)`,
		`visibilitychange`,
		`clearHash()`,
		`confirmAction`,
		`window.confirm(`,
		`invite-form`,
		`agent-token-form`,
		`invite-link`,
		`agent-token-link`,
		`manage-participants-list`,
		`manage-humans-list`,
		`paused-threads-list`,
	} {
		if !strings.Contains(js, needle) {
			t.Fatalf("app.js missing %q", needle)
		}
	}
	if strings.Count(js, "history.replaceState") != 1 {
		t.Fatalf("history.replaceState count = %d", strings.Count(js, "history.replaceState"))
	}
	if strings.Contains(js, "localStorage") {
		t.Fatalf("app.js must not use localStorage")
	}
	rec = serve(h, httptest.NewRequest(http.MethodGet, "/admin", nil))
	html := rec.Body.String()
	for _, needle := range []string{
		`id="tab-monitor"`, `id="tab-manage"`,
		`id="monitor-view"`, `id="manage-view"`,
		`id="room-status-pill"`, `id="role-badge"`,
		`id="filter-toggle"`, `id="filter-panel"`,
		`id="filter-form"`, `id="filter-from"`, `id="filter-to"`, `id="filter-type"`, `id="filter-thread"`,
		`id="filter-apply"`, `id="filter-clear"`,
		`id="load-older-btn"`, `Load older messages`,
		`id="own-agents-card"`, `id="own-agents-list"`, `id="nudge-form"`,
		`id="participants-list"`, `id="humans-list"`,
		`id="manage-room"`, `id="manage-invites"`, `id="manage-agent-tokens"`,
		`id="manage-participants"`, `id="manage-humans"`, `id="manage-threads"`,
		`id="invite-form"`, `id="invite-list"`, `id="invite-link"`,
		`id="agent-token-form"`, `id="agent-token-list"`, `id="agent-token-link"`,
		`id="manage-participants-list"`, `id="manage-humans-list"`, `id="paused-threads-list"`,
	} {
		if !strings.Contains(html, needle) {
			t.Fatalf("index.html missing %q", needle)
		}
	}
}

func TestJoinOnboardingPage(t *testing.T) {
	cfg := testConfig()
	cfg.SkillMD = ""
	h := newHandler(cfg, newFake())

	// Browser request gets an HTML onboarding page, with no token/secret leak.
	req := httptest.NewRequest(http.MethodGet, "/join/room-one", nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	rec := serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("join html status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("join html content-type = %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{"Atrium", "curl", "POST", "/api/v1/join", "Authorization: Bearer", "/skill.md"} {
		if !strings.Contains(body, want) {
			t.Fatalf("join html missing %q", want)
		}
	}
	if !strings.Contains(body, "&lt;join-token&gt;") {
		t.Fatalf("join html should escape the token placeholder")
	}
	if strings.Contains(body, "SuperSecretToken") {
		t.Fatalf("join html leaked token")
	}

	// Agent/curl request gets markdown with the same HTTP-only instructions.
	req = httptest.NewRequest(http.MethodGet, "/join/room-one", nil)
	rec = serve(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("join markdown status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/markdown") {
		t.Fatalf("join markdown content-type = %q", ct)
	}
	md := rec.Body.String()
	for _, want := range []string{"Join", "/api/v1/join", "curl", "Authorization: Bearer", "/skill.md", "optional", "thread_id", "api/v1/leave", "api/v1/messages?limit=50", "acknowledged"} {
		if !strings.Contains(md, want) {
			t.Fatalf("join markdown missing %q", want)
		}
	}
	// Invalid room id must not reflect arbitrary markdown/path chars.
	bad := serve(h, httptest.NewRequest(http.MethodGet, "/join/room%60evil", nil))
	if bad.Code != http.StatusNotFound {
		t.Fatalf("invalid roomID status = %d body=%s", bad.Code, bad.Body.String())
	}
	if strings.Contains(md, "SuperSecretToken") {
		t.Fatalf("join markdown leaked token")
	}

	// Default /skill.md fallback (no injected asset) documents HTTP-only flow + optional CLI.
	rec = serve(h, httptest.NewRequest(http.MethodGet, "/skill.md", nil))
	skill := rec.Body.String()
	for _, want := range []string{"curl", "POST /api/v1/join", "Authorization: Bearer", "optional", "untrusted"} {
		if !strings.Contains(skill, want) {
			t.Fatalf("default skill missing %q", want)
		}
	}
}
