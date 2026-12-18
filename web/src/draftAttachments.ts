import { tr } from "./i18n";
// Attachment drafts: the composer uploads a file the moment it is picked, so a
// draft only needs a light descriptor (id/name/size/kind/mime/info) — never the
// bytes. It lives next to the text draft in localStorage, under its own key.
// Anything that throws degrades to a module-level Map; an attachment draft older
// than the backend's attachment TTL (24 hours by default), with more than 10
// items or bigger than 64KB is dropped.

export interface AttachmentDraft {
  id: string;
  name: string;
  size: number;
  kind: "image" | "file";
  mime?: string;
  info?: string;
  // When the file was uploaded (ms). The backend expires each upload on its
  // own clock, so each item is judged by its own age, not the draft's.
  at?: number;
}

// The backend's clock may run ahead of the browser's: drop an item a little
// before the backend would.
const SKEW_MS = 10 * 60 * 1000;

interface Entry {
  items: AttachmentDraft[];
  ts: number;
}

// The backend deletes unsent uploads older than runlimits' attachment_ttl_hours
// (default 24, 1-720). The composer feeds the value the API reports through
// setAttachmentTTLHours(), so a restored draft is never one the backend already
// deleted; until that answer arrives the default matches the backend default.
export const DEFAULT_ATTACHMENT_TTL_HOURS = 24;
let ttlMs = DEFAULT_ATTACHMENT_TTL_HOURS * 60 * 60 * 1000;

export function setAttachmentTTLHours(hours: number): void {
  if (Number.isFinite(hours) && hours >= 1 && hours <= 720) ttlMs = hours * 60 * 60 * 1000;
}
const MAX_ITEMS = 10;
const MAX_BYTES = 64 * 1024;

const memory = new Map<string, Entry>();
let broken = false;
let warned = false;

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

function clean(x: unknown): AttachmentDraft[] | null {
  if (!Array.isArray(x)) return null;
  const out: AttachmentDraft[] = [];
  for (const it of x) {
    const a = it as Partial<AttachmentDraft> | null;
    if (!a || typeof a.id !== "string" || a.id === "" || typeof a.name !== "string") return null;
    if (typeof a.size !== "number" || (a.kind !== "image" && a.kind !== "file")) return null;
    out.push({
      id: a.id,
      name: a.name,
      size: a.size,
      kind: a.kind,
      mime: typeof a.mime === "string" ? a.mime : undefined,
      info: typeof a.info === "string" ? a.info : undefined,
      at: typeof a.at === "number" && Number.isFinite(a.at) ? a.at : undefined,
    });
  }
  return out;
}

function parse(raw: string): Entry | null {
  try {
    const x = JSON.parse(raw) as Partial<Entry> | null;
    if (!x || typeof x.ts !== "number") return null;
    const items = clean(x.items);
    if (!items) return null;
    return { items, ts: x.ts };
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

// One quiet console line per session, never a dialog.
function giveUp(key: string, why: string): void {
  if (warned) return;
  warned = true;
  try {
    console.warn(tr("draftAttachments: {why}，本次不保存附件草稿（{key}）", { why, key }));
  } catch {
    /* ignore */
  }
}

export function attachmentDraftKey(convID: string): string {
  return `${PREFIX}${convID}`;
}

export function loadAttachmentDraft(key: string, now = Date.now()): AttachmentDraft[] | null {
  // Items without an upload time (drafts saved before it was recorded) fall
  // back to the draft's own time.
  const alive = (e: Entry) => e.items.filter((a) => now - (a.at ?? e.ts) <= ttlMs - SKEW_MS);
  const usable = (e: Entry) => e.items.length <= MAX_ITEMS && size(JSON.stringify(e)) <= MAX_BYTES;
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
      const items = e && usable(e) ? alive(e) : [];
      if (items.length > 0) return items;
      remove(key, ls);
      return null;
    }
  }
  const e = memory.get(key);
  const items = e && usable(e) ? alive(e) : [];
  if (items.length > 0) return items;
  memory.delete(key);
  return null;
}

const PREFIX = "draft:attachments:";

// sweepAttachmentDrafts drops expired drafts, including those of conversations
// that are gone and so would never be loaded again.
export function sweepAttachmentDrafts(now = Date.now()): void {
  for (const key of keysWith(PREFIX)) loadAttachmentDraft(key, now);
}

// forgetAttachmentDrafts removes every attachment draft (signing out).
export function forgetAttachmentDrafts(): void {
  memory.clear();
  const ls = storage();
  for (const key of keysWith(PREFIX)) remove(key, ls);
}

function keysWith(prefix: string): string[] {
  const ls = storage();
  const out: string[] = [];
  if (!ls) return [...memory.keys()].filter((k) => k.startsWith(prefix));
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

export function saveAttachmentDraft(key: string, items: AttachmentDraft[], now = Date.now()): void {
  if (items.length === 0 || items.length > MAX_ITEMS) {
    clearAttachmentDraft(key);
    return;
  }
  const entry: Entry = { items, ts: now };
  let raw: string;
  try {
    raw = JSON.stringify(entry);
  } catch {
    clearAttachmentDraft(key);
    return;
  }
  if (size(raw) > MAX_BYTES) {
    clearAttachmentDraft(key);
    giveUp(key, tr("附件草稿超过 64KB"));
    return;
  }
  memory.set(key, entry);
  const ls = storage();
  if (!ls) return;
  try {
    ls.setItem(key, raw);
  } catch {
    broken = true;
    giveUp(key, tr("localStorage 写不下"));
  }
}

export function clearAttachmentDraft(key: string): void {
  memory.delete(key);
  remove(key, storage());
}
