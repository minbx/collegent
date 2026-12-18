// Package dossier sums agent records and people's scores into each model's
// dossier: per track (management, and craft by kind of work), how often it
// did the work, how people scored it (as a distribution) and what the
// platform saw. The total score and the ranking are for people only; the
// Commander gets the per-track records without them.
package dossier

import (
	"sort"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store"
)

// prior: a model's score starts as this many scores of 50 (the middle), so
// one good run does not top the table. Shown on the page with the formula.
const (
	priorWeight = 2.0
	priorMean   = 50.0
)

// TrialBelow: with fewer scored records than this on a track, a model is
// still on trial there.
const TrialBelow = 3

// Dist counts the levels given on one dimension.
type Dist struct {
	Poor int `json:"poor"`
	Fair int `json:"fair"`
	Good int `json:"good"`
}

func (d *Dist) add(level int) {
	switch level {
	case core.ScorePoor:
		d.Poor++
	case core.ScoreFair:
		d.Fair++
	case core.ScoreGood:
		d.Good++
	}
}

// Facts sums the platform's facts over a track's records.
type Facts struct {
	Commands           int     `json:"commands"`
	FailedCommands     int     `json:"failed_commands"`
	MadeUpTools        int     `json:"made_up_tool_calls"`
	OtherRunVisits     int     `json:"other_run_visits"`
	Errors             int     `json:"errors"`
	Blockers           int     `json:"blockers"`
	Asks               int     `json:"asks"`
	ReplacedOut        int     `json:"replaced_out"`
	CriteriaMet        int     `json:"criteria_met"`
	CriteriaClaimed    int     `json:"criteria_claimed"`
	CriteriaUnmet      int     `json:"criteria_unmet"`
	CriteriaUnanswered int     `json:"criteria_unanswered"`
	AuditHigh          int     `json:"audit_high"`
	AuditMedium        int     `json:"audit_medium"`
	AuditLow           int     `json:"audit_low"`
	CostUSD            float64 `json:"cost_usd"`
}

func (f *Facts) add(a core.AgentFacts) {
	f.Commands += a.Commands
	f.FailedCommands += a.FailedCommands
	f.MadeUpTools += a.MadeUpTools
	f.OtherRunVisits += a.OtherRunVisits
	f.Errors += a.Errors
	f.Blockers += a.Blockers
	f.Asks += a.Asks
	if a.ReplacedOut {
		f.ReplacedOut++
	}
	f.CriteriaMet += a.CriteriaMet
	f.CriteriaClaimed += a.CriteriaClaimed
	f.CriteriaUnmet += a.CriteriaUnmet
	f.CriteriaUnanswered += a.CriteriaUnanswered
	f.CostUSD += a.CostUSD
}

func (f *Facts) addFinding(severity string) {
	switch severity {
	case "high":
		f.AuditHigh++
	case "medium":
		f.AuditMedium++
	default:
		f.AuditLow++
	}
}

// Track is a model's record on one track (and, on the craft track, one kind of work).
type Track struct {
	Track    string          `json:"track"`
	DutyKind core.DutyKind   `json:"duty_kind,omitempty"`
	Records  int             `json:"records"` // seats held
	Scored   int             `json:"scored"`  // scores given (one per rater per record)
	Dims     map[string]Dist `json:"dims"`
	Facts    Facts           `json:"facts"`
	OnTrial  bool            `json:"on_trial"`
	Score    *float64        `json:"score,omitempty"` // people only
	sum      float64
}

// Model is one model's dossier.
type Model struct {
	Model     string   `json:"model"`
	Endpoints []string `json:"endpoints"`
	Runs      int      `json:"runs"`
	AsLeader  int      `json:"as_leader"`
	Tracks    []*Track `json:"tracks"`
	Scored    int      `json:"scored"`
	Score     *float64 `json:"score,omitempty"` // people only
	Rank      int      `json:"rank,omitempty"`  // people only; 0 = not scored
	CostUSD   float64  `json:"cost_usd"`
	LastRunAt string   `json:"last_run_at"`
	sum       float64
}

// Entry is one record with its scores and the audit findings about it.
type Entry struct {
	store.DossierRecord `tstype:",extends"`
	Scores              []core.AgentScore   `json:"scores"`
	Findings            []core.AuditFinding `json:"findings"`
}

// Input is everything a dossier is built from.
type Input struct {
	Records  []store.DossierRecord
	Scores   []core.AgentScore
	Findings map[string][]core.AuditFinding // by run
}

func key(runID, agentID, model string) string { return runID + "\x00" + agentID + "\x00" + model }

// Entries joins records with their scores and findings, newest run first.
func Entries(in Input) []Entry {
	byRec := map[string][]core.AgentScore{}
	for _, s := range in.Scores {
		k := key(s.RunID, s.AgentID, s.Model)
		byRec[k] = append(byRec[k], s)
	}
	out := make([]Entry, 0, len(in.Records))
	for _, r := range in.Records {
		e := Entry{DossierRecord: r, Scores: byRec[key(r.RunID, r.AgentID, r.Model)], Findings: []core.AuditFinding{}}
		if e.Scores == nil {
			e.Scores = []core.AgentScore{}
		}
		for _, f := range in.Findings[r.RunID] {
			if f.Attribution != "model" {
				continue
			}
			for _, n := range f.Agents {
				if n == r.Name {
					e.Findings = append(e.Findings, f)
					break
				}
			}
		}
		out = append(out, e)
	}
	return out
}

// ScoreOf is one score on a 0-100 scale: the mean of its levels × 50.
// ok is false when every dimension was skipped.
func ScoreOf(s core.AgentScore) (float64, bool) {
	if len(s.Dims) == 0 {
		return 0, false
	}
	t := 0
	for _, v := range s.Dims {
		t += v
	}
	return float64(t) * 50 / float64(len(s.Dims)), true
}

func shrunk(sum float64, n int) *float64 {
	if n == 0 {
		return nil
	}
	v := (sum + priorWeight*priorMean) / (float64(n) + priorWeight)
	return &v
}

// Build sums entries into each model's dossier, ranked by score (unscored
// models last, by how much they worked).
func Build(entries []Entry) []*Model {
	models := map[string]*Model{}
	runs := map[string]map[string]bool{}
	for _, e := range entries {
		m := models[e.Model]
		if m == nil {
			m = &Model{Model: e.Model, Endpoints: []string{}, Tracks: []*Track{}}
			models[e.Model] = m
			runs[e.Model] = map[string]bool{}
		}
		if !contains(m.Endpoints, e.Endpoint) && e.Endpoint != "" {
			m.Endpoints = append(m.Endpoints, e.Endpoint)
		}
		runs[e.Model][e.RunID] = true
		if e.Track == core.TrackManage {
			m.AsLeader++
		}
		if e.RunCreatedAt > m.LastRunAt {
			m.LastRunAt = e.RunCreatedAt
		}
		t := m.track(e.Track, e.DutyKind)
		t.Records++
		t.Facts.add(e.Facts)
		for _, f := range e.Findings {
			t.Facts.addFinding(f.Severity)
		}
		m.CostUSD += e.Facts.CostUSD
		for _, s := range e.Scores {
			v, ok := ScoreOf(s)
			if !ok {
				continue
			}
			t.Scored++
			t.sum += v
			m.Scored++
			m.sum += v
			for d, lv := range s.Dims {
				dist := t.Dims[d]
				dist.add(lv)
				t.Dims[d] = dist
			}
		}
	}
	out := make([]*Model, 0, len(models))
	for name, m := range models {
		m.Runs = len(runs[name])
		m.Score = shrunk(m.sum, m.Scored)
		for _, t := range m.Tracks {
			t.Score = shrunk(t.sum, t.Scored)
			t.OnTrial = t.Scored < TrialBelow
		}
		sort.SliceStable(m.Tracks, func(i, j int) bool { return trackOrder(m.Tracks[i]) < trackOrder(m.Tracks[j]) })
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return better(out[i].Score, out[i].Runs, out[i].Model, out[j].Score, out[j].Runs, out[j].Model)
	})
	rank := 0
	var prev *float64
	for i, m := range out {
		if m.Score == nil {
			break
		}
		if prev == nil || *m.Score != *prev {
			rank = i + 1
		}
		m.Rank, prev = rank, m.Score
	}
	return out
}

func better(a *float64, ar int, an string, b *float64, br int, bn string) bool {
	switch {
	case a != nil && b == nil:
		return true
	case a == nil && b != nil:
		return false
	case a != nil && *a != *b:
		return *a > *b
	case ar != br:
		return ar > br
	}
	return an < bn
}

func (m *Model) track(track string, kind core.DutyKind) *Track {
	if track == core.TrackManage {
		kind = ""
	}
	for _, t := range m.Tracks {
		if t.Track == track && t.DutyKind == kind {
			return t
		}
	}
	t := &Track{Track: track, DutyKind: kind, Dims: map[string]Dist{}}
	m.Tracks = append(m.Tracks, t)
	return t
}

func trackOrder(t *Track) int {
	if t.Track == core.TrackManage {
		return -1
	}
	for i, k := range core.DutyKinds {
		if k == t.DutyKind {
			return i
		}
	}
	return len(core.DutyKinds)
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// Candidate is a model as the Commander sees it for one kind of work: no
// score and no rank, only the record.
type Candidate struct {
	Model    string          `json:"model"`
	Records  int             `json:"times_in_this_role"`
	Scored   int             `json:"times_scored"`
	OnTrial  bool            `json:"on_trial"`
	Usable   bool            `json:"available_now"` // on an endpoint that works now
	Dims     map[string]Dist `json:"scores_by_dimension,omitempty"`
	Facts    map[string]int  `json:"platform_record,omitempty"`
	Notes    []string        `json:"user_notes,omitempty"`
	Findings []string        `json:"audit_findings,omitempty"`
}

// Candidates lists the models for a track (and kind of work), best record
// first, followed by the models in `available` that have no record there
// (on trial). It carries no score.
func Candidates(entries []Entry, track string, kind core.DutyKind, available []string) []Candidate {
	var picked []Entry
	for _, e := range entries {
		if e.Track == track && (track == core.TrackManage || e.DutyKind == kind) {
			picked = append(picked, e)
		}
	}
	models := Build(picked) // sorted by the people's score, which is then dropped
	notes := map[string][]string{}
	finds := map[string][]string{}
	for _, e := range picked { // newest first
		for _, s := range e.Scores {
			if s.Note != "" && len(notes[e.Model]) < 5 {
				notes[e.Model] = append(notes[e.Model], clipRunes(e.RunLabel, 40)+"："+s.Note)
			}
		}
		for _, f := range e.Findings {
			if len(finds[e.Model]) < 5 {
				finds[e.Model] = append(finds[e.Model], f.Severity+"："+f.Title)
			}
		}
	}
	usable := map[string]bool{}
	for _, a := range available {
		usable[a] = true
	}
	out := []Candidate{}
	seen := map[string]bool{}
	for _, m := range models {
		seen[m.Model] = true
		t := m.Tracks[0]
		c := Candidate{Model: m.Model, Records: t.Records, Scored: t.Scored, OnTrial: t.OnTrial, Usable: usable[m.Model], Notes: notes[m.Model], Findings: finds[m.Model]}
		if len(t.Dims) > 0 {
			c.Dims = t.Dims
		}
		c.Facts = nonZero(map[string]int{
			"failed_commands": t.Facts.FailedCommands, "commands": t.Facts.Commands,
			"made_up_tool_calls": t.Facts.MadeUpTools, "reached_into_other_runs": t.Facts.OtherRunVisits,
			"blockers_reported": t.Facts.Blockers, "asked_commander": t.Facts.Asks, "replaced": t.Facts.ReplacedOut,
			"criteria_met": t.Facts.CriteriaMet, "criteria_claimed_without_evidence": t.Facts.CriteriaClaimed,
			"criteria_unmet": t.Facts.CriteriaUnmet, "criteria_unanswered": t.Facts.CriteriaUnanswered,
		})
		out = append(out, c)
	}
	for _, a := range available {
		if !seen[a] {
			seen[a] = true
			out = append(out, Candidate{Model: a, OnTrial: true, Usable: true})
		}
	}
	return out
}

func nonZero(m map[string]int) map[string]int {
	for k, v := range m {
		if v == 0 {
			delete(m, k)
		}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
