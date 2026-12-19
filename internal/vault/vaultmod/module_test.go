package vaultmod

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/tools"
	"github.com/minbx/collegent/internal/vault/vaulttest"
)

// run is a run of team t-red in project p1.
type run struct {
	id, team string
	vals     map[any]any
	who      map[string]module.Participant // mission handles; nil: no mission
}

func newRun(team string) *run { return &run{id: "run-1", team: team, vals: map[any]any{}} }

func (r *run) ID() string        { return r.id }
func (r *run) ProjectID() string { return "p1" }
func (r *run) TeamID() string    { return r.team }
func (r *run) Value(k any) any   { return r.vals[k] }
func (r *run) SetValue(k, v any) { r.vals[k] = v }
func (r *run) Participant(_ context.Context, h string) (module.Participant, error) {
	if r.who == nil {
		return module.Participant{}, module.ErrNoMission
	}
	p, ok := r.who[strings.ToUpper(h)]
	if !ok {
		return module.Participant{}, errNoHandle
	}
	return p, nil
}

var errNoHandle = errors.New("no such handle")

func callTool(t *testing.T, ts []tools.Tool, name string, in any) (string, error) {
	t.Helper()
	for _, tl := range ts {
		if tl.Spec().Name == name {
			raw, _ := json.Marshal(in)
			return tl.Call(context.Background(), tools.Env{}, raw)
		}
	}
	t.Fatalf("no tool %s", name)
	return "", nil
}

func names(ts []tools.Tool) string {
	var n []string
	for _, tl := range ts {
		n = append(n, tl.Spec().Name)
	}
	return strings.Join(n, ",")
}

func TestTeamWalletTools(t *testing.T) {
	fv := vaulttest.New()
	m := New(fv, nil)
	ctx := context.Background()
	nowallet := newRun("t-none")
	m.LoadRun(ctx, nowallet)
	if got := m.Tools(ctx, module.Seat{Role: prompts.Leader, AgentID: "leader", Run: nowallet}); got != nil {
		t.Fatal("tools given to a team that had no wallet at start")
	}
	if l := m.PromptLine(module.Seat{Role: prompts.Leader, Run: nowallet}); l != "" {
		t.Fatalf("note for a team without a wallet: %q", l)
	}
	rs := newRun("t-red")
	m.LoadRun(ctx, rs)
	if got := m.Tools(ctx, module.Seat{Role: prompts.Researcher, AgentID: "researcher", Run: rs}); got != nil {
		t.Fatal("a solo researcher has no wallet")
	}
	if got := names(m.Tools(ctx, module.Seat{Role: prompts.Member, AgentID: "member-1", Run: rs})); got != "wallet_info" {
		t.Fatalf("member tools: %s", got)
	}
	lt := m.Tools(ctx, module.Seat{Role: prompts.Leader, AgentID: "leader", Run: rs})
	if got := names(lt); got != "wallet_info,wallet_history,wallet_transfer" {
		t.Fatalf("leader tools: %s", got)
	}
	info, err := callTool(t, lt, "wallet_info", struct{}{})
	if err != nil || !strings.Contains(info, vaulttest.RedAddr) || strings.Contains(info, vaulttest.BlueAddr) || !strings.Contains(info, `"2.5"`) || !strings.Contains(info, "其余资产余额为 0") {
		t.Fatalf("wallet_info: %s %v", info, err)
	}
	// Another team's wallet appears anonymously in the history.
	hist, _ := callTool(t, lt, "wallet_history", map[string]any{})
	if !strings.Contains(hist, "本项目的另一个钱包") || strings.Contains(hist, "蓝队") {
		t.Fatalf("history leaks: %s", hist)
	}
	out, err := callTool(t, lt, "wallet_transfer", map[string]any{"chain": "base", "asset": "USDC", "amount": "1", "to": vaulttest.BlueAddr, "reason": "买数据"})
	if err != nil || !strings.Contains(out, "正在发送") {
		t.Fatalf("transfer: %s %v", out, err)
	}
	req := fv.Transfers[0]
	if req.WalletID != "w-red" || req.RequestedBy != "run:run-1/leader" || req.ByPerson != "" {
		t.Fatalf("request %+v", req)
	}
	out, _ = callTool(t, lt, "wallet_transfer", map[string]any{"chain": "base", "asset": "USDC", "amount": "100", "to": vaulttest.BlueAddr, "reason": "x"})
	if !strings.Contains(out, "需要人工批准") || !strings.Contains(out, "超过单笔上限") {
		t.Fatalf("pending reply: %s", out)
	}
	// A handle needs a multi-team mission.
	if _, err := callTool(t, lt, "wallet_transfer", map[string]any{"chain": "base", "asset": "USDC", "amount": "1", "to": "K7", "reason": "x"}); err == nil || !strings.Contains(err.Error(), "只有多团队任务里才能用代号转账") {
		t.Fatalf("handle accepted outside a mission: %v", err)
	}
	// In one, it pays the team's active wallet.
	rs.who = map[string]module.Participant{"K7": {ProjectID: "p1", TeamID: "t-blue"}}
	if _, err := callTool(t, lt, "wallet_transfer", map[string]any{"chain": "base", "asset": "USDC", "amount": "1", "to": "k7", "reason": "x"}); err != nil || fv.Transfers[len(fv.Transfers)-1].To != vaulttest.BlueAddr {
		t.Fatalf("handle K7: %v %+v", err, fv.Transfers)
	}
	if l := m.PromptLine(module.Seat{Role: prompts.Member, Run: rs}); !strings.Contains(l, "向队长") || strings.Contains(l, "wallet_transfer 申请") {
		t.Fatalf("member note: %s", l)
	}
}

// gate approves everything and remembers what it was asked.
type gate struct {
	asked []module.Action
	done  []string
}

func (g *gate) Pass(_ context.Context, a module.Action) (module.Approval, error) {
	g.asked = append(g.asked, a)
	return module.Approval{ID: "ap-1", By: "admin"}, nil
}
func (g *gate) Done(a module.Approval, failure string) { g.done = append(g.done, a.ID+":"+failure) }
func (g *gate) FindTeam(_ context.Context, ref string) (core.Team, error) {
	return core.Team{ID: "t-" + ref, Name: ref}, nil
}

func TestCommanderWalletTools(t *testing.T) {
	fv := vaulttest.New()
	m := New(fv, nil)
	g := &gate{}
	ts := m.Tools(context.Background(), module.Seat{Role: prompts.Commander, AgentID: "commander", Run: &run{id: "conv-1"}, Gate: g})
	out, err := callTool(t, ts, "wallet_transfer", map[string]any{"wallet": "红队金库", "chain": "base", "asset": "USDC", "amount": "2", "to": "蓝队", "reason": "拨款"})
	if err != nil || !strings.Contains(out, "正在发送") {
		t.Fatalf("%s %v", out, err)
	}
	if req := fv.Transfers[0]; req.To != vaulttest.BlueAddr || req.RequestedBy != "conversation:conv-1" {
		t.Fatalf("request %+v", req)
	}
	// Freezing needs no approval; unfreezing always asks.
	if out, err := callTool(t, ts, "freeze_wallet", map[string]any{"wallet": "蓝队金库", "frozen": true}); err != nil || !strings.Contains(out, "已冻结") {
		t.Fatalf("freeze: %s %v", out, err)
	}
	if fv.Updates[0].Status != core.WalletFrozen || len(g.asked) != 0 {
		t.Fatalf("not frozen, or asked: %+v %+v", fv.Updates[0], g.asked)
	}
	if _, err := callTool(t, ts, "freeze_wallet", map[string]any{"wallet": "蓝队金库", "frozen": false}); err != nil || len(g.asked) != 1 || !g.asked[0].Always {
		t.Fatalf("unfreeze: %v %+v", err, g.asked)
	}
	// Creating for a team: the gate finds the team and approves.
	if out, err := callTool(t, ts, "create_wallet", map[string]any{"name": "新钱包", "team": "绿队", "requested_by_user": true}); err != nil || !strings.Contains(out, "新钱包") {
		t.Fatalf("create: %s %v", out, err)
	}
	if a := g.asked[1]; a.Name != "create_wallet" || !a.Explicit || a.Title != "创建钱包「新钱包」，交给团队「绿队」" || fv.Wallets[2].TeamID != "t-绿队" {
		t.Fatalf("create asked %+v, made %+v", a, fv.Wallets[2])
	}
	if strings.Join(g.done, ",") != ":,ap-1:,ap-1:" {
		t.Fatalf("done: %v", g.done)
	}
}

// httpKit is module.HTTP with every request made by an admin whose password is "pw".
type httpKit struct{}

func (httpKit) wrap(f module.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f(w, r, auth.User{ID: "u1", Username: "admin", Role: auth.RoleAdmin})
	}
}
func (k httpKit) Viewer(f module.Handler) http.HandlerFunc   { return k.wrap(f) }
func (k httpKit) Operator(f module.Handler) http.HandlerFunc { return k.wrap(f) }
func (k httpKit) Admin(f module.Handler) http.HandlerFunc    { return k.wrap(f) }
func (httpKit) Internal(w http.ResponseWriter, err error) {
	module.WriteErr(w, http.StatusInternalServerError, err.Error())
}
func (httpKit) ProjectFilter(http.ResponseWriter, *http.Request) (string, bool) { return "p1", true }
func (httpKit) ProjectFor(_ http.ResponseWriter, _ *http.Request, id string) (string, bool) {
	return id, true
}
func (httpKit) ConfirmPassword(_ context.Context, _ auth.User, pw string) (bool, error) {
	return pw == "pw", nil
}

func TestRoutes(t *testing.T) {
	fv := vaulttest.New()
	mux := http.NewServeMux()
	New(fv, nil).Routes(mux, httpKit{})
	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	if w := do("GET", "/api/vault/wallets", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "红队金库") {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	if w := do("GET", "/api/vault/wallets/nope", ""); w.Code != 404 {
		t.Fatalf("missing wallet: %d", w.Code)
	}
	if w := do("POST", "/api/vault/wallets/w-red/export", `{"password":"x"}`); w.Code != 403 {
		t.Fatalf("export with a wrong password: %d", w.Code)
	}
	if w := do("POST", "/api/vault/wallets/w-red/export", `{"password":"pw"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "0xkey") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("export: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/vault/wallets/w-red/transfer", `{"chain":"base","asset":"USDC","amount":"1","to":"x","reason":"r"}`); w.Code != 200 || fv.Transfers[0].RequestedBy != "user:u1" || fv.Transfers[0].ByPerson != "admin" {
		t.Fatalf("transfer: %d %+v", w.Code, fv.Transfers)
	}
	if w := do("POST", "/api/vault/txs/t1/reject", `{"note":"no"}`); w.Code != 200 || !strings.Contains(w.Body.String(), core.TxRejected) {
		t.Fatalf("reject: %d %s", w.Code, w.Body)
	}
}

func TestTraitsCoverTheTools(t *testing.T) {
	fv := vaulttest.New()
	m := New(fv, nil)
	ctx := context.Background()
	rs := newRun("t-red")
	m.LoadRun(ctx, rs)
	all := m.Tools(ctx, module.Seat{Role: prompts.Leader, AgentID: "leader", Run: rs})
	all = append(all, m.Tools(ctx, module.Seat{Role: prompts.Commander, Run: &run{}, Gate: &gate{}})...)
	traits := map[string]bool{}
	for _, tr := range m.ToolTraits() {
		traits[tr.Name] = true
		if tr.Catalog == "" {
			t.Errorf("%s has no catalog line", tr.Name)
		}
	}
	given := map[string]bool{}
	for _, tl := range all {
		given[tl.Spec().Name] = true
		if !traits[tl.Spec().Name] {
			t.Errorf("%s has no traits", tl.Spec().Name)
		}
	}
	for n := range traits {
		if !given[n] {
			t.Errorf("traits for a tool nobody gets: %s", n)
		}
	}
}
