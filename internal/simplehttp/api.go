package simplehttp

import (
	"errors"
	"net/http"
	"strconv"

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
	ReplyTo  string `json:"reply_to,omitempty"`
}

type joinResponse struct {
	Member           simple.Member `json:"member"`
	Room             simple.Room   `json:"room"`
	CSRFToken        string        `json:"csrf_token,omitempty"`
	ParticipantToken string        `json:"participant_token,omitempty"`
	KeptAs           string        `json:"kept_as,omitempty"`
}

type typingRequest struct {
	Text string `json:"text"`
}

type ackRequest struct {
	Seq int64 `json:"seq"`
}

type sessionResponse struct {
	Member    simple.Member `json:"member"`
	Room      simple.Room   `json:"room"`
	CSRFToken *string       `json:"csrf_token"`
	KeptAs    string        `json:"kept_as,omitempty"`
}

func (s *Server) handleJoin(w http.ResponseWriter, r *http.Request) {
	if err := s.checkJoinOrigin(r); err != nil {
		writeError(w, err)
		return
	}
	req, err := s.decodeJSON[joinRequest](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	kind := simple.Kind(req.Kind)
	if kind != simple.KindHuman && kind != simple.KindAgent {
		writeError(w, model.E(model.CodeBadRequest, "kind must be human or agent"))
		return
	}
	validKey := joinValidKey(req.Kind, req.Token)
	if err := s.limits.allowErr("join", validKey); err != nil {
		writeError(w, err)
		return
	}
	switch kind {
	case simple.KindHuman:
		sessionToken, member, err := s.svc.JoinHuman(req.Token, req.Name)
		if err != nil {
			if s.handleJoinAttemptError(w, r, err, validKey) {
				return
			}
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
			KeptAs:    s.keptAs(),
		})
	case simple.KindAgent:
		token, member, err := s.svc.JoinAgent(req.Token, req.Name)
		if err != nil {
			if s.handleJoinAttemptError(w, r, err, validKey) {
				return
			}
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, joinResponse{
			Member:           member,
			Room:             s.svc.Room(),
			ParticipantToken: token,
			KeptAs:           s.keptAs(),
		})
	}
}

// handleJoinAttemptError classifies invalid-link joins into a separate
// per-IP bucket and removes the transient per-token bucket so invalid floods
// cannot consume valid links' buckets or accumulate buckets.
func (s *Server) handleJoinAttemptError(w http.ResponseWriter, r *http.Request, err error, validKey string) bool {
	var me *model.Error
	if !errors.As(err, &me) || me == nil || me.Code != model.CodeInvalidLink {
		return false
	}
	s.limits.discard("join", validKey)
	if limErr := s.limits.allowErr("join_invalid", clientIP(r)); limErr != nil {
		writeError(w, limErr)
		return true
	}
	return false
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	auth, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	resp := sessionResponse{Member: auth.member, Room: s.svc.Room(), KeptAs: s.keptAs()}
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
	multipart := isMultipartContentType(r)
	op := "message"
	if multipart {
		op = "upload"
	}
	if err := s.limits.allowErr(op, q.member.ID); err != nil {
		writeError(w, err)
		return
	}
	if multipart {
		s.handlePostMultipartMessage(w, r, q)
		return
	}
	req, err := s.decodeJSON[messageRequest](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	msg, err := s.svc.PostMessageReply(q.member, req.Body, req.ClientID, req.ReplyTo)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, msg)
}

func (s *Server) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkUIWrite(r, q); err != nil {
		writeError(w, err)
		return
	}
	if err := s.limits.allowErr("heartbeat", q.member.ID); err != nil {
		writeError(w, err)
		return
	}
	member, err := s.svc.Heartbeat(q.member)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "member": member})
}

func (s *Server) handleTyping(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkUIWrite(r, q); err != nil {
		writeError(w, err)
		return
	}
	if err := s.limits.allowErr("typing", q.member.ID); err != nil {
		writeError(w, err)
		return
	}
	req, err := s.decodeJSON[typingRequest](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.svc.Typing(q.member, req.Text); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAck(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkUIWrite(r, q); err != nil {
		writeError(w, err)
		return
	}
	if err := s.limits.allowErr("ack", q.member.ID); err != nil {
		writeError(w, err)
		return
	}
	req, err := s.decodeJSON[ackRequest](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	member, err := s.svc.Ack(q.member, req.Seq)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "member": member})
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
	if err := s.limits.allowErr("kick", q.member.ID); err != nil {
		writeError(w, err)
		return
	}
	if _, err := s.svc.Kick(q.member, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleClaim(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkUIWrite(r, q); err != nil {
		writeError(w, err)
		return
	}
	if err := s.limits.allowErr("claim", q.member.ID); err != nil {
		writeError(w, err)
		return
	}
	claimed, err := s.svc.Claim(q.member, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, claimed)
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
	if err := s.limits.allowErr("leave", q.member.ID); err != nil {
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
