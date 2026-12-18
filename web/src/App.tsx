import { useCallback, useEffect, useState } from "react";
import { ProjectProvider, useProject } from "./project";
import { ProjectSwitcher, ProjectsPage } from "./Projects";
import { CostPage } from "./Cost";
import { authEvents, authStatus, listRuns, logout, vaultPending } from "./api";
import { Account } from "./Account";
import { BoardsPage, MissionBoard } from "./Boards";
import { ChatPage } from "./ChatView";
import { DioramaPage } from "./Diorama";
import { forgetDrafts, sweepDrafts } from "./draft";
import { forgetAttachmentDrafts, sweepAttachmentDrafts } from "./draftAttachments";
import { KBPanel } from "./KBPanel";
import { SkillsPage } from "./Skills";
import { Login, Setup } from "./AuthPages";
import type * as auth from "./gen/auth";
import type * as core from "./gen/core";
import { RunsPage } from "./RunsPage";
import { AuditsPage } from "./Audits";
import { DossierPage } from "./Dossier";
import { RunView } from "./RunView";
import { Settings } from "./Settings";
import { Teams, type TeamTab } from "./Teams";
import { Prompts, promptRoles } from "./Prompts";
import { Tools, toolTabs, type ToolTab } from "./Tools";
import { Users } from "./Users";
import { can, roleLabel } from "./format";
import { themeLabel, useTheme, type ThemeMode } from "./theme";
import { Vault, vaultTabs, type VaultTab } from "./Vault";
import { CrumbTarget, ErrorBoundary, Icon } from "./ui";
import { StartupNoticeBell } from "./StartupNotice";
import { tr } from "./i18n";
import { LangSelect } from "./i18n/node";

const themeIcon: Record<ThemeMode, string> = { system: "monitor", light: "sun", dark: "moon" };

type NavItem = {
  path: string;
  label: string;
  icon: string;
  active: boolean;
  show: boolean;
  badge?: number;
  children?: { path: string; label: string; active: boolean; badge?: number }[];
};

type Route =
  | { page: "chat"; id?: string }
  | { page: "run"; id: string }
  | { page: "runs" }
  | { page: "audits" }
  | { page: "boards"; id?: string }
  | { page: "map" }
  | { page: "kb" }
  | { page: "skills" }
  | { page: "teams"; id?: string; tab?: TeamTab }
  | { page: "settings" }
  | { page: "dossier"; model?: string }
  | { page: "tools"; tab: ToolTab }
  | { page: "prompts"; role: string }
  | { page: "users" }
  | { page: "projects"; id?: string }
  | { page: "cost" }
  | { page: "vault"; tab: VaultTab; id?: string }
  | { page: "account" };

function parseHash(): Route {
  const h = location.hash.replace(/^#/, "");
  let m: RegExpMatchArray | null;
  if ((m = h.match(/^\/runs\/([\w-]+)/))) return { page: "run", id: m[1] };
  if (h.startsWith("/runs")) return { page: "runs" };
  if (h.startsWith("/audits")) return { page: "audits" };
  if (h.startsWith("/map")) return { page: "map" };
  if (h.startsWith("/kb")) return { page: "kb" };
  if (h.startsWith("/skills")) return { page: "skills" };
  if ((m = h.match(/^\/boards(?:\/([\w-]+))?/))) return { page: "boards", id: m[1] };
  if ((m = h.match(/^\/chat\/([\w-]+)/))) return { page: "chat", id: m[1] };
  if ((m = h.match(/^\/teams(?:\/([\w-]+))?(?:\/([\w-]+))?/)))
    return { page: "teams", id: m[1], tab: (["prompts", "wallet"].includes(m[2] ?? "") ? m[2] : "members") as TeamTab };
  if (h.startsWith("/settings")) return { page: "settings" };
  if ((m = h.match(/^\/dossier(?:\/(.+))?/))) {
    let model: string | undefined;
    try {
      model = m[1] ? decodeURIComponent(m[1]) : undefined;
    } catch {
      model = m[1];
    }
    return { page: "dossier", model };
  }
  if ((m = h.match(/^\/tools(?:\/([\w-]+))?/))) {
    const tab = toolTabs.find((t) => t.id === m![1]);
    return { page: "tools", tab: tab ? tab.id : "settings" };
  }
  if ((m = h.match(/^\/prompts(?:\/([\w-]+))?/))) {
    const role = promptRoles.find((r) => r.id === m![1]);
    return { page: "prompts", role: role ? role.id : "commander" };
  }
  if (h.startsWith("/users")) return { page: "users" };
  if ((m = h.match(/^\/projects(?:\/([\w-]+))?/))) return { page: "projects", id: m[1] };
  if (h.startsWith("/cost")) return { page: "cost" };
  if ((m = h.match(/^\/vault(?:\/([\w-]+))?(?:\/([\w-]+))?/))) {
    const tab = vaultTabs.find((t) => t.id === m![1]);
    return { page: "vault", tab: tab ? tab.id : "wallets", id: m[2] };
  }
  if (h.startsWith("/account")) return { page: "account" };
  return { page: "chat" };
}

export function go(path: string) {
  location.hash = `#${path}`;
}

export function App() {
  const [state, setState] = useState<"loading" | "setup" | "login" | "ready" | "offline">("loading");
  const [user, setUser] = useState<auth.User | null>(null);

  const check = useCallback(() => {
    authStatus()
      .then((s) => {
        if (s.user) {
          setUser(s.user);
          setState("ready");
        } else {
          setUser(null);
          setState(s.needs_setup ? "setup" : "login");
        }
      })
      .catch(() => setState("offline"));
  }, []);

  useEffect(() => {
    check();
    const onUnauthorized = () => {
      setUser(null);
      setState("login");
    };
    authEvents.addEventListener("unauthorized", onUnauthorized);
    return () => authEvents.removeEventListener("unauthorized", onUnauthorized);
  }, [check]);

  const signedIn = (u: auth.User) => {
    setUser(u);
    setState("ready");
  };

  switch (state) {
    case "loading":
      return null;
    case "offline":
      return (
        <div className="auth-page">
          <div className="auth-card card card-pad">
            <h1>{tr("无法连接服务器")}</h1>
            <p className="muted">{tr("请确认服务已经启动（docker compose ps），然后刷新页面。")}</p>
            <button className="primary" onClick={check}>
              {tr("重试")}
            </button>
          </div>
        </div>
      );
    case "setup":
      return <Setup onDone={signedIn} />;
    case "login":
      return <Login onDone={signedIn} />;
  }
  return (
    <ProjectProvider>
      <Shell user={user!} onSignedOut={() => setState("login")} onUserChanged={check} />
    </ProjectProvider>
  );
}

function Shell({ user, onSignedOut, onUserChanged }: { user: auth.User; onSignedOut: () => void; onUserChanged: () => void }) {
  const [route, setRoute] = useState<Route>(parseHash());
  const [runs, setRuns] = useState<core.Run[]>([]);
  const [menuOpen, setMenuOpen] = useState(false);
  const [crumbEl, setCrumbEl] = useState<HTMLElement | null>(null);
  // On wide screens the menu button hides the sidebar (remembered); on
  // narrow ones it opens the sidebar as a drawer.
  const [navHidden, setNavHiddenState] = useState(() => {
    try {
      return localStorage.getItem("nav.hidden") === "1";
    } catch {
      return false;
    }
  });
  const toggleNav = () => {
    if (window.matchMedia("(max-width: 860px)").matches) {
      setMenuOpen(!menuOpen);
      return;
    }
    const v = !navHidden;
    setNavHiddenState(v);
    try {
      localStorage.setItem("nav.hidden", v ? "1" : "0");
    } catch {
      /* not remembered */
    }
  };
  const theme = useTheme();
  const { current: project } = useProject();
  // Expanded sidebar sub-menus; a menu opens by itself when one of its pages is shown.
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const toggle = (path: string, open: boolean) => setExpanded((e) => ({ ...e, [path]: open }));
  useEffect(() => {
    if (route.page === "tools") setExpanded((e) => ({ ...e, "/tools": true }));
    if (route.page === "prompts") setExpanded((e) => ({ ...e, "/prompts": true }));
    if (route.page === "vault") setExpanded((e) => ({ ...e, "/vault": true }));
    if (route.page === "settings" || route.page === "dossier") setExpanded((e) => ({ ...e, "/models": true }));
  }, [route.page]);

  // Transfers waiting for approval (admins only), shown beside 金库 › 待批准.
  const [pending, setPending] = useState(0);
  const isAdmin = can(user, "admin");
  const refresh = useCallback(() => {
    listRuns(project)
      .then(setRuns)
      .catch(() => undefined);
    if (isAdmin)
      vaultPending()
        .then((p) => setPending(p.count))
        .catch(() => undefined);
  }, [project, isAdmin]);

  // While something is running the list refreshes every few seconds, so
  // its tokens and cost move as the run spends them.
  const busy = runs.some((r) => r.status === "running");
  useEffect(() => {
    refresh();
    const t = window.setInterval(refresh, busy ? 3000 : 10000);
    return () => window.clearInterval(t);
  }, [refresh, busy]);

  useEffect(() => {
    const onHash = () => {
      setRoute(parseHash());
      setMenuOpen(false);
    };
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  // Drafts that outlived their conversation or their TTL go once per page load.
  useEffect(() => {
    sweepDrafts();
    sweepAttachmentDrafts();
  }, []);

  // Signing out on purpose forgets what was typed: on a shared computer the
  // next person must not find it. (An expired session keeps the drafts: the
  // same person signs back in and carries on.)
  const signOut = async () => {
    await logout().catch(() => undefined);
    forgetDrafts();
    forgetAttachmentDrafts();
    onSignedOut();
  };

  const running = runs.filter((r) => r.status === "running").length;
  const groups: { title: string; items: NavItem[] }[] = [
    {
      title: tr("工作区"),
      items: [
        { path: "/", label: tr("主智能体"), icon: "chat", active: route.page === "chat", show: can(user, "operator") },
        { path: "/map", label: tr("沙盘"), icon: "map", active: route.page === "map", show: true },
        { path: "/runs", label: tr("任务列表"), icon: "list", active: route.page === "runs" || route.page === "run", show: true, badge: running },
        { path: "/boards", label: tr("白板"), icon: "board", active: route.page === "boards", show: true },
        {
          path: "/kb",
          label: tr("知识库"),
          icon: "book",
          active: route.page === "kb" || route.page === "skills",
          show: true,
          children: [
            { path: "/kb", label: tr("条目"), active: route.page === "kb" },
            { path: "/skills", label: "Skill", active: route.page === "skills" },
          ],
        },
        { path: "/audits", label: tr("审计"), icon: "audit", active: route.page === "audits", show: true },
        { path: "/teams", label: tr("团队"), icon: "team", active: route.page === "teams", show: true },
      ],
    },
    {
      title: tr("管理"),
      items: [
        { path: "/cost", label: tr("成本"), icon: "coin", active: route.page === "cost", show: can(user, "admin") },
        {
          path: "/vault",
          label: tr("金库"),
          icon: "vault",
          active: route.page === "vault",
          show: can(user, "admin"),
          badge: pending,
          children: vaultTabs.map((t) => ({
            path: `/vault/${t.id}`,
            label: t.label,
            active: route.page === "vault" && route.tab === t.id,
            badge: t.id === "pending" ? pending : 0,
          })),
        },
        {
          path: "/models",
          label: tr("模型"),
          icon: "server",
          active: route.page === "settings" || route.page === "dossier",
          show: can(user, "admin") || user.role === "scorer",
          children: [
            ...(can(user, "admin") ? [{ path: "/settings", label: tr("接入"), active: route.page === "settings" }] : []),
            { path: "/dossier", label: tr("档案"), active: route.page === "dossier" },
          ],
        },
        {
          path: "/tools",
          label: tr("工具"),
          icon: "tool",
          active: route.page === "tools",
          show: can(user, "admin"),
          children: toolTabs.map((t) => ({ path: `/tools/${t.id}`, label: t.label, active: route.page === "tools" && route.tab === t.id })),
        },
        {
          path: "/prompts",
          label: tr("提示词"),
          icon: "prompt",
          active: route.page === "prompts",
          show: can(user, "admin"),
          children: promptRoles.map((r) => ({ path: `/prompts/${r.id}`, label: r.label, active: route.page === "prompts" && route.role === r.id })),
        },
        { path: "/users", label: tr("用户"), icon: "users", active: route.page === "users", show: can(user, "admin") },
      ],
    },
  ];

  // 页面的「身份」只由页面和记录 id 决定：切标签/角色不应重挂整页，
  // 否则标签页里的输入草稿会随组件卸载一起丢掉。
  // vault 只按页面：切换钱包/新建/导入都不重挂（WalletDetail 自己按 id 重置）。
  const pageErrorKey =
    route.page === "run"
      ? `run-${route.id}`
      : route.page === "boards"
        ? `boards-${route.id ?? "list"}`
        : route.page === "dossier"
          ? `dossier-${route.model ?? ""}`
          : route.page;

  return (
    <div className={`shell ${route.page === "chat" ? "is-chat" : ""} ${navHidden ? "nav-hidden" : ""}`}>
      <header className="topbar">
        <button className="icon-btn menu-btn" onClick={toggleNav} aria-label={tr("展开或收起菜单")} title={tr("展开或收起菜单")} aria-expanded={menuOpen}>
          <Icon name="menu" />
        </button>
        {/* The page's breadcrumbs render here (see Crumbs). */}
        <div className="topbar-crumbs" ref={setCrumbEl} />
        <div className="topbar-right">
          <StartupNoticeBell />
          <a href="#/account" className="account">
            <span className="avatar" aria-hidden="true">
              {user.username.slice(0, 1).toUpperCase()}
            </span>
            <span className="account-name">{user.username}</span>
            <span className="account-role">{roleLabel[user.role] ?? user.role}</span>
          </a>
          <LangSelect />
          <button
            className="icon-btn"
            onClick={theme.cycle}
            title={tr("配色：{p}（点击切换）", { p: themeLabel[theme.mode] })}
            aria-label={tr("配色：{p}，点击切换", { p: themeLabel[theme.mode] })}
          >
            <Icon name={themeIcon[theme.mode]} />
          </button>
          <button className="icon-btn" onClick={signOut} title={tr("退出登录")} aria-label={tr("退出登录")}>
            <Icon name="logout" />
          </button>
        </div>
      </header>
      <aside className={`sidebar ${menuOpen ? "open" : ""}`} aria-hidden={navHidden && !menuOpen ? true : undefined}>
        <div className="sidebar-inner">
        <ProjectSwitcher canEdit={can(user, "operator")} />
        {groups.map((g) => {
          const items = g.items.filter((i) => i.show);
          if (items.length === 0) return null;
          return (
            <nav key={g.title} className="nav-group" aria-label={g.title}>
              <div className="nav-title">{g.title}</div>
              <ul className="nav-list">
                {items.map((n) => {
                  if (!n.children) {
                    return (
                      <li key={n.path}>
                        <a href={`#${n.path}`} className={`nav-item ${n.active ? "active" : ""}`} aria-current={n.active ? "page" : undefined}>
                          <Icon name={n.icon} />
                          <span>{n.label}</span>
                          {!!n.badge && (
                            <span className="nav-badge" title={tr("{badge} 个进行中", { badge: n.badge })}>
                              {n.badge}
                            </span>
                          )}
                        </a>
                      </li>
                    );
                  }
                  const open = expanded[n.path] ?? n.active;
                  const subID = `nav-sub-${n.path.slice(1)}`;
                  return (
                    <li key={n.path}>
                      <button
                        type="button"
                        className={`nav-item ${n.active && !open ? "active" : ""}`}
                        aria-expanded={open}
                        aria-controls={subID}
                        onClick={() => toggle(n.path, !open)}
                      >
                        <Icon name={n.icon} />
                        <span>{n.label}</span>
                        {!open && !!n.badge && (
                          <span className="nav-badge nav-badge-warn" title={tr("{badge} 笔等待批准", { badge: n.badge })}>
                            {n.badge}
                          </span>
                        )}
                        <span className="nav-chevron">
                          <Icon name="chevron" size={12} />
                        </span>
                      </button>
                      {open && (
                        <ul className="nav-sub" id={subID}>
                          {n.children.map((c) => (
                            <li key={c.path}>
                              <a href={`#${c.path}`} className={`nav-item ${c.active ? "active" : ""}`} aria-current={c.active ? "page" : undefined}>
                                {c.label}
                                {!!c.badge && (
                                  <span className="nav-badge nav-badge-warn" title={tr("{badge} 笔等待批准", { badge: c.badge })}>
                                    {c.badge}
                                  </span>
                                )}
                              </a>
                            </li>
                          ))}
                        </ul>
                      )}
                    </li>
                  );
                })}
              </ul>
            </nav>
          );
        })}
        </div>
      </aside>
      <CrumbTarget.Provider value={crumbEl}>
      <main className="main">
        {/* A new page fades in; switching conversations keeps the chat page
            (and its conversation list) mounted. */}
        <div className="main-inner" key={route.page === "run" ? `run-${route.id}` : route.page}>
          <ErrorBoundary key={pageErrorKey}>
          {route.page === "chat" && (can(user, "operator") ? <ChatPage user={user} selected={route.id} /> : <RunsPage runs={runs} />)}
          {route.page === "runs" && <RunsPage runs={runs} />}
          {route.page === "audits" && <AuditsPage />}
          {route.page === "map" && <DioramaPage user={user} />}
          {route.page === "kb" && <KBPanel canShare={can(user, "admin")} />}
          {route.page === "skills" && <SkillsPage canEdit={can(user, "operator")} canReview={can(user, "admin")} />}
          {route.page === "boards" && (route.id ? <MissionBoard key={route.id} id={route.id} /> : <BoardsPage />)}
          {route.page === "run" && <RunView key={route.id} runID={route.id} user={user} onFinished={refresh} />}
          {route.page === "teams" && <Teams user={user} selected={route.id} tab={route.tab} />}
          {route.page === "settings" && can(user, "admin") && <Settings />}
          {route.page === "dossier" && <DossierPage model={route.model} />}
          {route.page === "tools" && can(user, "admin") && <Tools tab={route.tab} />}
          {route.page === "vault" && can(user, "admin") && <Vault tab={route.tab} id={route.id} onChanged={refresh} />}
          {route.page === "prompts" && can(user, "admin") && <Prompts role={route.role} />}
          {route.page === "users" && can(user, "admin") && <Users me={user} />}
          {route.page === "projects" && <ProjectsPage canEdit={can(user, "operator")} prompts={route.id} />}
          {route.page === "cost" && can(user, "admin") && <CostPage />}
          {route.page === "account" && <Account user={user} onChanged={onUserChanged} />}
          </ErrorBoundary>
        </div>
      </main>
      </CrumbTarget.Provider>
    </div>
  );
}
