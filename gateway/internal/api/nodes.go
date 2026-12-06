package api

import (
	"net/http"
)

func (s *Server) listNodes(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.b.Nodes())
}

type addNodeRequest struct {
	Name string `json:"name"`
}

func (s *Server) addNode(w http.ResponseWriter, r *http.Request) {
	var req addNodeRequest
	if !decodeBody(w, r, &req) {
		return
	}
	n, err := s.b.AddNode(req.Name)
	if err != nil {
		s.writeError(w, err)
		return
	}
	s.log.Info("node added", "admin", principalOf(r).User, "node", n.ID, "name", n.Name)
	writeJSON(w, http.StatusCreated, n)
}

func (s *Server) createJoinToken(w http.ResponseWriter, r *http.Request) {
	j, err := s.b.JoinToken(r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	s.log.Info("node join token issued", "admin", principalOf(r).User, "node", r.PathValue("id"))
	writeJSON(w, http.StatusCreated, j)
}

func (s *Server) deleteNode(w http.ResponseWriter, r *http.Request) {
	if err := s.b.DeleteNode(r.PathValue("id")); err != nil {
		s.writeError(w, err)
		return
	}
	s.log.Info("node deleted", "admin", principalOf(r).User, "node", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}
