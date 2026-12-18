package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/runlimits"
)

func toRunLimits(l runlimits.Limits) RunLimits {
	return RunLimits{MaxTurns: l.MaxTurns, LeaderMaxTurns: l.LeaderMaxTurns, TurnsUnlimited: l.TurnsUnlimited, TimeoutMinutes: l.TimeoutMinutes, AttachmentTTLHours: l.AttachmentTTLHours,
		RestartResume: l.RestartResume, ResumeWithinMinutes: l.ResumeWithinMinutes}
}

func (s *Server) runLimits(w http.ResponseWriter) (runlimits.Limits, bool) {
	if s.Limits == nil {
		s.internal(w, errors.New("run limits are not configured"))
		return runlimits.Limits{}, false
	}
	return s.Limits.Get(), true
}

// getRunLimits returns the limits a run started now would use.
func (s *Server) getRunLimits(w http.ResponseWriter, r *http.Request, _ auth.User) {
	l, ok := s.runLimits(w)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, toRunLimits(l))
}

// putRunLimits validates and saves the limits; the next run uses them, a
// running one keeps the limits it started with.
func (s *Server) putRunLimits(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if s.Limits == nil {
		s.internal(w, errors.New("run limits are not configured"))
		return
	}
	var in RunLimits
	if !decodeBody(w, r, &in) {
		return
	}
	err := s.Limits.Save(r.Context(), runlimits.Limits{MaxTurns: in.MaxTurns, LeaderMaxTurns: in.LeaderMaxTurns, TurnsUnlimited: in.TurnsUnlimited, TimeoutMinutes: in.TimeoutMinutes, AttachmentTTLHours: in.AttachmentTTLHours, RestartResume: in.RestartResume, ResumeWithinMinutes: in.ResumeWithinMinutes})
	if err != nil {
		if errors.Is(err, runlimits.ErrInvalid) {
			writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), runlimits.ErrInvalid.Error()+": "))
			return
		}
		s.internal(w, err)
		return
	}
	l := s.Limits.Get()
	writeJSON(w, http.StatusOK, toRunLimits(l))
}

// getAttachmentTTL reports how long unsent uploads are kept. Unlike the limits
// above it is readable by every operator: every composer needs it to drop
// attachment drafts the backend has already deleted.
func (s *Server) getAttachmentTTL(w http.ResponseWriter, r *http.Request, _ auth.User) {
	l, ok := s.runLimits(w)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, AttachmentTTL{AttachmentTTLHours: l.AttachmentTTLHours})
}
