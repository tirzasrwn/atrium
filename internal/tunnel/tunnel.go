// Package tunnel detects and starts best-effort public tunnel helpers.
package tunnel

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	startTimeout = 15 * time.Second
	maxLogBytes  = 8 << 10
)

var candidates = []string{"cloudflared", "tailscale", "ngrok", "tunnelmole", "pinggy"}

// Detect returns the first available tunnel helper in preference order:
// cloudflared, tailscale, ngrok, tunnelmole, pinggy.
func Detect() (string, bool) {
	for _, name := range candidates {
		if _, err := helperBinary(name); err == nil {
			return name, true
		}
	}
	return "", false
}

// helperBinary resolves the executable for a tunnel helper name. tunnelmole
// ships two CLI names (tmole and tunnelmole); prefer the short one. pinggy
// uses the system OpenSSH client.
func helperBinary(name string) (string, error) {
	switch name {
	case "tunnelmole":
		for _, bin := range []string{"tmole", "tunnelmole"} {
			if p, err := exec.LookPath(bin); err == nil {
				return p, nil
			}
		}
		return "", fmt.Errorf("%s not found in PATH; %s", name, installHint(name))
	case "pinggy":
		p, err := exec.LookPath("ssh")
		if err != nil {
			return "", fmt.Errorf("%s needs the OpenSSH client (ssh) in PATH; %s: %w", name, installHint(name), err)
		}
		return p, nil
	}
	p, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%s not found in PATH; %s: %w", name, installHint(name), err)
	}
	return p, nil
}

func installHint(name string) string {
	switch name {
	case "cloudflared":
		return "install cloudflared from https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/ (or pass --public-url if you run a tunnel yourself)"
	case "tailscale":
		return "install tailscale from https://tailscale.com/download (or pass --public-url if you run a tunnel yourself)"
	case "ngrok":
		return "install ngrok from https://ngrok.com/download (or pass --public-url if you run a tunnel yourself)"
	case "tunnelmole":
		return "install tunnelmole with \"npm install -g tunnelmole\" (or run \"npx tunnelmole <port>\" and pass --public-url https://<host>)"
	case "pinggy":
		return "install the OpenSSH client (ssh); pinggy runs \"ssh -p 443 -R0:localhost:<port> a.pinggy.io\" (or pass --public-url https://<host> if you run a tunnel yourself)"
	default:
		return "install cloudflared, tunnelmole, pinggy, tailscale, or ngrok (or pass --public-url if you run a tunnel yourself)"
	}
}

func portFromURL(localURL string) (string, error) {
	u, err := url.Parse(localURL)
	if err != nil {
		return "", fmt.Errorf("parse local URL %q: %w", localURL, err)
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return port, nil
}

func argsFor(name, localURL string) ([]string, error) {
	switch name {
	case "cloudflared":
		return []string{"tunnel", "--url", localURL}, nil
	case "ngrok":
		return []string{"http", localURL}, nil
	case "tailscale":
		return []string{"funnel", localURL}, nil
	case "tunnelmole":
		port, err := portFromURL(localURL)
		if err != nil {
			return nil, err
		}
		return []string{port}, nil
	case "pinggy":
		port, err := portFromURL(localURL)
		if err != nil {
			return nil, err
		}
		return []string{
			"-tt",
			"-o", "StrictHostKeyChecking=no",
			"-o", "UserKnownHostsFile=/dev/null",
			"-o", "ServerAliveInterval=30",
			"-o", "ServerAliveCountMax=3",
			"-p", "443",
			"-R0:localhost:" + port,
			"a.pinggy.io",
		}, nil
	default:
		return nil, fmt.Errorf("unsupported tunnel helper %q; supported helpers: cloudflared, tunnelmole, pinggy, tailscale, ngrok; %s", name, installHint(""))
	}
}

// commandEnv returns overrides for helpers that misbehave in a real terminal.
// Pinggy draws a full-screen TUI (cursor-positioning escapes, no newlines)
// when TERM is a capable terminal, which hides the URL from the line parser;
// TERM=dumb makes it print plain URL lines instead.
func commandEnv(name string) []string {
	if name != "pinggy" {
		return nil
	}
	env := os.Environ()
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "TERM=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "TERM=dumb")
}

// Start launches the named tunnel helper (cloudflared, tunnelmole, pinggy,
// tailscale, or ngrok) and waits for it to report a public https:// URL on
// stdout or stderr. On success, stop terminates the process and waits for it
// to exit.
func Start(ctx context.Context, name, localURL string) (publicURL string, stop func(), err error) {
	args, err := argsFor(name, localURL)
	if err != nil {
		return "", nil, err
	}
	bin, err := helperBinary(name)
	if err != nil {
		return "", nil, err
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	if env := commandEnv(name); env != nil {
		cmd.Env = env
	}
	configureProcessGroup(cmd)

	lines := &lineCollector{urlCh: make(chan string, 1)}
	cmd.Stdout = &streamWriter{lines: lines, stream: 1}
	cmd.Stderr = &streamWriter{lines: lines, stream: 2}

	if err := cmd.Start(); err != nil {
		return "", nil, fmt.Errorf("start %s: %w", name, err)
	}

	waitCh := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(waitCh)
	}()

	var once sync.Once
	stop = func() {
		once.Do(func() {
			killProcessGroup(cmd)
			<-waitCh
		})
	}
	abort := func() {
		killProcessGroup(cmd)
		<-waitCh
	}

	timer := time.NewTimer(startTimeout)
	defer timer.Stop()

	for {
		select {
		case u := <-lines.urlCh:
			return u, stop, nil
		case <-waitCh:
			// cmd.Wait has returned, so os/exec copy goroutines are done and
			// all output has been processed by the writers.
			lines.flush()
			if u, ok := lines.firstURL(); ok {
				return u, stop, nil
			}
			if waitErr != nil {
				return "", nil, fmt.Errorf("%s exited before reporting a public URL: %v%s", name, waitErr, lines.outputSuffix())
			}
			return "", nil, fmt.Errorf("%s exited before reporting a public URL%s", name, lines.outputSuffix())
		case <-ctx.Done():
			abort()
			return "", nil, fmt.Errorf("%s cancelled while waiting for public URL: %w", name, ctx.Err())
		case <-timer.C:
			abort()
			return "", nil, fmt.Errorf("%s did not report a public https:// URL within %s%s", name, startTimeout, lines.outputSuffix())
		}
	}
}

type streamWriter struct {
	lines  *lineCollector
	stream int
}

func (s *streamWriter) Write(p []byte) (int, error) {
	s.lines.write(s.stream, p)
	return len(p), nil
}

// lineCollector accumulates helper output across stdout/stderr and extracts
// the first valid https URL.
type lineCollector struct {
	mu      sync.Mutex
	urlCh   chan string
	url     string
	hasURL  bool
	pending [2][]byte
	log     []byte
}

func (c *lineCollector) write(stream int, p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.log = append(c.log, p...)
	if len(c.log) > maxLogBytes {
		c.log = c.log[len(c.log)-maxLogBytes:]
	}

	buf := append(c.pending[stream-1], p...)
	for {
		idx := bytes.IndexByte(buf, '\n')
		if idx < 0 {
			break
		}
		c.scanLocked(string(buf[:idx]))
		buf = buf[idx+1:]
	}
	if len(buf) > 4096 {
		// Keep a bounded tail of a long line; scan it only once complete or on exit.
		buf = buf[len(buf)-4096:]
	}
	c.pending[stream-1] = buf
}

// flush scans any buffered partial lines when the helper exits (some helpers
// print the URL without a trailing newline). Call after command output closes.
func (c *lineCollector) flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.pending {
		if len(c.pending[i]) > 0 {
			c.scanLocked(string(c.pending[i]))
			c.pending[i] = nil
		}
	}
}

func (c *lineCollector) scanLocked(line string) {
	if c.hasURL {
		return
	}
	if u, ok := extractURL(stripANSI(line)); ok {
		c.url = u
		c.hasURL = true
		select {
		case c.urlCh <- u:
		default:
		}
	}
}

func (c *lineCollector) outputSuffix() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := strings.TrimSpace(string(c.log))
	if out == "" {
		return ""
	}
	if len(out) > 500 {
		out = out[len(out)-500:]
	}
	return ": " + out
}

func (c *lineCollector) firstURL() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.url, c.hasURL
}

var urlPattern = regexp.MustCompile(`https://[^\s"'<>|\x00-\x1f]+`)

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// stripANSI removes ANSI CSI sequences so terminal-drawn output cannot glue
// escapes onto a URL (url.Parse rejects control characters).
func stripANSI(s string) string {
	if !strings.ContainsRune(s, 0x1b) {
		return s
	}
	return ansiPattern.ReplaceAllString(s, " ")
}

var tunnelHostSuffixes = []string{
	".trycloudflare.com",
	".cfargotunnel.com",
	".ngrok-free.app",
	".ngrok-free.dev",
	".ngrok.io",
	".ngrok.app",
	".ts.net",
	".tunnelmole.net",
	".tunnelmole.com",
	".pinggy-free.link",
	".free.pinggy.net",
	".pinggy.link",
}

var ignoredTunnelHosts = []string{
	"cloudflare.com",
	"github.com",
	"tailscale.com",
	"ngrok.com",
	"dashboard.tunnelmole.com",
	"pinggy.io",
}

func isTunnelHost(host string) bool {
	h := strings.ToLower(host)
	for _, suffix := range tunnelHostSuffixes {
		if strings.HasSuffix(h, suffix) {
			return true
		}
	}
	return false
}

func isIgnoredHost(host string) bool {
	h := strings.ToLower(host)
	for _, suffix := range ignoredTunnelHosts {
		if h == suffix || strings.HasSuffix(h, "."+suffix) {
			return true
		}
	}
	return false
}

func extractURL(line string) (string, bool) {
	fallback := ""
	for _, raw := range urlPattern.FindAllString(line, -1) {
		u := strings.TrimRight(raw, ".,;:!?)]}")
		parsed, err := url.Parse(u)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
			continue
		}
		host := parsed.Hostname()
		if host == "" || isIgnoredHost(host) {
			continue
		}
		if isTunnelHost(host) {
			return u, true
		}
		if fallback == "" {
			fallback = u
		}
	}
	if fallback != "" {
		return fallback, true
	}
	return "", false
}
