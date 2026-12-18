// Topic labels: the vocabulary is fetched once and shared by every chip.
import { useEffect, useState } from "react";
import { listKBTopics, type KBTopic } from "./api";
import { tr } from "./i18n";

let cache: Map<string, KBTopic> | null = null;
let loading: Promise<Map<string, KBTopic>> | null = null;

function load(): Promise<Map<string, KBTopic>> {
  if (cache) return Promise.resolve(cache);
  loading ??= listKBTopics()
    .then((ts) => (cache = new Map(ts.map((t) => [t.id, t]))))
    .catch(() => {
      loading = null;
      return new Map<string, KBTopic>();
    });
  return loading;
}

/** The vocabulary by id; empty until it has loaded. */
export function useTopics(): Map<string, KBTopic> {
  const [m, setM] = useState<Map<string, KBTopic>>(() => cache ?? new Map());
  useEffect(() => {
    let live = true;
    load().then((x) => {
      if (live) setM(x);
    });
    return () => {
      live = false;
    };
  }, []);
  return m;
}

/** What a chip shows and links to for one topic id. */
export function topicChip(id: string, m: Map<string, KBTopic>): { label: string; title: string; href: string } {
  const t = m.get(id);
  if (!t) {
    const href = id.startsWith("CWE-") ? `https://cwe.mitre.org/data/definitions/${id.slice(4)}.html` : "#";
    return { label: id, title: tr("主题 {id}", { id }), href };
  }
  const from = t.vocab === "CWE" ? tr("MITRE CWE View-699（软件缺陷）") : tr("ACM 计算分类体系 2012 · {p}", { p: t.group ?? "" });
  return { label: t.zh, title: tr("{id} {name}\n{from}\n点开看官方说明", { id: t.id, name: t.name, from }), href: t.href };
}

/** One topic as a chip that links to its official page. */
export function TopicChip({ id, m }: { id: string; m: Map<string, KBTopic> }) {
  const c = topicChip(id, m);
  return (
    <a className="kb-chip kb-chip-topic" href={c.href} target="_blank" rel="noreferrer" title={c.title}>
      {c.label}
    </a>
  );
}
