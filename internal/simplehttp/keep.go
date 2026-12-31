package simplehttp

import (
	"net/http"

	"atrium/internal/model"
	"atrium/internal/simple"
)

type keepRequest struct {
	Name string `json:"name"`
}

func (s *Server) keptAs() string {
	if s.cfg.Keep != nil {
		return s.cfg.Keep.KeptAs()
	}
	return ""
}

func (s *Server) handleKeep(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkUIWrite(r, q); err != nil {
		writeError(w, err)
		return
	}
	if q.member.Kind != simple.KindHuman {
		writeError(w, model.E(model.CodeForbidden, "only humans can keep chats"))
		return
	}
	if s.cfg.Keep == nil {
		writeError(w, model.E(model.CodeInternal, "keep is not configured"))
		return
	}
	if err := s.limits.allowErr("keep", q.member.ID); err != nil {
		writeError(w, err)
		return
	}
	req, err := s.decodeJSON[keepRequest](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	slug, err := s.cfg.Keep.Keep(req.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"kept_as": slug})
}

func (s *Server) handleUnkeep(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkUIWrite(r, q); err != nil {
		writeError(w, err)
		return
	}
	if q.member.Kind != simple.KindHuman {
		writeError(w, model.E(model.CodeForbidden, "only humans can unkeep chats"))
		return
	}
	if s.cfg.Keep == nil {
		writeError(w, model.E(model.CodeInternal, "keep is not configured"))
		return
	}
	if err := s.limits.allowErr("keep", q.member.ID); err != nil {
		writeError(w, err)
		return
	}
	if err := s.cfg.Keep.Unkeep(); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
