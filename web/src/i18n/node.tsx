import { Fragment, type ReactNode } from "react";
import { lang, langs, setLang, tr, type Lang } from "./index";

/** The interface language picker: each language named in itself; choosing one reloads the page. */
export function LangSelect({ className = "lang-select" }: { className?: string }) {
  return (
    <select className={className} value={lang} onChange={(e) => setLang(e.target.value as Lang)} title={tr("界面语言")} aria-label={tr("界面语言")}>
      {langs.map((l) => (
        <option key={l.id} value={l.id}>
          {l.label}
        </option>
      ))}
    </select>
  );
}

/** tr() for text with elements in it: each {name} is filled with params[name], which may be JSX. */
export function trNode(src: string, params: Record<string, ReactNode>): ReactNode {
  const parts = tr(src).split(/\{(\w+)\}/);
  return (
    <>
      {parts.map((p, i) => (i % 2 ? <Fragment key={i}>{p in params ? params[p] : `{${p}}`}</Fragment> : p))}
    </>
  );
}
