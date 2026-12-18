import { useCallback, useEffect, useReducer, useRef, useState } from "react";
import { conversationHistory, getRun, wsURL, type Scope } from "./api";
import type * as api from "./gen/api";
import type * as core from "./gen/core";
import { applyEvent, emptyTrace, type TraceState } from "./trace";

type Action = { type: "reset" } | { type: "events"; events: core.Event[] } | { type: "replace"; trace: TraceState };

function reducer(s: TraceState, a: Action): TraceState {
  if (a.type === "reset") return emptyTrace;
  if (a.type === "replace") return a.trace;
  return a.events.reduce(applyEvent, s);
}

export type Link = "connecting" | "live" | "closed" | "retrying";

/** How many exchanges a conversation opens with, and each older page adds. */
const TAIL = 4;
const PAGE = 8;

// Streams a run's or conversation's events over WebSocket, reconnecting from
// the last seen event ID (until the run finishes; conversations stay open).
// synced turns true once the stored history has arrived. A conversation
// opens with only its latest exchanges; loadOlder fetches the ones before.
// For runs, events lists the stored events in order (no streamed deltas),
// for views that place them on a timeline.
export function useRunTrace(
  runID: string | null,
  scope: Scope = "run",
): {
  trace: TraceState;
  events: core.Event[];
  link: Link;
  synced: boolean;
  more: boolean;
  loadingOlder: boolean;
  loadOlder: () => Promise<void>;
} {
  const [trace, dispatch] = useReducer(reducer, emptyTrace);
  const [events, setEvents] = useState<core.Event[]>([]);
  const keepEvents = scope === "run";
  const [link, setLink] = useState<Link>("connecting");
  const [synced, setSynced] = useState(false);
  const [more, setMore] = useState(false);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const lastId = useRef(0);
  const firstId = useRef(0);
  const finished = useRef(false);
  // Until the stored history has all arrived, events are only collected: the
  // page draws it in one go at "synced" instead of growing from the first event.
  const backlog = useRef(true);
  // Every event received, so older history can be put in front of it.
  const log = useRef<core.Event[]>([]);
  // Events waiting for the next animation frame.
  const pending = useRef<core.Event[]>([]);
  const frame = useRef<number | undefined>(undefined);
  const generation = useRef(0);

  const flush = useCallback(() => {
    if (frame.current !== undefined) cancelAnimationFrame(frame.current);
    frame.current = undefined;
    const batch = pending.current;
    pending.current = [];
    if (!batch.length) return;
    dispatch({ type: "events", events: batch });
    if (keepEvents) {
      const stored = batch.filter((e) => e.type !== "llm.delta");
      if (stored.length) setEvents((prev) => prev.concat(stored));
    }
  }, [keepEvents]);

  useEffect(() => {
    const gen = ++generation.current;
    dispatch({ type: "reset" });
    setEvents([]);
    setSynced(false);
    setMore(false);
    setLoadingOlder(false);
    lastId.current = 0;
    firstId.current = 0;
    finished.current = false;
    backlog.current = true;
    log.current = [];
    pending.current = [];
    if (!runID) return;

    let ws: WebSocket | null = null;
    let retry: number | undefined;
    let stopped = false;

    const connect = (delay: number) => {
      setLink(delay ? "retrying" : "connecting");
      ws = new WebSocket(wsURL(scope, runID, lastId.current, scope === "conversation" ? TAIL : 0));
      ws.onopen = () => setLink("live");
      ws.onmessage = (m) => {
        if (gen !== generation.current) return;
        const msg = JSON.parse(m.data) as api.WSMessage;
        if (msg.kind === "synced") {
          // Show the whole history in one render, together with the flag.
          backlog.current = false;
          flush();
          if (msg.first_id) {
            firstId.current = msg.first_id;
            setMore(!!msg.more);
          }
          setSynced(true);
          return;
        }
        if (msg.kind !== "event" || !msg.event) return;
        const ev = msg.event;
        if (ev.id) lastId.current = Math.max(lastId.current, ev.id);
        if (ev.type === "run.finished") finished.current = true;
        if (ev.type === "run.resumed") finished.current = false;
        if (ev.type === "llm.completed") {
          // The streamed pieces of a finished turn are no longer needed.
          const turn = (ev.payload as core.LLMCompletedPayload).turn;
          log.current = log.current.filter((x) => !(x.type === "llm.delta" && x.agent_id === ev.agent_id && (x.payload as core.LLMDeltaPayload).turn === turn));
        }
        log.current.push(ev);
        pending.current.push(ev);
        if (!backlog.current) frame.current ??= requestAnimationFrame(flush);
      };
      ws.onclose = () => {
        if (stopped) return;
        if (finished.current) {
          // A restart of the server finishes the run (failed) and resumes it
          // a few seconds later: the run.resumed event only comes over a new
          // socket. Ask whether the run goes on before letting the page go
          // quiet (the 22:31 deploy of 12-07 left run pages stopped there).
          if (scope === "run") {
            setLink("retrying");
            stillRunning(runID, 0);
            return;
          }
          setLink("closed");
          return;
        }
        const next = Math.min((delay || 500) * 2, 8000);
        setLink("retrying");
        retry = window.setTimeout(() => connect(next), next);
      };
    };
    // stillRunning reconnects if the finished run is running again, retrying
    // while the server is down (about two minutes in all).
    const stillRunning = (id: string, attempt: number) => {
      retry = window.setTimeout(async () => {
        if (stopped || gen !== generation.current) return;
        try {
          const d = await getRun(id);
          if (stopped || gen !== generation.current) return;
          if (d.run.status === "running" || d.run.status === "queued") {
            finished.current = false;
            connect(500);
          } else {
            setLink("closed");
          }
        } catch {
          if (attempt < 15) stillRunning(id, attempt + 1);
          else setLink("closed");
        }
      }, Math.min(1000 * 2 ** attempt, 8000));
    };
    connect(0);
    // Don't wait forever for the history marker (e.g. the socket can't connect).
    const giveUp = window.setTimeout(() => {
      backlog.current = false;
      flush();
      setSynced(true);
    }, 4000);

    return () => {
      stopped = true;
      window.clearTimeout(giveUp);
      window.clearTimeout(retry);
      if (frame.current !== undefined) cancelAnimationFrame(frame.current);
      frame.current = undefined;
      ws?.close();
    };
  }, [runID, scope, flush]);

  const busy = useRef(false);
  const loadOlder = useCallback(async () => {
    if (!runID || !firstId.current || busy.current) return;
    const gen = generation.current;
    busy.current = true;
    setLoadingOlder(true);
    try {
      const h = await conversationHistory(runID, firstId.current, PAGE);
      if (gen !== generation.current) return;
      // Rebuild the view with the older exchanges in front.
      flush();
      log.current = [...h.events, ...log.current];
      dispatch({ type: "replace", trace: log.current.reduce(applyEvent, emptyTrace) });
      firstId.current = h.first_id;
      setMore(h.more && h.first_id > 0);
    } catch {
      /* the sentinel stays; scrolling up again retries */
    } finally {
      busy.current = false;
      if (gen === generation.current) setLoadingOlder(false);
    }
  }, [runID, flush]);

  return { trace, events, link, synced, more, loadingOlder, loadOlder };
}
