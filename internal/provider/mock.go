package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/minbx/collegent/internal/core"
)

// mockSession is a scripted, offline "model" for development and tests. It
// plays whichever role its tools imply:
//   - solo researcher: search → fetch first result → answer citing it
//   - team member: search → fetch → note_add → report to the leader
//   - team leader: plan → assign one task per member → wait → read notes →
//     update progress → submit the report
//
// No API key or LLM network access is needed.
type mockSession struct {
	cfg      SessionConfig
	input    string // latest user message (task)
	prompt   string // first user message
	step     int
	last     []ToolResult
	lastCall string
	history  []map[string]any
	// notesCache keeps the leader's last note_list result for the report.
	notesCache []mockNote
	// candidates are a member's remaining search results to try.
	candidates []string
	// computer is the remote computer the Commander is granting.
	computer string
	// messaged / boarded: a member of a multi-team mission has contacted
	// another participant / read the other boards.
	messaged, boarded bool
	// images counts the pictures it was shown.
	images   int
	DeltaGap time.Duration
	// runIDs / missionID: what it started, so it can look again while the
	// teams work (the platform's wait tools no longer block).
	runIDs    []string
	missionID string
	polls     int
}

func newMock(cfg SessionConfig) *mockSession {
	return &mockSession{cfg: cfg, DeltaGap: 25 * time.Millisecond}
}

// mockPollGap is how long the mock Commander waits between looks at a running
// task. The tools never block, so a test double that wants the result has to
// look again; a real Commander is told to wait for the platform's notice.
const mockPollGap = 100 * time.Millisecond

func (s *mockSession) AddUserText(text string) {
	if s.prompt == "" {
		s.prompt = text
	}
	s.input, s.step, s.lastCall = text, 0, ""
	s.history = append(s.history, map[string]any{"role": "user", "text": text})
}

func (s *mockSession) AddUserContent(text string, images []Image) {
	s.AddUserText(text)
	s.images += len(images)
}

func (s *mockSession) AddToolResults(results []ToolResult) {
	s.last = results
	for _, r := range results {
		s.images += len(r.Images)
	}
	s.history = append(s.history, map[string]any{"role": "tool", "results": results})
}

func (s *mockSession) History() json.RawMessage {
	b, _ := json.Marshal(s.history)
	return b
}

func (s *mockSession) Restore(history json.RawMessage) error {
	if err := json.Unmarshal(history, &s.history); err != nil {
		return err
	}
	// The first thing the session was told is its task.
	for _, h := range s.history {
		if h["role"] == "user" {
			if t, ok := h["text"].(string); ok && s.prompt == "" {
				s.prompt = t
			}
		}
	}
	return nil
}

func (s *mockSession) AddAssistant(text string, calls []core.ToolCall) {
	s.history = append(s.history, map[string]any{"role": "assistant", "text": text, "tool_calls": calls})
}

func (s *mockSession) hasTool(name string) bool {
	for _, t := range s.cfg.Tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

func (s *mockSession) Next(ctx context.Context, onDelta func(Delta)) (*Turn, error) {
	var turn *Turn
	switch {
	case len(s.cfg.Tools) == 0 && strings.Contains(s.cfg.System, "起标题"):
		turn = &Turn{Text: mockTitle(s.input)}
	case s.hasTool("echo"): // endpoint connectivity test
		turn = &Turn{Text: "ok"}
		if s.step == 0 {
			turn.ToolCalls = []core.ToolCall{call("echo", "echo", map[string]any{"text": "ping"})}
		}
	case s.hasTool("start_run"):
		turn = s.commander()
	case s.hasTool("plan_milestones"):
		turn = s.leader()
	case s.hasTool("note_add"):
		turn = s.member()
	default:
		turn = s.solo()
	}
	s.step++
	if len(turn.ToolCalls) > 0 {
		turn.Stop = core.StopToolUse
		s.lastCall = turn.ToolCalls[0].Name
	} else {
		turn.Stop = core.StopEndTurn
	}
	if err := s.stream(ctx, onDelta, core.DeltaThinking, turn.Thinking); err != nil {
		return nil, err
	}
	if err := s.stream(ctx, onDelta, core.DeltaText, turn.Text); err != nil {
		return nil, err
	}
	turn.Usage = core.Usage{InputTokens: 100 * int64(s.step), OutputTokens: int64(utf8.RuneCountInString(turn.Text)) + 20}
	s.history = append(s.history, map[string]any{"role": "assistant", "text": turn.Text, "tool_calls": turn.ToolCalls})
	return turn, nil
}

// mockTitle names a conversation after its latest substantive request.
func mockTitle(transcript string) string {
	lines := strings.Split(transcript, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		t, ok := strings.CutPrefix(lines[i], "用户：")
		if !ok || len([]rune(t)) <= 4 {
			continue
		}
		if r := []rune(t); len(r) > 14 {
			t = string(r[:14])
		}
		return "「" + t + "」"
	}
	if t := strings.TrimSpace(lines[0]); t != "" && !strings.HasPrefix(t, "用户：") && !strings.HasPrefix(t, "主智能体：") {
		if r := []rune(t); len(r) > 14 {
			t = string(r[:14])
		}
		return t // a task description
	}
	return "新话题"
}

// ---- solo ----

func (s *mockSession) solo() *Turn {
	switch {
	case strings.Contains(s.input, "不要再调用任何工具"):
		// The platform's last turn after running out: answer with what it has.
		return &Turn{Text: fmt.Sprintf("（模拟模型）回合用完前的最终答案：关于「%s」，目前只做了一部分，没核实的部分如上。", s.prompt)}
	case s.step == 0 && s.hasTool("web_search"):
		return &Turn{Thinking: "任务需要资料，先用搜索找到相关来源。", Text: "我先搜索一下相关资料。",
			ToolCalls: []core.ToolCall{call("mock_search", "web_search", map[string]any{"query": s.prompt})}}
	case s.step == 1 && s.hasTool("web_fetch"):
		url := firstURL(s.last)
		if url == "" {
			return &Turn{Text: "搜索没有返回可用结果，无法继续抓取。"}
		}
		return &Turn{Thinking: "选第一条搜索结果抓取正文。", Text: "找到了一些结果，我来读取第一条：" + url,
			ToolCalls: []core.ToolCall{call("mock_fetch", "web_fetch", map[string]any{"url": url})}}
	}
	src, ok := fetched(s.last)
	if !ok {
		return &Turn{Text: fmt.Sprintf("（模拟模型）关于「%s」，本次没有成功获取到来源，无法给出有依据的结论。", s.prompt)}
	}
	return &Turn{Text: fmt.Sprintf("（模拟模型）关于「%s」的初步结论：\n\n根据《%s》[source:%s]，%s\n\n来源：%s",
		s.prompt, src.Title, src.SourceID, excerpt(src.Content, 160), src.URL)}
}

// ---- team member ----

var milestoneRef = regexp.MustCompile(`【关联里程碑 (m\d+)：`)

func (s *mockSession) member() *Turn {
	task := s.input
	if i := strings.Index(task, "\n"); i >= 0 {
		task = task[i+1:]
	}
	task = milestoneRef.ReplaceAllString(task, "")
	if i := strings.Index(task, "】\n"); i >= 0 {
		task = task[i+len("】\n"):]
	}
	task = strings.TrimSpace(task)
	milestone := ""
	if m := milestoneRef.FindStringSubmatch(s.input); m != nil {
		milestone = m[1]
	}

	switch {
	case s.step == 0 && strings.Contains(s.input, "其他参与者的消息"):
		return &Turn{Text: "（模拟）已读其他参与者的消息，无需回复。"}
	case s.step == 0:
		s.candidates = nil
		return &Turn{Thinking: "先搜索任务相关的资料。", Text: "开始检索：" + excerpt(task, 40),
			ToolCalls: []core.ToolCall{call(fmt.Sprintf("s%d", len(s.history)), "web_search", map[string]any{"query": excerpt(task, 60)})}}
	case s.lastCall == "web_search" || (s.lastCall == "web_fetch" && !fetchedOK(s.last)):
		if s.lastCall == "web_search" {
			s.candidates = allURLs(s.last, 3)
		}
		if len(s.candidates) == 0 {
			return &Turn{Text: "没有能读取的搜索结果，这个任务无法完成。建议换一个方向或来源。"}
		}
		url := s.candidates[0]
		s.candidates = s.candidates[1:]
		return &Turn{Text: "读取：" + url,
			ToolCalls: []core.ToolCall{call(fmt.Sprintf("f%d", len(s.history)), "web_fetch", map[string]any{"url": url})}}
	case s.lastCall == "web_fetch":
		src, _ := fetched(s.last)
		in := map[string]any{"content": fmt.Sprintf("《%s》：%s", src.Title, excerpt(src.Content, 100)), "source_ids": []string{src.SourceID}}
		if milestone != "" {
			in["milestone_id"] = milestone
		}
		calls := []core.ToolCall{call(fmt.Sprintf("n%d", len(s.history)), "note_add", in)}
		if s.hasTool("memo_write") {
			calls = append(calls, call(fmt.Sprintf("memo%d", len(s.history)), "memo_write", map[string]any{"content": "已读：" + src.Title}))
		}
		if s.hasTool("remote_run") {
			calls = append(calls, call(fmt.Sprintf("r%d", len(s.history)), "remote_run", map[string]any{
				"command": "uname -s; whoami; echo \"$WORKSPACE\"; echo found > \"$NAS/remote-$(date +%s).txt\"; ls \"$NAS\""}))
		}
		if s.hasTool("sandbox_run") {
			file := fmt.Sprintf("/nas/findings-%d.md", len(s.history))
			calls = append(calls,
				call(fmt.Sprintf("w%d", len(s.history)), "sandbox_write_file", map[string]any{"path": file, "content": "# " + src.Title + "\n\n" + excerpt(src.Content, 300) + "\n"}),
				call(fmt.Sprintf("x%d", len(s.history)), "sandbox_run", map[string]any{"command": "python3 -c 'import pandas; print(pandas.__version__, sum(range(10)))'; ls /nas"}))
		}
		return &Turn{Text: "把发现贴到白板。", ToolCalls: calls}
	case s.lastCall == "note_add" && s.hasTool("mission_directory") && !s.messaged:
		return &Turn{Text: "看看还有谁在做这个任务。", ToolCalls: []core.ToolCall{call(fmt.Sprintf("d%d", len(s.history)), "mission_directory", map[string]any{})}}
	case s.lastCall == "mission_directory":
		s.messaged = true
		var dir struct {
			Participants []struct {
				Handle string `json:"handle"`
			} `json:"participants"`
		}
		_ = leadingJSON(firstText(s.last), &dir)
		if len(dir.Participants) == 0 {
			return &Turn{Text: "（模拟）任务完成，没有其他参与者。"}
		}
		return &Turn{Text: "通知一下其他参与者。", ToolCalls: []core.ToolCall{call(fmt.Sprintf("m%d", len(s.history)), "send_message", map[string]any{
			"to": dir.Participants[len(dir.Participants)-1].Handle, "text": "我这边已经贴了一条线索，你们那边有相关发现吗？"})}}
	case (s.lastCall == "send_message" || s.lastCall == "note_add") && s.hasTool("mission_boards") && !s.boarded:
		s.boarded = true
		return &Turn{Text: "看看其他白板。", ToolCalls: []core.ToolCall{call(fmt.Sprintf("b%d", len(s.history)), "mission_boards", map[string]any{})}}
	default:
		return &Turn{Text: "（模拟）任务完成：已阅读 1 个来源并记录到笔记板。" + firstText(s.last)}
	}
}

func fetchedOK(results []ToolResult) bool {
	_, ok := fetched(results)
	return ok
}

func allURLs(results []ToolResult, n int) []string {
	var urls []string
	for _, r := range results {
		var out struct {
			Results []struct {
				URL string `json:"url"`
			} `json:"results"`
		}
		if !r.IsError && leadingJSON(r.Content, &out) == nil {
			for _, x := range out.Results {
				if x.URL != "" && len(urls) < n {
					urls = append(urls, x.URL)
				}
			}
		}
	}
	return urls
}

var transferRe = regexp.MustCompile(`从(\S+?)在(\S+?)上转\s*([0-9.]+)\s*([A-Za-z]+)\s*到\s*(\S+)`)

// ---- commander (chat) ----

// commander follows simple keyword rules so tests can drive every path:
//
//	"建…团队"    list_models → create_team (explicit)
//	"删除"       list_teams → delete_team (always confirmed)
//	"派…"        list_teams → start_run (explicit; "比赛"/"竞赛" = all teams)
//	"调研/研究"  list_teams → start_run proposed on its own initiative
//	"停"         list_runs → cancel_run (explicit)
//	"转账"       wallet_transfer, from "从<钱包>在<链>上转<数额> <资产>到<地址或名称>"
//
// then wait_for_runs → summary; anything else gets a direct reply.
func (s *mockSession) commander() *Turn {
	in := s.input
	// A platform notice about a finished mission: the Commander reports it.
	// It repeats what the notice says, not the instructions after it: the
	// reply streams at DeltaGap per four characters, and repeating those
	// too made a three-run notice take most of a test's 30-second wait.
	if strings.Contains(in, "【平台通知】") {
		said, _, _ := strings.Cut(strings.Replace(in, "【平台通知】", "", 1), "\n\n")
		return &Turn{Text: "任务完成。" + said}
	}
	if i := strings.Index(in, "\n\n【附件 "); i >= 0 {
		in = in[:i] // keywords come from what the user typed
	}
	has := func(subs ...string) bool {
		for _, x := range subs {
			if !strings.Contains(in, x) {
				return false
			}
		}
		return true
	}
	last := firstText(s.last)
	switch {
	case has("建", "团队"):
		switch s.lastCall {
		case "":
			return &Turn{Text: "先看看有哪些模型。", ToolCalls: []core.ToolCall{call("models", "list_models", map[string]any{})}}
		case "list_models":
			model := firstModel(last)
			seat := func(n string) map[string]any { return map[string]any{"name": n, "model": model} }
			return &Turn{Text: "按你的要求建团队。", ToolCalls: []core.ToolCall{call("create", "create_team", map[string]any{
				"name": "测试队", "leader": seat("队长"), "members": []any{seat("队员A"), seat("队员B")}, "requested_by_user": true,
			})}}
		default:
			return &Turn{Text: "团队已处理：" + excerpt(last, 80)}
		}
	case has("授权") && s.hasTool("grant_remote_computer"):
		switch s.lastCall {
		case "":
			return &Turn{Text: "先看看有哪些远程电脑。", ToolCalls: []core.ToolCall{call("rc", "list_remote_computers", map[string]any{})}}
		case "list_remote_computers":
			var out struct {
				Computers []struct {
					ID string `json:"id"`
				} `json:"computers"`
			}
			_ = leadingJSON(last, &out)
			if len(out.Computers) == 0 {
				return &Turn{Text: "还没有配置远程电脑。"}
			}
			s.computer = out.Computers[0].ID
			return &Turn{Text: "再查一下团队。", ToolCalls: []core.ToolCall{call("teams", "list_teams", map[string]any{})}}
		case "list_teams":
			return &Turn{Text: "授权需要你确认。", ToolCalls: []core.ToolCall{call("grant", "grant_remote_computer", map[string]any{
				"team": firstTeam(last), "computer": s.computer, "reason": "用户要求",
			})}}
		default:
			return &Turn{Text: last}
		}
	case has("删除"):
		switch s.lastCall {
		case "":
			return &Turn{Text: "查一下团队。", ToolCalls: []core.ToolCall{call("teams", "list_teams", map[string]any{})}}
		case "list_teams":
			return &Turn{Text: "删除需要你确认。", ToolCalls: []core.ToolCall{call("del", "delete_team", map[string]any{"team": firstTeam(last)})}}
		default:
			return &Turn{Text: last}
		}
	case has("转账") || transferRe.MatchString(in):
		if s.lastCall != "" {
			return &Turn{Text: last}
		}
		m := transferRe.FindStringSubmatch(in)
		if m == nil {
			return &Turn{Text: "请按「从<钱包>在<链>上转<数额> <资产>到<地址>」的格式说。"}
		}
		return &Turn{Text: "提交转账申请。", ToolCalls: []core.ToolCall{call("pay", "wallet_transfer", map[string]any{
			"wallet": m[1], "chain": m[2], "amount": m[3], "asset": m[4], "to": m[5], "reason": "用户要求的测试转账"})}}
	case has("停"):
		switch s.lastCall {
		case "":
			return &Turn{Text: "查一下进行中的任务。", ToolCalls: []core.ToolCall{call("runs", "list_runs", map[string]any{})}}
		case "list_runs":
			id := runningRun(last)
			if id == "" {
				return &Turn{Text: "现在没有进行中的任务。"}
			}
			return &Turn{Text: "停止它。", ToolCalls: []core.ToolCall{call("cancel", "cancel_run", map[string]any{"run_id": id, "requested_by_user": true})}}
		default:
			return &Turn{Text: last}
		}
	case has("派") || has("调研") || has("研究"):
		explicit := has("派")
		switch s.lastCall {
		case "":
			return &Turn{Text: "看看有哪些团队。", ToolCalls: []core.ToolCall{call("teams", "list_teams", map[string]any{})}}
		case "list_teams":
			teams := allTeams(last)
			if len(teams) == 0 {
				return &Turn{Text: "现在还没有团队。"}
			}
			args := map[string]any{"prompt": in, "title": mockTitle(in), "requested_by_user": explicit, "reason": "需要多方面检索与交叉核对"}
			// How far to go: the user's own criteria when the message gives
			// them; drafted (and so confirmed by the user) when the user asks
			// the Commander to set them; otherwise a plain one taken as asked.
			criteria, fromUser := "报告回答了任务里的问题，结论附来源", explicit
			if i := strings.Index(in, "验收标准："); i >= 0 {
				criteria, fromUser = strings.TrimSpace(in[i+len("验收标准："):]), true
			}
			if has("你来定标准") {
				fromUser = false
			}
			if !fromUser {
				args["acceptance_why"] = "用户没说做到什么程度，按调研任务的常规要求起草"
			}
			args["acceptance"], args["acceptance_from_user"] = []string{criteria}, fromUser
			switch {
			case (has("协作") || has("分工") || has("挑错")) && len(teams) < 2:
				return &Turn{Text: "需要至少两个团队。"}
			case has("协作"):
				args["teams"], args["mode"] = teams, "collab"
			case has("分工"):
				var as []map[string]any
				for i, t := range teams {
					as = append(as, map[string]any{"team": t, "prompt": fmt.Sprintf("%s（第 %d 部分）", in, i+1)})
				}
				args["assignments"], args["mode"] = as, "split"
			case has("挑错"):
				args["teams"], args["reviewers"], args["mode"] = teams[:1], teams[1:2], "review"
			case has("比赛") || has("竞赛"):
				args["teams"] = teams
			default:
				args["teams"] = teams[:1]
			}
			if ids := attachmentRef.FindAllStringSubmatch(s.input, -1); len(ids) > 0 {
				var as []string
				for _, m := range ids {
					as = append(as, m[1])
				}
				args["attachments"] = as
			}
			return &Turn{Text: "给团队派任务。", ToolCalls: []core.ToolCall{call("start", "start_run", args)}}
		case "start_run":
			ids := startedRuns(last)
			if len(ids) == 0 {
				return &Turn{Text: "没有开始任务。" + last}
			}
			// The platform's wait tools do not block, and a Commander that keeps
			// looking would burn its turns: like a real one, it says what it sent
			// and waits for the end notice.
			return &Turn{Text: "团队已经开始工作了，结束会通知我。"}
		case "wait_for_mission":
			var out struct {
				Results json.RawMessage `json:"results"`
			}
			_ = leadingJSON(last, &out)
			return &Turn{Text: "任务完成。" + summaries(string(out.Results))}
		case "wait_for_runs":
			return &Turn{Text: "任务完成。" + summaries(last)}
		default:
			return &Turn{Text: "任务完成。" + summaries(last)}
		}
	default:
		text := "（模拟主智能体）收到：" + excerpt(in, 80)
		if n := len(attachmentRef.FindAllString(s.input, -1)); n > 0 {
			text += fmt.Sprintf("。共 %d 个附件，其中我看到了 %d 张图片", n, s.images)
		}
		return &Turn{Thinking: "简单问题，直接回答。", Text: text}
	}
}

func firstModel(listModels string) string {
	var out struct {
		Endpoints []struct {
			Models []struct {
				ID string `json:"id"`
			} `json:"models"`
		} `json:"endpoints"`
	}
	_ = json.Unmarshal([]byte(listModels), &out)
	for _, e := range out.Endpoints {
		for _, m := range e.Models {
			return m.ID
		}
	}
	return ""
}

func allTeams(listTeams string) []string {
	var out struct {
		Teams []struct {
			Name string `json:"name"`
		} `json:"teams"`
	}
	_ = json.Unmarshal([]byte(listTeams), &out)
	var names []string
	for _, t := range out.Teams {
		names = append(names, t.Name)
	}
	return names
}

func firstTeam(listTeams string) string {
	if t := allTeams(listTeams); len(t) > 0 {
		return t[0]
	}
	return ""
}

func runningRun(listRuns string) string {
	var out struct {
		Runs []struct {
			RunID  string `json:"run_id"`
			Status string `json:"status"`
		} `json:"runs"`
	}
	_ = json.Unmarshal([]byte(listRuns), &out)
	for _, r := range out.Runs {
		if r.Status == "running" {
			return r.RunID
		}
	}
	return ""
}

var attachmentRef = regexp.MustCompile(`编号 ([0-9a-f]{8}-[0-9a-f-]{27}|att-[a-z0-9-]+)`)

func missionOf(startRun string) string {
	var out struct {
		MissionID string `json:"mission_id"`
	}
	_ = json.Unmarshal([]byte(startRun), &out)
	return out.MissionID
}

func startedRuns(startRun string) []string {
	var out struct {
		Runs []struct {
			RunID string `json:"run_id"`
		} `json:"runs"`
	}
	_ = json.Unmarshal([]byte(startRun), &out)
	var ids []string
	for _, r := range out.Runs {
		if r.RunID != "" {
			ids = append(ids, r.RunID)
		}
	}
	return ids
}

func summaries(waitResult string) string {
	type sum struct {
		Team   string `json:"team"`
		Status string `json:"status"`
		Report *struct {
			Summary string `json:"summary"`
		} `json:"report"`
	}
	var list []sum
	if json.Unmarshal([]byte(waitResult), &list) != nil {
		var one sum
		_ = json.Unmarshal([]byte(waitResult), &one)
		list = []sum{one}
	}
	var parts []string
	for _, x := range list {
		p := x.Team + "：" + x.Status
		if x.Report != nil {
			p += "，报告摘要：" + x.Report.Summary
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "；")
}

// ---- team leader ----

var rosterRe = regexp.MustCompile(`你的队员：(.+?)。`)

func (s *mockSession) leader() *Turn {
	var members []string
	if m := rosterRe.FindStringSubmatch(s.cfg.System); m != nil {
		members = strings.Split(m[1], "、")
	}
	question := strings.TrimSpace(strings.TrimPrefix(s.prompt, "任务：\n"))
	// What the platform adds after the task (criteria, budget) is not the question.
	for _, marker := range []string{"\n\n验收标准", "\n\n这个任务没有给出验收标准", "\n\n投入上限"} {
		if i := strings.Index(question, marker); i >= 0 {
			question = strings.TrimSpace(question[:i])
		}
	}
	ownCriteria := strings.Contains(s.prompt, "set_acceptance")

	// Told to hand in the report now (out of turns, or reminded): skip
	// planning and go straight to the notes, progress and report.
	wrapping := strings.Contains(s.input, "submit_report") && s.input != s.prompt
	switch {
	case wrapping && s.lastCall == "":
		return &Turn{Text: "立刻整理笔记并提交报告。", ToolCalls: []core.ToolCall{call("notes", "note_list", map[string]any{})}}
	case s.step == 0 && !wrapping:
		n := max(1, min(len(members), 3))
		aspects := []string{"背景与基本概念", "最新进展", "争议与局限"}
		var ms []string
		for i := 0; i < n; i++ {
			ms = append(ms, question+"："+aspects[i])
		}
		calls := []core.ToolCall{call("plan", "plan_milestones", map[string]any{"milestones": ms})}
		if ownCriteria {
			// The task came without criteria: set the team's own first.
			calls = append([]core.ToolCall{call("criteria", "set_acceptance", map[string]any{
				"criteria": []string{"报告覆盖「" + strings.Join(aspects[:n], "」「") + "」，每个方面至少一条有来源的发现"},
			})}, calls...)
		}
		return &Turn{Thinking: "先把问题拆成几个方面。", Text: "我先拆解问题。", ToolCalls: calls}
	case s.step == 1 && !wrapping:
		var calls []core.ToolCall
		n := max(1, min(len(members), 3))
		for i, name := range members {
			mid := fmt.Sprintf("m%d", i%n+1)
			calls = append(calls, call(fmt.Sprintf("assign%d", i), "assign_task", map[string]any{
				"member": name, "milestone_id": mid, "task": question,
			}))
		}
		return &Turn{Text: "给每位队员分配一个方面。", ToolCalls: calls}
	case s.lastCall == "assign_task" || (s.lastCall == "wait_for_messages" && inProgress(s.last) > 0):
		return &Turn{Text: "等待队员汇报。", ToolCalls: []core.ToolCall{call(fmt.Sprintf("wait%d", s.step), "wait_for_messages", map[string]any{"timeout_seconds": 120})}}
	case s.lastCall == "wait_for_messages":
		return &Turn{Text: "汇报都到了，查看笔记板。", ToolCalls: []core.ToolCall{call("notes", "note_list", map[string]any{})}}
	case s.lastCall == "note_list":
		notes := parseNotes(s.last)
		byMilestone := map[string][]string{}
		for _, n := range notes {
			if len(n.SourceIDs) > 0 && n.MilestoneID != "" {
				byMilestone[n.MilestoneID] = append(byMilestone[n.MilestoneID], n.Ref)
			}
		}
		var calls []core.ToolCall
		n := max(1, min(len(members), 3))
		for i := 1; i <= n; i++ {
			mid := fmt.Sprintf("m%d", i)
			in := map[string]any{"milestone_id": mid, "status": "done", "evidence_note_ids": byMilestone[mid]}
			if len(byMilestone[mid]) == 0 {
				in["status"], in["comment"] = "blocked", "没有找到带来源的笔记"
				delete(in, "evidence_note_ids")
			}
			calls = append(calls, call(fmt.Sprintf("progress%d", i), "report_progress", in))
		}
		if s.hasTool("sandbox_list_files") {
			calls = append(calls, call("nas", "sandbox_list_files", map[string]any{"path": "/nas"}))
		}
		if len(notes) > 0 && s.hasTool("note_review") {
			calls = append(calls, call("review", "note_review", map[string]any{"note": notes[0].Ref, "status": "verified", "comment": "来源可靠"}))
		}
		s.notesCache = notes
		return &Turn{Text: "更新里程碑进度。", ToolCalls: calls}
	case s.lastCall == "report_progress":
		findings := []map[string]any{}
		for _, n := range s.notesCache {
			findings = append(findings, map[string]any{"text": n.Content, "source_ids": n.SourceIDs})
		}
		return &Turn{Text: "整理并提交报告。", ToolCalls: []core.ToolCall{call("submit", "submit_report", map[string]any{
			"summary":        fmt.Sprintf("（模拟模型）关于「%s」，团队共收集到 %d 条笔记，以下是初步发现。", question, len(findings)),
			"findings":       findings,
			"dissent":        []string{},
			"open_questions": []string{"模拟模型不会真正分析内容，结论仅用于测试流程。"},
			"confidence":     "low",
		})}}
	default:
		return &Turn{Text: "报告已提交。"}
	}
}

type mockNote struct {
	Ref         string   `json:"ref"`
	MilestoneID string   `json:"milestone_id"`
	Content     string   `json:"content"`
	SourceIDs   []string `json:"source_ids"`
}

func parseNotes(results []ToolResult) []mockNote {
	for _, r := range results {
		var out struct {
			Notes []mockNote `json:"notes"`
		}
		if !r.IsError && leadingJSON(r.Content, &out) == nil {
			return out.Notes
		}
	}
	return nil
}

func inProgress(results []ToolResult) int {
	for _, r := range results {
		c := r.Content
		if i := strings.Index(c, "{"); i >= 0 {
			c = c[i:]
		}
		var out struct {
			Pending int `json:"tasks_in_progress"`
		}
		if json.Unmarshal([]byte(c), &out) == nil {
			return out.Pending
		}
	}
	return 0
}

// ---- helpers ----

type fetchedPage struct {
	SourceID string `json:"source_id"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Content  string `json:"content"`
}

func fetched(results []ToolResult) (fetchedPage, bool) {
	for _, r := range results {
		var p fetchedPage
		if !r.IsError && json.Unmarshal([]byte(r.Content), &p) == nil && p.SourceID != "" {
			return p, true
		}
	}
	return fetchedPage{}, false
}

func firstText(results []ToolResult) string {
	for _, r := range results {
		if !r.IsError {
			return r.Content
		}
	}
	return ""
}

func excerpt(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

func (s *mockSession) stream(ctx context.Context, onDelta func(Delta), kind core.DeltaKind, text string) error {
	r := []rune(text)
	for i := 0; i < len(r); i += 4 {
		j := min(i+4, len(r))
		onDelta(Delta{Kind: kind, Text: string(r[i:j])})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.DeltaGap):
		}
	}
	return nil
}

func call(id, name string, input map[string]any) core.ToolCall {
	b, _ := json.Marshal(input)
	return core.ToolCall{ID: id, Name: name, Input: b}
}

func firstURL(results []ToolResult) string {
	for _, r := range results {
		var out struct {
			Results []struct {
				URL string `json:"url"`
			} `json:"results"`
		}
		if !r.IsError && leadingJSON(r.Content, &out) == nil {
			for _, x := range out.Results {
				if x.URL != "" {
					return x.URL
				}
			}
		}
	}
	return ""
}

// leadingJSON decodes the JSON value a tool result starts with; the platform
// may append lines after it (mail, the clock).
func leadingJSON(s string, v any) error {
	return json.NewDecoder(strings.NewReader(s)).Decode(v)
}
