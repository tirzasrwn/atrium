package simplehttp

import (
	"encoding/json"
	"net/http"
	"time"

	"atrium/internal/simple"
)

type sseStream struct {
	w            http.ResponseWriter
	rc           *http.ResponseController
	writeTimeout time.Duration
}

func newSSEStream(w http.ResponseWriter, writeTimeout time.Duration) *sseStream {
	return &sseStream{w: w, rc: http.NewResponseController(w), writeTimeout: writeTimeout}
}

func (s *sseStream) writeFrame(frame []byte) error {
	if s.writeTimeout > 0 {
		_ = s.rc.SetWriteDeadline(time.Now().Add(s.writeTimeout))
	}
	if _, err := s.w.Write(frame); err != nil {
		return err
	}
	return s.rc.Flush()
}

// handleEvents is the SSE fallback for clients that cannot use WebSocket. It
// streams the same JSON events as one `data: <json>\n\n` frame each.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if _, ok := w.(http.Flusher); !ok {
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
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	stream := newSSEStream(w, s.sseWriteTimeout)
	defer func() { _ = stream.rc.SetWriteDeadline(time.Time{}) }()
	if s.sseWriteTimeout > 0 {
		_ = stream.rc.SetWriteDeadline(time.Now().Add(s.sseWriteTimeout))
	}
	if err := stream.rc.Flush(); err != nil {
		return
	}
	writeEvent := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return stream.writeFrame(append(append([]byte("data: "), data...), '\n', '\n'))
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

	heartbeat := time.NewTicker(s.sseHeartbeatInterval)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if err := stream.writeFrame([]byte(": ping\n\n")); err != nil {
				return
			}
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
