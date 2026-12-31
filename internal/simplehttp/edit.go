package simplehttp

import (
	"net/http"
)

type editMessageRequest struct {
	Body string `json:"body"`
}

func (s *Server) handleEditMessage(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkUIWrite(r, q); err != nil {
		writeError(w, err)
		return
	}
	if err := s.limits.allowErr("message", q.member.ID); err != nil {
		writeError(w, err)
		return
	}
	req, err := s.decodeJSON[editMessageRequest](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	msg, err := s.svc.EditMessage(q.member, r.PathValue("id"), req.Body)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, msg)
}

func (s *Server) handleDeleteMessage(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkUIWrite(r, q); err != nil {
		writeError(w, err)
		return
	}
	if err := s.limits.allowErr("message", q.member.ID); err != nil {
		writeError(w, err)
		return
	}
	msg, err := s.svc.DeleteMessage(q.member, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, msg)
}
