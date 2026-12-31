package simplehttp

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func assertSecurityHeaders(t *testing.T, label string, h func(string) string) {
	t.Helper()
	csp := h("Content-Security-Policy")
	for _, want := range []string{
		"default-src 'self'",
		"script-src 'self'",
		"object-src 'none'",
		"base-uri 'none'",
		"frame-ancestors 'none'",
	} {
		if !strings.Contains(csp, want) {
			t.Fatalf("%s CSP %q missing %q", label, csp, want)
		}
	}
	if got := h("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("%s X-Content-Type-Options = %q, want nosniff", label, got)
	}
	if got := h("X-Frame-Options"); got != "DENY" {
		t.Fatalf("%s X-Frame-Options = %q, want DENY", label, got)
	}
	if got := h("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("%s Referrer-Policy = %q, want no-referrer", label, got)
	}
}

func TestSecurityHeadersOnPagesAndAPI(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	agentTok, _ := a.mustJoinAgent("Bee", f.agentLink)
	sess, _ := a.mustJoinHuman("Ana", f.humanLink)

	cases := []struct {
		label string
		get   func() result
	}{
		{"chat", func() result { return a.get("/chat", nil) }},
		{"app.js", func() result { return a.get("/app.js", nil) }},
		{"agent html", func() result { return a.get("/agent", map[string]string{"Accept": "text/html"}) }},
		{"agent markdown", func() result { return a.get("/agent", nil) }},
		{"healthz", func() result { return a.get("/healthz", nil) }},
		{"session", func() result {
			return a.get("/api/v1/auth/session", map[string]string{"Cookie": sessionCookieName + "=" + sess.cookie})
		}},
		{"messages", func() result { return a.get("/api/v1/messages", bearer(agentTok)) }},
		{"not found", func() result { return a.get("/does-not-exist", nil) }},
	}
	for _, tc := range cases {
		r := tc.get()
		if r.status == 0 {
			t.Fatalf("%s: no response", tc.label)
		}
		assertSecurityHeaders(t, tc.label, r.header)
	}
}

func TestHSTSOnlyOnHTTPSBase(t *testing.T) {
	f := newRoom(t)
	httpAPI := newHTTP(t, f, nil)
	if got := httpAPI.get("/healthz", nil).header("Strict-Transport-Security"); got != "" {
		t.Fatalf("HTTP HSTS = %q, want empty", got)
	}
	httpsAPI := newHTTP(t, f, func(c *Config) {
		c.BaseURL = func() string { return "https://room.example.com" }
		c.ListenAddr = "127.0.0.1:8787"
	})
	got := httpsAPI.get("/healthz", nil).header("Strict-Transport-Security")
	if !strings.Contains(got, "max-age=31536000") {
		t.Fatalf("HTTPS HSTS = %q, want max-age=31536000", got)
	}
}

func TestCacheHeadersAndVary(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	agentTok, _ := a.mustJoinAgent("Bee", f.agentLink)
	sess, _ := a.mustJoinHuman("Ana", f.humanLink)

	apiCases := []struct {
		label string
		get   func() result
	}{
		{"session", func() result {
			return a.get("/api/v1/auth/session", map[string]string{"Cookie": sessionCookieName + "=" + sess.cookie})
		}},
		{"messages", func() result { return a.get("/api/v1/messages", bearer(agentTok)) }},
		{"wait", func() result { return a.get("/api/v1/wait?timeout=10ms", bearer(agentTok)) }},
	}
	for _, tc := range apiCases {
		r := tc.get()
		if r.status != http.StatusOK {
			t.Fatalf("%s status = %d: %s", tc.label, r.status, r.body)
		}
		if got := r.header("Cache-Control"); !strings.Contains(got, "no-store") {
			t.Fatalf("%s Cache-Control = %q, want no-store", tc.label, got)
		}
		if got := r.header("Pragma"); !strings.Contains(got, "no-cache") {
			t.Fatalf("%s Pragma = %q, want no-cache", tc.label, got)
		}
	}

	agent := a.get("/agent", nil)
	if got := agent.header("Cache-Control"); !strings.Contains(got, "no-store") {
		t.Fatalf("agent Cache-Control = %q, want no-store", got)
	}
	if got := agent.header("Vary"); !strings.Contains(got, "Accept") {
		t.Fatalf("agent Vary = %q, want Accept", got)
	}
	agentHTML := a.get("/agent", map[string]string{"Accept": "text/html"})
	if got := agentHTML.header("Vary"); !strings.Contains(got, "Accept") {
		t.Fatalf("agent HTML Vary = %q, want Accept", got)
	}

	for _, path := range []string{"/chat", "/app.js", "/app.css", "/app-mermaid.js", "/skill.md"} {
		r := a.get(path, nil)
		if r.status != http.StatusOK {
			t.Fatalf("%s status = %d", path, r.status)
		}
		if got := r.header("Cache-Control"); got != "no-cache" {
			t.Fatalf("%s Cache-Control = %q, want no-cache", path, got)
		}
	}
}

func TestSSECacheControlNoStore(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, func(c *Config) {
		c.SSEHeartbeatInterval = time.Second
	})
	tok, _ := a.mustJoinAgent("Bee", f.agentLink)
	_, resp, cancel := openSSE(t, a, bearer(tok))
	defer cancel()
	if got := resp.Header.Get("Cache-Control"); !strings.Contains(got, "no-store") {
		t.Fatalf("SSE Cache-Control = %q, want no-store", got)
	}
}
