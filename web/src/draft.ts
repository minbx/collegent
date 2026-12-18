// Chat composer drafts: keep what the user typed in localStorage so a reload or
// a conversation switch doesn't lose it. Anything that throws degrades to a
// module-level Map; a draft older than 7 days or bigger than 100KB is dropped.

const TTL_MS = 7 * 24 * 60 * 60 * 1000;
const MAX_BYTES = 100 * 1024;

interface Entry {
  text: string;
  ts: number;
}

const memory = new Map<string, Entry>();
let broken = false;

function storage(): Storage | null {
  if (broken) return null;
  try {
    return typeof localStorage === "undefined" ? null : localStorage;
  } catch {
    broken = true;
    return null;
  }
}

function size(s: string): number {
  try {
    return new TextEncoder().encode(s).length;
  } catch {
    return s.length * 2;
  }
}

function parse(raw: string): Entry | null {
  try {
    const x = JSON.parse(raw) as Partial<Entry> | null;
    if (!x || typeof x.text !== "string" || typeof x.ts !== "number") return null;
    return { text: x.text, ts: x.ts };
  } catch {
    return null;
  }
}

function remove(key: string, ls: Storage | null): void {
  if (!ls) return;
  try {
    ls.removeItem(key);
  } catch {
    broken = true;
  }
}

const PREFIX = "draft:composer:";

export function draftKey(convID: string): string {
  return `${PREFIX}${convID}`;
}

function keysWith(prefix: string): string[] {
  const ls = storage();
  if (!ls) return [...memory.keys()].filter((k) => k.startsWith(prefix));
  const out: string[] = [];
  try {
    for (let i = 0; i < ls.length; i++) {
      const k = ls.key(i);
      if (k?.startsWith(prefix)) out.push(k);
    }
  } catch {
    broken = true;
  }
  return out;
}

// sweepDrafts drops expired drafts, including those of conversations that are
// gone and so would never be loaded again.
export function sweepDrafts(now = Date.now()): void {
  for (const key of keysWith(PREFIX)) loadDraft(key, now);
}

// forgetDrafts removes every text draft: after signing out, what was typed
// must not stay readable in this browser.
export function forgetDrafts(): void {
  memory.clear();
  const ls = storage();
  for (const key of keysWith(PREFIX)) remove(key, ls);
}

export function loadDraft(key: string, now = Date.now()): string | null {
  const ls = storage();
  if (ls) {
    let raw: string | null = null;
    try {
      raw = ls.getItem(key);
    } catch {
      broken = true;
    }
    if (!broken) {
      if (raw === null) {
        memory.delete(key);
        return null;
      }
      const e = parse(raw);
      if (e && now - e.ts <= TTL_MS && size(e.text) <= MAX_BYTES) return e.text;
      remove(key, ls);
      return null;
    }
  }
  const e = memory.get(key);
  if (e && now - e.ts <= TTL_MS && size(e.text) <= MAX_BYTES) return e.text;
  memory.delete(key);
  return null;
}

export function saveDraft(key: string, text: string, now = Date.now()): void {
  if (text.trim() === "" || size(text) > MAX_BYTES) {
    clearDraft(key);
    return;
  }
  memory.set(key, { text, ts: now });
  const ls = storage();
  if (!ls) return;
  try {
    ls.setItem(key, JSON.stringify({ text, ts: now }));
  } catch {
    broken = true;
  }
}

export function clearDraft(key: string): void {
  memory.delete(key);
  remove(key, storage());
}
