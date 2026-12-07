package api

import (
	"encoding/json"
	"net/http"
)

type egressPolicyRequest struct {
	Name   string          `json:"name"`
	Policy json.RawMessage `json:"policy"`
}

// admin時は?owner=の一致のみ, プリセットを含む
func (s *Server) listEgressPolicies(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		match := filterOf(r, admin)
		writeJSON(w, http.StatusOK, s.b.ListEgressPolicies(func(owner string) bool { return match(owner, "") }, true))
	}
}

func (s *Server) getEgressPolicy(w http.ResponseWriter, r *http.Request) {
	p, err := s.b.GetEgressPolicy(principalOf(r).User, r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) createEgressPolicy(w http.ResponseWriter, r *http.Request) {
	var req egressPolicyRequest
	if !decodeBody(w, r, &req) {
		return
	}
	p, err := s.b.CreateEgressPolicy(r.Context(), principalOf(r).User, req.Name, req.Policy)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) updateEgressPolicy(w http.ResponseWriter, r *http.Request) {
	var req egressPolicyRequest
	if !decodeBody(w, r, &req) {
		return
	}
	p, err := s.b.UpdateEgressPolicy(r.Context(), principalOf(r).User, r.PathValue("id"), req.Name, req.Policy)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) deleteEgressPolicy(w http.ResponseWriter, r *http.Request) {
	if err := s.b.DeleteEgressPolicy(r.Context(), principalOf(r).User, r.PathValue("id")); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// VM所有者のポリシとプリセットのみ
func (s *Server) attachEgressPolicy(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PolicyID string `json:"policy_id"`
		}
		if !decodeBody(w, r, &req) {
			return
		}
		if req.PolicyID == "" {
			writeJSON(w, http.StatusBadRequest, errorBody("policy_id is required"))
			return
		}
		vm, ok := s.lookupVM(w, r, admin, false)
		if !ok {
			return
		}
		if err := s.b.AttachEgressPolicy(r.Context(), vm.ID, vm.Owner, req.PolicyID); err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
