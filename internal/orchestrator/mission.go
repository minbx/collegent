package orchestrator

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/tools"
)

// A hub connects the team runs of one multi-team mission. Agents address
// each other by handles assigned per mission (K7, Q3…): no team, role,
// name or model, so a message or a board item is judged on its content.
// People see the real names in the events.

type addr struct{ run, agent string }

type hub struct {
	r       *Runner
	mission core.Mission

	mu       sync.Mutex
	teams    map[string]*teamRun // live team runs by run ID
	order    []string            // run IDs in start order (board numbers)
	handle   map[addr]string
	who      map[string]addr
	label    map[addr]string            // "团队·成员" for people
	readable map[string]map[string]bool // run → runs whose boards it may read (review missions)
	done     map[string]chan struct{}   // closed when the run ends
	results  map[string]core.RunFinishedPayload
	wakes    map[addr]int // times a message woke an idle member
}

const maxMessageWakes = 30

func (r *Runner) hubFor(m core.Mission) *hub {
	if !core.OpenMode(m.Mode) && m.Mode != core.ModeReview {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hubs == nil {
		r.hubs = map[string]*hub{}
	}
	h, ok := r.hubs[m.ID]
	if !ok {
		h = &hub{r: r, mission: m, teams: map[string]*teamRun{}, handle: map[addr]string{}, who: map[string]addr{},
			label: map[addr]string{}, readable: map[string]map[string]bool{}, done: map[string]chan struct{}{}, wakes: map[addr]int{},
			results: map[string]core.RunFinishedPayload{}}
		r.hubs[m.ID] = h
	}
	return h
}

// dropHub forgets a mission's hub once the mission is over.
func (r *Runner) dropHub(missionID string) {
	r.mu.Lock()
	delete(r.hubs, missionID)
	r.mu.Unlock()
}

const handleChars = "ABCDEFGHJKLMNPQRSTUVWXYZ"

// newHandle returns an unused handle such as "K7". Call with h.mu held.
func (h *hub) newHandle() string {
	for {
		b := make([]byte, 2)
		_, _ = rand.Read(b)
		s := fmt.Sprintf("%c%d", handleChars[int(b[0])%len(handleChars)], 2+int(b[1])%8)
		if _, taken := h.who[s]; !taken {
			return s
		}
	}
}

// track registers a run so others can wait for it (any run of the mission,
// also before its agents exist).
func (h *hub) track(runID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.done[runID]; !ok {
		h.done[runID] = make(chan struct{})
		h.order = append(h.order, runID)
	}
}

// join registers a team run's agents.
func (h *hub) join(t *teamRun) {
	h.mu.Lock()
	defer h.mu.Unlock()
	run := t.rs.id
	h.teams[run] = t
	team := t.rs.teamName
	add := func(id, name string) {
		a := addr{run, id}
		hd := h.newHandle()
		h.handle[a], h.who[hd] = hd, a
		h.label[a] = team + "·" + name
	}
	add(t.leader.info.ID, t.leader.info.Name)
	for _, m := range t.members {
		add(m.id, m.name)
	}
}

// leave marks a run as ended: messages to its agents fail from now on.
func (h *hub) leave(runID string, result core.RunFinishedPayload) {
	h.mu.Lock()
	delete(h.teams, runID)
	h.results[runID] = result
	ch, ok := h.done[runID]
	if !ok {
		ch = make(chan struct{})
		h.done[runID] = ch
	}
	h.mu.Unlock()
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func (h *hub) result(runID string) core.RunFinishedPayload {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.results[runID]
}

// wait blocks until the run has ended.
func (h *hub) wait(ctx context.Context, runID string) error {
	h.mu.Lock()
	ch, ok := h.done[runID]
	if !ok {
		ch = make(chan struct{})
		h.done[runID] = ch
	}
	h.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// allow lets run read the boards of others (review missions).
func (h *hub) allow(run string, others ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.readable[run] == nil {
		h.readable[run] = map[string]bool{}
	}
	for _, o := range others {
		h.readable[run][o] = true
	}
}

// boardsFor lists the runs whose boards run may read, in start order.
func (h *hub) boardsFor(run string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, o := range h.order {
		if o == run {
			continue
		}
		if core.OpenMode(h.mission.Mode) || h.readable[run][o] {
			out = append(out, o)
		}
	}
	return out
}

func (h *hub) boardName(run string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return fmt.Sprintf("板%d", slices.Index(h.order, run)+1)
}

// send delivers a message from one agent to the agent behind a handle.
func (h *hub) send(from addr, toHandle, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("text must not be empty")
	}
	toHandle = strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(toHandle, "@")))
	h.mu.Lock()
	to, ok := h.who[toHandle]
	fromHandle := h.handle[from]
	if !ok {
		h.mu.Unlock()
		return "", fmt.Errorf("no participant %q; use mission_directory to see the handles", toHandle)
	}
	if to == from {
		h.mu.Unlock()
		return "", errors.New("that is your own handle")
	}
	t := h.teams[to.run]
	src := h.teams[from.run]
	fromLabel, toLabel := h.label[from], h.label[to]
	h.mu.Unlock()
	if t == nil {
		return "", fmt.Errorf("%s has finished its work and no longer receives messages", toHandle)
	}

	p := core.MessageSentPayload{
		From: from.agent, To: to.agent, Kind: core.MsgMessage, Text: text,
		FromRun: from.run, ToRun: to.run, FromHandle: fromHandle, ToHandle: toHandle, FromLabel: fromLabel, ToLabel: toLabel,
	}
	if src != nil {
		src.rs.emit(from.agent, 0, core.EvMessageSent, p)
	}
	if to.run != from.run {
		// The receiving run's copy belongs to none of its agents: the
		// sender's ID ("leader") names someone else in this run.
		t.rs.emit("", 0, core.EvMessageSent, p)
	}
	msg := inboxMsg{From: fromHandle, FromName: fromHandle, Kind: core.MsgMessage, Text: text}
	if to.agent == t.leader.info.ID {
		select {
		case t.leaderInbox <- msg:
		default:
			return "", fmt.Errorf("%s has too many unread messages; try later", toHandle)
		}
		return "已发送给 " + toHandle, nil
	}
	m := t.memberByID(to.agent)
	if m == nil {
		return "", fmt.Errorf("%s is not available", toHandle)
	}
	m.deliver(msg, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.wakes[to] >= maxMessageWakes {
			return false
		}
		h.wakes[to]++
		return true
	})
	return "已发送给 " + toHandle, nil
}

// ---- tools ----

type directoryInput struct{}

type missionSendInput struct {
	To   string `json:"to" jsonschema:"required,description=Handle of the participant (from mission_directory)"`
	Text string `json:"text" jsonschema:"required"`
}

type boardsInput struct {
	Board string `json:"board,omitempty" jsonschema:"description=Only this board (e.g. 板2)"`
	Kind  string `json:"kind,omitempty" jsonschema:"enum=clue,enum=inference,enum=question"`
}

// missionTools are what an agent of a multi-team mission gets on top of
// its team's tools.
func (h *hub) missionTools(t *teamRun, agentID string) []tools.Tool {
	me := addr{t.rs.id, agentID}
	var ts []tools.Tool
	if core.OpenMode(h.mission.Mode) {
		ts = append(ts,
			tools.NewFunc("mission_directory",
				"List the other participants of this mission (all teams) by handle, with what each is working on. "+
					"Handles say nothing about team, role or model.",
				func(context.Context, tools.Env, directoryInput) (string, error) {
					return h.directory(me), nil
				}),
		)
		if agentID == t.leader.info.ID {
			ts = append(ts, tools.NewFunc("message_participant",
				"Send a message to any participant of the mission by handle (from mission_directory). Replies arrive with wait_for_messages.",
				func(_ context.Context, _ tools.Env, in missionSendInput) (string, error) {
					return h.send(me, in.To, in.Text)
				}))
		}
	}
	ts = append(ts, tools.NewFunc("mission_boards",
		"Read the whiteboards of the other teams in this mission. Boards are numbered (板1, 板2…) and items carry no author; "+
			"weigh them on their content and sources. Refer to an item as 板2:n3.",
		func(ctx context.Context, _ tools.Env, in boardsInput) (string, error) {
			return h.boards(ctx, me.run, in)
		}))
	return ts
}

func (h *hub) directory(me addr) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	type entry struct {
		Handle    string `json:"handle"`
		Status    string `json:"status"`
		WorkingOn string `json:"working_on,omitempty"`
	}
	var out []entry
	for _, run := range h.order {
		t := h.teams[run]
		if t == nil {
			continue
		}
		if a := (addr{run, t.leader.info.ID}); a != me {
			out = append(out, entry{Handle: h.handle[a], Status: "working"})
		}
		for _, m := range t.members {
			a := addr{run, m.id}
			if a == me {
				continue
			}
			busy, cur := m.state()
			st := "idle"
			if busy {
				st = "working"
			}
			out = append(out, entry{Handle: h.handle[a], Status: st, WorkingOn: clipLine(cur, 120)})
		}
	}
	slices.SortFunc(out, func(a, b entry) int { return strings.Compare(a.Handle, b.Handle) })
	return tools.ToJSON(map[string]any{"you": h.handle[me], "participants": out})
}

func (h *hub) boards(ctx context.Context, run string, in boardsInput) (string, error) {
	type board struct {
		Board string           `json:"board"`
		Notes []map[string]any `json:"notes"`
	}
	var out []board
	for _, other := range h.boardsFor(run) {
		name := h.boardName(other)
		if in.Board != "" && in.Board != name {
			continue
		}
		notes, err := h.r.store.ListRunNotes(ctx, other)
		if err != nil {
			return "", err
		}
		refs := map[string]string{}
		for _, n := range notes {
			refs[n.ID] = n.Ref
		}
		srcs, err := h.sourceURLs(ctx, other)
		if err != nil {
			return "", err
		}
		b := board{Board: name, Notes: []map[string]any{}}
		for _, n := range notes {
			if in.Kind != "" && string(n.Kind) != in.Kind {
				continue
			}
			v := map[string]any{"ref": name + ":" + n.Ref, "kind": n.Kind, "content": n.Content, "status": n.Status}
			var urls []string
			for _, id := range n.SourceIDs {
				if u := srcs[id]; u != "" {
					urls = append(urls, u)
				}
			}
			if len(urls) > 0 {
				v["source_urls"] = urls
			}
			if len(n.BasedOn) > 0 {
				var based []string
				for _, id := range n.BasedOn {
					based = append(based, name+":"+refs[id])
				}
				v["based_on"] = based
			}
			if n.ReviewNote != "" {
				v["review_comment"] = n.ReviewNote
			}
			b.Notes = append(b.Notes, v)
		}
		out = append(out, b)
	}
	if len(out) == 0 {
		return tools.ToJSON(map[string]any{"boards": []board{}, "note": "没有可以查看的其他白板"}), nil
	}
	return tools.ToJSON(map[string]any{"boards": out,
		"note": "要引用其他团队的来源，请用 web_fetch 重新读取 source_urls 里的网页，再用你自己拿到的 source_id。"}), nil
}

func (h *hub) sourceURLs(ctx context.Context, run string) (map[string]string, error) {
	srcs, err := h.r.store.ListRunSources(ctx, run)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(srcs))
	for _, s := range srcs {
		out[s.ID] = s.URL
	}
	return out, nil
}

var sourceRef = regexp.MustCompile(`\[source:([^\]\s]+)\]`)

// reportForOthers rewrites a run's report so another team can use it:
// source IDs (meaningless outside the run) become URLs.
func (h *hub) reportForOthers(ctx context.Context, run, text string) string {
	srcs, err := h.sourceURLs(ctx, run)
	if err != nil {
		return text
	}
	return sourceRef.ReplaceAllStringFunc(text, func(m string) string {
		if u := srcs[sourceRef.FindStringSubmatch(m)[1]]; u != "" {
			return "(" + u + ")"
		}
		return m
	})
}

// missionLine is the {{tools}} note about working with other teams.
func missionLine(m core.Mission, leader bool) string {
	switch {
	case core.OpenMode(m.Mode):
		l := "\n- 这个任务有多个团队同时参与"
		if m.Mode == core.ModeSplit {
			l += "，各团队负责整体目标的不同部分。整体目标：" + clipLine(m.Title, 600) + "\n  "
		} else {
			l += "，一起完成同一个任务。"
		}
		l += "参与者只以代号出现（如 K7），看不出团队、角色或模型。mission_directory 列出所有代号和各自在做什么；mission_boards 可以读其他团队的白板（条目不署名，引用写作 板2:n3）。"
		if leader {
			l += "用 message_participant 给任何代号发消息，回复会出现在 wait_for_messages 里。需要别的团队的发现或想避免重复劳动时，直接去问。"
		} else {
			l += "send_message 填 to（代号）就能发给任何参与者，不填则发给你的队长。别人给你发的消息会在你下一步操作时出现；需要回复时用 send_message 回复对方代号。"
		}
		return l
	case m.Mode == core.ModeReview:
		return "\n- mission_boards 可以读与本任务相关的其他团队的白板（条目不署名，引用写作 板2:n3）。"
	}
	return ""
}

// ---- member mail ----

// deliver queues a message for a member. An idle member is woken to deal
// with it (allowWake limits how often); a busy one sees it after its next
// tool call.
func (m *member) deliver(msg inboxMsg, allowWake func() bool) {
	m.mu.Lock()
	m.mail = append(m.mail, msg)
	idle := !m.busy && !m.wakeQueued
	m.mu.Unlock()
	if idle && allowWake() {
		m.wake()
	}
}

func (m *member) wake() {
	m.mu.Lock()
	if m.wakeQueued {
		m.mu.Unlock()
		return
	}
	m.wakeQueued = true
	m.mu.Unlock()
	select {
	case m.inbox <- inboxMsg{Kind: core.MsgMessage}:
	default:
		m.mu.Lock()
		m.wakeQueued = false
		m.mu.Unlock()
	}
}

func (m *member) takeMail() []inboxMsg {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.mail
	m.mail = nil
	return out
}

func (m *member) state() (bool, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.busy, m.current
}

func formatMail(msgs []inboxMsg) string {
	var b strings.Builder
	for _, x := range msgs {
		fmt.Fprintf(&b, "\n【%s 发来的消息】%s", x.FromName, x.Text)
	}
	return b.String()
}

// ---- review missions ----

// ReviewRequest starts a review mission: the target teams research the
// question; when they are done the reviewer teams challenge their reports;
// then each target team answers the challenges and submits a revised
// report, which is the mission's result.
type ReviewRequest struct {
	Mission   *core.Mission
	Prompt    string
	Targets   []core.Team
	Reviewers []core.Team
	UserID    string
	Files     []StartFile // the user's attachments, given to every stage
}

// StartReview starts the target runs and drives the later stages in the
// background. The mission is marked dispatched when the last stage starts
// (or the review stops early), so it finishes only after the responses.
func (r *Runner) StartReview(ctx context.Context, req ReviewRequest) ([]core.Run, error) {
	h := r.hubFor(*req.Mission)
	if h == nil {
		return nil, badRequest("not a review mission")
	}
	var targets []core.Run
	var errs []string
	for i := range req.Targets {
		run, err := r.Start(ctx, StartRequest{Prompt: req.Prompt, Team: &req.Targets[i], UserID: req.UserID, Mission: req.Mission, Stage: core.StageTarget, Files: req.Files})
		if err != nil {
			errs = append(errs, req.Targets[i].Name+": "+err.Error())
			continue
		}
		targets = append(targets, run)
	}
	if len(targets) == 0 {
		r.markDispatched(req.Mission.ID)
		return nil, fmt.Errorf("%w: %s", ErrBadRequest, strings.Join(errs, "; "))
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer r.markDispatched(req.Mission.ID)
		r.driveReview(h, req, targets)
	}()
	return targets, nil
}

func (r *Runner) markDispatched(missionID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if done, err := r.store.MarkMissionDispatched(ctx, missionID); err != nil {
		r.log.Error("mark mission dispatched", "mission", missionID, "err", err)
	} else if done {
		r.dropHub(missionID)
		// Every run ended before dispatch finished: the mission is over, so
		// roll it up to the project knowledge base too (same best-effort hook).
		r.writeMissionEndSummary(ctx, missionID)
	}
}

func (r *Runner) driveReview(h *hub, req ReviewRequest, targets []core.Run) {
	ctx := r.baseCtx
	teamOf := map[string]core.Team{}
	for i, run := range targets {
		teamOf[run.ID] = req.Targets[i]
	}
	waitAll := func(runs []core.Run) bool {
		for _, run := range runs {
			if h.wait(ctx, run.ID) != nil {
				return false
			}
		}
		return true
	}
	if !waitAll(targets) {
		return
	}
	var done []core.Run
	var reports strings.Builder
	for _, run := range targets {
		res := h.result(run.ID)
		if res.Status != core.RunSucceeded || strings.TrimSpace(res.FinalText) == "" {
			continue
		}
		done = append(done, run)
		fmt.Fprintf(&reports, "\n\n=== 报告%d（对应 %s）===\n%s", len(done), h.boardName(run.ID), h.reportForOthers(ctx, run.ID, res.FinalText))
	}
	if len(done) == 0 {
		r.log.Warn("review mission: no target report to review", "mission", req.Mission.ID)
		return
	}
	targetIDs := make([]string, 0, len(done))
	for _, run := range done {
		targetIDs = append(targetIDs, run.ID)
	}

	reviewPrompt := "这是一次核查任务。下面的任务已经由其他团队完成，请你们团队逐条核查他们的结论。\n\n原任务：\n" + req.Prompt +
		"\n\n待核查的报告：" + reports.String() +
		"\n\n要求：\n- 用 mission_boards 查看对方的白板（线索、推断及来源），重新读取关键来源，独立核实；可以自己检索反例和遗漏。\n" +
		"- 找出：没有来源支持或来源不支持的结论、推断跳跃、遗漏的重要信息、过时或错误的数据、相互矛盾之处。\n" +
		"- submit_report 时：summary 写总体评价；findings 每条是一个具体质疑（指出针对哪条结论、问题是什么、你的证据），附你们自己的 source_id；没有问题的结论不用列。\n" +
		"- 只质疑有依据的问题，不要为了挑错而挑错。"
	var reviews []core.Run
	for i := range req.Reviewers {
		run, err := r.Start(ctx, StartRequest{Prompt: reviewPrompt, Team: &req.Reviewers[i], UserID: req.UserID, Mission: req.Mission,
			Stage: core.StageReview, Reads: targetIDs, Files: req.Files})
		if err != nil {
			r.log.Warn("review mission: start reviewer", "team", req.Reviewers[i].Name, "err", err)
			continue
		}
		reviews = append(reviews, run)
	}
	if len(reviews) == 0 || !waitAll(reviews) {
		return
	}
	var challenges strings.Builder
	var reviewIDs []string
	for _, run := range reviews {
		res := h.result(run.ID)
		if res.Status != core.RunSucceeded || strings.TrimSpace(res.FinalText) == "" {
			continue
		}
		reviewIDs = append(reviewIDs, run.ID)
		fmt.Fprintf(&challenges, "\n\n=== 核查意见%d（对应 %s）===\n%s", len(reviewIDs), h.boardName(run.ID), h.reportForOthers(ctx, run.ID, res.FinalText))
	}
	if len(reviewIDs) == 0 {
		r.log.Warn("review mission: no review came back", "mission", req.Mission.ID)
		return
	}

	for _, run := range done {
		team := teamOf[run.ID]
		prompt := "你们团队之前完成了下面这个任务，之后另一个团队对你们的报告做了核查。请逐条回应核查意见，并提交修订后的最终报告。\n\n原任务：\n" + req.Prompt +
			"\n\n你们之前提交的报告（对应 " + h.boardName(run.ID) + "）：\n" + h.reportForOthers(ctx, run.ID, h.result(run.ID).FinalText) +
			"\n\n核查意见：" + challenges.String() +
			"\n\n要求：\n- 用 mission_boards 查看你们之前的白板和核查方的白板；对每条质疑重新核实，必要时补充检索。\n" +
			"- 质疑成立就接受并修正结论；不成立就反驳，并给出证据。\n" +
			"- submit_report 时：summary 和 findings 写修订后的结论（引用你们在这次执行中读取的来源）；dissent 逐条写明对每条质疑的处理：接受还是反驳、理由；open_questions 写仍未解决的问题。"
		if _, err := r.Start(ctx, StartRequest{Prompt: prompt, Team: &team, UserID: req.UserID, Mission: req.Mission,
			Stage: core.StageResponse, Reads: append([]string{run.ID}, reviewIDs...), Files: req.Files}); err != nil {
			r.log.Warn("review mission: start response", "team", team.Name, "err", err)
		}
	}
}
