package kb

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
)

func TestTokens(t *testing.T) {
	got := tokens("固态电池 Toyota 2027年量产, EV")
	want := []string{"固态", "态电", "电池", "toyota", "2027", "年量", "量产", "ev"}
	if !slices.Equal(got, want) {
		t.Fatalf("tokens = %q, want %q", got, want)
	}
	if got := tokens("铝"); !slices.Equal(got, []string{"铝"}) {
		t.Fatalf("single CJK char = %q", got)
	}
}

func entry(content, title string, status core.NoteStatus, age time.Duration) core.KBEntry {
	return core.KBEntry{Note: core.Note{Content: content, Status: status, CreatedAt: time.Now().Add(-age)}, MissionTitle: title}
}

func TestSearchRanks(t *testing.T) {
	es := []core.KBEntry{
		entry("丰田计划 2027 年量产全固态电池", "固态电池进展", core.NoteOpen, time.Hour),
		entry("宁德时代发布钠离子电池", "钠电池", core.NoteVerified, time.Hour),
		entry("丰田全固态电池量产推迟到 2028 年", "固态电池进展", core.NoteRejected, 2*time.Hour),
		entry("Unrelated note about weather", "天气", core.NoteOpen, time.Minute),
	}
	hits := Search(es, "丰田 固态电池 量产", 10)
	if len(hits) != 2 {
		t.Fatalf("got %d hits: %+v", len(hits), hits)
	}
	if hits[0].Entry.Note.Status != core.NoteOpen || hits[1].Entry.Note.Status != core.NoteRejected {
		t.Fatalf("a ruled-out note must rank below an open one with the same match: %+v", hits)
	}
	if hits := Search(es, "weather", 10); len(hits) != 1 {
		t.Fatalf("latin word search: %+v", hits)
	}
	if hits := Search(es, "  ", 10); hits != nil {
		t.Fatal("empty query must return nothing")
	}
	if hits := Search(es, "电池", 1); len(hits) != 1 {
		t.Fatal("limit not applied")
	}
}

func TestMatch(t *testing.T) {
	score, ex := Match("锂 价格", "2025 年碳酸锂价格大幅下跌，\n回到每吨 7 万元附近。")
	if score < 0.5 || !strings.Contains(ex, "价格") {
		t.Fatalf("score=%v excerpt=%q", score, ex)
	}
	if s, _ := Match("天气", "碳酸锂"); s != 0 {
		t.Fatal("no match must score 0")
	}
}

// A lesson deep in a summary is found by its own paragraph, the excerpt is
// that paragraph, and words scattered over unrelated lines do not add up.
func TestMatchSpans(t *testing.T) {
	title := "任务收尾：订单模块：并发下单"
	body := "# 任务收尾汇总\n\n任务：订单模块：并发下单\n结束时间：2026-11-08 10:16\n参与：1 个执行体\n\n## 结论\n- 订单模块完成。\n\n" +
		"## 关键发现\n- 并发下单偶发死锁：改成按商品 ID 升序加锁，lock_timeout 设为 800ms。\n"
	score, ex := MatchSpans("死锁 加锁", title, body)
	if score < 0.9 || !strings.Contains(ex, "800ms") {
		t.Fatalf("score=%v excerpt=%q", score, ex)
	}
	scattered := "- 性能指标见附表。\n- 会员数据迁移完成。\n- 优化了打印。"
	if s, _ := MatchSpans("数据 性能 优化", "任务收尾：会员积分上线", scattered); s >= 0.99 {
		t.Fatalf("three words on three unrelated lines should not score as one match: %v", s)
	}
}
