package simplehttp

import (
	"context"
	"encoding/json"
	"errors"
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
// after the member's shared delivery cursor (or `since` for replay-only calls).
// Without `since`, messages posted before the member joined and an agent's own
// messages are skipped, matching WS/SSE delivery semantics.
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
	res, err := s.svc.WaitContext(r.Context(), q.member, timeout, since)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}
		writeError(w, err)
		return
	}
	if err := r.Context().Err(); err != nil {
		return
	}
	if err := writeWaitJSON(w, http.StatusOK, map[string]any{"messages": ensureSlice(res.Messages)}); err != nil {
		return
	}
	if err := http.NewResponseController(w).Flush(); err != nil {
		return
	}
	if since == nil && res.HighestSeq > 0 {
		s.svc.MarkDelivered(q.member.ID, res.HighestSeq)
	}
}

func writeWaitJSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(v)
}
