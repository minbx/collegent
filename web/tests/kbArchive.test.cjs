const assert = require("node:assert/strict");
const path = require("node:path");
const test = require("node:test");
const { loadTypescript, loadDeclaration } = require("./load-typescript.cjs");
const source = (name) => path.resolve(__dirname, "../src", name);
const archive = loadTypescript(source("kbArchive.ts"));
const tree = loadTypescript(source("kbTree.ts"));
const toRow = loadDeclaration(source("KBPanel.tsx"), "toRow");
const P = "bbbbbbbb-0000-4000-8000-000000000001";
const A = "aaaaaaaa-0000-4000-8000-000000000001";
const B = "aaaaaaaa-0000-4000-8000-000000000002";
const NEW_A = "aaaaaaaa-0000-4000-8000-000000000003";
const AT = "2026-11-16T15:21:58.997465+00:00";
function row(ref, id = A, name = "甲队", extra = {}) {
  return {
    ref, title: ref, kind: "note", scope: "project", project_id: P,
    status: "archived", token_count: 1, source_count: 0, created_at: AT,
    meta: { archived_from_team_id: id, archived_from_team: name, archived_at: AT },
    ...extra,
  };
}
const teamNodes = (rows, names = tree.emptyNames(), archived = true) =>
  tree.buildKBTree(rows, names, archived).flat.filter((node) => node.level === "team");

test("decode the trigger's archive origin without rewriting current ownership", () => {
  const input = row("a", A.toUpperCase());
  const before = JSON.stringify(input);
  assert.deepEqual(archive.archivedTeamOf(input), { id: A, name: "甲队" });
  assert.equal(JSON.stringify(input), before);
  assert.equal(input.team_id, undefined);
  assert.equal(input.scope, "project");
});

test("missing, malformed or incomplete archive metadata stays unassigned", () => {
  for (const meta of [undefined, null, "bad", [], 42, {}, { archived_from_team_id: "_" },
    { archived_from_team: "甲队" }, { archived_from_team_id: 42 }]) {
    const input = row("a", A, "甲队", { meta });
    assert.equal(archive.archivedTeamOf(input), null);
    assert.equal(tree.teamKeyOf(input), tree.UNASSIGNED);
  }
});

test("active, superseded and currently assigned rows cannot masquerade as deleted teams", () => {
  for (const status of ["active", "superseded", "", undefined]) {
    assert.equal(archive.archivedTeamOf(row("a", A, "甲队", { status })), null);
  }
  const assigned = row("a", A, "旧甲队", { team_id: NEW_A });
  assert.equal(archive.archivedTeamOf(assigned), null);
  assert.equal(tree.teamKeyOf(assigned), NEW_A);
});

test("archive time comes from valid recorded timestamps, never an invented date", () => {
  assert.equal(archive.archiveTimeOf(row("a")), AT);
  assert.equal(archive.archiveTimeOf(row("a", A, "甲队", { archived_at: "2026-11-17T00:00:00Z" })), "2026-11-17T00:00:00Z");
  assert.equal(archive.archiveTimeOf(row("a", A, "甲队", { archived_at: "bad" })), AT);
  for (const meta of [undefined, null, { archived_at: "bad" }, { archived_at: "0" }, { archived_at: 42 }]) {
    assert.equal(archive.archiveTimeOf(row("a", A, "甲队", { meta })), undefined);
  }
  assert.equal(archive.archiveTimeOf(row("a", A, "甲队", { status: "active" })), undefined);
});

test("the real list-row conversion retains archive metadata but not a body", () => {
  const input = row("a", A, "甲队", { scope: "agent", agent_id: "member-1", body: "not list data" });
  const output = toRow(input);
  assert.equal(output.meta, input.meta);
  assert.equal(output.scope, "agent");
  assert.equal(output.agent_id, "member-1");
  assert.equal(output.team_id, undefined);
  assert.equal(output.body, undefined);
});

test("the real detail enrichment retains archive metadata and caches it", async () => {
  let calls = 0;
  const input = row("a");
  const loadStruct = loadDeclaration(source("KBPanel.tsx"), "loadStruct", {
    structCache: new Map(),
    getEntry: async () => { calls += 1; return { entry: input, sources: [] }; },
  });
  assert.equal((await loadStruct("a")).meta, input.meta);
  assert.equal((await loadStruct("a")).meta, input.meta);
  assert.equal(calls, 1);
});

test("two deleted teams remain distinct and selectable by their recorded IDs", () => {
  const rows = [toRow(row("a")), toRow(row("b", B, "乙队"))];
  const nodes = teamNodes(rows);
  assert.equal(nodes.length, 2);
  assert.equal(nodes.find((node) => node.key === A).label, "甲队（已删除）");
  assert.equal(nodes.find((node) => node.key === B).label, "乙队（已删除）");
  assert.equal(nodes.reduce((count, node) => count + node.count, 0), 2);
  assert.deepEqual(rows.filter((r) => tree.matches(r, { p: P, t: A })).map((r) => r.ref), ["a"]);
  assert.deepEqual(rows.filter((r) => tree.matches(r, { p: P, t: B })).map((r) => r.ref), ["b"]);
});

test("recreating a live team with the same name does not absorb the old team's archive", () => {
  const names = tree.emptyNames();
  names.teams.set(NEW_A, "甲队");
  const rows = [row("old"), row("new", A, "甲队", { status: "active", team_id: NEW_A })];
  const nodes = teamNodes(rows, names);
  assert.equal(nodes.length, 2);
  assert.equal(nodes.find((node) => node.key === A).label, "甲队（已删除）");
  assert.equal(nodes.find((node) => node.key === NEW_A).label, "甲队");
  assert.equal(nodes.find((node) => node.key === NEW_A).archivedTeam, undefined);
  assert.deepEqual(rows.filter((r) => tree.matches(r, { t: A })).map((r) => r.ref), ["old"]);
});

test("archive snapshot names do not depend on the current teams API", () => {
  const names = tree.emptyNames();
  names.teams.set(A, "not the saved name");
  assert.equal(teamNodes([row("a")], names)[0].label, "甲队（已删除）");
  assert.equal(teamNodes([row("a", A, "甲队", { meta: undefined })], names)[0].label, "未归属团队");
});

test("known IDs without names use distinguishable ID labels, not guessed names", () => {
  const rows = [row("a", A, undefined), row("b", B, undefined)];
  for (const r of rows) delete r.meta.archived_from_team;
  const nodes = teamNodes(rows);
  assert.equal(nodes.length, 2);
  assert.notEqual(nodes[0].label, nodes[1].label);
  assert.ok(nodes.every((node) => node.label.includes("（已删除）")));
});

test("two deleted generations with the same name remain visibly distinct", () => {
  const nodes = teamNodes([row("a", A, "甲队"), row("b", B, "甲队")]);
  assert.equal(nodes.length, 2);
  assert.notEqual(nodes[0].label, nodes[1].label);
  for (const node of nodes) {
    assert.ok(node.label.startsWith("甲队（已删除）"));
    assert.ok(node.label.includes(node.key));
  }
});

test("archive directory links, breadcrumbs and entries retain the archive view", () => {
  const input = row("a");
  const result = tree.buildKBTree([input], tree.emptyNames(), true);
  for (const node of result.flat) assert.equal(tree.parseHash(node.path).arch, "1");
  const selection = { ...tree.selOf(input), e: input.ref };
  assert.equal(selection.t, A);
  assert.equal(selection.arch, "1");
  assert.equal(tree.parseHash(tree.entryHash(input)).arch, "1");
  for (const crumb of tree.trailFor(result, selection, tree.emptyNames())) {
    if (crumb.href) assert.equal(tree.parseHash(crumb.href).arch, "1");
  }
  for (const node of result.flat) assert.equal(tree.nodeOnPath(node, selection), true);
  assert.equal(tree.nodeOnPath(result.projects[0], { p: "other", arch: "1" }), false);
});

test("active paths do not gain the archive flag", () => {
  const input = row("active", A, "甲队", { status: "active", team_id: NEW_A });
  const result = tree.buildKBTree([input], tree.emptyNames());
  assert.equal(tree.parseHash(tree.entryHash(input)).arch, undefined);
  for (const node of result.flat) assert.equal(tree.parseHash(node.path).arch, undefined);
});

test("existing active/history partition behaviour is unchanged", () => {
  assert.equal(archive.isArchived({ status: "active" }), false);
  assert.equal(archive.isArchived({}), false);
  assert.equal(archive.isArchived({ status: "archived" }), true);
  assert.equal(archive.isArchived({ status: "superseded" }), true);
  assert.equal(archive.isArchived({ archived_at: AT }), true);
});
