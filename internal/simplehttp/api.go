package simplehttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"atrium/internal/model"
	"atrium/internal/simple"
)

type joinRequest struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Token string `json:"token"`
}

type messageRequest struct {
	Body     string `json:"body"`
	ClientID string `json:"client_id"`
}

type joinResponse struct {
	Member           simple.Member `json:"member"`
	Room             simple.Room   `json:"room"`
	CSRFToken        string        `json:"csrf_token,omitempty"`
	ParticipantToken string        `json:"participant_token,omitempty"`
}

type sessionResponse struct {
	Member    simple.Member `json:"member"`
	Room      simple.Room   `json:"room"`
	CSRFToken *string       `json:"csrf_token"`
}

func (s *Server) handleJoin(w http.ResponseWriter, r *http.Request) {
	req, err := decodeJSON[joinRequest](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	switch simple.Kind(req.Kind) {
	case simple.KindHuman:
		sessionToken, member, err := s.svc.JoinHuman(req.Token, req.Name)
		if err != nil {
			writeError(w, err)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    sessionToken,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   s.secureCookies(),
		})
		writeJSON(w, http.StatusOK, joinResponse{
			Member:    member,
			Room:      s.svc.Room(),
			CSRFToken: s.csrfFor(sessionToken),
		})
	case simple.KindAgent:
		token, member, err := s.svc.JoinAgent(req.Token, req.Name)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, joinResponse{
			Member:           member,
			Room:             s.svc.Room(),
			ParticipantToken: token,
		})
	default:
		writeError(w, model.E(model.CodeBadRequest, "kind must be human or agent"))
	}
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	auth, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	resp := sessionResponse{Member: auth.member, Room: s.svc.Room()}
	if auth.viaCookie {
		csrf := auth.csrf
		resp.CSRFToken = &csrf
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	_, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	filter, err := s.listFilter(r)
	if err != nil {
		writeError(w, err)
		return
	}
	msgs, err := s.svc.ListMessages(filter)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": ensureSlice(msgs)})
}

// listFilter parses the since/before/limit query into a ListFilter.
func (s *Server) listFilter(r *http.Request) (simple.ListFilter, error) {
	filter := simple.ListFilter{}
	q := r.URL.Query()
	if raw := q.Get("since"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			return filter, model.E(model.CodeBadRequest, "invalid since")
		}
		filter.Since = v
	}
	if raw := q.Get("before"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			return filter, model.E(model.CodeBadRequest, "invalid before")
		}
		filter.Before = v
	}
	if raw := q.Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return filter, model.E(model.CodeBadRequest, "invalid limit")
		}
		filter.Limit = v
	}
	return filter, nil
}

func (s *Server) handlePostMessage(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkUIWrite(r, q); err != nil {
		writeError(w, err)
		return
	}
	req, err := decodeJSON[messageRequest](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	msg, err := s.svc.PostMessage(q.member, req.Body, req.ClientID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, msg)
}

func (s *Server) handleWait(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	timeout := 60 * time.Second
	if raw := r.URL.Query().Get("timeout"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			writeError(w, model.E(model.CodeBadRequest, "invalid timeout"))
			return
		}
		if d > maxWaitTimeout {
			d = maxWaitTimeout
		}
		timeout = d
	}
	var since *int64
	if raw := r.URL.Query().Get("since"); raw != "" {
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

// handleEvents streams the room hub over SSE. On kick/leave the hub closes
// the subscriber channel and the stream ends.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, model.E(model.CodeInternal, "streaming unsupported"))
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	ch, err := s.svc.Subscribe(ctx, q.member)
	if err != nil {
		writeError(w, err)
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

func (s *Server) handleParticipants(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	members, err := s.svc.Members(q.member)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": ensureSlice(members)})
}

func (s *Server) handleKick(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkUIWrite(r, q); err != nil {
		writeError(w, err)
		return
	}
	if _, err := s.svc.Kick(q.member, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLeave(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkUIWrite(r, q); err != nil {
		writeError(w, err)
		return
	}
	if err := s.svc.Leave(q.member); err != nil {
		writeError(w, err)
		return
	}
	if q.viaCookie {
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   s.secureCookies(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
