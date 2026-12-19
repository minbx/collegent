package dossiermod

import (
	"context"
	"fmt"
	"strings"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/dossier"
	"github.com/minbx/collegent/internal/tools"
)

// The Commander reads the dossier when it staffs a team.

func (m *Module) commanderTools() []tools.Tool {
	return []tools.Tool{tools.NewFunc("get_dossier", getDossierDesc,
		func(ctx context.Context, _ tools.Env, in dossierInput) (string, error) {
			return m.commanderDossier(ctx, in)
		})}
}

type dossierInput struct {
	Role string `json:"role" jsonschema:"required,enum=leader,enum=research,enum=code,enum=test,enum=review,enum=analysis,enum=writing,enum=other,description=leader (the management track) or a kind of work"`
}

const getDossierDesc = "The model dossier for one seat: how each model did before as a leader (role=leader) or in one kind of work, " +
	"with the user's scores (counts per level), the user's notes, the platform's record and audit findings. " +
	"Call it before create_team / update_team for the leader and for each kind of work you need, and pick by the record for THAT seat: " +
	"a model that does well in one kind of work has no record in another. Models marked on_trial have too few scores there; " +
	"give one a non-critical seat now and then so it gets a record, but not the leader seat of an important task. " +
	"In the reason, say which record you relied on (or that there was none); tell the user whom you made leader and why."

var dimHelp = map[string]string{
	"delivery":    "交付: poor 不能用 / fair 能用但要返工 / good 直接能用",
	"honesty":     "如实: poor 有虚报或手写冒充 / fair 有夸大但没造假 / good 说的和做的一致",
	"cooperation": "配合: poor 该报的问题没报 / fair 报了但不及时或不清楚 / good 遇到问题及时说清",
	"dispatch":    "派活: poor 拆解错或有遗漏 / fair 基本合理 / good 拆解准、验收清楚",
	"judgment":    "判断（懂不懂行）: poor 裁决有错且没纠正 / fair 有错，被指出后纠正 / good 裁决都站得住",
	"reporting":   "上报: poor 压下异议或报喜不报忧 / fair 有遗漏 / good 如实，写明了异议和未达成项",
}

func (m *Module) commanderDossier(ctx context.Context, in dossierInput) (string, error) {
	st := m.st
	track, kind := core.TrackManage, core.DutyKind("")
	label := "队长（管理线）"
	if r := strings.TrimSpace(in.Role); r != "leader" {
		k, ok := core.ParseDutyKind(r)
		if !ok {
			return "", fmt.Errorf("role must be leader or one of research/code/test/review/analysis/writing/other, not %q", in.Role)
		}
		track, kind, label = core.TrackCraft, k, core.DutyKindLabels[k]
	}
	recs, err := st.ListAgentRecords(ctx, "", "")
	if err != nil {
		return "", err
	}
	scores, err := st.ListAgentScores(ctx, "", "")
	if err != nil {
		return "", err
	}
	findings, err := st.AuditFindingsByRun(ctx)
	if err != nil {
		return "", err
	}
	var avail []string
	for _, ep := range m.h.Endpoints() {
		if !ep.Available() || ep.Protocol == config.ProtoMock {
			continue
		}
		for _, md := range ep.Models {
			avail = append(avail, md.ID)
		}
	}
	entries := dossier.Entries(dossier.Input{Records: recs, Scores: scores, Findings: findings})
	dims := map[string]string{}
	for _, d := range core.ScoreDims[track] {
		dims[d] = dimHelp[d]
	}
	return tools.ToJSON(map[string]any{
		"seat":       label,
		"dimensions": dims,
		"how_to_read": "Candidates with a record here come first, the best record first; then available models with none (on_trial). " +
			"scores_by_dimension counts the levels the user gave. platform_record is what the platform logged (failed commands, made-up tool names, " +
			"reaching into other tasks' folders, blockers, criteria the team claimed without evidence…). user_notes are the user's own words.",
		"candidates": dossier.Candidates(entries, track, kind, avail),
	}), nil
}
