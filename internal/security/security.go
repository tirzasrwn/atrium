// Package security provides token generation/hashing, secret detection and
// rate limiting helpers for Atrium.
package security

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"sync"
	"time"

	"atrium/internal/model"
)

// RandomToken returns nBytes of cryptographically random data encoded as
// raw base64url (no padding).
func RandomToken(nBytes int) (string, error) {
	if nBytes <= 0 {
		return "", fmt.Errorf("token byte length must be positive, got %d", nBytes)
	}
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// HashToken returns the lowercase hex SHA-256 digest of s.
func HashToken(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

var secretPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"private_key", regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},
	{"aws_access_key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"github_token", regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{8,}|github_pat_[A-Za-z0-9_]{8,})\b`)},
	{"openai_key", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{12,}\b`)},
	{"bearer_token", regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{16,}\b`)},
	{"secret_assignment", regexp.MustCompile(`(?i)\b[A-Za-z0-9_-]*?(?:password|passwd|pwd|secret|token|api[-_]?key|access[-_]?key)["']?\s*[:=]\s*(?:"[^"]{8,}"|'[^']{8,}'|[^\s,;"']{8,})`)},
	{"credential_url", regexp.MustCompile(`(?i)\b(?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?|redis|rediss|amqp|amqps)://[^\s:/@]*:[^\s/@]+@`)},
}

// DetectSecret reports whether s looks like it contains a secret. The returned
// name identifies the matched pattern, never the secret value itself.
func DetectSecret(s string) (name string, found bool) {
	for _, p := range secretPatterns {
		if p.re.MatchString(s) {
			return p.name, true
		}
	}
	return "", false
}

// CheckMessage validates a message body and all attachments against secret
// patterns. It returns a *model.Error with CodeSecretDetected naming the
// offending field and pattern without echoing the secret value.
func CheckMessage(body string, attachments []model.Attachment) error {
	check := func(field, value string) error {
		if pat, found := DetectSecret(value); found {
			return &model.Error{
				Code:    model.CodeSecretDetected,
				Message: fmt.Sprintf("%s contains what looks like a secret matching pattern %q; remove it before sending", field, pat),
			}
		}
		return nil
	}
	if err := check("body", body); err != nil {
		return err
	}
	for i, a := range attachments {
		if err := check(fmt.Sprintf("attachments[%d].name", i), a.Name); err != nil {
			return err
		}
		if err := check(fmt.Sprintf("attachments[%d].content", i), a.Content); err != nil {
			return err
		}
	}
	return nil
}

// Bucket is a concurrency-safe token bucket with continuous refill.
type Bucket struct {
	mu     sync.Mutex
	rate   float64 // tokens per second
	burst  float64
	tokens float64
	last   time.Time
	seen   bool
}

// NewBucket creates a bucket refilling at ratePerMin tokens per minute with
// capacity burst. The bucket starts full.
func NewBucket(ratePerMin float64, burst int) *Bucket {
	if burst < 0 {
		burst = 0
	}
	rate := ratePerMin / 60
	if rate < 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		rate = 0
	}
	return &Bucket{
		rate:   rate,
		burst:  float64(burst),
		tokens: float64(burst),
	}
}

// Allow consumes one token at time now if available. When denied, retryAfter
// is the duration until one token is available (zero if the bucket never
// refills).
func (b *Bucket) Allow(now time.Time) (ok bool, retryAfter time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.seen {
		b.seen = true
		b.last = now
	} else if now.After(b.last) {
		if b.rate > 0 {
			b.tokens = math.Min(b.burst, b.tokens+now.Sub(b.last).Seconds()*b.rate)
		}
		b.last = now
	}

	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	if b.rate <= 0 {
		return false, 0
	}
	waitSeconds := (1 - b.tokens) / b.rate
	retry := time.Duration(math.Ceil(waitSeconds * float64(time.Second)))
	if retry <= 0 {
		retry = time.Nanosecond
	}
	return false, retry
}
