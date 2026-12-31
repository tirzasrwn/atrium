package simplehttp

import (
	"net/http"
	"strings"
	"testing"
)

func TestMethodNotAllowedReturnsJSON405AndAllow(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)

	cases := []struct {
		method, path string
		allow        []string
	}{
		{"PUT", "/api/v1/messages", []string{"GET", "HEAD", "POST"}},
		{"DELETE", "/api/v1/messages", []string{"GET", "HEAD", "POST"}},
		{"OPTIONS", "/api/v1/messages", []string{"GET", "HEAD", "POST"}},
		{"GET", "/api/v1/join", []string{"POST"}},
		{"POST", "/chat", []string{"GET", "HEAD"}},
		{"POST", "/api/v1/files/f_abc", []string{"GET", "HEAD"}},
		{"GET", "/api/v1/participants/agt_abc/kick", []string{"POST"}},
		{"GET", "/api/v1/participants/agt_abc/claim", []string{"POST"}},
		{"GET", "/api/v1/keep", []string{"POST", "DELETE"}},
		{"GET", "/api/v1/messages/m_abc", []string{"PATCH", "DELETE"}},
		{"PUT", "/api/v1/messages/m_abc", []string{"PATCH", "DELETE"}},
		{"POST", "/api/v1/messages/m_abc", []string{"PATCH", "DELETE"}},
		{"OPTIONS", "/api/v1/messages/m_abc", []string{"PATCH", "DELETE"}},
	}
	for _, tc := range cases {
		r := a.do(tc.method, tc.path, nil, nil)
		if r.status != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s status = %d, want 405: %s", tc.method, tc.path, r.status, r.body)
		}
		if code, _ := r.errCode(t); code != "method_not_allowed" {
			t.Fatalf("%s %s code = %q, want method_not_allowed", tc.method, tc.path, code)
		}
		allow := r.header("Allow")
		for _, want := range tc.allow {
			if !strings.Contains(allow, want) {
				t.Fatalf("%s %s Allow = %q, missing %q", tc.method, tc.path, allow, want)
			}
		}
	}
}

func TestUnknownPathsStillJSON404(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/nope"},
		{"POST", "/chat/extra"},
		{"GET", "/api/v1/messages/extra/child"},
		{"GET", "/api/v1/files/a/b"},
		{"GET", "/chat/"},
	} {
		r := a.do(tc.method, tc.path, nil, nil)
		if r.status != http.StatusNotFound {
			t.Fatalf("%s %s status = %d, want 404: %s", tc.method, tc.path, r.status, r.body)
		}
		if code, _ := r.errCode(t); code != "not_found" {
			t.Fatalf("%s %s code = %q, want not_found", tc.method, tc.path, code)
		}
		if allow := r.header("Allow"); allow != "" {
			t.Fatalf("%s %s unexpected Allow = %q", tc.method, tc.path, allow)
		}
	}
}
