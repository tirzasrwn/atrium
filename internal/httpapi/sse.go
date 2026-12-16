package httpapi

import (
	"context"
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
	s.serveSSE(w, r, actor, func(ctx context.Context) error {
		_, present, err := s.cookieSession(r.WithContext(ctx))
		if err != nil {
			return err
		}
		if !present {
			return model.E(model.CodeUnauthorized, "session required")
		}
		return nil
	})
}

func (s *Server) handleAgentEvents(w http.ResponseWriter, r *http.Request) {
	actor, err := s.requireParticipant(r)
	if err != nil {
		writeError(w, err)
		return
	}
	s.serveSSE(w, r, actor, func(ctx context.Context) error {
		_, err := s.svc.AuthenticateParticipant(ctx, actorToken(r))
		return err
	})
}

func actorToken(r *http.Request) string {
	token, _, _ := bearerToken(r)
	return token
}

// serveSSE subscribes, then re-validates credentials to close the revoke/kick
// race between initial auth and subscription registration.
func (s *Server) serveSSE(w http.ResponseWriter, r *http.Request, actor model.Actor, revalidate func(context.Context) error) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	ch, err := s.svc.Subscribe(ctx, actor)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := revalidate(ctx); err != nil {
		cancel()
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
		case <-ctx.Done():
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
