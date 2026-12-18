const assert = require("node:assert/strict");
const path = require("node:path");
const test = require("node:test");
const { loadTypescript } = require("./load-typescript.cjs");
const { applyEvent, emptyTrace } = loadTypescript(path.resolve(__dirname, "../src/trace.ts"));

let id = 0;
const ev = (type, payload, agent = "member-1", ts = "2026-12-07T13:00:00Z") => ({ id: ++id, type, agent_id: agent, ts, payload });

// Run 01a250a5…ad4e: after a restart the agents' turns started at 1 again and
// the page merged them into the old rows, showing nothing after 22:31.
test("turns after a resume that start again at 1 get rows of their own", () => {
  const evs = [
    ev("llm.requested", { turn: 1 }),
    ev("llm.completed", { turn: 1, text: "", tool_calls: [{ id: "a", name: "sandbox_run", input: {} }] }),
    ev("tool.called", { call_id: "a", name: "sandbox_run", input: { command: "ls" } }),
    ev("tool.result", { call_id: "a", name: "sandbox_run", content: "x" }),
    ev("run.finished", { status: "failed" }, ""),
    ev("run.resumed", {}, ""),
    ev("llm.requested", { turn: 1 }, "member-1", "2026-12-07T13:32:00Z"),
    ev("llm.completed", { turn: 1, text: "", tool_calls: [{ id: "b", name: "sandbox_run", input: {} }] }, "member-1", "2026-12-07T13:32:05Z"),
    ev("tool.called", { call_id: "b", name: "sandbox_run", input: { command: "id" } }, "member-1", "2026-12-07T13:32:05Z"),
  ];
  const s = evs.reduce(applyEvent, emptyTrace);
  const turns = s.items.filter((it) => it.kind === "turn").map((it) => s.turns[it.key]);
  assert.equal(turns.length, 2);
  assert.deepEqual(turns.map((t) => t.tools.map((x) => x.callId)), [["a"], ["b"]]);
  assert.equal(turns[1].startedAt, Date.parse("2026-12-07T13:32:00Z"));
});

test("an ordinary turn keeps one row from request to completion", () => {
  const s = [
    ev("llm.requested", { turn: 3 }, "leader"),
    ev("llm.completed", { turn: 3, text: "ok", tool_calls: [] }, "leader"),
  ].reduce(applyEvent, emptyTrace);
  assert.equal(s.items.filter((it) => it.kind === "turn").length, 1);
  assert.equal(s.turns["leader:3"].text, "ok");
});
