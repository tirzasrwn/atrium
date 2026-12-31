package simplehttp

import (
	"math"
	"net"
	"net/http"
	"sync"
	"time"

	"atrium/internal/model"
	"atrium/internal/security"
)

// rateRule is a token bucket refilling at perMin tokens per minute with burst
// capacity. Keep these values in sync with docs and the audit addendum.
type rateRule struct {
	perMin float64
	burst  int
}

var rateRuleSet = map[string]rateRule{
	"message":      {perMin: 120, burst: 20},
	"upload":       {perMin: 30, burst: 10},
	"join":         {perMin: 300, burst: 100},
	"join_invalid": {perMin: 120, burst: 60},
	"typing":       {perMin: 120, burst: 30},
	"ack":          {perMin: 240, burst: 60},
	"heartbeat":    {perMin: 120, burst: 20},
	"claim":        {perMin: 30, burst: 10},
	"kick":         {perMin: 30, burst: 10},
	"leave":        {perMin: 30, burst: 5},
	"keep":         {perMin: 30, burst: 10},
}

type rateBucket struct {
	bucket *security.Bucket
	last   time.Time
}

type rateLimiter struct {
	mu        sync.Mutex
	now       func() time.Time
	rules     map[string]rateRule
	buckets   map[string]*rateBucket
	lastSweep time.Time
}

func newRateLimiter(rules map[string]rateRule) *rateLimiter {
	return &rateLimiter{
		now:     time.Now,
		rules:   rules,
		buckets: map[string]*rateBucket{},
	}
}

func defaultRateLimiter() *rateLimiter {
	rules := make(map[string]rateRule, len(rateRuleSet))
	for k, v := range rateRuleSet {
		rules[k] = v
	}
	return newRateLimiter(rules)
}

// joinValidKey scopes valid-link join bursts by kind and hashed link token,
// which stays stable for remote clients behind a local tunnel.
func joinValidKey(kind, token string) string {
	return kind + ":" + security.HashToken(token)
}

func (l *rateLimiter) discard(op, key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, op+"\x00"+key)
}

func (l *rateLimiter) sweepLocked(now time.Time) {
	if !l.lastSweep.IsZero() && now.Sub(l.lastSweep) < time.Minute {
		return
	}
	l.lastSweep = now
	for key, entry := range l.buckets {
		if now.Sub(entry.last) > 10*time.Minute {
			delete(l.buckets, key)
		}
	}
}

func (l *rateLimiter) allow(op, key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rule, ok := l.rules[op]
	if !ok {
		return true, 0
	}
	now := l.now()
	l.sweepLocked(now)
	mapKey := op + "\x00" + key
	entry := l.buckets[mapKey]
	if entry == nil {
		entry = &rateBucket{bucket: security.NewBucket(rule.perMin, rule.burst)}
		l.buckets[mapKey] = entry
	}
	allowed, retry := entry.bucket.Allow(now)
	entry.last = now
	return allowed, retry
}

func (l *rateLimiter) allowErr(op, key string) error {
	allowed, retry := l.allow(op, key)
	if allowed {
		return nil
	}
	seconds := int(math.Ceil(retry.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	return model.RateLimit(model.CodeRateLimited, seconds, "too many requests; retry later")
}

// clientIP extracts the peer IP without trusting forwarding headers.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	if r.RemoteAddr == "" {
		return "unknown"
	}
	return r.RemoteAddr
}
