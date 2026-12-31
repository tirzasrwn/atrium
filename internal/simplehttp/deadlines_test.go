package simplehttp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestMultipartBodyReadTimeout(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, func(c *Config) {
		c.MultipartBodyTimeout = 100 * time.Millisecond
	})
	agentTok, _ := a.mustJoinAgent("Bot", f.agentLink)

	u, err := url.Parse(a.base)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	partial := "--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"x.txt\"\r\n\r\npartial"
	req := fmt.Sprintf("POST /api/v1/messages HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nContent-Type: multipart/form-data; boundary=b\r\nContent-Length: 500\r\nConnection: close\r\n\r\n%s",
		u.Host, agentTok, partial)
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatalf("write partial multipart request: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response after multipart timeout: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusRequestTimeout {
		t.Fatalf("multipart timeout status = %d, want 408: %s", resp.StatusCode, raw)
	}
	var e struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatalf("multipart timeout JSON decode: %v (%s)", err, raw)
	}
	if e.Code != "request_timeout" {
		t.Fatalf("multipart timeout code = %q, want request_timeout", e.Code)
	}
}

func TestUploadConcurrencyCap(t *testing.T) {
	f := newRoom(t)
	srv := newServer(f, func(c *Config) {
		c.MaxConcurrentUploads = 1
		c.MultipartBodyTimeout = 2 * time.Second
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	a := &api{t: t, base: ts.URL}
	agentTok, _ := a.mustJoinAgent("Bot", f.agentLink)

	pr, pw := io.Pipe()
	defer pw.Close()
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/messages", pr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+agentTok)
	req.Header.Set("Content-Type", "multipart/form-data; boundary=b")
	firstDone := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if resp != nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		firstDone <- err
	}()
	if _, err := pw.Write([]byte("--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"x.txt\"\r\n\r\npartial")); err != nil {
		t.Fatalf("write partial body: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for len(srv.uploadSlots) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("first upload never acquired the upload slot")
		}
		time.Sleep(5 * time.Millisecond)
	}

	second := postMultipart(a, bearer(agentTok), map[string]string{"client_id": "second"},
		map[string]uploadFile{"file": {name: "a.txt", data: []byte("x")}})
	if second.status != http.StatusTooManyRequests {
		t.Fatalf("second concurrent upload status = %d, want 429: %s", second.status, second.body)
	}
	if code, _ := second.errCode(t); code != "rate_limited" {
		t.Fatalf("second concurrent upload code = %q, want rate_limited", code)
	}
	if second.header("Retry-After") == "" {
		t.Fatal("second concurrent upload missing Retry-After")
	}

	_ = pw.Close()
	select {
	case <-firstDone:
	case <-time.After(3 * time.Second):
		t.Fatal("first upload did not finish after closing body")
	}
	deadline = time.Now().Add(2 * time.Second)
	for len(srv.uploadSlots) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("upload slot was not released after first request")
		}
		time.Sleep(5 * time.Millisecond)
	}
	third := postMultipart(a, bearer(agentTok), map[string]string{"client_id": "third"},
		map[string]uploadFile{"file": {name: "b.txt", data: []byte("y")}})
	if third.status != http.StatusOK {
		t.Fatalf("upload after release status = %d, want 200: %s", third.status, third.body)
	}
}
