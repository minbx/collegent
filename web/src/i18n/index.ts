// Interface language. The Chinese text in the source is the key (gettext
// style): tr("新建项目") shows that text in Chinese and its entry in en.ts or
// ja.ts in English or Japanese, falling back to the Chinese when an entry is
// missing. Placeholders are written {name} and filled from params.
//
// The language is fixed for a page load: it is read once, before any module
// builds its labels, so tr() also works for module-level constants. Switching
// stores the choice and reloads the page. With no stored choice the browser's
// languages decide (Chinese, Japanese, otherwise English). The choice lives in
// localStorage per browser, like the colour theme.
import en from "./en";
import ja from "./ja";

export type Lang = "zh" | "en" | "ja";

export const langs: { id: Lang; label: string }[] = [
  { id: "zh", label: "简体中文" },
  { id: "en", label: "English" },
  { id: "ja", label: "日本語" },
];

const storageKey = "lang";
const dicts: Record<Exclude<Lang, "zh">, Record<string, string>> = { en, ja };

/** The language a browser asks for, from its preference list. */
export function fromBrowser(prefs: readonly string[]): Lang {
  for (const p of prefs) {
    const l = p.toLowerCase();
    if (l.startsWith("zh")) return "zh";
    if (l.startsWith("ja")) return "ja";
    if (l.startsWith("en")) return "en";
  }
  return "en";
}

function stored(): Lang | null {
  try {
    const v = typeof localStorage === "undefined" ? null : localStorage.getItem(storageKey);
    return v === "zh" || v === "en" || v === "ja" ? v : null;
  } catch {
    return null; // storage blocked: follow the browser
  }
}

function detect(): Lang {
  const s = stored();
  if (s) return s;
  if (typeof navigator === "undefined") return "zh";
  return fromBrowser(navigator.languages?.length ? navigator.languages : [navigator.language ?? ""]);
}

/** The language of this page load. */
export const lang: Lang = detect();

if (typeof document !== "undefined") {
  document.documentElement.lang = lang === "zh" ? "zh-CN" : lang;
}

/** The BCP 47 locale for dates and numbers. */
export const locale = lang === "zh" ? "zh-CN" : lang === "ja" ? "ja-JP" : "en-US";

type Params = Record<string, string | number | null | undefined>;

/** Fills {name} placeholders; unknown ones are left as written. */
export function fill(s: string, params?: Params): string {
  if (!params) return s;
  return s.replace(/\{(\w+)\}/g, (m, k: string) => (k in params ? String(params[k] ?? "") : m));
}

/** Translates Chinese source text into the page's language. */
export function tr(src: string, params?: Params): string {
  const s = lang === "zh" ? src : (dicts[lang][src] ?? src);
  return fill(s, params);
}

/** Stores a language choice and reloads the page in it. */
export function setLang(l: Lang) {
  try {
    localStorage.setItem(storageKey, l);
  } catch {
    // storage blocked: the choice lasts for this load only
  }
  location.reload();
}
