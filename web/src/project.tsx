// The project being worked in. Lists (teams, runs, boards, conversations)
// show only its content; "" means all projects (an overview for people —
// agents always work inside one project).
import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { listProjects } from "./api";
import type * as core from "./gen/core";

export interface ProjectState {
  projects: core.Project[];
  current: string; // project ID, or "" for all projects
  project?: core.Project; // the current one
  setCurrent: (id: string) => void;
  reload: () => Promise<void>;
  name: (id: string) => string;
}

const Ctx = createContext<ProjectState>({
  projects: [],
  current: "",
  setCurrent: () => undefined,
  reload: async () => undefined,
  name: (id) => id,
});

export const useProject = () => useContext(Ctx);

const key = "project.current";

export function ProjectProvider({ children }: { children: ReactNode }) {
  const [projects, setProjects] = useState<core.Project[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [current, setCurrentState] = useState<string | null>(() => {
    try {
      return localStorage.getItem(key);
    } catch {
      return null;
    }
  });
  const reload = useCallback(async () => {
    const ps = await listProjects().catch(() => [] as core.Project[]);
    setProjects(ps);
    // Start in the default project; drop a remembered one that is gone.
    setCurrentState((cur) => {
      if (cur === "" || (cur && ps.some((p) => p.id === cur))) return cur;
      return ps.find((p) => p.is_default)?.id ?? "";
    });
    setLoaded(true);
  }, []);
  useEffect(() => {
    reload();
  }, [reload]);

  const setCurrent = useCallback((id: string) => {
    setCurrentState(id);
    try {
      localStorage.setItem(key, id);
    } catch {
      /* storage unavailable */
    }
  }, []);

  const value = useMemo<ProjectState>(
    () => ({
      projects,
      current: current ?? "",
      project: projects.find((p) => p.id === current),
      setCurrent,
      reload,
      name: (id) => projects.find((p) => p.id === id)?.name ?? "",
    }),
    [projects, current, setCurrent, reload],
  );
  // Wait for the first load so pages do not list everything for a moment.
  if (!loaded) return null;
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}
