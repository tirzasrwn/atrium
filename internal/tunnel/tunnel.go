// Package tunnel detects and starts best-effort public tunnel helpers.
package tunnel

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	startTimeout = 15 * time.Second
	postURLGrace = 250 * time.Millisecond
	maxLogBytes  = 8 << 10
)

var candidates = []string{"tailscale", "cloudflared"}

// Detect returns the first available tunnel helper in preference order:
// tailscale, cloudflared.
func Detect() (string, bool) {
	for _, name := range candidates {
		if _, err := helperBinary(name); err == nil {
			return name, true
		}
	}
	return "", false
}

// helperBinary resolves the executable for a tunnel helper name.
func helperBinary(name string) (string, error) {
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
	default:
		return "install tailscale or cloudflared (or pass --public-url if you run a tunnel yourself)"
	}
}

func argsFor(name, localURL string) ([]string, error) {
	switch name {
	case "cloudflared":
		return []string{"tunnel", "--url", localURL}, nil
	case "tailscale":
		return []string{"funnel", localURL}, nil
	default:
		return nil, fmt.Errorf("unsupported tunnel helper %q; supported helpers: tailscale, cloudflared; %s", name, installHint(""))
	}
}

// Process is a running tunnel helper and its lifecycle signals.
type Process struct {
	URL string

	cmd      *exec.Cmd
	done     chan struct{}
	mu       sync.Mutex
	waitErr  error
	stopOnce sync.Once
}

// Done is closed when the helper process exits.
func (p *Process) Done() <-chan struct{} { return p.done }

// WaitErr returns the helper exit error after Done is closed.
func (p *Process) WaitErr() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waitErr
}

// Stop terminates the helper process group and waits for it to exit. It is
// idempotent.
func (p *Process) Stop() {
	if p == nil {
		return
	}
	p.stopOnce.Do(func() {
		select {
		case <-p.done:
			return
		default:
		}
		killProcessGroup(p.cmd)
		<-p.done
	})
}

// Start launches the named tunnel helper (cloudflared or tailscale), waits for
// it to report a public https:// URL from a known tunnel domain, verifies it
// stays running briefly, and returns the process handle. On success, Stop
// terminates the process and waits for it to exit.
func Start(ctx context.Context, name, localURL string) (publicURL string, stop func(), err error) {
	p, err := StartProcess(ctx, name, localURL)
	if err != nil {
		return "", nil, err
	}
	return p.URL, p.Stop, nil
}

// StartProcess is Start with an explicit process handle exposing Done/WaitErr
// so callers can monitor unexpected helper exits after startup.
func StartProcess(ctx context.Context, name, localURL string) (*Process, error) {
	args, err := argsFor(name, localURL)
	if err != nil {
		return nil, err
	}
	bin, err := helperBinary(name)
	if err != nil {
		return nil, err
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	configureProcessGroup(cmd)

	lines := &lineCollector{urlCh: make(chan string, 1)}
	cmd.Stdout = &streamWriter{lines: lines, stream: 1}
	cmd.Stderr = &streamWriter{lines: lines, stream: 2}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", name, err)
	}

	p := &Process{cmd: cmd, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		p.mu.Lock()
		p.waitErr = err
		p.mu.Unlock()
		close(p.done)
	}()

	abort := func() {
		killProcessGroup(cmd)
		<-p.done
	}

	timer := time.NewTimer(startTimeout)
	defer timer.Stop()

	for {
		select {
		case u := <-lines.urlCh:
			// Do not accept a helper that prints a URL and immediately dies.
			grace := time.NewTimer(postURLGrace)
			select {
			case <-p.done:
				grace.Stop()
				return nil, fmt.Errorf("%s exited immediately after reporting %s: %v%s", name, u, p.WaitErr(), lines.outputSuffix())
			case <-ctx.Done():
				grace.Stop()
				abort()
				return nil, fmt.Errorf("%s cancelled while confirming public URL: %w", name, ctx.Err())
			case <-timer.C:
				grace.Stop()
				abort()
				return nil, fmt.Errorf("%s did not remain running after reporting %s within %s%s", name, u, startTimeout, lines.outputSuffix())
			case <-grace.C:
				grace.Stop()
				select {
				case <-p.done:
					return nil, fmt.Errorf("%s exited immediately after reporting %s: %v%s", name, u, p.WaitErr(), lines.outputSuffix())
				default:
				}
				p.URL = u
				return p, nil
			}
		case <-p.done:
			// cmd.Wait has returned, so os/exec copy goroutines are done and
			// all output has been processed by the writers.
			lines.flush()
			if u, ok := lines.firstURL(); ok {
				return nil, fmt.Errorf("%s exited immediately after reporting %s: %v%s", name, u, p.WaitErr(), lines.outputSuffix())
			}
			if err := p.WaitErr(); err != nil {
				return nil, fmt.Errorf("%s exited before reporting a public URL: %v%s", name, err, lines.outputSuffix())
			}
			return nil, fmt.Errorf("%s exited before reporting a public URL%s", name, lines.outputSuffix())
		case <-ctx.Done():
			abort()
			return nil, fmt.Errorf("%s cancelled while waiting for public URL: %w", name, ctx.Err())
		case <-timer.C:
			abort()
			return nil, fmt.Errorf("%s did not report a public https:// URL within %s%s", name, startTimeout, lines.outputSuffix())
		}
	}
}

// NormalizePublicURL validates and normalizes a public base URL as a bare
// HTTPS origin: scheme https, non-empty host, no userinfo/query/fragment, and
// only an empty or "/" path. Default port 443 is removed and host casing is
// normalized. It returns scheme://host[:port] with no trailing slash.
func NormalizePublicURL(raw string) (string, error) {
	if strings.ContainsAny(raw, "\r\n\t") {
		return "", fmt.Errorf("public URL must not contain control characters")
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("public URL is empty")
	}
	if strings.ContainsAny(s, "?#") {
		return "", fmt.Errorf("public URL must be a bare https:// host origin without query or fragment")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid public URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", fmt.Errorf("public URL must use https:// scheme")
	}
	if u.Opaque != "" || u.User != nil {
		return "", fmt.Errorf("public URL must not contain userinfo or an opaque path")
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("public URL must include a host")
	}
	if strings.HasSuffix(u.Host, ":") {
		return "", fmt.Errorf("public URL has an empty port")
	}
	if u.Path != "" && u.Path != "/" {
		return "", fmt.Errorf("public URL must not contain a path")
	}
	if u.RawPath != "" && u.RawPath != "/" {
		return "", fmt.Errorf("public URL must not contain an escaped path")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || strings.ContainsAny(host, "%/\\") {
		return "", fmt.Errorf("public URL has an invalid host")
	}
	port := u.Port()
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("public URL has an invalid port")
		}
		if n == 443 {
			port = ""
		}
	}
	authority := host
	if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	if port != "" {
		authority = net.JoinHostPort(host, port)
	}
	return "https://" + authority, nil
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
	".ts.net",
}

var ignoredTunnelHosts = []string{
	"cloudflare.com",
	"github.com",
	"tailscale.com",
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
	for _, raw := range urlPattern.FindAllString(line, -1) {
		u := strings.TrimRight(raw, ".,;:!?)]}")
		normalized, err := NormalizePublicURL(u)
		if err != nil {
			continue
		}
		parsed, err := url.Parse(normalized)
		if err != nil {
			continue
		}
		host := parsed.Hostname()
		if host == "" || isIgnoredHost(host) || !isTunnelHost(host) {
			continue
		}
		return normalized, true
	}
	return "", false
}
