// 沙盘：一个项目一栋楼。建模在 building/scene.ts，这里管相机、输入、点选和楼层面板。
// 整栋楼看外立面；点一层（楼层面板或直接点楼），上面的楼层升起变淡，镜头推进去看这层的室内。
// 看楼的镜头在 building/orbitCamera.ts；第一人称（附身一个智能体在楼里走、坐电梯，进出时镜头飞进飞出）在 building/firstPerson.ts。
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import * as THREE from "three";
import { createFirstPerson, type FpHud } from "./building/firstPerson";
import { createOrbitCamera, reduced, type Cam } from "./building/orbitCamera";
import { RenderScheduler } from "./building/renderScheduler";
import { buildBuilding } from "./building/scene";
import type { BFloor, BLive, BMove, BState, BTrip, Building, PickInfo } from "./building/scene";
import { statusLabel } from "./StatusIcon";
import { Icon, useDismiss } from "./ui";
import { tr } from "./i18n";

export type { BFloor, BMove, BTrip };
type Sel = { seat: string } | { room: string } | { kb: true } | null;

/** 有鼠标和键盘的设备才给第一人称的入口（手机先不做）。 */
export const finePointer = () => typeof window !== "undefined" && !!window.matchMedia?.("(hover: hover) and (pointer: fine)").matches;
const isDark = () => {
  const t = document.documentElement.getAttribute("data-theme");
  if (t) return t === "dark";
  return !!window.matchMedia?.("(prefers-color-scheme: dark)").matches;
};
/** 跟着界面主题走：浅色是白天，深色是夜景。 */
function useNight() {
  const [night, setNight] = useState(isDark);
  useEffect(() => {
    const upd = () => setNight(isDark());
    const mq = window.matchMedia?.("(prefers-color-scheme: dark)");
    mq?.addEventListener?.("change", upd);
    const mo = new MutationObserver(upd);
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
    return () => {
      mq?.removeEventListener?.("change", upd);
      mo.disconnect();
    };
  }, []);
  return night;
}

export default function Building3D(props: {
  floors: BFloor[];
  states: Map<string, BState>;
  names: Map<string, string>;
  sel: Sel;
  moves: BMove[];
  trips: BTrip[];
  pending: number;
  onPickSeat: (key: string) => void;
  onPickRoom: (key: string) => void;
  onPickKB: () => void;
  onEmpty: () => void;
  /** 放在左上角、楼层按钮前面的控件（实时 / 回放） */
  lead?: ReactNode;
  /** 放在右上角、「⋯」前面的控件（面板开关） */
  trail?: ReactNode;
  /** 第一人称附身的是谁（座位 key，"commander" 是主智能体）；null = 没有 */
  fp?: string | null;
  onFp?: (key: string | null) => void;
  /** 第一人称时对着面前的人按 E。以后对话、下指令从这里接；现在是在右侧面板看他的详情。 */
  onInteract?: (key: string) => void;
}) {
  const host = useRef<HTMLDivElement>(null);
  const tipRef = useRef<HTMLDivElement>(null);
  const live = useRef(props);
  live.current = props;
  const night = useNight();
  const [err, setErr] = useState("");
  const [openI, setOpenI] = useState(-1);
  // 模型里的文字标签默认隐藏，选一次就记住
  const [labels, setLabelsState] = useState(() => {
    try {
      return localStorage.getItem("map.labels") === "1";
    } catch {
      return false;
    }
  });
  // 楼层列表也默认收起，用按钮展开，选一次就记住
  const [listOpen, setListOpenState] = useState(() => {
    try {
      return localStorage.getItem("map.floors") === "1";
    } catch {
      return false;
    }
  });
  const setListOpen = (v: boolean) => {
    setListOpenState(v);
    try {
      localStorage.setItem("map.floors", v ? "1" : "0");
    } catch {
      /* storage unavailable */
    }
  };
  // 右上角「⋯」菜单：环绕模式（镜头绕着大楼慢慢转）、显示文字
  const [menuOpen, setMenuOpen] = useState(false);
  const menuRef = useRef<HTMLDivElement>(null);
  const [orbit, setOrbit] = useState(false);
  const [hud, setHud] = useState<FpHud | null>(null);
  // 镜头正在飞进（或飞出）某个人的眼睛：这时不显示第一人称的界面，也不显示看整栋楼的控件
  const [flying, setFlying] = useState(false);
  const veilRef = useRef<HTMLDivElement>(null);
  // 第一人称时准星指着某人点一下（或按 E）弹出的菜单：变成他、看详情
  const [fpMenu, setFpMenu] = useState<string | null>(null);
  const fpMenuRef = useRef(fpMenu);
  fpMenuRef.current = fpMenu;
  useEffect(() => {
    if (!props.fp) setFpMenu(null);
  }, [props.fp]);
  // 右键小人弹出的菜单：附身、看详情
  const [ctx, setCtx] = useState<{ x: number; y: number; key: string } | null>(null);
  const ctxRef = useRef<HTMLDivElement>(null);
  useDismiss(!!ctx, ctxRef, () => setCtx(null), { wheel: true });
  useEffect(() => {
    if (ctx) ctxRef.current?.querySelector("button")?.focus();
  }, [ctx]);
  const fine = useMemo(finePointer, []);
  const orbitRef = useRef(orbit);
  orbitRef.current = orbit;
  useDismiss(menuOpen, menuRef, () => setMenuOpen(false));
  const labelsRef = useRef(labels);
  labelsRef.current = labels;
  const toggleLabels = () => {
    const v = !labels;
    setLabelsState(v);
    try {
      localStorage.setItem("map.labels", v ? "1" : "0");
    } catch {
      /* storage unavailable */
    }
  };
  const ctl = useRef<{
    open: (i: number) => void;
    invalidate: () => void;
    setLabels: (on: boolean) => void;
    centre: () => void;
    floorOfSeat: (k: string) => number;
    floorKeys: string[];
    enterFp: (seat: string, instant?: boolean) => void;
    exitFp: () => void;
    lock: () => void;
    ride: (to: number) => void;
    levels: { i: number; no: string; name: string }[];
  } | null>(null);
  // 只有楼层和座位变了才重建模型；状态和消息每帧读 live
  const sig = useMemo(() => props.floors.map((f) => `${f.key}:${f.name}:${f.seats.map((s) => `${s.key}@${s.name}@${s.role}`).join(",")}`).join("|"), [props.floors]);

  useEffect(() => {
    const el = host.current;
    if (!el) return;
    let renderer: THREE.WebGLRenderer;
    try {
      renderer = new THREE.WebGLRenderer({ antialias: true, alpha: true });
    } catch {
      setErr(tr("这个浏览器没有可用的 WebGL，看不了大楼。"));
      return;
    }
    renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2));
    renderer.outputColorSpace = THREE.SRGBColorSpace;
    renderer.toneMapping = THREE.ACESFilmicToneMapping;
    renderer.toneMappingExposure = night ? 1.15 : 1.1;
    renderer.shadowMap.enabled = true;
    renderer.shadowMap.type = THREE.PCFSoftShadowMap;
    el.appendChild(renderer.domElement);
    const font = getComputedStyle(document.body).fontFamily || "sans-serif";
    const b: Building = buildBuilding(live.current.floors, night, font, labelsRef.current);
    const camera = new THREE.PerspectiveCamera(32, 1, 0.5, 1200);
    const orbit = createOrbitCamera(camera, b.top);
    const { cam, home } = orbit;
    const animTo = (to: Cam) => {
      orbit.animTo(to);
      sched.invalidate();
    };

    // 打开的楼层：上面的楼层升起变淡，镜头只画这一层的室内
    let selected = -1;
    const floorView = (i: number): Cam => ({ theta: -0.32, phi: 0.74, r: 68, tx: 3, ty: b.floors[i].baseY, tz: 2 });
    const showFloor = (i: number) => {
      if (selected >= 0) camera.layers.disable(b.floors[selected].layer);
      selected = i;
      b.open(i);
      if (i >= 0) camera.layers.enable(b.floors[i].layer);
      setOpenI(i);
    };
    const open = (i: number) => {
      if (fpc.remember(i)) return; // 第一人称时选中别人不动镜头，退出时再打开那一层
      if (i === selected) return;
      showFloor(i);
      const to = i >= 0 ? floorView(i) : home;
      animTo(orbitRef.current ? { ...to, theta: cam.theta, tx: 0, tz: 0 } : to);
    };

    let last = performance.now();
    const frame = () => {
      const now = performance.now();
      const dt = Math.min(0.1, (now - last) / 1000);
      last = now;
      // 环绕模式：绕着当前的目标点（整栋楼或打开的那一层）转；拖动时、第一人称时停下
      let moving = orbit.tick(dt, orbitRef.current && !drag && !fpc.on);
      const inFp = fpc.on;
      const f = fpc.tick(dt);
      if (f.moving) moving = true;
      const p = live.current;
      const lv: BLive = { states: p.states, moves: p.moves, trips: p.trips, pending: p.pending, selSeat: p.sel && "seat" in p.sel ? p.sel.seat : null, fp: f.live };
      if (b.sync(lv, reduced() ? Math.min(1, dt * 2.2) : dt, selected)) moving = true;
      if (!inFp) orbit.apply();
      renderer.render(b.scene, camera);
      sched.setContinuous(moving);
    };
    const sched = new RenderScheduler(frame);
    const ovFov = () => ((el.clientWidth || 1) / (el.clientHeight || 1) < 1 ? 42 : 32);
    const resize = () => {
      const w = el.clientWidth || 1, h = el.clientHeight || 1;
      renderer.setSize(w, h, false);
      camera.aspect = w / h;
      camera.fov = fpc.on ? 70 : ovFov();
      camera.updateProjectionMatrix();
      sched.invalidate();
    };
    const dom = renderer.domElement;

    const fpc = createFirstPerson({
      b,
      camera,
      dom,
      orbit,
      floors: {
        selected: () => selected,
        open: showFloor,
        walkIn: () => {
          showFloor(-1);
          for (const fl of b.floors) camera.layers.enable(fl.layer);
        },
        walkOut: (i) => {
          for (const fl of b.floors) camera.layers.disable(fl.layer);
          selected = -1;
          showFloor(i);
        },
        view: floorView,
      },
      invalidate: () => sched.invalidate(),
      resize,
      overviewFov: ovFov,
      ui: {
        hud: setHud,
        flying: setFlying,
        menu: setFpMenu,
        menuOpen: () => fpMenuRef.current !== null,
        veil: (o) => {
          if (veilRef.current) veilRef.current.style.opacity = o > 0 ? o.toFixed(3) : "0";
        },
        hideTip: () => {
          if (tipRef.current) tipRef.current.hidden = true;
        },
        exit: () => live.current.onFp?.(null),
      },
    });
    const ro = new ResizeObserver(resize);
    ro.observe(el);
    resize();
    sched.start();

    // ---- 看楼时的输入：拖动、缩放、悬停提示、点选、右键菜单（第一人称的在 firstPerson.ts）
    const ray = new THREE.Raycaster();
    const pickAt = (cx: number, cy: number): PickInfo | null => {
      const r = dom.getBoundingClientRect();
      ray.setFromCamera(new THREE.Vector2(((cx - r.left) / r.width) * 2 - 1, -((cy - r.top) / r.height) * 2 + 1), camera);
      const hit = ray.intersectObjects(b.pickables(), false)[0];
      return (hit?.object.userData.pick as PickInfo | undefined) ?? null;
    };
    // 右键：先找小人（整栋楼时也找），再看是不是顶层（主智能体）
    const personAt = (cx: number, cy: number): string | null => {
      const r = dom.getBoundingClientRect();
      ray.setFromCamera(new THREE.Vector2(((cx - r.left) / r.width) * 2 - 1, -((cy - r.top) / r.height) * 2 + 1), camera);
      const hit = ray.intersectObjects(b.figurePicks(), false)[0];
      const p = hit?.object.userData.pick as PickInfo | undefined;
      if (p?.kind === "seat") return p.key;
      const q = pickAt(cx, cy);
      return q?.kind === "commander" ? "commander" : q?.kind === "seat" ? q.key : null;
    };
    const openCtx = (e: PointerEvent) => {
      const key = personAt(e.clientX, e.clientY);
      if (!key) return setCtx(null);
      const r = el.getBoundingClientRect();
      if (tipRef.current) tipRef.current.hidden = true;
      setCtx({ x: Math.min(e.clientX - r.left, r.width - 232), y: Math.min(e.clientY - r.top, r.height - 140), key });
    };
    let drag: { x: number; y: number; pan: boolean; moved: boolean } | null = null;
    const ptrs = new Map<number, { x: number; y: number }>();
    let pinch = 0;
    const onDown = (e: PointerEvent) => {
      if (fpc.on) return fpc.pointerDown(e);
      dom.setPointerCapture(e.pointerId);
      ptrs.set(e.pointerId, { x: e.clientX, y: e.clientY });
      if (ptrs.size === 2) {
        const [a, c] = [...ptrs.values()];
        pinch = Math.hypot(a.x - c.x, a.y - c.y);
      }
      drag = { x: e.clientX, y: e.clientY, pan: e.shiftKey || e.button === 2, moved: false };
    };
    const onMove = (e: PointerEvent) => {
      if (fpc.on) return;
      const tip = tipRef.current;
      if (ptrs.has(e.pointerId)) ptrs.set(e.pointerId, { x: e.clientX, y: e.clientY });
      if (ptrs.size === 2) {
        const [a, c] = [...ptrs.values()];
        const d = Math.hypot(a.x - c.x, a.y - c.y);
        if (pinch) orbit.zoom(pinch / Math.max(d, 1));
        pinch = d;
        if (drag) drag.moved = true;
        sched.invalidate();
        return;
      }
      if (drag) {
        const dx = e.clientX - drag.x, dy = e.clientY - drag.y;
        if (!drag.moved && Math.abs(dx) + Math.abs(dy) < 4) return;
        drag.moved = true;
        orbit.drag(dx, dy, drag.pan);
        drag.x = e.clientX;
        drag.y = e.clientY;
        if (tip) tip.hidden = true;
        sched.invalidate();
        return;
      }
      if (!tip || e.pointerType === "touch") return;
      const hit = pickAt(e.clientX, e.clientY);
      if (!hit) {
        tip.hidden = true;
        dom.style.cursor = "";
        return;
      }
      dom.style.cursor = "pointer";
      const p = live.current;
      let text = "";
      if (hit.kind === "seat") {
        const st = p.states.get(hit.key);
        text = `<b>${esc(p.names.get(hit.key) ?? hit.key)}</b> · ${st ? statusLabel[st.st] : ""}${st?.text ? tr("：{esc}", { esc: esc(st.text) }) : ""}`;
      } else if (hit.kind === "floor") text = `<b>${esc(p.floors.find((f) => f.key === hit.key)?.name ?? "")}</b>`;
      else if (hit.kind === "commander") text = tr("<b>顶层 · 主智能体</b>");
      else text = tr("<b>楼顶 · 知识库</b>");
      tip.innerHTML = text;
      const r = el.getBoundingClientRect();
      tip.style.left = `${e.clientX - r.left}px`;
      tip.style.top = `${e.clientY - r.top}px`;
      tip.hidden = false;
    };
    const onUp = (e: PointerEvent) => {
      if (fpc.on) return;
      ptrs.delete(e.pointerId);
      if (ptrs.size < 2) pinch = 0;
      const d = drag;
      drag = null;
      if (d && !d.moved && e.button === 2) return openCtx(e);
      if (!d || d.moved || e.button === 2) return;
      const hit = pickAt(e.clientX, e.clientY);
      const p = live.current;
      if (!hit) {
        if (selected >= 0) p.onEmpty();
        return;
      }
      if (hit.kind === "seat") p.onPickSeat(hit.key);
      else if (hit.kind === "floor") p.onPickRoom(hit.key);
      else if (hit.kind === "commander") p.onPickSeat("commander");
      else p.onPickKB();
    };
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      if (fpc.on) return;
      const d = e.deltaMode === 1 ? e.deltaY * 16 : e.deltaY;
      orbit.zoom(Math.exp(d * 0.0012));
      sched.invalidate();
    };
    const onDbl = () => !fpc.on && animTo(selected >= 0 ? floorView(selected) : home);
    const onCtx = (e: Event) => e.preventDefault();
    const onLeave = () => {
      if (tipRef.current) tipRef.current.hidden = true;
    };
    dom.addEventListener("pointerdown", onDown);
    dom.addEventListener("pointermove", onMove);
    dom.addEventListener("pointerup", onUp);
    dom.addEventListener("pointercancel", onUp);
    dom.addEventListener("pointerleave", onLeave);
    dom.addEventListener("wheel", onWheel, { passive: false });
    dom.addEventListener("dblclick", onDbl);
    dom.addEventListener("contextmenu", onCtx);
    dom.style.touchAction = "none";

    // 环绕时绕着楼（或打开的那一层）的正中转，楼在画面里不左右晃
    const centre = () => animTo({ ...cam, tx: 0, tz: 0 });
    ctl.current = {
      open,
      invalidate: () => sched.invalidate(),
      setLabels: b.setLabels,
      centre,
      floorOfSeat: b.floorOfSeat,
      floorKeys: b.floors.map((f) => f.key),
      enterFp: fpc.enter,
      exitFp: fpc.exit,
      lock: fpc.lock,
      ride: fpc.rideTo,
      levels: b.levels.map((l) => ({ i: l.i, no: l.no, name: l.name })),
    };
    // 重建后接着显示原来打开的那层
    const s0 = live.current.sel;
    const i0 = !s0 ? -1 : "seat" in s0 ? b.floorOfSeat(s0.seat) : "room" in s0 ? b.floors.findIndex((f) => f.key === s0.room) : -1;
    if (i0 >= 0) open(i0);
    else if (live.current.fp) orbit.apply();
    else {
      // 进场：楼一层层叠上去，镜头同时从远处、偏一点的角度推近到看整栋楼的位置（约 1.3 秒）
      b.intro();
      Object.assign(cam, { ...home, r: home.r * 1.35, phi: home.phi - 0.12, theta: home.theta - 0.35 });
      orbit.apply();
      orbit.animTo(home, 0.75);
      sched.invalidate();
    }
    // 重建（换主题、楼层变了）时接着附身
    if (live.current.fp) fpc.enter(live.current.fp, true);

    return () => {
      ctl.current = null;
      fpc.dispose();
      ro.disconnect();
      sched.dispose();
      dom.removeEventListener("pointerdown", onDown);
      dom.removeEventListener("pointermove", onMove);
      dom.removeEventListener("pointerup", onUp);
      dom.removeEventListener("pointercancel", onUp);
      dom.removeEventListener("pointerleave", onLeave);
      dom.removeEventListener("wheel", onWheel);
      dom.removeEventListener("dblclick", onDbl);
      dom.removeEventListener("contextmenu", onCtx);
      b.dispose();
      renderer.dispose();
      dom.remove();
    };
    // sig 代表楼层和座位；night 换主题时重建
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sig, night]);

  // 选中谁就打开谁的那一层；清空选中回到整栋楼
  useEffect(() => {
    const c = ctl.current;
    if (!c) return;
    const s = props.sel;
    const i = !s ? -1 : "seat" in s ? c.floorOfSeat(s.seat) : "room" in s ? c.floorKeys.indexOf(s.room) : -1;
    c.open(i);
  }, [props.sel]);
  useEffect(() => {
    ctl.current?.setLabels(labels);
    ctl.current?.invalidate();
  }, [labels]);
  useEffect(() => {
    if (orbit) ctl.current?.centre();
    ctl.current?.invalidate();
  }, [orbit]);
  useEffect(() => {
    const c = ctl.current;
    if (!c) return;
    if (props.fp) c.enterFp(props.fp);
    else c.exitFp();
  }, [props.fp]);
  // 数据变了画一帧
  useEffect(() => ctl.current?.invalidate(), [props.states, props.moves, props.trips, props.pending, props.sel]);

  const selSeat = props.sel && "seat" in props.sel ? props.sel.seat : null;
  const floorsTop = [...props.floors.map((f, i) => ({ key: f.key, name: f.name, no: `${i + 2}F`, room: true })), { key: "commander", name: tr("主智能体"), no: `${props.floors.length + 2}F`, room: false }].reverse();
  const stOf = (key: string, room: boolean) => {
    const seats = room ? props.floors.find((f) => f.key === key)?.seats.map((s) => s.key) ?? [] : ["commander"];
    const sts = seats.map((k) => props.states.get(k)?.st ?? "off");
    return sts.includes("stuck") ? "stuck" : sts.some((x) => ["work", "computer", "wait", "silent"].includes(x)) ? "on" : "";
  };
  return (
    <div className="bld3d" ref={host}>
      {err && <p className="dio-empty">{err}</p>}
      <div className="bld3d-tip" ref={tipRef} hidden />
      {ctx && (
        <div className="bld3d-ctx" ref={ctxRef} role="menu" aria-label={props.names.get(ctx.key) ?? tr("这个人")} style={{ left: ctx.x, top: ctx.y }}>
          <p className="bld3d-ctx-head">
            <b>{props.names.get(ctx.key) ?? (ctx.key === "commander" ? tr("主智能体") : "")}</b>
            {props.states.get(ctx.key) ? ` · ${statusLabel[props.states.get(ctx.key)!.st]}` : ""}
          </p>
          {fine && props.onFp && (
            <button type="button" role="menuitem" onClick={() => (setCtx(null), props.onFp?.(ctx.key))}>
              {tr("变成")} {props.names.get(ctx.key) ?? (ctx.key === "commander" ? tr("主智能体") : "TA")}{tr("（第一人称）")}
            </button>
          )}
          <button type="button" role="menuitem" onClick={() => (setCtx(null), props.onPickSeat(ctx.key))}>
            {tr("看详情")}
          </button>
        </div>
      )}
      <div className="bld3d-veil" ref={veilRef} aria-hidden="true" />
      <div className="bld3d-right" hidden={flying}>
      {fine && props.onFp && !props.fp && (
        <button type="button" className="btn small bld3d-go" onClick={() => props.onFp?.("commander")} title={tr("第一人称：变成主智能体，WASD 走、鼠标看")}>
          <Icon name="eye" size={15} />
          {tr("变成主智能体")}
        </button>
      )}
      {!props.fp && (
        <button
          type="button"
          className="btn small bld3d-orbit"
          aria-pressed={orbit}
          aria-label={tr("环绕模式")}
          title={orbit ? tr("环绕模式：开（镜头绕着大楼慢慢转），点一下停下") : tr("环绕模式：镜头绕着大楼慢慢转")}
          onClick={() => setOrbit(!orbit)}
        >
          <Icon name="orbit" size={16} />
        </button>
      )}
      {props.trail}
      <div className="bld3d-menu" ref={menuRef}>
        <button type="button" className="btn small bld3d-more" aria-haspopup="menu" aria-expanded={menuOpen} aria-label={tr("更多")} title={tr("更多")} onClick={() => setMenuOpen(!menuOpen)}>
          <Icon name="more" size={16} />
        </button>
        {menuOpen && (
          <div className="bld3d-menu-pop" role="menu">
            <button type="button" role="menuitemcheckbox" aria-checked={labels} onClick={toggleLabels}>
              <span className="chk" aria-hidden="true">{labels ? "✓" : ""}</span>
              {tr("显示文字")}
              <span className="muted small">{tr("楼层牌、区域名、人名")}</span>
            </button>
            {fine && props.onFp && (props.fp || (selSeat && selSeat !== "commander")) && (
              <>
                <div className="bld3d-menu-sep" role="separator" />
                {props.fp && (
                  <button type="button" role="menuitem" onClick={() => (setMenuOpen(false), props.onFp?.(null))}>
                    <span className="chk" aria-hidden="true" />
                    {tr("退出第一人称")}
                    <span className="muted small">{tr("回到看整栋楼")}</span>
                  </button>
                )}
                {selSeat && selSeat !== "commander" && selSeat !== props.fp && (
                  <button type="button" role="menuitem" onClick={() => (setMenuOpen(false), props.onFp?.(selSeat))}>
                    <span className="chk" aria-hidden="true" />
                    {tr("变成")}{props.names.get(selSeat) ?? tr("选中的人")}
                    <span className="muted small">{tr("第一人称，附身选中的这个人")}</span>
                  </button>
                )}
              </>
            )}
          </div>
        )}
      </div>
      </div>
      {hud && (
        <FpOverlay
          hud={hud}
          me={props.fp ? props.names.get(props.fp) ?? (props.fp === "commander" ? tr("主智能体") : "") : ""}
          facing={hud.facing ? `${props.names.get(hud.facing) ?? (hud.facing === "commander" ? tr("主智能体") : "")}${props.states.get(hud.facing) ? ` · ${statusLabel[props.states.get(hud.facing)!.st]}` : ""}` : ""}
          menu={fpMenu}
          menuName={fpMenu ? props.names.get(fpMenu) ?? (fpMenu === "commander" ? tr("主智能体") : "TA") : ""}
          levels={ctl.current?.levels ?? []}
          onExit={() => props.onFp?.(null)}
          onLock={() => ctl.current?.lock()}
          onRide={(to) => ctl.current?.ride(to)}
          onBecome={(key) => {
            setFpMenu(null);
            ctl.current?.lock(); // 这一下点击就是用户手势，顺手把鼠标锁回去
            props.onFp?.(key);
          }}
          onDetail={(key) => {
            setFpMenu(null);
            props.onInteract?.(key);
          }}
          onCancel={() => {
            setFpMenu(null);
            ctl.current?.lock();
          }}
        />
      )}
      <div className="bld3d-tools" hidden={!!hud || flying || !!props.fp}>
        {props.lead}
        <button type="button" className="btn small" aria-expanded={listOpen} aria-controls="bld3d-floors" onClick={() => setListOpen(!listOpen)} title={listOpen ? tr("收起楼层列表") : tr("展开楼层列表")}>
          {tr("楼层{p}", { p: openI >= 0 ? ` · ${floorsTop.find((f) => (f.room ? props.floors[openI]?.key === f.key : openI === props.floors.length))?.no ?? ""}` : "" })}
          <span className={`bld3d-caret${listOpen ? " up" : ""}`} aria-hidden="true" />
        </button>
        {openI >= 0 && (
          <button type="button" className="btn small" onClick={() => props.onEmpty()}>
            {tr("回到整栋楼")}
          </button>
        )}
      </div>
      <nav className="bld3d-floors" id="bld3d-floors" aria-label={tr("楼层")} hidden={!listOpen || !!hud || flying || !!props.fp}>
        <button type="button" aria-pressed={openI < 0} onClick={() => props.onEmpty()}>
          <span className="no">{tr("全")}</span>
          <span>{tr("整栋楼")}</span>
        </button>
        {floorsTop.map((f) => (
          <button key={f.key} type="button" aria-pressed={openI >= 0 && (f.room ? props.floors[openI]?.key === f.key : openI === props.floors.length)} onClick={() => (f.room ? props.onPickRoom(f.key) : props.onPickSeat("commander"))}>
            <span className="no">{f.no}</span>
            <span className="nm">{f.name}</span>
            <span className={`dot ${stOf(f.key, f.room)}`} />
          </button>
        ))}
        <button type="button" disabled>
          <span className="no">1F</span>
          <span>{tr("大堂 · 访客")}</span>
        </button>
      </nav>
      <ul className="dio-3d-sr">
        {props.floors.map((f, i) => (
          <li key={f.key}>
            {tr("{p} 楼 {name}：", { p: i + 2, name: f.name })}{f.seats.map((s) => `${props.names.get(s.key) ?? s.name}${statusLabel[props.states.get(s.key)?.st ?? "off"]}`).join(tr("，"))}
          </li>
        ))}
      </ul>
    </div>
  );
}

/** 第一人称时盖在画面上的东西：你是谁、在哪层、准星、面前的人、电梯按钮、操作说明。 */
function FpOverlay({
  hud,
  me,
  facing,
  menu,
  menuName,
  levels,
  onExit,
  onLock,
  onRide,
  onBecome,
  onDetail,
  onCancel,
}: {
  hud: FpHud;
  me: string;
  facing: string;
  menu: string | null;
  menuName: string;
  levels: { i: number; no: string; name: string }[];
  onExit: () => void;
  onLock: () => void;
  onRide: (to: number) => void;
  onBecome: (key: string) => void;
  onDetail: (key: string) => void;
  onCancel: () => void;
}) {
  return (
    <div className="bld3d-fp">
      <div className="bld3d-fp-bar">
        <span>
          {tr("你是")} <b>{me}</b> · {hud.where}
          {hud.tp ? tr(" · 第三人称") : ""}
        </span>
        <button type="button" className="btn small" onClick={onExit}>
          {tr("退出第一人称")}
        </button>
      </div>
      {menu ? (
        <div className="bld3d-fp-menu" role="menu" aria-label={menuName}>
          <p className="bld3d-ctx-head">{facing ? <b>{facing}</b> : <b>{menuName}</b>}</p>
          <button type="button" role="menuitem" autoFocus onClick={() => onBecome(menu)}>
            {tr("变成 {menuName}", { menuName })}
          </button>
          <button type="button" role="menuitem" onClick={() => onDetail(menu)}>
            {tr("看详情")}
          </button>
          <button type="button" role="menuitem" onClick={onCancel}>
            {tr("取消")}
          </button>
        </div>
      ) : hud.locked ? (
        <span className={`bld3d-fp-cross${hud.facing ? " on" : ""}`} aria-hidden="true" />
      ) : !hud.started ? (
        <button type="button" className="bld3d-fp-start" onClick={onLock}>
          <b>{tr("点画面开始")}</b>
          <span>{tr("鼠标会锁在画面里用来转视角，按 Esc 松开；松开后再按一次 Esc 退出第一人称。不想锁鼠标，也可以直接用键盘：WASD 走，← → 转身。")}</span>
        </button>
      ) : (
        <button type="button" className="bld3d-fp-free" onClick={onLock}>
          {tr("鼠标没锁定 · 点画面用鼠标转视角")}
        </button>
      )}
      {facing && !menu && (
        <p className="bld3d-fp-facing">
          <b>{facing}</b>
        </p>
      )}
      {(hud.lift >= 0 || hud.riding) && (
        <div className="bld3d-fp-lift" role="group" aria-label={tr("电梯")}>
          <span className="muted small">{hud.riding ? tr("电梯去 {riding}…", { riding: hud.riding }) : tr("电梯：按数字键或点楼层")}</span>
          {[...levels].reverse().map((l) => (
            <button key={l.i} type="button" disabled={!!hud.riding || l.i === hud.floor} aria-current={l.i === hud.floor ? "true" : undefined} onClick={() => onRide(l.i)}>
              <span className="no">{l.no}</span>
              {l.name}
            </button>
          ))}
        </div>
      )}
      <p className="bld3d-fp-keys">{tr("WASD 走 · 鼠标或 ← → 转身 · 空格跳 · Shift 跑 · V 换视角 · 电梯里按数字键换层 · Esc 松开鼠标")}</p>
    </div>
  );
}

const esc = (s: string) => s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c] ?? c);
