// Package lessonmod is what the platform learns from finished tasks: the
// summary a task leaves in its project's knowledge base when it ends, the
// lessons a model draws from its record (citing what the record shows), and
// skills drafted from lessons people reviewed.
package lessonmod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/store"
)

// Store is what the lessons read and write.
type Store interface {
	LoadMissionSummarySource(ctx context.Context, missionID string) (store.MissionSummarySource, []store.MissionSummaryRun, error)
	UpsertMissionSummary(ctx context.Context, in store.MissionSummaryInput) (store.KBRecord, bool, error)
	lessonStore
	DeleteUnreviewedLesson(ctx context.Context, missionID string) error
	skillStore
	FailStaleSkillDrafts(ctx context.Context, olderThan time.Duration) (int64, error)
	// The Commander's model ("commander") writes the skill drafts.
	GetSetting(ctx context.Context, key string, v any) error
}

// Module is the lessons.
type Module struct {
	st   Store
	log  *slog.Logger
	h    module.Host
	http module.HTTP
}

// New is the lessons over st.
func New(st Store, log *slog.Logger) *Module {
	if log == nil {
		log = slog.Default()
	}
	return &Module{st: st, log: log}
}

func (m *Module) ID() string { return "lessons" }

func (m *Module) Bind(h module.Host) { m.h = h }

// Start ends drafts left by a server that stopped mid-draft: a draft is
// written by a goroutine of the server, so at start none is.
func (m *Module) Start(ctx context.Context) {
	if n, err := m.st.FailStaleSkillDrafts(ctx, 0); err != nil {
		m.log.Warn("end stale skill drafts", "err", err)
	} else if n > 0 {
		m.log.Info("ended skill drafts interrupted by a restart", "drafts", n)
	}
}

// commanderModel is the Commander's model, which drafts are written with
// (empty when none is set: the draft call then says so).
func (m *Module) commanderModel(ctx context.Context) core.CommanderModel {
	var cm core.CommanderModel
	_ = m.st.GetSetting(ctx, "commander", &cm)
	return cm
}

// errBadRequest is a request the module refuses: its message is for the
// person who sent it.
var errBadRequest = errors.New("bad request")

func badRequest(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errBadRequest, fmt.Sprintf(format, a...))
}
