package tunnel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func makeBin(t *testing.T, dir, name, script string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestDetectOrderAndMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	t.Run("none", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("PATH", dir)
		if name, ok := Detect(); ok || name != "" {
			t.Fatalf("Detect() = %q, %v; want empty,false", name, ok)
		}
	})
	t.Run("removed helpers are ignored", func(t *testing.T) {
		dir := t.TempDir()
		makeBin(t, dir, "ngrok", "#!/bin/sh\nexit 0\n")
		makeBin(t, dir, "tmole", "#!/bin/sh\nexit 0\n")
		makeBin(t, dir, "ssh", "#!/bin/sh\nexit 0\n")
		t.Setenv("PATH", dir)
		if name, ok := Detect(); ok || name != "" {
			t.Fatalf("Detect() = %q, %v; want empty,false", name, ok)
		}
	})
	t.Run("tailscale only", func(t *testing.T) {
		dir := t.TempDir()
		makeBin(t, dir, "tailscale", "#!/bin/sh\nexit 0\n")
		t.Setenv("PATH", dir)
		if name, ok := Detect(); !ok || name != "tailscale" {
			t.Fatalf("Detect() = %q, %v; want tailscale,true", name, ok)
		}
	})
	t.Run("tailscale first", func(t *testing.T) {
		dir := t.TempDir()
		makeBin(t, dir, "cloudflared", "#!/bin/sh\nexit 0\n")
		makeBin(t, dir, "tailscale", "#!/bin/sh\nexit 0\n")
		t.Setenv("PATH", dir)
		if name, ok := Detect(); !ok || name != "tailscale" {
			t.Fatalf("Detect() = %q, %v; want tailscale,true", name, ok)
		}
	})
}

func TestStartMissingBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for _, name := range []string{"cloudflared", "tailscale"} {
		url, stop, err := Start(context.Background(), name, "http://127.0.0.1:8787")
		if err == nil {
			if stop != nil {
				stop()
			}
			t.Fatalf("%s: expected error", name)
		}
		if url != "" {
			t.Fatalf("%s: url = %q, want empty", name, url)
		}
		if stop != nil {
			t.Fatalf("%s: stop should be nil on error", name)
		}
		msg := strings.ToLower(err.Error())
		if !strings.Contains(msg, name) || !strings.Contains(msg, "install") {
			t.Fatalf("%s: error lacks name/install guidance: %v", name, err)
		}
	}
	for _, name := range []string{"ngrok", "tunnelmole", "pinggy", "nope"} {
		if _, _, err := Start(context.Background(), name, "http://127.0.0.1:8787"); err == nil {
			t.Fatalf("%s: expected error for unsupported helper", name)
		}
	}
}

func waitForFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return strings.TrimSpace(string(b))
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
	return ""
}

func TestStartFakeCloudflaredAndStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	pidFile := filepath.Join(dir, "pid")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > " + argsFile + "\n" +
		"echo $$ > " + pidFile + "\n" +
		"echo '2026-INF |  https://fake-tunnel.trycloudflare.com  |' >&2\n" +
		"/bin/sleep 30\n"
	makeBin(t, dir, "cloudflared", script)
	t.Setenv("PATH", dir)

	url, stop, err := Start(context.Background(), "cloudflared", "http://127.0.0.1:8787")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if url != "https://fake-tunnel.trycloudflare.com" {
		t.Fatalf("publicURL = %q", url)
	}
	if stop == nil {
		t.Fatal("stop is nil")
	}
	pid := waitForFile(t, pidFile)
	args := waitForFile(t, argsFile)
	if args != "tunnel\n--url\nhttp://127.0.0.1:8787" {
		t.Fatalf("cloudflared args = %q", args)
	}
	// process should be running before stop
	if err := syscall.Kill(atoi(pid), 0); err != nil {
		t.Fatalf("fake process not running before stop: %v", err)
	}
	done := make(chan struct{})
	go func() {
		stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("stop did not return")
	}
	// idempotent stop
	stop()
	// process should be gone (retry briefly for OS reap)
	deadline := time.Now().Add(time.Second)
	for {
		err := syscall.Kill(atoi(pid), 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %s still alive after stop (err=%v)", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			continue
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func TestLineCollectorStripsANSI(t *testing.T) {
	c := &lineCollector{urlCh: make(chan string, 1)}
	c.write(1, []byte("\x1b[5;4Hhttps://ansi-drawn.trycloudflare.com\x1b[0m\n"))
	u, ok := c.firstURL()
	if !ok || u != "https://ansi-drawn.trycloudflare.com" {
		t.Fatalf("firstURL = %q, %v; want URL without ANSI escapes", u, ok)
	}
}

func TestStartFakeTailscale(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > " + argsFile + "\n" +
		"echo 'Available on the internet: https://fake.tail1234.ts.net/'\n" +
		"/bin/sleep 30\n"
	makeBin(t, dir, "tailscale", script)
	t.Setenv("PATH", dir)

	url, stop, err := Start(context.Background(), "tailscale", "http://127.0.0.1:8787")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stop()
	if url != "https://fake.tail1234.ts.net" {
		t.Fatalf("publicURL = %q", url)
	}
	if args := waitForFile(t, argsFile); args != "funnel\nhttp://127.0.0.1:8787" {
		t.Fatalf("tailscale args = %q", args)
	}
}

func TestStartFakeExitsWithoutURL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	makeBin(t, dir, "cloudflared", "#!/bin/sh\necho 'failed to authenticate' >&2\nexit 1\n")
	t.Setenv("PATH", dir)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	url, stop, err := Start(ctx, "cloudflared", "http://127.0.0.1:8787")
	if err == nil {
		stop()
		t.Fatal("expected error when helper exits without URL")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("Start took too long to detect exited helper: %v", time.Since(start))
	}
	if url != "" || stop != nil {
		t.Fatalf("url/stap on error = %q, %v", url, stop != nil)
	}
	if !strings.Contains(err.Error(), "failed to authenticate") {
		t.Fatalf("error lacks helper output: %v", err)
	}
}

func TestStartFailsWhenHelperExitsImmediatelyAfterURL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	makeBin(t, dir, "cloudflared", "#!/bin/sh\necho 'https://quick-print.trycloudflare.com' >&2\n")
	t.Setenv("PATH", dir)

	url, stop, err := Start(context.Background(), "cloudflared", "http://127.0.0.1:8787")
	if err == nil {
		if stop != nil {
			stop()
		}
		t.Fatal("Start returned success for a helper that exited immediately")
	}
	if url != "" || stop != nil {
		t.Fatalf("url/stop on error = %q, %v; want empty/nil", url, stop != nil)
	}
}

func TestStartIgnoresArbitraryHTTPSDocsURL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo 'docs: https://example.com/docs' >&2\n" +
		"echo 'INF | https://real-quick.trycloudflare.com |' >&2\n" +
		"/bin/sleep 5\n"
	makeBin(t, dir, "cloudflared", script)
	t.Setenv("PATH", dir)

	url, stop, err := Start(context.Background(), "cloudflared", "http://127.0.0.1:8787")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stop()
	if url != "https://real-quick.trycloudflare.com" {
		t.Fatalf("publicURL = %q, want real tunnel URL", url)
	}
}

func TestStartTimesOutOnNonTunnelURL(tt *testing.T) {
	if runtime.GOOS == "windows" {
		tt.Skip("shell-script based test")
	}
	dir := tt.TempDir()
	script := "#!/bin/sh\necho 'docs: https://example.com/docs' >&2\n/bin/sleep 5\n"
	makeBin(tt, dir, "cloudflared", script)
	tt.Setenv("PATH", dir)
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()

	url, stop, err := Start(ctx, "cloudflared", "http://127.0.0.1:8787")
	if err == nil {
		if stop != nil {
			stop()
		}
		tt.Fatal("Start accepted a non-tunnel docs URL")
	}
	if url != "" || stop != nil {
		tt.Fatalf("url/stop on error = %q, %v", url, stop != nil)
	}
}

func TestNormalizePublicURL(t *testing.T) {
	valid := map[string]string{
		"https://example.com":        "https://example.com",
		"https://EXAMPLE.com/":       "https://example.com",
		" https://example.com:443 ":  "https://example.com",
		"https://example.com:8443":   "https://example.com:8443",
		"https://[2001:db8::1]:443/": "https://[2001:db8::1]",
		"https://[2001:db8::1]:8443": "https://[2001:db8::1]:8443",
	}
	for in, want := range valid {
		got, err := NormalizePublicURL(in)
		if err != nil || got != want {
			t.Errorf("NormalizePublicURL(%q) = %q, %v; want %q, nil", in, got, err, want)
		}
	}
	invalid := []string{
		"http://example.com",
		"https://",
		"https://user:pass@example.com",
		"https://example.com?x=1",
		"https://example.com#frag",
		"https://example.com/path",
		"https://example.com//",
		"//example.com",
		"example.com",
		"https://exa mple.com",
		"https://example.com:99999",
		"https://example.com:abc",
		"https://example.com:",
		"https://example.com/\n",
	}
	for _, in := range invalid {
		if got, err := NormalizePublicURL(in); err == nil {
			t.Errorf("NormalizePublicURL(%q) = %q, nil; want error", in, got)
		}
	}
}

func TestStartProcessDoneChannelAndStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo 'https://process-test.trycloudflare.com' >&2\n" +
		"/bin/sleep 5\n"
	makeBin(t, dir, "cloudflared", script)
	t.Setenv("PATH", dir)

	p, err := StartProcess(context.Background(), "cloudflared", "http://127.0.0.1:8787")
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	select {
	case <-p.Done():
		t.Fatal("process Done closed while helper should still be running")
	default:
	}
	p.Stop()
	p.Stop()
	select {
	case <-p.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("process Done did not close after Stop")
	}
}

func TestStartProcessReportsUnexpectedExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo 'https://exit-later.trycloudflare.com' >&2\n" +
		"/bin/sleep 0.6\n"
	makeBin(t, dir, "cloudflared", script)
	t.Setenv("PATH", dir)

	p, err := StartProcess(context.Background(), "cloudflared", "http://127.0.0.1:8787")
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	select {
	case <-p.Done():
	case <-time.After(3 * time.Second):
		p.Stop()
		t.Fatal("process Done did not close after helper exit")
	}
	if p.URL != "https://exit-later.trycloudflare.com" {
		t.Fatalf("URL = %q", p.URL)
	}
}

func TestLineCollectorSplitWritesAndFinalFlush(t *testing.T) {
	c := &lineCollector{urlCh: make(chan string, 1)}
	c.write(1, []byte("banner docs.example\nhttps://foo"))
	if _, ok := c.firstURL(); ok {
		t.Fatal("partial line must not be scanned before newline")
	}
	c.write(1, []byte(".trycloudflare.com\n"))
	u, ok := c.firstURL()
	if !ok || u != "https://foo.trycloudflare.com" {
		t.Fatalf("firstURL = %q, %v; want full split URL", u, ok)
	}

	c2 := &lineCollector{urlCh: make(chan string, 1)}
	c2.write(1, []byte("https://no-newline.trycloudflare.com"))
	if _, ok := c2.firstURL(); ok {
		t.Fatal("partial URL without newline should wait for flush")
	}
	c2.flush()
	u2, ok2 := c2.firstURL()
	if !ok2 || u2 != "https://no-newline.trycloudflare.com" {
		t.Fatalf("flushed URL = %q, %v", u2, ok2)
	}
}

func TestStartRespectsContextCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	makeBin(t, dir, "cloudflared", "#!/bin/sh\necho $$ > "+pidFile+"\nsleep 30\n")
	t.Setenv("PATH", dir)

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	url, stop, err := Start(ctx, "cloudflared", "http://127.0.0.1:8787")
	if err == nil {
		stop()
		t.Fatal("expected error on context timeout")
	}
	if url != "" || stop != nil {
		t.Fatalf("url/stop on error = %q, %v", url, stop != nil)
	}
	pid := waitForFile(t, pidFile)
	deadline := time.Now().Add(time.Second)
	for {
		err := syscall.Kill(atoi(pid), 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %s still alive after timeout (err=%v)", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStartCloudflaredSkipsBannerTermsAndDocs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo 'Thank you for trying Cloudflare Tunnel. Terms: https://www.cloudflare.com/website-terms/ docs: https://developers.cloudflare.com/cloudflare-one/' >&2\n" +
		"echo 'INF |  https://real-quick.trycloudflare.com  |' >&2\n" +
		"/bin/sleep 5\n"
	makeBin(t, dir, "cloudflared", script)
	t.Setenv("PATH", dir)

	url, stop, err := Start(context.Background(), "cloudflared", "http://127.0.0.1:8787")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stop()
	if url != "https://real-quick.trycloudflare.com" {
		t.Fatalf("publicURL = %q, want real tunnel URL", url)
	}
}
