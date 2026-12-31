package simplehttp

import (
	"sync"

	"atrium/internal/model"
)

const streamRetryAfterSeconds = 5

// streamLimiter bounds concurrent WebSocket/SSE subscriptions per member and
// across the server. Long-poll concurrency is bounded in the service layer.
type streamLimiter struct {
	mu           sync.Mutex
	perMember    map[string]int
	total        int
	maxPerMember int
	maxTotal     int
}

func newStreamLimiter(maxPerMember, maxTotal int) *streamLimiter {
	return &streamLimiter{
		perMember:    map[string]int{},
		maxPerMember: maxPerMember,
		maxTotal:     maxTotal,
	}
}

func (l *streamLimiter) acquire(memberID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= l.maxTotal {
		return model.RateLimit(model.CodeRateLimited, streamRetryAfterSeconds,
			"server realtime stream limit reached; close another stream or retry later")
	}
	if l.perMember[memberID] >= l.maxPerMember {
		return model.RateLimit(model.CodeRateLimited, streamRetryAfterSeconds,
			"too many active realtime streams for this member; close another stream or retry later")
	}
	l.perMember[memberID]++
	l.total++
	return nil
}

func (l *streamLimiter) release(memberID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n := l.perMember[memberID]; n > 1 {
		l.perMember[memberID] = n - 1
	} else {
		delete(l.perMember, memberID)
	}
	if l.total > 0 {
		l.total--
	}
}
