// Package cost turns recorded model calls and tool use into the cost
// report: tokens and money, broken down by project, task, run, role, model
// and day, plus the places where tokens are wasted.
package cost

import (
	"sort"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/store"
)

// Line is the cost of one slice of the calls.
type Line struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	Sub        string `json:"sub,omitempty"`
	Status     string `json:"status,omitempty"` // runs
	Calls      int    `json:"calls"`
	Input      int64  `json:"input_tokens"`
	CacheRead  int64  `json:"cache_read_tokens"`
	CacheWrite int64  `json:"cache_write_tokens"`
	Output     int64  `json:"output_tokens"`
	// Spend is money for pay-as-you-go endpoints (recorded, or estimated at
	// today's prices for calls made before a price was set).
	Spend float64 `json:"spend"`
	// SubValue is subscription usage at list prices: what it would have
	// cost pay-as-you-go.
	SubValue float64 `json:"sub_value"`
	// Cost = Spend + SubValue, the comparable figure.
	Cost float64 `json:"cost"`
	// UnpricedTokens were used on models without a price.
	UnpricedTokens int64 `json:"unpriced_tokens"`
}

func (l *Line) Tokens() int64 { return l.Input + l.CacheRead + l.CacheWrite + l.Output }

func (l *Line) add(c call) {
	l.Calls++
	l.Input += c.Usage.InputTokens
	l.CacheRead += c.Usage.CacheReadTokens
	l.CacheWrite += c.Usage.CacheWriteTokens
	l.Output += c.Usage.OutputTokens
	l.Spend += c.spend
	l.SubValue += c.subValue
	l.Cost += c.spend + c.subValue
	l.UnpricedTokens += c.unpriced
}

type Fee struct {
	Endpoint   string  `json:"endpoint"`
	Name       string  `json:"name"`
	MonthlyFee float64 `json:"monthly_fee"`
}

type ToolLine struct {
	Name    string  `json:"name"`
	Backend string  `json:"backend,omitempty"`
	Calls   int     `json:"calls"`
	Errors  int     `json:"errors"`
	Seconds float64 `json:"seconds"`
	Chars   int64   `json:"chars"` // what the results put into contexts
	Cost    float64 `json:"cost"`
}

type Unpriced struct {
	Endpoint string `json:"endpoint"`
	Name     string `json:"name"`
	Model    string `json:"model"`
	Tokens   int64  `json:"tokens"`
	Note     string `json:"note"`
}

type RolePrompt struct {
	Role         string  `json:"role"`
	Calls        int     `json:"calls"`
	AvgPrompt    int64   `json:"avg_prompt_tokens"` // tokens sent per call
	OutputShare  float64 `json:"output_share"`      // output / all tokens
	CacheHitRate float64 `json:"cache_hit_rate"`
}

type Waste struct {
	FailedRuns       Line         `json:"failed_runs"` // runs that ended without a report
	FailedList       []Line       `json:"failed_list"`
	DuplicateFetches int          `json:"duplicate_fetches"`
	CacheHitRate     float64      `json:"cache_hit_rate"` // cache reads / tokens sent
	InputShare       float64      `json:"input_share"`    // tokens sent / all tokens
	ByRole           []RolePrompt `json:"by_role"`
}

type Report struct {
	Since     time.Time  `json:"since"`
	Days      int        `json:"days"`
	Total     Line       `json:"total"`
	Estimated float64    `json:"estimated"` // part of Spend estimated at today's prices
	Fees      []Fee      `json:"fees"`
	FeesTotal float64    `json:"fees_total"` // per month
	ToolCost  float64    `json:"tool_cost"`
	Overhead  Line       `json:"overhead"` // titles and labels written by the platform
	ByProject []Line     `json:"by_project"`
	ByMission []Line     `json:"by_mission"`
	ByRun     []Line     `json:"by_run"`
	ByRole    []Line     `json:"by_role"`
	ByModel   []Line     `json:"by_model"`
	ByDay     []Line     `json:"by_day"`
	Tools     []ToolLine `json:"tools"`
	Unpriced  []Unpriced `json:"unpriced"`
	Waste     Waste      `json:"waste"`
}

// Inputs are what the report is built from.
type Inputs struct {
	Since        time.Time
	Days         int
	Calls        []store.CostCall
	Tools        []store.ToolUse
	Overhead     core.Usage
	OverheadCost float64
	OverheadN    int
	Duplicates   int
	Endpoint     func(id string) (config.Endpoint, bool)
	Backends     []core.SearchBackend
	ProjectName  func(id string) string
	Location     *time.Location
}

type call struct {
	store.CostCall
	spend, subValue float64
	unpriced        int64
	estimated       float64
}

var roleNames = map[string]string{"commander": "主智能体", "leader": "队长", "researcher": "单智能体"}

func roleOf(agent string) string {
	if strings.HasPrefix(agent, "member-") {
		return "队员"
	}
	if r, ok := roleNames[agent]; ok {
		return r
	}
	return agent
}

var failed = map[string]bool{"failed": true, "cancelled": true, "exhausted": true, "refused": true}

// Build computes the report.
func Build(in Inputs) Report {
	loc := in.Location
	if loc == nil {
		loc = time.UTC
	}
	rep := Report{Since: in.Since, Days: in.Days, Fees: []Fee{}, Tools: []ToolLine{}, Unpriced: []Unpriced{}}
	groups := map[string]map[string]*Line{}
	group := func(name, key, label, sub string) *Line {
		g := groups[name]
		if g == nil {
			g = map[string]*Line{}
			groups[name] = g
		}
		l := g[key]
		if l == nil {
			l = &Line{Key: key, Label: label, Sub: sub}
			g[key] = l
		}
		return l
	}
	unpriced := map[string]*Unpriced{}
	usedSubs := map[string]bool{}
	roleCalls := map[string]*Line{}
	for _, raw := range in.Calls {
		c := call{CostCall: raw}
		ep, ok := in.Endpoint(c.Endpoint)
		tokens := c.Usage.InputTokens + c.Usage.CacheReadTokens + c.Usage.CacheWriteTokens + c.Usage.OutputTokens
		var price config.Price
		if ok {
			price = ep.Model(c.Model).Price
		}
		list := provider.Cost(price, c.Usage)
		switch {
		case ok && ep.BillingMode() == config.BillingSubscription:
			usedSubs[ep.ID] = true
			c.subValue = list
			if list == 0 && tokens > 0 {
				c.unpriced = tokens
			}
		case c.Cost > 0:
			c.spend = c.Cost
		case list > 0:
			c.spend, c.estimated = list, list
		case tokens > 0 && ep.Protocol != config.ProtoMock:
			c.unpriced = tokens
		}
		if ok && tokens > 0 && ep.Protocol != config.ProtoMock {
			key := c.Endpoint + "|" + c.Model
			note := ""
			switch {
			case price.Input == 0 && price.Output == 0:
				note = "没有填价格，这些 token 没有算进金额"
			case price.CacheRead == 0 && c.Usage.CacheReadTokens > 0:
				note = "没有填缓存读取价格，缓存部分按 0 计"
			}
			if note != "" {
				u := unpriced[key]
				if u == nil {
					u = &Unpriced{Endpoint: c.Endpoint, Name: ep.Name, Model: c.Model, Note: note}
					unpriced[key] = u
				}
				u.Tokens += tokens
			}
		}
		rep.Estimated += c.estimated
		rep.Total.add(c)

		role := roleOf(c.AgentID)
		group("role", role, role, "").add(c)
		if roleCalls[role] == nil {
			roleCalls[role] = &Line{}
		}
		roleCalls[role].add(c)
		model := c.Model
		epName := c.Endpoint
		if ok {
			epName = ep.Name
		}
		group("model", c.Endpoint+"|"+model, model, epName).add(c)
		pname := in.ProjectName(c.ProjectID)
		group("project", c.ProjectID, pname, "").add(c)
		day := c.TS.In(loc).Format("2006-01-02")
		group("day", day, day, "").add(c)
		switch {
		case c.RunID != "":
			group("mission", c.MissionID, orDash(c.MissionTitle), pname).add(c)
			who := c.TeamName
			if c.RunKind == "solo" || who == "" {
				who = "单智能体"
			}
			l := group("run", c.RunID, who, orDash(c.MissionTitle))
			l.Status = c.RunStatus
			l.add(c)
			if failed[c.RunStatus] {
				rep.Waste.FailedRuns.add(c)
			}
		case c.ConversationID != "":
			group("mission", "conversations:"+c.ProjectID, "主智能体对话", pname).add(c)
		}
	}

	sorted := func(name string, byKey bool) []Line {
		out := []Line{}
		for _, l := range groups[name] {
			out = append(out, *l)
		}
		sort.Slice(out, func(i, j int) bool {
			if byKey {
				return out[i].Key < out[j].Key
			}
			if out[i].Cost != out[j].Cost {
				return out[i].Cost > out[j].Cost
			}
			return out[i].Tokens() > out[j].Tokens()
		})
		return out
	}
	rep.ByProject = sorted("project", false)
	rep.ByMission = top(sorted("mission", false), 30)
	rep.ByRun = top(sorted("run", false), 30)
	rep.ByRole = sorted("role", false)
	rep.ByModel = sorted("model", false)
	rep.ByDay = sorted("day", true)
	for _, l := range sorted("run", false) {
		if failed[l.Status] {
			rep.Waste.FailedList = append(rep.Waste.FailedList, l)
		}
	}
	rep.Waste.FailedList = top(rep.Waste.FailedList, 10)

	// Subscriptions in use and their fees.
	for id := range usedSubs {
		if ep, ok := in.Endpoint(id); ok {
			rep.Fees = append(rep.Fees, Fee{Endpoint: id, Name: ep.Name, MonthlyFee: ep.MonthlyFee})
			rep.FeesTotal += ep.MonthlyFee
		}
	}
	sort.Slice(rep.Fees, func(i, j int) bool { return rep.Fees[i].Name < rep.Fees[j].Name })

	// Tools: paid search calls, sandbox time, what results add to contexts.
	priceOf := map[string]float64{}
	for _, b := range in.Backends {
		priceOf[b.ID] = b.PricePerCall
	}
	for _, t := range in.Tools {
		tl := ToolLine{Name: t.Name, Backend: t.Backend, Calls: t.Calls, Errors: t.Errors, Seconds: float64(t.DurationMS) / 1000, Chars: t.Chars}
		if t.Backend != "" {
			tl.Cost = float64(t.Calls) * priceOf[t.Backend]
		}
		rep.ToolCost += tl.Cost
		rep.Tools = append(rep.Tools, tl)
	}
	sort.Slice(rep.Tools, func(i, j int) bool { return rep.Tools[i].Chars > rep.Tools[j].Chars })

	rep.Overhead = Line{Key: "overhead", Label: "平台开销（起标题）", Calls: in.OverheadN, Input: in.Overhead.InputTokens,
		CacheRead: in.Overhead.CacheReadTokens, CacheWrite: in.Overhead.CacheWriteTokens, Output: in.Overhead.OutputTokens,
		Spend: in.OverheadCost, Cost: in.OverheadCost}

	for _, u := range unpriced {
		rep.Unpriced = append(rep.Unpriced, *u)
	}
	sort.Slice(rep.Unpriced, func(i, j int) bool { return rep.Unpriced[i].Tokens > rep.Unpriced[j].Tokens })

	// Where tokens go: what is sent vs written, and how much is cached.
	t := rep.Total
	sent := t.Input + t.CacheRead + t.CacheWrite
	if sent > 0 {
		rep.Waste.CacheHitRate = float64(t.CacheRead) / float64(sent)
	}
	if all := t.Tokens(); all > 0 {
		rep.Waste.InputShare = float64(sent) / float64(all)
	}
	rep.Waste.DuplicateFetches = in.Duplicates
	for _, l := range rep.ByRole {
		rl := roleCalls[l.Label]
		s := rl.Input + rl.CacheRead + rl.CacheWrite
		rp := RolePrompt{Role: l.Label, Calls: rl.Calls}
		if rl.Calls > 0 {
			rp.AvgPrompt = s / int64(rl.Calls)
		}
		if all := rl.Tokens(); all > 0 {
			rp.OutputShare = float64(rl.Output) / float64(all)
		}
		if s > 0 {
			rp.CacheHitRate = float64(rl.CacheRead) / float64(s)
		}
		rep.Waste.ByRole = append(rep.Waste.ByRole, rp)
	}
	// A nil slice is written as JSON null, and the cost page reads these as
	// arrays ("no data yet" is a normal state on a fresh platform).
	for _, lines := range []*[]Line{&rep.ByProject, &rep.ByMission, &rep.ByRun, &rep.ByRole, &rep.ByModel, &rep.ByDay} {
		if *lines == nil {
			*lines = []Line{}
		}
	}
	if rep.Waste.FailedList == nil {
		rep.Waste.FailedList = []Line{}
	}
	if rep.Waste.ByRole == nil {
		rep.Waste.ByRole = []RolePrompt{}
	}
	return rep
}

func top(l []Line, n int) []Line {
	if len(l) > n {
		return l[:n]
	}
	return l
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}
