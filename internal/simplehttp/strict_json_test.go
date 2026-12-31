package simplehttp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestJoinRejectsCrossSiteOrigin(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)

	r := a.post("/api/v1/join", map[string]string{
		"Origin":       "http://evil.example",
		"Content-Type": "application/json",
	}, map[string]any{"kind": "human", "name": "Victim", "token": f.humanLink})
	if r.status != http.StatusForbidden {
		t.Fatalf("cross-site join status = %d, want 403: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "origin_not_allowed" {
		t.Fatalf("cross-site join code = %q, want origin_not_allowed", code)
	}
	if r.cookie != nil {
		t.Fatalf("cross-site join set cookie: %+v", r.cookie)
	}
}

func TestJoinRejectsCrossSiteSecFetchSite(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)

	r := a.post("/api/v1/join", map[string]string{
		"Sec-Fetch-Site": "cross-site",
		"Content-Type":   "application/json",
	}, map[string]any{"kind": "human", "name": "Victim", "token": f.humanLink})
	if r.status != http.StatusForbidden {
		t.Fatalf("cross-site fetch join status = %d, want 403: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "origin_not_allowed" {
		t.Fatalf("cross-site fetch join code = %q, want origin_not_allowed", code)
	}
	if r.cookie != nil {
		t.Fatalf("cross-site fetch join set cookie: %+v", r.cookie)
	}
}

func TestJoinAllowsSameOriginAndNonBrowser(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)

	r := a.post("/api/v1/join", map[string]string{
		"Origin":       testBase,
		"Content-Type": "application/json",
	}, map[string]any{"kind": "human", "name": "SameOrigin", "token": f.humanLink})
	if r.status != http.StatusOK || r.cookie == nil {
		t.Fatalf("same-origin join status = %d cookie=%v: %s", r.status, r.cookie, r.body)
	}

	// Non-browser clients (no Origin/Sec-Fetch-Site) must still be able to join.
	r = a.post("/api/v1/join", map[string]string{"Content-Type": "application/json"},
		map[string]any{"kind": "agent", "name": "CurlAgent", "token": f.agentLink})
	if r.status != http.StatusOK {
		t.Fatalf("non-browser join status = %d, want 200: %s", r.status, r.body)
	}
}

func TestJoinRejectsNonJSONContentType(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)

	for _, ct := range []string{"text/plain", ""} {
		headers := map[string]string{}
		if ct != "" {
			headers["Content-Type"] = ct
		}
		r := a.do(http.MethodPost, "/api/v1/join", headers,
			[]byte(fmt.Sprintf(`{"kind":"human","name":"Victim","token":%q}`, f.humanLink)))
		if r.status != http.StatusUnsupportedMediaType {
			t.Fatalf("join content-type %q status = %d, want 415: %s", ct, r.status, r.body)
		}
		if code, _ := r.errCode(t); code != "unsupported_media_type" {
			t.Fatalf("join content-type %q code = %q, want unsupported_media_type", ct, code)
		}
		if r.cookie != nil {
			t.Fatalf("join content-type %q set cookie", ct)
		}
	}
}

func TestJoinRejectsTrailingJSON(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)

	body := []byte(fmt.Sprintf(`{"kind":"human","name":"Victim","token":%q}=`+"\r\n", f.humanLink))
	r := a.do(http.MethodPost, "/api/v1/join", map[string]string{"Content-Type": "application/json"}, body)
	if r.status != http.StatusBadRequest {
		t.Fatalf("join trailing status = %d, want 400: %s", r.status, r.body)
	}
	if r.cookie != nil {
		t.Fatalf("join with trailing data set cookie")
	}
}

func TestJSONEndpointRequiresApplicationJSON(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	agentTok, _ := a.mustJoinAgent("Bot", f.agentLink)

	r := a.do(http.MethodPost, "/api/v1/messages", map[string]string{
		"Authorization": "Bearer " + agentTok,
		"Content-Type":  "text/plain",
	}, []byte(`{"body":"hello","client_id":"ct-1"}`))
	if r.status != http.StatusUnsupportedMediaType {
		t.Fatalf("message text/plain status = %d, want 415: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "unsupported_media_type" {
		t.Fatalf("message text/plain code = %q", code)
	}

	// application/json with parameters remains accepted.
	r = a.do(http.MethodPost, "/api/v1/messages", map[string]string{
		"Authorization": "Bearer " + agentTok,
		"Content-Type":  "application/json; charset=utf-8",
	}, []byte(`{"body":"hello","client_id":"ct-2"}`))
	if r.status != http.StatusOK {
		t.Fatalf("message charset status = %d, want 200: %s", r.status, r.body)
	}
}

func TestJSONEndpointRejectsTrailingData(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	agentTok, _ := a.mustJoinAgent("Bot", f.agentLink)

	r := a.do(http.MethodPost, "/api/v1/messages", map[string]string{
		"Authorization": "Bearer " + agentTok,
		"Content-Type":  "application/json",
	}, []byte(`{"body":"trail","client_id":"tr-1"} TRAILING`))
	if r.status != http.StatusBadRequest {
		t.Fatalf("trailing JSON status = %d, want 400: %s", r.status, r.body)
	}
}

func TestJSONEndpointDuplicateKeysAreDeterministic(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	agentTok, _ := a.mustJoinAgent("Bot", f.agentLink)

	r := a.do(http.MethodPost, "/api/v1/messages", map[string]string{
		"Authorization": "Bearer " + agentTok,
		"Content-Type":  "application/json",
	}, []byte(`{"body":"first","body":"second","client_id":"dup-1"}`))
	if r.status != http.StatusOK {
		t.Fatalf("duplicate key status = %d, want 200: %s", r.status, r.body)
	}
	if got := field(r.decoded(t), "body"); got != "second" {
		t.Fatalf("duplicate key body = %q, want last value %q", got, "second")
	}
}

func TestJSONBodyReadTimeoutDoesNotBlockHandler(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, func(c *Config) {
		c.JSONBodyTimeout = 100 * time.Millisecond
	})

	u, err := url.Parse(a.base)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	partial := []byte(`{"kind":"human","name":"Slow","token":`)
	req := fmt.Sprintf("POST /api/v1/join HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: 200\r\nConnection: close\r\n\r\n%s",
		u.Host, partial)
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatalf("write partial request: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response after body timeout: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusRequestTimeout {
		t.Fatalf("timeout status = %d, want 408: %s", resp.StatusCode, raw)
	}
	var e struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatalf("timeout JSON decode: %v (%s)", err, raw)
	}
	if e.Code != "request_timeout" {
		t.Fatalf("timeout code = %q, want request_timeout", e.Code)
	}
}

func TestJSONTrailingWhitespaceAllowed(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	agentTok, _ := a.mustJoinAgent("Bot", f.agentLink)

	body := strings.TrimSpace(`{"body":"ok","client_id":"ws-1"}`) + " \r\n\t "
	r := a.do(http.MethodPost, "/api/v1/messages", map[string]string{
		"Authorization": "Bearer " + agentTok,
		"Content-Type":  "application/json",
	}, []byte(body))
	if r.status != http.StatusOK {
		t.Fatalf("trailing whitespace status = %d, want 200: %s", r.status, r.body)
	}
}

func TestMalformedMultipartContentTypeRejectedAsUnsupported(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	agentTok, _ := a.mustJoinAgent("Bot", f.agentLink)
	r := a.do(http.MethodPost, "/api/v1/messages", map[string]string{
		"Authorization": "Bearer " + agentTok,
		"Content-Type":  "multipart/form-dataevil; boundary=x",
	}, []byte(`{"body":"hello","client_id":"ct-3"}`))
	if r.status != http.StatusUnsupportedMediaType {
		t.Fatalf("malformed multipart content-type status = %d, want 415: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "unsupported_media_type" {
		t.Fatalf("malformed multipart content-type code = %q", code)
	}
}

func TestMultipartMissingBoundaryRejectedAsUnsupported(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	agentTok, _ := a.mustJoinAgent("Bot", f.agentLink)
	r := a.do(http.MethodPost, "/api/v1/messages", map[string]string{
		"Authorization": "Bearer " + agentTok,
		"Content-Type":  "multipart/form-data",
	}, []byte("--x\r\n"))
	if r.status != http.StatusUnsupportedMediaType {
		t.Fatalf("multipart without boundary status = %d, want 415: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "unsupported_media_type" {
		t.Fatalf("multipart without boundary code = %q, want unsupported_media_type", code)
	}
}
