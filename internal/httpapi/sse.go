package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"

	"atrium/internal/model"
)

func (s *Server) handleUIEvents(w http.ResponseWriter, r *http.Request) {
	_, actor, err := s.requireSession(r)
	if err != nil {
		writeError(w, err)
		return
	}
	s.serveSSE(w, r, actor)
}

func (s *Server) handleAgentEvents(w http.ResponseWriter, r *http.Request) {
	actor, err := s.requireParticipant(r)
	if err != nil {
		writeError(w, err)
		return
	}
	s.serveSSE(w, r, actor)
}

func (s *Server) serveSSE(w http.ResponseWriter, r *http.Request, actor model.Actor) {
	ch, err := s.svc.Subscribe(r.Context(), actor)
	if err != nil {
		writeError(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, model.E(model.CodeInternal, "streaming unsupported"))
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			data, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
