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
	t.Run("ngrok only", func(t *testing.T) {
		dir := t.TempDir()
		makeBin(t, dir, "ngrok", "#!/bin/sh\nexit 0\n")
		t.Setenv("PATH", dir)
		if name, ok := Detect(); !ok || name != "ngrok" {
			t.Fatalf("Detect() = %q, %v; want ngrok,true", name, ok)
		}
	})
	t.Run("tailscale over ngrok", func(t *testing.T) {
		dir := t.TempDir()
		makeBin(t, dir, "ngrok", "#!/bin/sh\nexit 0\n")
		makeBin(t, dir, "tailscale", "#!/bin/sh\nexit 0\n")
		t.Setenv("PATH", dir)
		if name, ok := Detect(); !ok || name != "tailscale" {
			t.Fatalf("Detect() = %q, %v; want tailscale,true", name, ok)
		}
	})
	t.Run("cloudflared first", func(t *testing.T) {
		dir := t.TempDir()
		makeBin(t, dir, "ngrok", "#!/bin/sh\nexit 0\n")
		makeBin(t, dir, "tailscale", "#!/bin/sh\nexit 0\n")
		makeBin(t, dir, "cloudflared", "#!/bin/sh\nexit 0\n")
		t.Setenv("PATH", dir)
		if name, ok := Detect(); !ok || name != "cloudflared" {
			t.Fatalf("Detect() = %q, %v; want cloudflared,true", name, ok)
		}
	})
}

func TestStartMissingBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for _, name := range []string{"cloudflared", "tailscale", "ngrok", "tunnelmole", "pinggy"} {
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
	if _, _, err := Start(context.Background(), "nope", "http://127.0.0.1:8787"); err == nil {
		t.Fatal("expected error for unsupported helper")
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

func TestStartFakeNgrokStdout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > " + argsFile + "\n" +
		"echo 'url=https://fake-ngrok.ngrok-free.app'\n" +
		"/bin/sleep 30\n"
	makeBin(t, dir, "ngrok", script)
	t.Setenv("PATH", dir)

	url, stop, err := Start(context.Background(), "ngrok", "http://127.0.0.1:9999")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stop()
	if url != "https://fake-ngrok.ngrok-free.app" {
		t.Fatalf("publicURL = %q", url)
	}
	if args := waitForFile(t, argsFile); args != "http\nhttp://127.0.0.1:9999" {
		t.Fatalf("ngrok args = %q", args)
	}
}

func TestStartFakeTunnelmole(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > " + argsFile + "\n" +
		"echo 'https://fake-tmole.tunnelmole.net ⟶   http://localhost:8787'\n" +
		"echo 'Share to Reddit: https://dashboard.tunnelmole.com/share/reddit/abc'\n" +
		"/bin/sleep 30\n"
	makeBin(t, dir, "tmole", script)
	t.Setenv("PATH", dir)

	url, stop, err := Start(context.Background(), "tunnelmole", "http://127.0.0.1:8787")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stop()
	if url != "https://fake-tmole.tunnelmole.net" {
		t.Fatalf("publicURL = %q, want tunnelmole URL", url)
	}
	if args := waitForFile(t, argsFile); args != "8787" {
		t.Fatalf("tunnelmole args = %q, want port 8787", args)
	}
}

func TestStartFakePinggy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	termFile := filepath.Join(dir, "term")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > " + argsFile + "\n" +
		"printf '%s\\n' \"$TERM\" > " + termFile + "\n" +
		"echo 'Pinggy Pro: https://dashboard.pinggy.io'\n" +
		"echo 'https://fake-123-231-172-66.run.pinggy-free.link'\n" +
		"/bin/sleep 30\n"
	makeBin(t, dir, "ssh", script)
	t.Setenv("PATH", dir)
	t.Setenv("TERM", "xterm-256color")

	url, stop, err := Start(context.Background(), "pinggy", "http://127.0.0.1:8787")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stop()
	if url != "https://fake-123-231-172-66.run.pinggy-free.link" {
		t.Fatalf("publicURL = %q, want pinggy URL", url)
	}
	args := waitForFile(t, argsFile)
	for _, want := range []string{"-p", "443", "-R0:localhost:8787", "a.pinggy.io"} {
		if !strings.Contains(args, want) {
			t.Fatalf("pinggy args missing %q: %q", want, args)
		}
	}
	if term := waitForFile(t, termFile); term != "dumb" {
		t.Fatalf("pinggy TERM = %q, want dumb", term)
	}
}

func TestLineCollectorStripsANSI(t *testing.T) {
	c := &lineCollector{urlCh: make(chan string, 1)}
	c.write(1, []byte("\x1b[5;4Hhttps://ansi-drawn.tunnelmole.net\x1b[0m\n"))
	u, ok := c.firstURL()
	if !ok || u != "https://ansi-drawn.tunnelmole.net" {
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
	if url != "https://fake.tail1234.ts.net/" {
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

func TestStartFakePrintsURLAndExits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
	dir := t.TempDir()
	makeBin(t, dir, "cloudflared", "#!/bin/sh\necho 'https://quick-print.example' >&2\n")
	t.Setenv("PATH", dir)

	url, stop, err := Start(context.Background(), "cloudflared", "http://127.0.0.1:8787")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if stop != nil {
		stop()
	}
	if url != "https://quick-print.example" {
		t.Fatalf("publicURL = %q", url)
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
	c2.write(1, []byte("https://no-newline.example"))
	if _, ok := c2.firstURL(); ok {
		t.Fatal("partial URL without newline should wait for flush")
	}
	c2.flush()
	u2, ok2 := c2.firstURL()
	if !ok2 || u2 != "https://no-newline.example" {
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
		"sleep 5\n"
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
