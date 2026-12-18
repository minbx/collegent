// Colour theme: follow the OS, or force light/dark. The choice is kept in
// localStorage (per browser) and applied as <html data-theme="…">; with no
// attribute the stylesheet follows prefers-color-scheme.
import { useState } from "react";
import { tr } from "./i18n";

export type ThemeMode = "system" | "light" | "dark";

const key = "theme";
const order: ThemeMode[] = ["system", "light", "dark"];

export const themeLabel: Record<ThemeMode, string> = {
  system: tr("跟随系统"),
  light: tr("浅色"),
  dark: tr("深色"),
};

function stored(): ThemeMode {
  try {
    const v = localStorage.getItem(key);
    if (v === "light" || v === "dark") return v;
  } catch {
    // storage blocked: fall back to the OS setting
  }
  return "system";
}

export function applyTheme(mode: ThemeMode = stored()) {
  const root = document.documentElement;
  if (mode === "system") root.removeAttribute("data-theme");
  else root.setAttribute("data-theme", mode);
}

export function useTheme() {
  const [mode, setMode] = useState<ThemeMode>(stored);
  const cycle = () => {
    const next = order[(order.indexOf(mode) + 1) % order.length];
    try {
      if (next === "system") localStorage.removeItem(key);
      else localStorage.setItem(key, next);
    } catch {
      // not persisted, still applied for this page
    }
    applyTheme(next);
    setMode(next);
  };
  return { mode, cycle };
}
