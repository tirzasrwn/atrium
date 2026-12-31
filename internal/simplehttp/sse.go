package simplehttp

import (
	"encoding/json"
	"net/http"

	"atrium/internal/simple"
)

// handleEvents is the SSE fallback for clients that cannot use WebSocket. It
// streams the same JSON events as one `data: <json>\n\n` frame each.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.ErrNotSupported)
		return
	}
	if err := s.streams.acquire(q.member.ID); err != nil {
		writeError(w, err)
		return
	}
	defer s.streams.release(q.member.ID)

	ctx := r.Context()
	events, err := s.svc.Subscribe(ctx, q.member)
	if err != nil {
		writeError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	writeEvent := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if _, err := w.Write(append(append([]byte("data: "), data...), '\n', '\n')); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}

	// Agents replay missed room messages once before live events; humans
	// fetch history over REST instead.
	var backlogMaxSeq int64
	if q.member.Kind == simple.KindAgent {
		pending := s.pendingMessages(q.member.ID)
		if len(pending) > 0 {
			missed := make([]simple.Message, 0, len(pending))
			for _, m := range pending {
				if m.FromID != q.member.ID {
					missed = append(missed, m)
				}
			}
			if len(missed) > 0 {
				if err := writeEvent(wsBacklog{Type: "backlog", Messages: missed}); err != nil {
					return
				}
			}
			backlogMaxSeq = pending[len(pending)-1].Seq
			s.svc.MarkDelivered(q.member.ID, backlogMaxSeq)
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case ev, open := <-events:
			if !open {
				return
			}
			if ev.Type == simple.EventMessage && ev.Seq > 0 && ev.Seq <= backlogMaxSeq {
				continue
			}
			ownAgentMessage := q.member.Kind == simple.KindAgent &&
				ev.Type == simple.EventMessage && ev.Message != nil && ev.Message.FromID == q.member.ID
			if !ownAgentMessage {
				if err := writeEvent(ev); err != nil {
					return
				}
			}
			if ev.Type == simple.EventMessage && ev.Seq > 0 {
				s.svc.MarkDelivered(q.member.ID, ev.Seq)
			}
			if ev.Type == simple.EventClosed {
				return
			}
		}
	}
}
