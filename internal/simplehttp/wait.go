package simplehttp

import (
	"net/http"
	"strconv"
	"time"

	"atrium/internal/model"
)

const (
	defaultWaitTimeout = 60 * time.Second
	maxWaitTimeout     = 5 * time.Minute
)

// handleWait is the long-poll fallback: it waits up to timeout for messages
// after the member's server-side cursor (or `since` for replay-only calls).
func (s *Server) handleWait(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	query := r.URL.Query()
	timeout := defaultWaitTimeout
	if raw := query.Get("timeout"); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil || v <= 0 {
			writeError(w, model.E(model.CodeBadRequest, "invalid timeout"))
			return
		}
		if v > maxWaitTimeout {
			v = maxWaitTimeout
		}
		timeout = v
	}
	var since *int64
	if raw := query.Get("since"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeError(w, model.E(model.CodeBadRequest, "invalid since"))
			return
		}
		since = &v
	}
	msgs, err := s.svc.Wait(q.member, timeout, since)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": ensureSlice(msgs)})
}
