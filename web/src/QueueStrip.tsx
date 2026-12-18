import { useCallback, useEffect, useRef, useState } from "react";
import * as api from "./api";
import type { QueuedMessage } from "./gen/api";
import { Icon } from "./ui";
import { tr } from "./i18n";

// 主智能体还在回复时发出去的消息会排队。这里让人能改文字、调顺序（顺序就是
// 优先级）、把其中一条撤回到输入框——排在最上面的那条下一轮先跑。撤回而不是
// 删除：发出去时输入框的草稿已经清掉了，删掉就再也找不回这段文字。
export function QueueStrip({ convID, busy, onWithdraw }: { convID: string; busy: boolean; onWithdraw: (text: string) => void }) {
  const [items, setItems] = useState<QueuedMessage[]>([]);
  const [draft, setDraft] = useState<Record<string, string>>({});
  const [err, setErr] = useState("");
  const editing = useRef<Record<string, string>>({});
  editing.current = draft;

  const load = useCallback(() => {
    api
      .listQueue(convID)
      .then((r) => {
        setItems(r.items);
        // 正在编辑的文字别被轮询覆盖掉。
        setDraft(() => {
          const next: Record<string, string> = {};
          for (const it of r.items) next[it.id] = editing.current[it.id] ?? it.text;
          return next;
        });
      })
      .catch(() => undefined);
  }, [convID]);

  useEffect(() => {
    setItems([]);
    setDraft({});
    load();
  }, [load, convID]);

  // 回复期间队列会变（上一条跑完、下一条起来），隔一会儿对一次。
  useEffect(() => {
    if (!busy) return;
    const t = window.setInterval(load, 2000);
    return () => window.clearInterval(t);
  }, [busy, load]);

  if (items.length === 0) return null;

  const save = async (next: QueuedMessage[]) => {
    setErr("");
    try {
      const r = await api.setQueue(convID, next);
      setItems(r.items);
      setDraft(() => {
        const d: Record<string, string> = {};
        for (const it of r.items) d[it.id] = it.text;
        return d;
      });
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
      load();
    }
  };

  const move = (i: number, delta: number) => {
    const j = i + delta;
    if (j < 0 || j >= items.length) return;
    const next = items.slice();
    [next[i], next[j]] = [next[j], next[i]];
    void save(next);
  };

  // 撤回前先拿一次最新的队列：轮询之间那条可能已经开始处理了，那就撤不回，
  // 也不能再放回输入框（否则会发两遍）。
  const withdraw = async (ids: string[]) => {
    setErr("");
    try {
      const fresh = await api.listQueue(convID);
      const back = fresh.items.filter((x) => ids.includes(x.id) && !x.notice);
      if (back.length === 0) {
        setErr(tr("已经开始处理了，撤不回"));
        load();
        return;
      }
      const r = await api.setQueue(
        convID,
        fresh.items.filter((x) => !back.some((b) => b.id === x.id)),
      );
      setItems(r.items);
      setDraft(() => {
        const d: Record<string, string> = {};
        for (const it of r.items) d[it.id] = editing.current[it.id] ?? it.text;
        return d;
      });
      const text = back
        .map((x) => (editing.current[x.id] ?? x.text).trim())
        .filter((t) => t !== "")
        .join("\n\n");
      if (text !== "") onWithdraw(text);
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
      load();
    }
  };

  const commit = (q: QueuedMessage) => {
    const text = (draft[q.id] ?? q.text).trim();
    if (text === q.text) return;
    if (text === "") return; // 清空等于删除，用 ✕
    void save(items.map((x) => (x.id === q.id ? { ...x, text } : x)));
  };

  return (
    <div className="queue-strip">
      <div className="queue-head">
        <span>
          {tr("排队中 {length} 条", { length: items.length })}<span className="queue-hint">{tr("· 这一轮结束后从上往下处理")}</span>
        </span>
        {err && <span className="form-error small">{err}</span>}
        <span className="queue-spacer" />
        {items.some((q) => !q.notice) && (
          <button
            type="button"
            className="link queue-clear"
            onClick={() => void withdraw(items.filter((q) => !q.notice).map((q) => q.id))}
            title={tr("把排队的消息都放回输入框")}
          >
            {tr("全部撤回")}
          </button>
        )}
      </div>
      <ul>
        {items.map((q, i) => (
          <li key={q.id} className={q.notice ? "is-notice" : ""}>
            <span className="queue-n" aria-hidden="true">
              {i + 1}
            </span>
            {q.notice ? (
              <span className="queue-notice" title={q.text}>
                {tr("平台通知")}
              </span>
            ) : (
              <input
                className="queue-text"
                value={draft[q.id] ?? q.text}
                onChange={(e) => setDraft({ ...draft, [q.id]: e.target.value })}
                onBlur={() => commit(q)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                    e.preventDefault();
                    (e.currentTarget as HTMLInputElement).blur();
                  }
                  if (e.key === "Escape") {
                    setDraft({ ...draft, [q.id]: q.text });
                    (e.currentTarget as HTMLInputElement).blur();
                  }
                }}
                aria-label={tr("排队中的消息")}
              />
            )}
            <span className="queue-actions">
              <button type="button" className="icon-btn" onClick={() => move(i, -1)} disabled={i === 0} title={tr("上移（更优先）")} aria-label={tr("上移")}>
                <Icon name="arrowUp" size={14} />
              </button>
              <button
                type="button"
                className="icon-btn queue-down"
                onClick={() => move(i, 1)}
                disabled={i === items.length - 1}
                title={tr("下移")}
                aria-label={tr("下移")}
              >
                <Icon name="arrowUp" size={14} />
              </button>
              {!q.notice && (
                <button
                  type="button"
                  className="icon-btn"
                  onClick={() => void withdraw([q.id])}
                  title={tr("撤回到输入框（不发了，文字放回输入框）")}
                  aria-label={tr("撤回到输入框")}
                >
                  <Icon name="edit" size={13} />
                </button>
              )}
            </span>
          </li>
        ))}
      </ul>
    </div>
  );
}
