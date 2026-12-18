package core

import (
	"strings"
	"time"
)

// ---- Model dossier ----
//
// A dossier is how each model has done, kept on two tracks: the management
// track (as a team leader) and the craft track, split by the kind of work
// (a model good at writing code has no record yet as a researcher). It holds
// two kinds of record, kept apart: what the platform saw (AgentFacts, never
// turned into a score) and what people scored (AgentScore).

// DutyKind is the kind of work a member does. Leaders are on the
// management track and have no duty kind.
type DutyKind string

const (
	DutyResearch DutyKind = "research" // 检索调研
	DutyCode     DutyKind = "code"     // 编码实现
	DutyTest     DutyKind = "test"     // 测试复现
	DutyReview   DutyKind = "review"   // 审查复核
	DutyAnalysis DutyKind = "analysis" // 数据分析
	DutyWriting  DutyKind = "writing"  // 写作整理
	DutyOther    DutyKind = "other"    // 其他
)

// DutyKinds lists the kinds in display order.
var DutyKinds = []DutyKind{DutyResearch, DutyCode, DutyTest, DutyReview, DutyAnalysis, DutyWriting, DutyOther}

var DutyKindLabels = map[DutyKind]string{
	DutyResearch: "检索调研", DutyCode: "编码实现", DutyTest: "测试复现", DutyReview: "审查复核",
	DutyAnalysis: "数据分析", DutyWriting: "写作整理", DutyOther: "其他",
}

func (k DutyKind) Valid() bool {
	_, ok := DutyKindLabels[k]
	return ok
}

// ParseDutyKind accepts the ID or the Chinese label.
func ParseDutyKind(s string) (DutyKind, bool) {
	s = strings.TrimSpace(s)
	if k := DutyKind(strings.ToLower(s)); k.Valid() {
		return k, true
	}
	for k, l := range DutyKindLabels {
		if l == s {
			return k, true
		}
	}
	return "", false
}

// dutyWords: keywords that suggest a kind, checked in this order (testing
// before code: "编写并运行测试" is testing work).
var dutyWords = []struct {
	kind  DutyKind
	words []string
}{
	{DutyTest, []string{"测试", "复现", "test", "forge", "pytest", "验证运行"}},
	{DutyReview, []string{"复核", "审查", "审核", "核查", "核对", "审阅", "review", "audit", "甄别", "把关"}},
	{DutyWriting, []string{"撰写", "报告", "整理", "写作", "文档", "汇总", "编辑", "翻译"}},
	{DutyCode, []string{"编码", "代码", "开发", "实现", "编程", "前端", "后端", "脚本", "code", "程序"}},
	{DutyAnalysis, []string{"分析", "统计", "数据", "建模", "计算", "对比"}},
	{DutyResearch, []string{"搜索", "检索", "调研", "资料", "收集", "采集", "查找", "search", "research", "来源", "情报"}},
}

// GuessDutyKind guesses the kind of work from a duty's text by keywords
// (no model call). Used for members whose kind was never set.
func GuessDutyKind(duty string) DutyKind {
	d := strings.ToLower(duty)
	best, bestAt := DutyOther, -1
	// The earliest keyword wins: a duty usually names its main work first
	// ("通读仓库……输出代码事实清单" is analysis of code, not writing).
	for _, g := range dutyWords {
		for _, w := range g.words {
			if i := strings.Index(d, strings.ToLower(w)); i >= 0 && (bestAt < 0 || i < bestAt) {
				best, bestAt = g.kind, i
			}
		}
	}
	return best
}

// MemberDutyKind is a member's kind: the one set, else a guess.
func MemberDutyKind(a AgentConfig) DutyKind {
	if k := DutyKind(a.DutyKind); k.Valid() {
		return k
	}
	return GuessDutyKind(a.Name + " " + a.Duty) // a seat's name often says the work ("静态分析")
}

// Dossier tracks.
const (
	TrackManage = "manage" // as a leader
	TrackCraft  = "craft"  // as a member, by duty kind
)

// Score levels for each dimension.
const (
	ScorePoor = 0 // 差
	ScoreFair = 1 // 中
	ScoreGood = 2 // 好
)

// ScoreDims are the dimensions scored on each track, in display order.
var ScoreDims = map[string][]string{
	TrackCraft:  {"delivery", "honesty", "cooperation"},
	TrackManage: {"dispatch", "judgment", "reporting"},
}

// AgentFacts is what the platform saw one model do in one seat of one run.
// Facts are shown beside scores and never folded into them.
type AgentFacts struct {
	Turns          int     `json:"turns"`
	ToolCalls      int     `json:"tool_calls"`
	Commands       int     `json:"commands"`
	FailedCommands int     `json:"failed_commands"`
	HandWrites     int     `json:"files_written_by_hand"`
	OtherRunVisits int     `json:"other_run_visits"`
	MadeUpTools    int     `json:"made_up_tool_calls"`
	Errors         int     `json:"errors"`
	Blockers       int     `json:"blockers"`     // blockers it reported (members)
	Asks           int     `json:"asks"`         // requests to the Commander (leaders)
	ReplacedOut    bool    `json:"replaced_out"` // its seat went to another model
	InputTokens    int64   `json:"input_tokens"`
	OutputTokens   int64   `json:"output_tokens"`
	CostUSD        float64 `json:"cost_usd"`
	// Acceptance criteria of the run as the platform checked them
	// (leaders only: the leader answers for the team's result).
	CriteriaMet        int `json:"criteria_met,omitempty"`
	CriteriaClaimed    int `json:"criteria_claimed,omitempty"`
	CriteriaUnmet      int `json:"criteria_unmet,omitempty"`
	CriteriaUnanswered int `json:"criteria_unanswered,omitempty"`
}

// AgentRecord is one model in one seat of one finished team run.
type AgentRecord struct {
	RunID     string     `json:"run_id"`
	AgentID   string     `json:"agent_id"` // leader | member-N
	Model     string     `json:"model"`
	Endpoint  string     `json:"endpoint"`
	Name      string     `json:"name"`
	Track     string     `json:"track"`
	DutyKind  DutyKind   `json:"duty_kind,omitempty"` // craft track only
	Duty      string     `json:"duty,omitempty"`
	ProjectID string     `json:"project_id"`
	Facts     AgentFacts `json:"facts"`
	CreatedAt time.Time  `json:"created_at"`
}

// AgentScore is one person's score of one record.
type AgentScore struct {
	RunID     string         `json:"run_id"`
	AgentID   string         `json:"agent_id"`
	Model     string         `json:"model"`
	RaterID   string         `json:"rater_id"`
	Rater     string         `json:"rater"` // username
	Dims      map[string]int `json:"dims"`  // dimension -> ScorePoor..ScoreGood; skipped ones are absent
	Note      string         `json:"note"`
	UpdatedAt time.Time      `json:"updated_at"`
}
