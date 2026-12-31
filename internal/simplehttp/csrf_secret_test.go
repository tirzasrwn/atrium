package simplehttp

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCSRFSecretConsistentAcrossServers(t *testing.T) {
	f := newRoom(t)
	secret := []byte("0123456789abcdef0123456789abcdef")
	srv1 := newServer(f, func(c *Config) { c.CSRFSecret = secret })
	ts1 := httptest.NewServer(srv1.Handler())
	t.Cleanup(ts1.Close)
	srv2 := newServer(f, func(c *Config) { c.CSRFSecret = secret })
	ts2 := httptest.NewServer(srv2.Handler())
	t.Cleanup(ts2.Close)

	a1 := &api{t: t, base: ts1.URL}
	a2 := &api{t: t, base: ts2.URL}
	sess, _ := a1.mustJoinHuman("Ana", f.humanLink)
	if sess.csrf == "" {
		t.Fatal("join did not return a csrf token")
	}

	cookieHeader := map[string]string{"Cookie": sessionCookieName + "=" + sess.cookie}
	csrf1 := field(a1.get("/api/v1/auth/session", cookieHeader).decoded(t), "csrf_token")
	csrf2 := field(a2.get("/api/v1/auth/session", cookieHeader).decoded(t), "csrf_token")
	if csrf1 == "" || csrf1 != csrf2 {
		t.Fatalf("csrf tokens differ across same-secret servers: %q vs %q", csrf1, csrf2)
	}
	if csrf1 != sess.csrf {
		t.Fatalf("joined csrf %q != session csrf %q", sess.csrf, csrf1)
	}

	// A token derived by server 1 must be accepted by server 2.
	for label, a := range map[string]*api{"srv1": a1, "srv2": a2} {
		h := map[string]string{
			"Cookie":       sessionCookieName + "=" + sess.cookie,
			"Origin":       testBase,
			"X-CSRF-Token": sess.csrf,
		}
		r := a.post("/api/v1/messages", h, map[string]any{"body": "secret-consistency-" + label, "client_id": "csrf-" + label})
		if r.status != http.StatusOK {
			t.Fatalf("%s rejected shared-secret csrf: status %d: %s", label, r.status, r.body)
		}
	}
}

func TestEmptyCSRFSecretGeneratesRandomPerServer(t *testing.T) {
	f := newRoom(t)
	srv1 := newServer(f, nil)
	ts1 := httptest.NewServer(srv1.Handler())
	t.Cleanup(ts1.Close)
	srv2 := newServer(f, nil)
	ts2 := httptest.NewServer(srv2.Handler())
	t.Cleanup(ts2.Close)

	a1 := &api{t: t, base: ts1.URL}
	a2 := &api{t: t, base: ts2.URL}
	sess, _ := a1.mustJoinHuman("Ana", f.humanLink)
	cookieHeader := map[string]string{"Cookie": sessionCookieName + "=" + sess.cookie}
	csrf1 := field(a1.get("/api/v1/auth/session", cookieHeader).decoded(t), "csrf_token")
	csrf2 := field(a2.get("/api/v1/auth/session", cookieHeader).decoded(t), "csrf_token")
	if csrf1 == "" || csrf2 == "" {
		t.Fatalf("empty csrf token: %q / %q", csrf1, csrf2)
	}
	if csrf1 == csrf2 {
		t.Fatalf("empty CSRFSecret produced identical tokens across independent servers: %q", csrf1)
	}
	h := map[string]string{
		"Cookie":       sessionCookieName + "=" + sess.cookie,
		"Origin":       testBase,
		"X-CSRF-Token": csrf1,
	}
	r := a2.post("/api/v1/messages", h, map[string]any{"body": "should fail", "client_id": "csrf-cross"})
	if r.status != http.StatusForbidden {
		t.Fatalf("cross-random-secret csrf status = %d, want 403: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "csrf_failed" {
		t.Fatalf("cross-random-secret csrf code = %q, want csrf_failed", code)
	}
}
