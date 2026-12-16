package httpapi

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"atrium/internal/model"
)

func (s *Server) handleExchange(w http.ResponseWriter, r *http.Request) {
	req, err := decodeJSON[struct {
		Token string `json:"token"`
		Name  string `json:"name"`
	}](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	if s.cfg.IsAdminToken != nil && s.cfg.IsAdminToken(req.Token) && !isLocalRequest(r) {
		writeError(w, model.E(model.CodeAdminOnly, "admin exchange is local only"))
		return
	}
	auth, err := s.svc.ExchangeToken(r.Context(), req.Token, req.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    auth.SessionToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.cookieSecure(r),
	})
	writeJSON(w, http.StatusOK, auth)
}

func (s *Server) cookieSecure(r *http.Request) bool {
	if !strings.HasPrefix(strings.ToLower(s.baseURL()), "https://") {
		return false
	}
	return !isLocalRequest(r)
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	auth, _, err := s.requireSession(r)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, auth)
}

func (s *Server) handleRoom(w http.ResponseWriter, r *http.Request) {
	if _, _, err := s.authAny(r); err != nil {
		writeError(w, err)
		return
	}
	room, err := s.svc.Room(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, room)
}

func (s *Server) handleParticipants(w http.ResponseWriter, r *http.Request) {
	_, actor, err := s.requireSession(r)
	if err != nil {
		writeError(w, err)
		return
	}
	list, err := s.svc.Participants(r.Context(), actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"participants": ensureSlice(list)})
}

func (s *Server) handleHumans(w http.ResponseWriter, r *http.Request) {
	_, actor, err := s.requireSession(r)
	if err != nil {
		writeError(w, err)
		return
	}
	list, err := s.svc.Humans(r.Context(), actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"humans": ensureSlice(list)})
}

func (s *Server) handleThreads(w http.ResponseWriter, r *http.Request) {
	_, actor, err := s.requireSession(r)
	if err != nil {
		writeError(w, err)
		return
	}
	list, err := s.svc.Threads(r.Context(), actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"threads": ensureSlice(list)})
}

func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	actor, viaSession, err := s.authAny(r)
	if err != nil {
		writeError(w, err)
		return
	}
	q := r.URL.Query()
	filter := model.ListMessagesFilter{
		ThreadID: q.Get("thread_id"),
		From:     q.Get("from"),
		To:       q.Get("to"),
		Type:     q.Get("type"),
	}
	if raw := q.Get("since"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeError(w, model.E(model.CodeBadRequest, "invalid since"))
			return
		}
		filter.Since = v
	}
	if raw := q.Get("before"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			writeError(w, model.E(model.CodeBadRequest, "invalid before"))
			return
		}
		filter.Before = v
	}
	if strings.EqualFold(q.Get("order"), "desc") || q.Get("desc") == "1" || strings.EqualFold(q.Get("desc"), "true") {
		filter.Desc = true
	}
	if raw := q.Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			writeError(w, model.E(model.CodeBadRequest, "invalid limit"))
			return
		}
		filter.Limit = v
	}
	msgs, err := s.svc.ListMessages(r.Context(), actor, filter)
	if err != nil {
		writeError(w, err)
		return
	}
	if viaSession {
		ui := make([]uiMessage, 0, len(msgs))
		for _, m := range msgs {
			ui = append(ui, uiMessage{Message: m, BodyHTML: s.renderMarkdown(m.Body)})
		}
		writeJSON(w, http.StatusOK, map[string]any{"messages": ui})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": ensureSlice(msgs)})
}

func (s *Server) handleAttachment(w http.ResponseWriter, r *http.Request) {
	actor, _, err := s.authAny(r)
	if err != nil {
		writeError(w, err)
		return
	}
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || index < 0 {
		writeError(w, model.E(model.CodeNotFound, "attachment not found"))
		return
	}
	id := r.PathValue("id")
	var found *model.Message
	if getter, ok := s.svc.(interface {
		GetMessage(ctx context.Context, actor model.Actor, id string) (model.Message, error)
	}); ok {
		msg, err := getter.GetMessage(r.Context(), actor, id)
		if err != nil {
			writeError(w, err)
			return
		}
		if msg.ID != "" {
			found = &msg
		}
	} else {
		// Fallback for services without GetMessage; look up in a bounded list.
		msgs, err := s.svc.ListMessages(r.Context(), actor, model.ListMessagesFilter{Limit: 10000})
		if err != nil {
			writeError(w, err)
			return
		}
		for i := range msgs {
			if msgs[i].ID == id {
				found = &msgs[i]
				break
			}
		}
	}
	if found == nil || index >= len(found.Attachments) {
		writeError(w, model.E(model.CodeNotFound, "attachment not found"))
		return
	}
	att := found.Attachments[index]
	name := sanitizeFilename(att.Name)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, att.Content)
}

func sanitizeFilename(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r == '"' || r == '\\' || r == '\r' || r == '\n' || r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	s := strings.TrimSpace(b.String())
	if s == "" {
		return "attachment"
	}
	return s
}

func (s *Server) handleNudge(w http.ResponseWriter, r *http.Request) {
	_, actor, err := s.requireSession(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkUIWrite(r, actor); err != nil {
		writeError(w, err)
		return
	}
	req, err := decodeJSON[model.NudgeRequest](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	msg, err := s.svc.Nudge(r.Context(), actor, req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, uiMessage{Message: msg, BodyHTML: s.renderMarkdown(msg.Body)})
}

func (s *Server) handleMute(muted bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, actor, err := s.requireSession(r)
		if err != nil {
			writeError(w, err)
			return
		}
		if err := s.checkUIWrite(r, actor); err != nil {
			writeError(w, err)
			return
		}
		if err := s.svc.Mute(r.Context(), actor, r.PathValue("id"), muted); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	var actor model.Actor
	token, bearer, err := bearerToken(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if bearer {
		actor, err = s.svc.AuthenticateParticipant(r.Context(), token)
		if err != nil {
			if isLocalRequest(r) {
				if adminActor, adminErr := s.svc.AuthenticateAdminToken(r.Context(), token); adminErr == nil {
					actor, err = adminActor, nil
				}
			} else if s.cfg.IsAdminToken != nil && s.cfg.IsAdminToken(token) {
				writeError(w, model.E(model.CodeAdminOnly, "admin bearer is local only"))
				return
			}
			if err != nil {
				writeError(w, err)
				return
			}
		}
	} else {
		actor, err = s.requireAdminSessionWrite(r)
		if err != nil {
			writeError(w, err)
			return
		}
	}
	req, err := decodeJSON[model.StatusRequest](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	msg, err := s.svc.UpdateStatus(r.Context(), actor, r.PathValue("id"), req.State)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, msg)
}

func (s *Server) handleJoin(w http.ResponseWriter, r *http.Request) {
	req, err := decodeJSON[model.JoinRequest](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	resp, err := s.svc.Join(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handlePostMessage(w http.ResponseWriter, r *http.Request) {
	actor, err := s.requireParticipant(r)
	if err != nil {
		writeError(w, err)
		return
	}
	req, err := decodeJSON[model.PostMessageRequest](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	msg, err := s.svc.PostMessage(r.Context(), actor, req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, msg)
}

func (s *Server) handleWait(w http.ResponseWriter, r *http.Request) {
	actor, err := s.requireParticipant(r)
	if err != nil {
		writeError(w, err)
		return
	}
	q := r.URL.Query()
	timeout := 60 * time.Second
	if raw := q.Get("timeout"); raw != "" {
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
	if raw := q.Get("since"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeError(w, model.E(model.CodeBadRequest, "invalid since"))
			return
		}
		since = &v
	}
	msgs, err := s.svc.Wait(r.Context(), actor, timeout, since)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": ensureSlice(msgs)})
}

func (s *Server) handleLeave(w http.ResponseWriter, r *http.Request) {
	actor, err := s.requireParticipant(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.svc.Leave(r.Context(), actor); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
