package api

import (
	"errors"
	"net/http"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/orchestrator"
)

// ---- approvals on the run page (plugin calls) ----

func (s *Server) listRunApprovals(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	writeJSON(w, http.StatusOK, s.Runner.PendingApprovals())
}

func (s *Server) resolveRunApproval(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in ApprovalDecision
	if !decodeBody(w, r, &in) {
		return
	}
	err := s.Runner.ResolveApproval(r.PathValue("id"), r.PathValue("approval"), in.Approve, in.Comment, u.Username)
	if errors.Is(err, orchestrator.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "This request has already been handled or has expired")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
