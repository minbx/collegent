// Package runlimits owns the per-run limits the admin can change in the web
// UI: how many model turns one agent task may take and how long one run may
// last. The values live in app_settings, so a saved change applies to the
// next run without a restart; the environment variables only supply the
// defaults used while nothing was saved.
package runlimits

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/minbx/collegent/internal/store"
)

// key is the app_settings row holding the limits.
const key = "run_limits"

// ErrInvalid marks a limits value the API should reject as a bad request.
var ErrInvalid = errors.New("invalid run limits")

// DefaultAttachmentTTLHours is how long an unsent upload is kept while nothing
// was saved yet; the web UI can change it (1-720 hours).
const DefaultAttachmentTTLHours = 24

// Limits are the per-run limits and the attachment retention, as stored and
// sent to the web UI.
type Limits struct {
	MaxTurns       int `json:"max_turns"`        // model calls per agent task
	LeaderMaxTurns int `json:"leader_max_turns"` // model calls for the leader / commander
	// TurnsUnlimited lifts both turn limits for runs: members and leaders go
	// on until they are done or the run's time limit is reached. There is no
	// cost control yet, and a cut-off at a fixed count made leaders ration
	// commands ("别浪费轮次") instead of checking results. The two numbers are
	// kept, so switching it off restores them, and a conversation reply with
	// the Commander still stops at LeaderMaxTurns (it has no time limit).
	TurnsUnlimited     bool `json:"turns_unlimited"`
	TimeoutMinutes     int  `json:"timeout_minutes"`      // wall-clock limit per run
	AttachmentTTLHours int  `json:"attachment_ttl_hours"` // unsent uploads older than this are deleted
	// What a start does with the runs the previous process left unfinished
	// (a crash, a deploy): carry on by itself, hold them for a person, or
	// leave them failed. Auto only applies within ResumeWithinMinutes of the
	// interruption; older ones are held, like a printer that will not resume
	// a print left cold too long.
	RestartResume       string `json:"restart_resume"`        // auto | ask | off
	ResumeWithinMinutes int    `json:"resume_within_minutes"` // auto-resume window
}

// What a start does with interrupted runs.
const (
	ResumeAuto = "auto" // carry on by themselves
	ResumeAsk  = "ask"  // pause them and tell the conversation; a person resumes
	ResumeOff  = "off"  // leave them failed, as before recovery existed

	DefaultResumeWithinMinutes = 60
)

// fillNew gives the fields newer than a saved row (or an older client) their
// defaults, keeping everything the user chose.
func fillNew(l *Limits) {
	if l.RestartResume == "" {
		l.RestartResume = ResumeAuto
	}
	if l.ResumeWithinMinutes == 0 {
		l.ResumeWithinMinutes = DefaultResumeWithinMinutes
	}
}

// Validate reports why l cannot be saved.
func Validate(l Limits) error {
	switch {
	case l.MaxTurns < 1 || l.MaxTurns > 200:
		return fmt.Errorf("%w: The maximum turns per task must be between 1 and 200", ErrInvalid)
	case l.LeaderMaxTurns < 1 || l.LeaderMaxTurns > 600:
		return fmt.Errorf("%w: The maximum turns of a leader/commander must be between 1 and 600", ErrInvalid)
	case l.LeaderMaxTurns < 1 || l.LeaderMaxTurns > 600:
		return fmt.Errorf("%w: The maximum turns of a leader/commander must be between 1 and 600", ErrInvalid)
	case l.TimeoutMinutes < 1 || l.TimeoutMinutes > 1440:
		return fmt.Errorf("%w: The timeout per task must be between 1 and 1440 minutes", ErrInvalid)
	case l.AttachmentTTLHours < 1 || l.AttachmentTTLHours > 720:
		return fmt.Errorf("%w: Attachments must be kept between 1 and 720 hours", ErrInvalid)
	case l.RestartResume != ResumeAuto && l.RestartResume != ResumeAsk && l.RestartResume != ResumeOff:
		return fmt.Errorf("%w: Resuming after a restart must be auto, ask or off", ErrInvalid)
	case l.ResumeWithinMinutes < 1 || l.ResumeWithinMinutes > 10080:
		return fmt.Errorf("%w: The automatic-resume window must be between 1 and 10080 minutes (7 days)", ErrInvalid)
	}
	return nil
}

// Store caches the limits in memory: every run reads them when it starts,
// the API writes them.
type Store struct {
	st *store.Store

	mu  sync.RWMutex
	cur Limits
}

// New loads the saved limits; defaults (built from the environment) apply
// while nothing was saved yet.
func New(ctx context.Context, st *store.Store, defaults Limits) (*Store, error) {
	if defaults.AttachmentTTLHours == 0 {
		defaults.AttachmentTTLHours = DefaultAttachmentTTLHours
	}
	if defaults.LeaderMaxTurns == 0 {
		// A default built by an older build only knows max_turns: keep the
		// historical three-times headroom for the leader until one is set.
		defaults.LeaderMaxTurns = defaults.MaxTurns * 3
	}
	if defaults.LeaderMaxTurns <= 0 {
		defaults.LeaderMaxTurns = 1
	}
	if defaults.LeaderMaxTurns == 0 {
		// A default built by an older build only knows max_turns: keep the
		// historical three-times headroom for the leader until one is set.
		defaults.LeaderMaxTurns = defaults.MaxTurns * 3
	}
	if defaults.LeaderMaxTurns <= 0 {
		defaults.LeaderMaxTurns = 1
	}
	fillNew(&defaults)
	s := &Store{st: st, cur: defaults}
	err := st.GetSetting(ctx, key, &s.cur)
	if err == nil {
		fillNew(&s.cur)
	}
	if err == nil && s.cur.AttachmentTTLHours == 0 {
		// A row saved before the attachment TTL existed: keep the run limits
		// the user chose and give the new field its default.
		s.cur.AttachmentTTLHours = defaults.AttachmentTTLHours
	}
	if err == nil && s.cur.LeaderMaxTurns == 0 {
		// A row saved before the leader limit existed: keep the run limits the
		// user chose and give the new field its default. The old code let a
		// leader take three times its saved max_turns, so the same budget
		// applies until the user sets one explicitly.
		s.cur.LeaderMaxTurns = s.cur.MaxTurns * 3
		if s.cur.LeaderMaxTurns <= 0 {
			s.cur.LeaderMaxTurns = defaults.LeaderMaxTurns
		}
	}
	if err == nil && s.cur.LeaderMaxTurns == 0 {
		// A row saved before the leader limit existed: keep the run limits the
		// user chose and give the new field its default. The old code let a
		// leader take three times its saved max_turns, so the same budget
		// applies until the user sets one explicitly.
		s.cur.LeaderMaxTurns = s.cur.MaxTurns * 3
		if s.cur.LeaderMaxTurns <= 0 {
			s.cur.LeaderMaxTurns = defaults.LeaderMaxTurns
		}
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.cur = defaults
	case err != nil:
		return nil, err
	case Validate(s.cur) != nil:
		// A row from an older build that no longer validates: start with
		// the defaults instead of failing the server.
		s.cur = defaults
	}
	return s, nil
}

// Get returns the limits in force for a run that starts now.
func (s *Store) Get() Limits {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

// Save validates l, persists it in app_settings and updates the cache.
func (s *Store) Save(ctx context.Context, l Limits) error {
	if l.LeaderMaxTurns == 0 {
		// A client from before the leader limit sends no leader value: give it
		// the same default the stored row gets (max_turns x 3, always <= 600).
		l.LeaderMaxTurns = l.MaxTurns * 3
	}
	fillNew(&l)
	if err := Validate(l); err != nil {
		return err
	}
	if err := s.st.PutSetting(ctx, key, l); err != nil {
		return err
	}
	s.mu.Lock()
	s.cur = l
	s.mu.Unlock()
	return nil
}
