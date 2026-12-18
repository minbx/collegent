// 沙盘: the project as a building. A floor per team with a desk per member,
// the Commander on the top floor, the knowledge base in the rooftop plant
// room. State is shown by light, colour and posture; messages between floors
// ride the lifts. Live by default, or a finished mission replayed.
import { useCallback, useEffect, useMemo, useRef, useState, lazy, Suspense, type ReactNode } from "react";
import { getReplay, listMissions, listRuns, listTeams, listWalletTxs } from "./api";
import type * as api from "./gen/api";
import type * as auth from "./gen/auth";
import type * as core from "./gen/core";
import { can, missionModeLabel, noteKindLabel, noteStatusLabel, taskLabel } from "./format";
import { useProject } from "./project";
import { StatusIcon, statusLabel } from "./StatusIcon";
import { buildTimeline, fmtClock, milestonesAt, notesAt, statusAt, tokensAt, type AgentStatus, type Alert, type Timeline } from "./timeline";
import { Crumbs, Icon, useDismiss } from "./ui";
import { finePointer, type BFloor, type BMove, type BTrip } from "./Building3D";
import { MOVE_C, ST_COLOR, hex } from "./building/colors";
// 大楼带整个 three.js，打开沙盘时才下载。
const Building3D = lazy(() => import("./Building3D"));
import { KBPanel } from "./KBPanel";
import { useRunTrace } from "./useRunTrace";
import { tr } from "./i18n";

// ---------------------------------------------------------------- layout
// The model is laid out once per scope: a room per team with a desk per
// seat (leader, member-1…), whatever runs the team did. At each moment every
// room is bound to the run the team was doing then (bind), so in a replay
// one team's runs play one after another in the same room.
interface Seat {
  key: string; // roomKey:agentID (solo: solo:<slot>)
  name: string;
  role: string;
  model: string;
  at: [number, number];
  z: number;
  agentID: string;
  runs?: string[]; // a solo desk's runs, in order
  runID?: string; // bound: the run behind this desk now
}
interface Room {
  key: string;
  name: string;
  x0: number;
  y0: number;
  w: number;
  d: number;
  seats: Seat[];
  runs: string[]; // this team's runs, in order
  runID?: string; // bound: the run in this room now
  teamID?: string;
  solo?: boolean;
}
interface Layout {
  plateW: number;
  plateD: number;
  hq: { x0: number; y0: number; x1: number; y1: number; h: number };
  lib: { x0: number; y0: number; x1: number; y1: number; h: number };
  rooms: Room[];
  commander: Seat;
  roads: [number, number, number, number][];
  trees: [number, number][];
  roomOfRun: Record<string, string>; // run → room key
  soloSeatOfRun: Record<string, string>; // solo run → seat key
}

const ROOM_D = 8, FLOOR = 0.3;
const memberNo = (id: string) => Number(id.replace(/\D+/g, "")) || 0;
const runStart = (r: core.Run, tls: Record<string, Timeline>) => tls[r.id]?.start || Date.parse(r.created_at);

function buildLayout(teams: core.Team[], scopeRuns: core.Run[], tls: Record<string, Timeline>): Layout {
  const ordered = [...scopeRuns].sort((a, b) => runStart(a, tls) - runStart(b, tls));
  const teamList: { id: string; name: string; config?: core.TeamConfig }[] = teams.map((t) => ({ id: t.id, name: t.name, config: t.config }));
  // Teams that are gone keep their room under the name they had; a team
  // deleted and made again under the same name is the same room.
  const roomKeyOf = new Map<string, string>(); // run → room key
  for (const r of ordered) {
    if (r.kind !== "team") continue;
    const name = r.team_name || tr("团队");
    let t = teamList.find((x) => x.id === r.team_id) ?? teamList.find((x) => x.name === name);
    if (!t) {
      t = { id: r.team_id || r.id, name, config: r.team ?? undefined };
      teamList.push(t);
    }
    roomKeyOf.set(r.id, t.id);
  }

  type Proto = { key: string; name: string; seats: Omit<Seat, "at" | "z">[]; runs: string[]; teamID?: string; solo?: boolean };
  const protos: Proto[] = [];
  const roomOfRun: Record<string, string> = {};
  const soloSeatOfRun: Record<string, string> = {};
  for (const t of teamList) {
    const runs = ordered.filter((r) => roomKeyOf.get(r.id) === t.id);
    // every seat the team had in any of these runs, or now
    const seats = new Map<string, Omit<Seat, "at" | "z">>();
    const add = (id: string, name: string, role: string, model: string) => {
      const k = `${t.id}:${id}`;
      seats.set(id, { key: k, name, role, model, agentID: id });
    };
    const fromConfig = (cfg?: core.TeamConfig) => {
      if (!cfg) return;
      add("leader", cfg.leader.name || tr("队长"), "leader", cfg.leader.model);
      cfg.members.forEach((m, i) => add(`member-${i + 1}`, m.name || tr("队员 {p}", { p: i + 1 }), "member", m.model));
    };
    fromConfig(t.config);
    for (const r of runs) {
      roomOfRun[r.id] = t.id;
      fromConfig(r.team ?? undefined);
      for (const a of tls[r.id]?.agents ?? []) add(a.id, a.name, a.role, a.model);
    }
    const list = [...seats.values()].sort((a, b) => (a.role === "leader" ? -1 : b.role === "leader" ? 1 : memberNo(a.agentID) - memberNo(b.agentID)));
    protos.push({ key: t.id, name: t.name, seats: list, runs: runs.map((r) => r.id), teamID: t.id });
  }
  // Single agents share one room; runs that overlap get separate desks.
  const solos = ordered.filter((r) => r.kind !== "team");
  if (solos.length) {
    const slotEnd: number[] = [], slotRuns: string[][] = [];
    for (const r of solos) {
      const s0 = runStart(r, tls), e0 = tls[r.id]?.end || s0;
      let i = slotEnd.findIndex((e) => e <= s0);
      if (i < 0 && slotEnd.length < 6) i = slotEnd.length;
      if (i < 0) i = slotEnd.indexOf(Math.min(...slotEnd));
      slotEnd[i] = Math.max(slotEnd[i] ?? 0, e0);
      (slotRuns[i] ??= []).push(r.id);
      soloSeatOfRun[r.id] = `solo:${i}`;
    }
    protos.push({
      key: "solo",
      name: tr("单智能体"),
      solo: true,
      runs: solos.map((r) => r.id),
      seats: slotRuns.map((runs, i) => ({ key: `solo:${i}`, name: tr("单智能体 {p}", { p: i + 1 }), role: "solo", model: "", agentID: "researcher", runs })),
    });
  }

  // rows of rooms under the Commander's office
  const MAX_ROW = 40, GAP = 3;
  const rooms: Room[] = [];
  let x = 0, y = 13.5, rowW = 0;
  for (const p of protos) {
    const n = p.seats.length;
    const w = p.solo ? Math.max(8, 2.2 + n * 3.1) : Math.max(10, 6.4 + Math.max(0, n - 1) * 3.1);
    if (x > 0 && x + w > MAX_ROW) {
      x = 0;
      y += ROOM_D + 4.5;
    }
    const room: Room = { key: p.key, name: p.name, x0: x, y0: y, w, d: ROOM_D, seats: [], runs: p.runs, teamID: p.teamID, solo: p.solo };
    const members = p.seats.filter((q) => q.role !== "leader");
    room.seats = p.seats.map((s, i) => {
      let at: [number, number];
      if (p.solo) at = [x + 1.8 + i * 3.1, y + 3.4];
      else if (s.role === "leader") at = [x + 2.6, y + 5.6];
      else {
        const k = members.indexOf(s);
        at = [x + 4.9 + k * 3.1, y + (k % 2 ? 4.7 : 2.4)];
      }
      return { ...s, at, z: FLOOR };
    });
    rooms.push(room);
    x += w + GAP;
    rowW = Math.max(rowW, x - GAP);
  }
  const plateW = Math.max(30, rowW + 1);
  const plateD = (rooms.length ? Math.max(...rooms.map((r) => r.y0 + r.d)) : 14) + 3;
  const hq = { x0: 1.5, y0: 1.5, x1: 9.5, y1: 8.5, h: 1.6 };
  const lib = { x0: plateW - 9, y0: 1.2, x1: plateW - 2, y1: 8.2, h: 3.4 };
  const commander: Seat = { key: "commander", name: tr("主智能体"), role: "commander", model: "", at: [5.6, 6.0], z: hq.h + FLOOR, agentID: "commander" };
  const roads: [number, number, number, number][] = [[-0.5, 10.6, plateW + 0.5, 12.4], [12.2, -0.5, 13.8, 10.6]];
  for (const r of rooms) if (r.y0 > 14) roads.push([-0.5, r.y0 - 3.2, plateW + 0.5, r.y0 - 1.6]);
  const trees: [number, number][] = [[-0.3, 9.4], [15.5, 3], [plateW - 12, 6.5], [plateW + 0.2, 10], [-0.3, plateD - 1], [plateW + 0.2, plateD - 1]];
  return { plateW, plateD, hq, lib, rooms, commander, roads: dedupeRoads(roads), trees, roomOfRun, soloSeatOfRun };
}
const dedupeRoads = (rs: [number, number, number, number][]) => rs.filter((r, i) => rs.findIndex((q) => q.join() === r.join()) === i);

/** The latest of these runs that had started by t. */
function runAt(runs: string[], tls: Record<string, Timeline>, t: number): string | undefined {
  let best: string | undefined;
  for (const id of runs) {
    const st = tls[id]?.start;
    if (st && st <= t) best = id;
  }
  return best;
}

/** The layout with every room and desk bound to the run behind it at time t. */
function bind(base: Layout, tls: Record<string, Timeline>, t: number): Layout {
  return {
    ...base,
    rooms: base.rooms.map((room) => {
      const rid = room.solo ? undefined : runAt(room.runs, tls, t);
      return {
        ...room,
        runID: rid,
        seats: room.seats.map((s) => {
          const sr = room.solo ? runAt(s.runs ?? [], tls, t) : rid;
          const a = sr ? tls[sr]?.agents.find((x) => x.id === s.agentID) : undefined;
          return { ...s, runID: sr, name: a?.name || s.name, model: a?.model || s.model };
        }),
      };
    }),
  };
}

/** Where an agent of a run sits. */
function seatKeyOf(base: Layout, run: string, agent: string): string | undefined {
  if (base.soloSeatOfRun[run]) return base.soloSeatOfRun[run];
  const room = base.roomOfRun[run];
  return room ? `${room}:${agent}` : undefined;
}

// ---------------------------------------------------------------- process time
// A replay counts only the time something was going on: the gaps between
// runs are cut out, so one mission follows the previous one directly.
interface Spans {
  segs: { t0: number; t1: number; at: number }[]; // real interval and where it starts in process time
  total: number;
}
function processSpans(intervals: [number, number][]): Spans {
  const sorted = intervals.filter(([a, b]) => a && b >= a).sort((a, b) => a[0] - b[0]);
  const merged: [number, number][] = [];
  for (const [a, b] of sorted) {
    const last = merged[merged.length - 1];
    if (last && a <= last[1]) last[1] = Math.max(last[1], b);
    else merged.push([a, b]);
  }
  let at = 0;
  const segs = merged.map(([t0, t1]) => {
    const s = { t0, t1, at };
    at += t1 - t0;
    return s;
  });
  return { segs, total: Math.max(1000, at) };
}
const toProc = (sp: Spans, t: number) => {
  for (const s of sp.segs) {
    if (t < s.t0) return s.at;
    if (t <= s.t1) return s.at + (t - s.t0);
  }
  return sp.total;
};
const fromProc = (sp: Spans, p: number) => {
  for (const s of sp.segs) if (p <= s.at + (s.t1 - s.t0)) return s.t0 + Math.max(0, p - s.at);
  const last = sp.segs[sp.segs.length - 1];
  return last ? last.t1 : Date.now();
};

// ---------------------------------------------------------------- feeds
function RunFeed({ id, onEvents }: { id: string; onEvents: (id: string, evs: core.Event[]) => void }) {
  const { events } = useRunTrace(id);
  useEffect(() => onEvents(id, events), [id, events, onEvents]);
  return null;
}

// ---------------------------------------------------------------- page
// 选中的三种东西：一个人、一个团队房间、或知识库那栋楼本身。
type Sel = { seat: string } | { room: string } | { kb: true } | null;
interface Flight {
  key: string;
  t: number;
  from: string; // seat key, "commander" or "kb"
  to: string;
  kind: string;
}
/** A walk to the reading corner and back takes this long on screen. */
const TRIP_MS = 26_000;
const READ_TOOLS = new Set(["kb_search", "kb_read", "skill_read"]);
/** A finished run's people show as done for this long after its end, then idle. */
const DONE_FOR = 60_000;

export function DioramaPage({ user }: { user: auth.User }) {
  const { current: project } = useProject();
  const [teams, setTeams] = useState<core.Team[]>([]);
  const [runs, setRuns] = useState<core.Run[]>([]);
  const [missions, setMissions] = useState<api.MissionSummary[]>([]);
  // 哪个项目的团队和任务已经拿到了。拿到之前不建楼：原来先按「没有团队」建一栋两层的楼，
  // 数据一到再重建成高楼，镜头跟着跳；切换项目时也先显示旧项目的楼
  const [loadedFor, setLoadedFor] = useState<string | null>(null);
  const loaded = loadedFor === project;
  const want = useRef(project);
  want.current = project;
  const [scope, setScope] = useState<string>("live"); // "live" | "all" | mission ID
  const [liveEvents, setLiveEvents] = useState<Record<string, core.Event[]>>({});
  const [replay, setReplay] = useState<api.ReplayData | null>(null);
  const [replayError, setReplayError] = useState("");
  const [pendingWallets, setPendingWallets] = useState<Set<string>>(new Set());

  const reload = useCallback(() => {
    Promise.all([listTeams(project), listRuns(project), listMissions(project)])
      .then(([t, r, m]) => {
        if (want.current !== project) return; // 已经切到别的项目了
        setTeams(t);
        setRuns(r);
        setMissions(m);
        setLoadedFor(project);
      })
      .catch(() => want.current === project && setLoadedFor(project));
    if (can(user, "admin")) {
      listWalletTxs({ project, status: "pending_approval" })
        .then((txs) => setPendingWallets(new Set(txs.map((x) => x.wallet_id))))
        .catch(() => undefined);
    }
  }, [project, user]);
  useEffect(() => {
    reload();
    const t = window.setInterval(reload, 15000);
    return () => window.clearInterval(t);
  }, [reload]);

  // The map opens live; a replay is chosen by hand. Switching projects goes back to live.
  const running = runs.filter((r) => r.status === "running");
  useEffect(() => setScope("live"), [project]);
  const live = scope === "live";

  // A replay loads its runs' events at once, slimmed for the timeline.
  useEffect(() => {
    setReplay(null);
    setReplayError("");
    if (live) return;
    let off = false;
    getReplay(scope === "all" ? { project } : { mission: scope })
      .then((d) => !off && setReplay(d))
      .catch((e: Error) => !off && setReplayError(e.message));
    return () => {
      off = true;
    };
  }, [scope, project, live]);

  const [wallMinute, setWallMinute] = useState(Date.now());
  useEffect(() => {
    const t = window.setInterval(() => setWallMinute(Date.now()), 60_000);
    return () => window.clearInterval(t);
  }, []);
  const scopeRuns = useMemo(() => {
    // live: what is running, and what finished in the last ten minutes
    if (live) return runs.filter((r) => r.status === "running" || (r.finished_at && wallMinute - Date.parse(r.finished_at) < 600_000));
    return replay?.runs ?? [];
  }, [live, runs, wallMinute, replay]);

  const onEvents = useCallback((id: string, evs: core.Event[]) => setLiveEvents((m) => (m[id] === evs ? m : { ...m, [id]: evs })), []);
  useEffect(() => setLiveEvents({}), [scope]);
  const replayEvents = useMemo(() => {
    const m: Record<string, core.Event[]> = {};
    for (const e of replay?.events ?? []) (m[e.run_id ?? ""] ??= []).push(e);
    return m;
  }, [replay]);
  const events = live ? liveEvents : replayEvents;

  // clock
  const [wall, setWall] = useState(Date.now());
  useEffect(() => {
    const t = window.setInterval(() => setWall(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, []);
  // Finished runs do not depend on the clock; only live ones are rebuilt each second.
  const liveWall = live ? wall : 0;
  const tls = useMemo(() => {
    const out: Record<string, Timeline> = {};
    for (const r of scopeRuns) out[r.id] = buildTimeline(events[r.id] ?? [], r.id, liveWall || Date.now());
    return out;
  }, [scopeRuns, events, liveWall]);

  // Replay time: the stretches when runs were going on, gaps cut out.
  const spans = useMemo(() => processSpans(live ? [] : scopeRuns.map((r) => [tls[r.id]?.start || 0, tls[r.id]?.end || 0] as [number, number])), [live, scopeRuns, tls]);
  const end = spans.total;

  const [t, setT] = useState(0);
  const [following, setFollowing] = useState(true);
  const [playing, setPlaying] = useState(false);
  const [speed, setSpeed] = useState(10);
  useEffect(() => {
    setFollowing(true);
    setPlaying(false);
  }, [scope]);
  const now = following ? end : Math.min(t, end); // process time

  // Playback keeps its own clock: each frame adds the real time that passed
  // times the speed, so ×10 is ten seconds of the task per second, however
  // slowly the page happens to render.
  const clock = useRef(0);
  const endRef = useRef(end);
  endRef.current = end;
  const seek = (v: number) => {
    clock.current = v;
    setT(v);
  };
  useEffect(() => {
    if (!playing) return;
    let last = performance.now(), raf = 0;
    const step = (ts: number) => {
      const dt = Math.min(1000, ts - last);
      last = ts;
      clock.current = Math.min(endRef.current, clock.current + dt * speed);
      setT(clock.current);
      if (clock.current >= endRef.current) {
        setPlaying(false);
        return;
      }
      raf = requestAnimationFrame(step);
    };
    raf = requestAnimationFrame(step);
    return () => cancelAnimationFrame(raf);
  }, [playing, speed]);
  // live: a smooth clock for flying envelopes
  const [, setTick] = useState(0);
  useEffect(() => {
    if (!live || !scopeRuns.length) return;
    let raf = 0;
    const loop = () => {
      setTick((x) => x + 1);
      raf = requestAnimationFrame(loop);
    };
    raf = requestAnimationFrame(loop);
    return () => cancelAnimationFrame(raf);
  }, [live, scopeRuns.length]);
  const tNow = live ? Date.now() : fromProc(spans, now); // real time shown
  // People and rooms change at most five times a second of playback; only
  // the envelopes move every frame. Live, once a second is plenty.
  const step = live ? 1000 : 200 * speed;
  const tState = live ? Math.floor(tNow / step) * step : fromProc(spans, Math.floor(now / step) * step);
  const start = live ? Math.min(...scopeRuns.map((r) => tls[r.id]?.start || Date.now()), Date.now()) : spans.segs[0]?.t0 ?? 0;

  const base = useMemo(() => buildLayout(teams, scopeRuns, tls), [teams, scopeRuns, tls]);
  const layout = useMemo(() => bind(base, tls, tState), [base, tls, tState]);
  const roomOfRun = useMemo(() => {
    const m = new Map<string, Room>();
    for (const r of layout.rooms) for (const id of r.runs) m.set(id, r);
    return m;
  }, [layout]);
  const missionOf = useMemo(() => {
    const m = new Map<string, core.Mission>();
    for (const x of replay?.missions ?? []) m.set(x.id, x);
    for (const x of missions) if (!m.has(x.mission.id)) m.set(x.mission.id, x.mission);
    return m;
  }, [replay, missions]);

  // When each mission ended: its whiteboards go to the knowledge base then.
  const missionEnds = useMemo(() => {
    const m = new Map<string, number>();
    if (live) return m;
    for (const r of scopeRuns) {
      const ms = r.mission_id ? missionOf.get(r.mission_id) : undefined;
      if (!ms?.finished_at || !tls[r.id]?.end) continue;
      m.set(ms.id, Math.max(m.get(ms.id) ?? 0, tls[r.id].end));
    }
    return m;
  }, [live, scopeRuns, missionOf, tls]);

  // The mission on stage now (the latest one with a run going on).
  const curMission = useMemo(() => {
    let best: core.Run | undefined;
    for (const r of scopeRuns) {
      const tl = tls[r.id];
      if (tl?.start && tl.start <= tState && (!tl.finished || tState <= tl.end + DONE_FOR)) if (!best || tl.start > (tls[best.id]?.start ?? 0)) best = r;
    }
    return best?.mission_id ? missionOf.get(best.mission_id) : undefined;
  }, [scopeRuns, tls, tState, missionOf]);

  // state of every person at tNow
  const states = useMemo(() => {
    const m = new Map<string, { st: AgentStatus; text: string; since: number; tool?: boolean }>();
    for (const room of layout.rooms)
      for (const s of room.seats) {
        const tl = s.runID ? tls[s.runID] : undefined;
        if (!tl?.start) {
          m.set(s.key, room.solo ? { st: "off", text: tr("未开始"), since: 0 } : { st: "idle", text: tr("空闲，没有任务"), since: 0 });
        } else if (!tl.agents.some((a) => a.id === s.agentID)) {
          m.set(s.key, { st: "off", text: tr("这次任务没有这个座位"), since: 0 });
        } else if (tl.finished && tState > tl.end) {
          m.set(s.key, tState - tl.end < DONE_FOR ? { st: "done", text: tr("已交付"), since: tl.end } : { st: "idle", text: tr("空闲"), since: tl.end });
        } else {
          m.set(s.key, statusAt(tl, s.agentID, tState));
        }
      }
    // the Commander: dispatching, waiting for teams, or done
    const active = scopeRuns.filter((r) => {
      const tl = tls[r.id];
      return tl?.start && tl.start <= tState && (!tl.finished || tState < tl.end);
    });
    const justSent = scopeRuns.some((r) => tls[r.id]?.start && tState >= tls[r.id].start - 6000 && tState < tls[r.id].start + 2000);
    const allDone = !live && scopeRuns.length > 0 && scopeRuns.every((r) => tls[r.id]?.finished && tState >= tls[r.id].end);
    let cmd: { st: AgentStatus; text: string; since: number };
    if (justSent) cmd = { st: "work", text: tr("派发任务"), since: tState };
    else if (active.length) cmd = { st: "wait", text: tr("等 {length} 个团队交报告", { length: active.length }), since: Math.min(...active.map((r) => tls[r.id].start)) };
    else if (allDone) cmd = { st: "done", text: tr("全部完成"), since: tState };
    else cmd = { st: "idle", text: live && !scopeRuns.length ? tr("现在没有在跑的任务") : tr("空闲"), since: 0 };
    m.set("commander", cmd);
    return m;
  }, [layout, tls, tState, scopeRuns, live]);

  // envelopes in the air
  const flights = useMemo(() => {
    const out: Flight[] = [];
    const seatOf = (run: string, agent: string) => {
      const k = seatKeyOf(base, run, agent);
      return k ? base.rooms.flatMap((x) => x.seats).find((s) => s.key === k) : undefined;
    };
    const cmd = "commander";
    const seen = new Set<string>();
    for (const r of scopeRuns) {
      const tl = tls[r.id];
      if (!tl?.start) continue;
      const lead = seatOf(r.id, r.kind === "team" ? "leader" : "researcher");
      if (lead) out.push({ key: `go-${r.id}`, t: tl.start, from: cmd, to: lead.key, kind: "mission" });
      for (const a of tl.arrows) {
        if (a.fromOther) continue; // drawn from the sender's run
        const from = seatOf(r.id, a.from);
        let to = a.toOther ? undefined : seatOf(r.id, a.to);
        if (a.toOther) {
          // the other run of the same mission whose agent this is
          const other = scopeRuns.find((x) => x.id !== r.id && x.mission_id === r.mission_id && tls[x.id]?.agents.some((g) => g.id === a.to && a.toLabel?.endsWith(g.name)));
          if (other) to = seatOf(other.id, a.to);
        }
        const d = `${Math.round(a.t / 2000)}-${a.from}-${a.to}-${a.text.slice(0, 20)}`;
        if (seen.has(d) || !from || !to) continue;
        seen.add(d);
        out.push({ key: `m-${r.id}-${a.id}`, t: a.t, from: from.key, to: to.key, kind: a.kind === "task" ? "task" : a.kind === "report" ? "report" : "msg" });
      }
      for (const m of tl.marks)
        if (m.kind === "report") {
          const s = seatOf(r.id, m.agent);
          if (s) out.push({ key: `rep-${r.id}-${m.id}`, t: m.t, from: s.key, to: cmd, kind: "report" });
        }
      if (r.kind !== "team" && tl.finished && lead) out.push({ key: `fin-${r.id}`, t: tl.end, from: lead.key, to: cmd, kind: "report" });
      // whiteboards go to the knowledge base when the mission ends
      const kbAt = r.mission_id ? missionEnds.get(r.mission_id) : undefined;
      const room = roomOfRun.get(r.id);
      if (kbAt && room && !room.solo && lead && notesAt(tl, kbAt).length) out.push({ key: `kb-${r.id}`, t: kbAt, from: lead.key, to: "kb", kind: "archive" });
    }
    return out;
  }, [scopeRuns, tls, base, roomOfRun, missionEnds]);
  // Live, a message leaves when the event happens; in a replay it lands then.
  // Replays measure flight in process time so the cut-out gaps do not matter.
  // After landing, the dashed line between the two stays a while and fades,
  // so who talked to whom can be followed. p runs 0→1 in flight, then up to
  // 1 + LINGER/FLY while the line fades.
  const FLY = live ? 1600 : Math.min(1600 * speed, 60_000);
  const LINGER = live ? 4000 : Math.min(4000 * speed, 150_000);
  const airborne = live
    ? flights.filter((f) => f.t <= tNow && tNow < f.t + FLY + LINGER).map((f) => ({ f, p: (tNow - f.t) / FLY }))
    : flights
        .map((f) => ({ f, pf: toProc(spans, f.t) }))
        .filter(({ pf }) => pf - FLY <= now && now < pf + LINGER)
        .map(({ f, pf }) => ({ f, p: 1 - (pf - now) / FLY }));
  const moves: BMove[] = airborne.filter(({ p }) => p <= 1).map(({ f, p }) => ({ key: f.key, from: f.from, to: f.to, kind: f.kind, p }));
  // Walks to the reading corner: a knowledge-base search or read, or a skill
  // read. One walk at a time per person; reads during a walk do not start another.
  const TRIP = live ? TRIP_MS : TRIP_MS * speed;
  const trips: BTrip[] = useMemo(() => {
    const out: BTrip[] = [];
    for (const room of layout.rooms)
      for (const s of room.seats) {
        const tl = s.runID ? tls[s.runID] : undefined;
        if (!tl) continue;
        let last = -Infinity;
        for (const sp of tl.spans) {
          if (sp.agent !== s.agentID || !sp.tool || !READ_TOOLS.has(sp.tool) || sp.t0 < last + TRIP) continue;
          last = sp.t0;
          if (sp.t0 <= tNow && tNow < sp.t0 + TRIP) out.push({ key: `${s.key}-${sp.t0}`, seat: s.key, p: (tNow - sp.t0) / TRIP });
        }
      }
    return out;
  }, [layout, tls, tNow, TRIP]);
  // The floors: a team per floor, in the order the model was laid out.
  const floors: BFloor[] = useMemo(() => base.rooms.map((r) => ({ key: r.key, name: r.name, solo: r.solo, seats: r.seats.map((x) => ({ key: x.key, name: x.name, role: x.role })) })), [base]);
  const names = useMemo(() => {
    const m = new Map<string, string>([["commander", tr("主智能体")]]);
    for (const r of layout.rooms) for (const x of r.seats) m.set(x.key, x.name);
    return m;
  }, [layout]);

  // alerts across the runs in view
  const alerts = useMemo(() => {
    const out: (Alert & { runID: string; who: string; seat?: string })[] = [];
    for (const r of scopeRuns) {
      const tl = tls[r.id];
      if (!tl) continue;
      const room = roomOfRun.get(r.id);
      for (const a of tl.alerts) {
        if (a.t > tState) continue;
        const k = a.agent ? seatKeyOf(base, r.id, a.agent) : undefined;
        const name = a.agent ? (tl.agents.find((g) => g.id === a.agent)?.name ?? a.agent) : "";
        out.push({ ...a, runID: r.id, who: `${room?.name ?? r.team_name ?? tr("单智能体")}${name ? " · " + name : ""}`, seat: k });
      }
    }
    const solved = (a: Alert) => !!(a.solvedAt && a.solvedAt <= tState);
    return out.sort((a, b) => (solved(a) === solved(b) ? b.t - a.t : solved(a) ? 1 : -1));
  }, [scopeRuns, tls, tState, roomOfRun, base]);
  const openAlerts = alerts.filter((a) => !(a.solvedAt && a.solvedAt <= tState));

  // the replay bar: missions as stretches of process time
  const missionBands = useMemo(() => {
    if (live) return [];
    const by = new Map<string, [number, number]>();
    for (const r of scopeRuns) {
      const tl = tls[r.id];
      if (!tl?.start) continue;
      const k = r.mission_id || r.id;
      const cur = by.get(k);
      by.set(k, cur ? [Math.min(cur[0], tl.start), Math.max(cur[1], tl.end)] : [tl.start, tl.end]);
    }
    return [...by.entries()].map(([k, [a, b]]) => {
      const ms = missionOf.get(k);
      const run = scopeRuns.find((r) => (r.mission_id || r.id) === k);
      return { key: k, label: ms ? taskLabel(ms.label, ms.title) : taskLabel(run?.label, run?.prompt ?? ""), from: toProc(spans, a), to: toProc(spans, b) };
    });
  }, [live, scopeRuns, tls, spans, missionOf]);
  const procAlerts = useMemo(() => alerts.map((a) => ({ ...a, t: toProc(spans, a.t) })), [alerts, spans]);
  // How a moment is shown: time since the first run live, process time in a replay.
  const clockOf = (at: number) => (live ? at - start : toProc(spans, at));

  // ---------------------------------------------------------------- selection & hover
  const [sel, setSel] = useState<Sel>(null);
  // The panel on the right starts closed, so the building gets the room; it is
  // remembered per browser once opened or closed by hand (a new key, so an old
  // "open" from before does not carry over).
  const [sideOpen, setSideOpenState] = useState(() => {
    try {
      return localStorage.getItem("map.side2") === "1";
    } catch {
      return false;
    }
  });
  const setSideOpen = (v: boolean) => {
    setSideOpenState(v);
    try {
      localStorage.setItem("map.side2", v ? "1" : "0");
    } catch {
      /* storage unavailable */
    }
  };
  // 选中一个人或一个团队，大楼就打开那一层；清空选中回到整栋楼。
  // 点一个人或知识库要看详情：面板收着就临时展开（不记住）；点楼层只是进去看，不展开。
  const pickSeat = (key: string) => {
    setSel({ seat: key });
    setSideOpenState(true);
  };
  const pickRoom = (key: string) => {
    setSel({ room: key });
  };
  // 点知识库：面板由 Detail 渲染（它自己拉数据），这里只换选中态。
  const pickKB = () => {
    setSel({ kb: true });
    setSideOpenState(true);
  };
  const backToAll = () => setSel(null);
  // 第一人称：附身的是谁（座位 key）。换项目、换回放时退出
  const [fp, setFp] = useState<string | null>(null);
  useEffect(() => setFp(null), [project, scope]);

  // ---------------------------------------------------------------- render
  const options = missions.slice(0, 30);
  // 原来顶部一整行的控件收进了画布四角：左上「实时 / 回放」，右上「面板」和「⋯」
  const source = <SourcePick live={live} scope={scope} running={running.length} options={options} mission={curMission} onPick={setScope} situation={<Situation states={states} layout={layout} live={live} mission={curMission} openAlerts={openAlerts.length} />} />;
  const panelBtn = (
    <button
      type="button"
      className="btn small dio-side-toggle"
      onClick={() => setSideOpen(!sideOpen)}
      aria-expanded={sideOpen}
      aria-controls="dio-side"
      aria-label={sideOpen ? tr("收起右侧面板") : (openAlerts.length ? tr("展开右侧面板，{n} 件事需要你看", { n: openAlerts.length }) : tr("展开右侧面板"))}
      title={sideOpen ? tr("收起右侧面板，沙盘铺满") : tr("展开右侧面板：需要你看的事、选中的人或团队")}
    >
      <Icon name="sidebar" size={15} />
      {!sideOpen && openAlerts.length > 0 && <span className="dio-n">{openAlerts.length}</span>}
    </button>
  );
  return (
    <section className="diorama-page">
      <Crumbs items={[{ label: tr("沙盘") }]} />
      {scopeRuns.map((r) => (
        <RunFeed key={r.id} id={r.id} onEvents={onEvents} />
      ))}
      <div className="dio-main">
        <section className="dio-stage card" aria-label={tr("沙盘")}>
          <div className="dio-canvas dio-canvas-3d">
            {project === "" ? (
              <AllProjects runs={runs} trail={panelBtn} />
            ) : (
              !loaded ? (
                <p className="dio-empty">{tr("正在加载大楼…")}</p>
              ) : (
              <Suspense fallback={<p className="dio-empty">{tr("正在加载大楼…")}</p>}>
                <Building3D
                  floors={floors}
                  states={states}
                  names={names}
                  sel={sel}
                  moves={moves}
                  trips={trips}
                  pending={pendingWallets.size}
                  onPickSeat={pickSeat}
                  onPickRoom={pickRoom}
                  onPickKB={pickKB}
                  onEmpty={backToAll}
                  lead={source}
                  trail={panelBtn}
                  fp={fp}
                  onFp={setFp}
                  onInteract={pickSeat}
                />
              </Suspense>
              )
            )}
            {!live && !replay && !replayError && <p className="dio-empty">{tr("正在加载回放…")}</p>}
            {!live && replayError && <p className="dio-empty">{tr("回放加载失败：{replayError}", { replayError })}</p>}
            {!live && replay && !scopeRuns.length && <p className="dio-empty">{tr("这里还没有做过的任务。")}</p>}
            <Legend />
            {/* 右侧面板浮在大楼画面里，不再占一整列 */}
            <aside className="dio-side" id="dio-side" hidden={!sideOpen}>
              <section className="card card-pad">
                <h2 className="dio-h2">
                  {tr("需要你看的")} <span className={`dio-n ${openAlerts.length ? "" : "zero"}`}>{openAlerts.length}</span>
                </h2>
                {alerts.length === 0 ? (
                  <p className="muted small">{tr("一切正常。正常的事不会出现在这里。")}</p>
                ) : (
                  <ol className="dio-alerts">
                    {alerts.slice(0, 20).map((a) => {
                      const solved = !!(a.solvedAt && a.solvedAt <= tState);
                      return (
                        <li key={`${a.runID}-${a.key}`} className={solved ? "solved" : ""}>
                          <button
                            type="button"
                            onClick={() => {
                              if (a.seat) pickSeat(a.seat);
                              else {
                                const room = roomOfRun.get(a.runID);
                                if (room) pickRoom(room.key);
                              }
                            }}
                          >
                            <span className={`sev ${solved ? "ok" : a.sev}`}>{solved ? tr("已解决") : a.key.startsWith("stuck-") ? tr("卡住") : a.sev === "crit" ? tr("出错") : tr("注意")}</span>
                            <span className="who">
                              {fmtClock(clockOf(a.t))} · {a.who}
                            </span>
                            <span className="what">
                              {a.text}
                              {solved && a.solved ? tr("（{solved}）", { solved: a.solved }) : ""}
                            </span>
                          </button>
                        </li>
                      );
                    })}
                  </ol>
                )}
              </section>
              <section className="card card-pad">
                <Detail sel={sel} layout={layout} states={states} tls={tls} tNow={tState} clockOf={clockOf} mission={curMission} live={live} onSeat={pickSeat} onRoom={pickRoom} onClose={() => setSel(null)} fp={fp} onBecome={project !== "" ? setFp : undefined} />
              </section>
            </aside>
          </div>
          {!live && (
          <Replay
            end={end}
            now={now}
            playing={playing}
            speed={speed}
            alerts={procAlerts}
            bands={missionBands}
            onSeek={(v) => {
              setFollowing(false);
              seek(v);
            }}
            onPlay={() => {
              if (playing) return setPlaying(false);
              seek(following || now >= end - 500 ? 0 : now);
              setFollowing(false);
              setPlaying(true);
            }}
            onSpeed={setSpeed}
          />
          )}
        </section>

      </div>
    </section>
  );
}

// ---------------------------------------------------------------- pieces

/** 全部项目：一个项目一栋楼，先选一栋进去。 */
function AllProjects({ runs, trail }: { runs: core.Run[]; trail: ReactNode }) {
  const { projects, setCurrent } = useProject();
  const running = new Map<string, number>();
  for (const r of runs) if (r.status === "running" && r.project_id) running.set(r.project_id, (running.get(r.project_id) ?? 0) + 1);
  return (
    <div className="bld-pick">
      <div className="bld-pick-head">
        <p className="muted small">{tr("沙盘是一个项目一栋楼。选一个项目进去：")}</p>
        {trail}
      </div>
      <ul>
        {projects.map((p) => {
          const n = running.get(p.id) ?? 0;
          return (
            <li key={p.id}>
              <button type="button" onClick={() => setCurrent(p.id)}>
                <span className="nm">{p.name}</span>
                <span className={`st ${n ? "on" : ""}`}>{n ? tr("{n} 个任务在跑", { n }) : tr("没有在跑的任务")}</span>
              </button>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function Situation({
  states,
  layout,
  live,
  mission,
  openAlerts,
}: {
  states: Map<string, { st: AgentStatus }>;
  layout: Layout;
  live: boolean;
  mission?: core.Mission;
  openAlerts: number;
}) {
  const people = layout.rooms.flatMap((r) => r.seats).filter((s) => s.runID);
  const c = (...st: AgentStatus[]) => people.filter((s) => st.includes(states.get(s.key)?.st ?? "off")).length;
  const parts: string[] = [];
  if (c("work", "computer", "silent")) parts.push(tr("{c} 人在干活", { c: c("work", "computer", "silent") }));
  if (c("wait")) parts.push(tr("{c} 人在等", { c: c("wait") }));
  if (c("stuck")) parts.push(tr("{c} 人卡住", { c: c("stuck") }));
  if (c("done")) parts.push(tr("{c} 人已交付", { c: c("done") }));
  return (
    <div className="dio-situation">
      {mission && <span>{missionModeLabel[mission.mode] ?? (mission.kind === "team" ? tr("单团队") : tr("单智能体"))}{tr("：{slice}", { slice: taskLabel(mission.label, mission.title).slice(0, 30) })}</span>}
      <span>{people.length ? parts.join(tr("，")) || tr("还没开始") : live ? tr("没有在跑的任务") : ""}</span>
      {openAlerts > 0 && <span className="need">{tr("{openAlerts} 件事需要你看", { openAlerts })}</span>}
    </div>
  );
}

/** 画布左上角：现在看的是实时还是哪次回放。点开是一张小菜单：上面是眼下的状况，下面选实时或回放哪个任务。 */
function SourcePick({
  live,
  scope,
  running,
  options,
  mission,
  situation,
  onPick,
}: {
  live: boolean;
  scope: string;
  running: number;
  options: api.MissionSummary[];
  mission?: core.Mission;
  situation: ReactNode;
  onPick: (scope: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  useDismiss(open, box, () => setOpen(false));
  const pick = (s: string) => {
    onPick(s);
    setOpen(false);
  };
  const cur = options.find((m) => m.mission.id === scope)?.mission ?? mission;
  const kind = live ? tr("实时{p}", { p: running ? ` · ${running}` : "" }) : scope === "all" ? tr("全程回放") : tr("回放");
  // 回放某个任务时按钮上带任务名；手机上地方小，只留「回放」，任务名在菜单里打勾的那一项
  const task = !live && scope !== "all" ? ` · ${cur ? taskLabel(cur.label, cur.title) : "…"}` : "";
  const item = (s: string, main: string, sub: string) => (
    <button key={s} type="button" role="menuitemradio" aria-checked={scope === s} onClick={() => pick(s)}>
      <span className="chk" aria-hidden="true">{scope === s ? "✓" : ""}</span>
      <span className="nm">{main}</span>
      {sub && <span className="muted small">{sub}</span>}
    </button>
  );
  return (
    <div className="dio-src" ref={box}>
      <button type="button" className="btn small dio-src-btn" aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(!open)} title={tr("看实时还是回放做过的任务")}>
        <span className={`dio-src-dot ${live ? (running ? "on" : "") : "replay"}`} aria-hidden="true" />
        <span className="dio-src-label">
          {kind}
          {task && <span className="dio-src-task">{task}</span>}
        </span>
        <span className={`bld3d-caret${open ? " up" : ""}`} aria-hidden="true" />
      </button>
      <div className="dio-3d-sr" aria-live="polite">
        {situation}
      </div>
      {open && (
        <div className="dio-src-pop" role="menu" aria-label={tr("看什么")}>
          {!(live && !running) && <div className="dio-src-now">{situation}</div>}
          {item("live", tr("实时"), running ? tr("{running} 个任务在跑", { running }) : tr("现在没有在跑的任务"))}
          {item("all", tr("全部任务（全程回放）"), "")}
          {options.length > 0 && <p className="dio-src-h">{tr("回放做过的任务")}</p>}
          <div className="dio-src-list">{options.map((m) => item(m.mission.id, taskLabel(m.mission.label, m.mission.title), new Date(m.mission.created_at).toLocaleString()))}</div>
        </div>
      )}
    </div>
  );
}

function Legend() {
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  useDismiss(open, box, () => setOpen(false));
  // 小人的躯干颜色 = 状态
  const items: [AgentStatus, string, string][] = [
    ["work", tr("在想"), tr("思考或调工具")],
    ["computer", tr("在用电脑"), tr("沙箱或远程电脑")],
    ["wait", tr("在等"), ""],
    ["stuck", tr("卡住"), tr("连续失败，脚下红圈、头上感叹号")],
    ["silent", tr("没汇报"), tr("一直在干活但不说")],
    ["done", tr("已交付"), ""],
    ["idle", tr("空闲"), tr("这一层关灯")],
  ];
  const sw = (c: number) => <i className="sw" style={{ background: hex(c) }} />;
  return (
    <div className="dio-legend" ref={box}>
      {open && (
        <div className="dio-legend-pop" role="dialog" aria-label={tr("图例")}>
          {items.map(([st, b, s]) => (
            <span key={st}>
              {sw(ST_COLOR[st])}
              <b>{b}</b>
              {s}
            </span>
          ))}
          <span>
            {sw(0x2f6fd0)}
            <b>{tr("楼板灯带")}</b>{tr("蓝：这层有人在干活；红：有人卡住")}
          </span>
          <span>
            {sw(MOVE_C.mission)}
            {sw(MOVE_C.report)}
            {sw(MOVE_C.msg)}
            <b>{tr("电梯")}</b>{tr("在中间的核心筒里：派活往下、汇报往上、团队之间的消息")}
          </span>
          <span>
            <b>{tr("屏幕闪一下")}</b>{tr("同一层的人之间发消息")}
          </span>
          <span>
            {sw(MOVE_C.archive)}
            <b>{tr("风管里的光")}</b>{tr("白板归档进楼顶的知识库")}
          </span>
          <span>
            <b>{tr("走到资料角")}</b>{tr("读知识库或 Skill")}
          </span>
          <span className="muted">{tr("点一层进去看；拖动旋转，滚轮缩放，Shift 或右键拖动平移，双击复位")}</span>
        </div>
      )}
      <button type="button" className="dio-legend-btn" onClick={() => setOpen(!open)} aria-expanded={open} aria-label={tr("图例")} title={tr("图例")}>
        <Icon name="help" size={16} />
      </button>
    </div>
  );
}

function Replay({
  end,
  now,
  playing,
  speed,
  alerts,
  bands,
  onSeek,
  onPlay,
  onSpeed,
}: {
  end: number;
  now: number;
  playing: boolean;
  speed: number;
  alerts: Alert[];
  bands: { key: string; label: string; from: number; to: number }[];
  onSeek: (t: number) => void;
  onPlay: () => void;
  onSpeed: (n: number) => void;
}) {
  const span = Math.max(1, end);
  const pct = (v: number) => `${((Math.min(span, Math.max(0, v)) / span) * 100).toFixed(2)}%`;
  return (
    <div className="dio-replay">
      <button className="dio-play" onClick={onPlay} aria-label={playing ? tr("暂停") : tr("从头回放")} title={playing ? tr("暂停") : tr("从头回放")}>
        <svg viewBox="0 0 14 14" aria-hidden="true">{playing ? <path d="M3 1.5h3v11H3zM8 1.5h3v11H8z" /> : <path d="M3 1.5v11l9.5-5.5z" />}</svg>
      </button>
      <span className="dio-clock" title={tr("只计算有任务在进行的时间")}>
        {fmtClock(now)} / {fmtClock(span)}
      </span>
      <div className="dio-scrub">
        <div className="dio-ticks">
          {alerts.map((a) => (
            <b key={a.key} className={a.sev} style={{ left: pct(a.t) }} />
          ))}
        </div>
        <input type="range" min={0} max={span} step={1000} value={Math.min(span, Math.max(0, now))} onChange={(e) => onSeek(Number(e.target.value))} aria-label={tr("时间")} />
        {bands.length > 1 && (
          <div className="dio-bands">
            {bands.map((b, i) => (
              <button
                key={b.key}
                type="button"
                className={`band c${i % 4}${now >= b.from && now <= b.to ? " on" : ""}`}
                style={{ left: pct(b.from), width: `calc(${pct(b.to)} - ${pct(b.from)})` }}
                title={b.label}
                aria-label={tr("跳到任务：{label}", { label: b.label })}
                onClick={() => onSeek(b.from)}
              />
            ))}
          </div>
        )}
      </div>
      <div className="seg-btns" role="group" aria-label={tr("回放速度")}>
        {[1, 5, 10, 30, 60].map((n) => (
          <button key={n} type="button" aria-pressed={speed === n} onClick={() => onSpeed(n)}>
            ×{n}
          </button>
        ))}
      </div>
    </div>
  );
}

function Detail({
  sel,
  layout,
  states,
  tls,
  tNow,
  clockOf,
  mission,
  live,
  onSeat,
  onRoom,
  onClose,
  fp,
  onBecome,
}: {
  sel: Sel;
  layout: Layout;
  states: Map<string, { st: AgentStatus; text: string; since: number }>;
  tls: Record<string, Timeline>;
  tNow: number;
  clockOf: (t: number) => number;
  mission?: core.Mission;
  live: boolean;
  onSeat: (k: string) => void;
  onRoom: (k: string) => void;
  onClose: () => void;
  fp: string | null;
  onBecome?: (k: string | null) => void;
}) {
  const close = (
    <button className="icon-btn" onClick={onClose} aria-label={tr("关闭")}>
      <Icon name="close" size={16} />
    </button>
  );
  // 知识库：面板自己拉列表与正文，Detail 只负责占位与关闭。
  if (sel && "kb" in sel) {
    return (
      <>
        <div className="dio-dhead">
          <div>
            <h2 className="dio-h2">{tr("知识库")}</h2>
            <span className="muted small">{tr("沙盘上那栋藏书楼")}</span>
          </div>
          {close}
        </div>
        <KBPanel onClose={onClose} />
      </>
    );
  }
  if (sel && "seat" in sel) {
    const s = sel.seat === "commander" ? layout.commander : layout.rooms.flatMap((r) => r.seats).find((x) => x.key === sel.seat);
    const st = states.get(sel.seat);
    if (!s || !st) return null;
    const room = layout.rooms.find((r) => r.seats.includes(s));
    const tl = s.runID ? tls[s.runID] : undefined;
    const log: [number, string][] = [];
    if (tl) {
      for (const sp of tl.spans) if (sp.agent === s.agentID && sp.t0 <= tNow) log.push([sp.t0, sp.kind === "think" ? tr("思考：{label}", { label: sp.label }) : sp.label]);
      for (const m of tl.marks) if (m.agent === s.agentID && m.t <= tNow) log.push([m.t, m.label]);
      for (const a of tl.arrows) {
        if (a.t > tNow) continue;
        if (a.from === s.agentID && !a.fromOther) log.push([a.t, tr("→ {p}：{slice}", { p: a.toLabel || a.to, slice: a.text.slice(0, 50) })]);
        if (a.to === s.agentID && !a.toOther) log.push([a.t, tr("← {p}：{slice}", { p: a.fromLabel || a.from, slice: a.text.slice(0, 50) })]);
      }
    }
    log.sort((a, b) => b[0] - a[0]);
    const notes = tl ? tl.marks.filter((m) => m.kind === "note" && m.agent === s.agentID && m.t <= tNow).length : 0;
    const sent = tl ? tl.arrows.filter((a) => a.from === s.agentID && !a.fromOther && a.t <= tNow).length : 0;
    return (
      <>
        <div className="dio-dhead">
          <div>
            <h2 className="dio-h2">{room ? `${room.name} · ${s.name}` : s.name}</h2>
            {s.model && <span className="muted small">{s.model}</span>}
          </div>
          {close}
        </div>
        <p className="dio-state">
          <StatusIcon st={st.st} />
          <b>{statusLabel[st.st]}</b>
          <span className="muted">{["off", "idle", "done"].includes(st.st) ? "" : st.text}</span>
        </p>
        {onBecome && finePointer() && (
          <p className="dio-become">
            {fp === sel.seat ? (
              <button type="button" className="btn small" onClick={() => onBecome(null)}>
                {tr("退出第一人称")}
              </button>
            ) : (
              <button type="button" className="btn small" onClick={() => onBecome(sel.seat)} title={tr("附身这个人，用 WASD 在楼里走、鼠标看、空格跳")}>
                {tr("变成 {name}（第一人称）", { name: s.name })}
              </button>
            )}
          </p>
        )}
        {tl && (
          <div className="dio-stats">
            <div>
              <b>{Math.round(tokensAt(tl, s.agentID, tNow) / 100) / 10}k</b>
              <span>token</span>
            </div>
            <div>
              <b>{notes}</b>
              <span>{tr("白板")}</span>
            </div>
            <div>
              <b>{sent}</b>
              <span>{tr("发出消息")}</span>
            </div>
          </div>
        )}
        {log.length > 0 && (
          <div className="dio-sec">
            <h3>{tr("这一路")}</h3>
            <ul className="dio-rows">
              {log.slice(0, 10).map(([t, txt], i) => (
                <li key={i}>
                  <span className="t">{fmtClock(clockOf(t))}</span>
                  <span>{txt}</span>
                </li>
              ))}
            </ul>
          </div>
        )}
        {s.runID && (
          <p className="dio-foot">
            <a href={`#/runs/${s.runID}`}>{tr("在泳道里看完整过程 →")}</a>
          </p>
        )}
      </>
    );
  }
  if (sel && "room" in sel) {
    const room = layout.rooms.find((r) => r.key === sel.room);
    if (!room) return null;
    const tl = room.runID ? tls[room.runID] : undefined;
    const ms = tl ? milestonesAt(tl, tNow) : [];
    const notes = tl ? notesAt(tl, tNow) : [];
    return (
      <>
        <div className="dio-dhead">
          <h2 className="dio-h2">{room.name}</h2>
          {close}
        </div>
        <div className="dio-sec">
          <h3>{tr("成员")}</h3>
          <ul className="dio-rows">
            {room.seats.map((s) => {
              const st = states.get(s.key);
              return (
                <li key={s.key}>
                  <button className="dio-lnk" onClick={() => onSeat(s.key)}>
                    <StatusIcon st={st?.st ?? "off"} size={14} />
                    <span>
                      <b>{s.name}</b> <span className="muted small">{s.model}</span>
                      <br />
                      <span className="small">{st ? statusLabel[st.st] + (["off", "idle", "done"].includes(st.st) ? "" : tr("：") + st.text) : ""}</span>
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
        </div>
        {ms.length > 0 && (
          <div className="dio-sec">
            <h3>{tr("里程碑")}</h3>
            <ul className="dio-rows">
              {ms.map((m) => (
                <li key={m.id}>
                  <span className={`chip ${m.evidenced ? "proven" : m.claimed ? "claimed" : m.status === "in_progress" ? "doing" : ""}`}>{m.evidenced ? tr("有证据") : m.claimed ? tr("没证据") : m.status === "in_progress" ? tr("进行中") : m.status === "blocked" ? tr("受阻") : tr("未开始")}</span>
                  <span>
                    {m.id} {m.title}
                  </span>
                </li>
              ))}
            </ul>
          </div>
        )}
        {notes.length > 0 && (
          <div className="dio-sec">
            <h3>{tr("白板（{length}）", { length: notes.length })}</h3>
            <ul className="dio-rows">
              {notes.slice(-8).map((n) => (
                <li key={n.id}>
                  <span className={`chip n-${n.status}`}>{noteStatusLabel[n.status] ?? n.status}</span>
                  <span>
                    {tr("{p}：{slice}", { p: noteKindLabel[n.kind] ?? "", slice: n.content.slice(0, 60) })}
                  </span>
                </li>
              ))}
            </ul>
          </div>
        )}
        {room.runID ? (
          <p className="dio-foot">
            <a href={`#/runs/${room.runID}`}>{tr("在泳道里看完整过程 →")}</a>
          </p>
        ) : (
          <p className="muted small">{live ? tr("这个团队现在没有任务。") : tr("这个团队没有参加这次任务。")}</p>
        )}
      </>
    );
  }
  // overview
  return (
    <>
      <h2 className="dio-h2">{live ? tr("实时") : tr("这次任务")}</h2>
      {mission && (
        <dl className="dio-kv">
          <dt>{tr("任务")}</dt>
          <dd>{taskLabel(mission.label, mission.title)}</dd>
          <dt>{tr("方式")}</dt>
          <dd>{missionModeLabel[mission.mode] ?? (mission.kind === "team" ? tr("单团队") : tr("单智能体"))}</dd>
          <dt>{tr("主智能体")}</dt>
          <dd>{states.get("commander")?.text}</dd>
        </dl>
      )}
      <div className="dio-sec">
        <h3>{tr("团队")}</h3>
        <ul className="dio-rows">
          {layout.rooms.map((r) => {
            const tl = r.runID ? tls[r.runID] : undefined;
            const ms = tl ? milestonesAt(tl, tNow) : [];
            return (
              <li key={r.key}>
                <button className="dio-lnk" onClick={() => onRoom(r.key)}>
                  <b>{r.name}</b>
                  <span className="dio-dots">
                    {r.seats.map((s) => (
                      <StatusIcon key={s.key} st={states.get(s.key)?.st ?? "off"} size={12} />
                    ))}
                  </span>
                  <span className="muted small">{tl ? tr("里程碑 {length}/{p}", { length: ms.filter((m) => m.claimed).length, p: ms.length || "–" }) : tr("没有任务")}</span>
                </button>
              </li>
            );
          })}
        </ul>
      </div>
      <p className="dio-foot muted small">{tr("大楼里的每一盏灯、每部电梯、每个人的姿势都对应一条真实事件。")}</p>
    </>
  );
}
