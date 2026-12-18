package orchestrator

import "github.com/minbx/collegent/internal/store"

// The Runner and the managers look these up on their store at run time and
// leave the feature out when it is missing, which suits test stores. The real
// store must have them all: these lines make a renamed or removed method a
// compile error instead of a feature that quietly stops working.
// TestStoreAssertionsChecked fails when a new lookup is not listed here or
// next to its interface.
var (
	_ auditStore              = (*store.Store)(nil)
	_ backlogEvents           = (*store.Store)(nil)
	_ dossierReader           = (*store.Store)(nil)
	_ dossierStore            = (*store.Store)(nil)
	_ eventLister             = (*store.Store)(nil)
	_ eventStore              = (*store.Store)(nil)
	_ historyStore            = (*store.Store)(nil)
	_ holdStore               = (*store.Store)(nil)
	_ missionAcceptanceSetter = (*store.Store)(nil)
	_ missionNotices          = (*store.Store)(nil)
	_ missionSummaryStore     = (*store.Store)(nil)
	_ pauseReasonStore        = (*store.Store)(nil)
	_ progressReader          = (*store.Store)(nil)
	_ progressStore           = (*store.Store)(nil)
	_ recentEventStore        = (*store.Store)(nil)
	_ runGetter               = (*store.Store)(nil)
	_ toolEventStore          = (*store.Store)(nil)
	_ usageStore              = (*store.Store)(nil)
)
