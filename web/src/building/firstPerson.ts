// 第一人称：附身一个智能体，WASD 走、鼠标看、空格跳，进核心筒的电梯按数字键换层；
// 进出时镜头飞进 / 飞出他的眼睛。走动和碰撞在 walker.ts，这里管附身的状态、键盘鼠标和镜头。
// 以后对话、下指令从准星菜单（ui.menu）接。
import * as THREE from "three";
import { camPos, reduced, type Cam, type OrbitCamera } from "./orbitCamera";
import type { BLive, Building } from "./scene";
import { EYE, backClear, feetAbs, forwardOf, levelOf, liftNear, ride, shaftAt, spawn, step, type Walker } from "./walker";

/** 第一人称时屏幕上要显示的东西。 */
export interface FpHud {
  where: string;
  started: boolean; // 点过画面或按过键之后，正中的「开始」卡片就收起来
  locked: boolean;
  tp: boolean;
  lift: number; // 站在哪部电梯里（-1 = 不在）
  riding: string; // 正在坐电梯去哪层
  floor: number;
  facing: string | null; // 面前是谁
}

/** 镜头飞进 / 飞出某人眼睛的一段：三次贝塞尔的四个点、看向哪里、视角从多大变到多大。 */
type Fly = { dir: "in" | "out"; t: number; dur: number; p: [THREE.Vector3, THREE.Vector3, THREE.Vector3, THREE.Vector3]; l0: THREE.Vector3; l1: THREE.Vector3; fov0: number; fov1: number; to?: Cam };
const flyLook = new THREE.Vector3();
const smooth = (x: number) => {
  const c = Math.min(1, Math.max(0, x));
  return c * c * (3 - 2 * c);
};
const MOVE = new Set(["KeyW", "KeyA", "KeyS", "KeyD", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "ShiftLeft", "ShiftRight"]);
const typing = (e: KeyboardEvent) => {
  const t = e.target as HTMLElement | null;
  return !!t?.closest?.("input, textarea, select, [contenteditable]");
};

export interface FpDeps {
  b: Building;
  camera: THREE.PerspectiveCamera;
  /** 画布：锁鼠标锁在它上面 */
  dom: HTMLElement;
  orbit: OrbitCamera;
  floors: {
    /** 现在打开着哪层（-1 = 整栋楼） */
    selected: () => number;
    /** 打开第 i 层：上面的楼层和屋顶升走 */
    open: (i: number) => void;
    /** 进楼：楼层全部落回原位，所有楼层的室内都画出来 */
    walkIn: () => void;
    /** 出楼：回到看楼时只画打开那层的室内，打开第 i 层 */
    walkOut: (i: number) => void;
    /** 看第 i 层时的镜头 */
    view: (i: number) => Cam;
  };
  invalidate: () => void;
  /** 按现在是不是第一人称重设视角和画布大小 */
  resize: () => void;
  /** 看楼时的视角 */
  overviewFov: () => number;
  ui: {
    hud: (h: FpHud | null) => void;
    flying: (on: boolean) => void;
    /** 准星菜单：打开（他的 key）或关上（null） */
    menu: (key: string | null) => void;
    menuOpen: () => boolean;
    /** 钻进眼睛时眼前暗一下：0–1 */
    veil: (opacity: number) => void;
    hideTip: () => void;
    /** 请外面把附身清掉（Esc 退出，或找不到这个人） */
    exit: () => void;
  };
}

export type FirstPerson = ReturnType<typeof createFirstPerson>;

export function createFirstPerson(d: FpDeps) {
  const { b, camera, dom, orbit, floors, ui } = d;
  // 附身谁、走到哪、按着哪些键；进来之前的镜头和打开的楼层，退出时还原
  const fp = {
    on: false,
    seat: "",
    w: null as Walker | null,
    tp: false,
    keys: new Set<string>(),
    jump: false,
    locked: false,
    unlockAt: 0,
    prevSel: -1,
    prevCam: { ...orbit.home } as Cam,
    facing: null as string | null,
    started: false,
    hud: "",
    fly: null as Fly | null,
  };

  const lock = () => {
    try {
      const r = dom.requestPointerLock() as unknown as Promise<void> | undefined;
      r?.catch?.(() => {});
    } catch {
      /* 浏览器不让锁鼠标：键盘照样能走 */
    }
  };
  const unlock = () => {
    if (document.pointerLockElement === dom) document.exitPointerLock();
  };
  // 准星指着人时（右键或 E）：放出鼠标，弹出他的菜单
  const aimMenu = () => {
    if (!fp.facing) return false;
    fp.keys.clear();
    unlock();
    ui.menu(fp.facing);
    return true;
  };

  // ---- 进出
  // 他眼睛的位置和正前方 6 米的那一点（镜头最后就停在这里、看着那里）
  const eyeOf = (w: Walker) => {
    const [fx, fz] = forwardOf(w.yaw);
    const cp = Math.cos(w.pitch), sp = Math.sin(w.pitch);
    const eye = new THREE.Vector3(w.x, feetAbs(w, b.levels) + EYE, w.z);
    return { eye, look: eye.clone().add(new THREE.Vector3(fx * cp * 6, sp * 6, fz * cp * 6)), fx, fz };
  };
  // 进第一人称：从现在的镜头飞进他的眼睛。从整栋楼（或别的楼层）飞进来时先把他那层打开，
  // 上面的楼层和屋顶升走，镜头从他身后上方落进去；落地时楼层再落回原位。
  const enter = (seat: string, instant = false) => {
    const sp = b.spawnOf(seat);
    if (!sp) {
      ui.exit();
      return;
    }
    const leaving = fp.fly?.dir === "out";
    const was = fp.on && !leaving; // 已经在第一人称里，换一个人
    if (!fp.on) {
      fp.prevSel = floors.selected();
      fp.prevCam = { ...orbit.cam };
    }
    const from = camera.position.clone();
    const fromLook = fp.on ? camera.getWorldDirection(new THREE.Vector3()).multiplyScalar(6).add(from) : new THREE.Vector3(orbit.cam.tx, orbit.cam.ty, orbit.cam.tz);
    const same = was && fp.w?.floor === sp.floor;
    fp.on = true;
    fp.seat = seat;
    fp.tp = false;
    fp.started = false;
    fp.keys.clear();
    fp.hud = "";
    b.inside(true);
    orbit.stop();
    fp.w = spawn(b.levels, sp.floor, sp.x, sp.z, sp.yaw);
    ui.hideTip();
    dom.style.cursor = "";
    // 重建（换主题）时直接到位
    if (instant) return land();
    const { eye, look, fx, fz } = eyeOf(fp.w);
    if (!same) floors.open(sp.floor);
    const rise = same ? 1.2 : 7, back = same ? 1.6 : 3.5;
    const c2 = eye.clone().add(new THREE.Vector3(-fx * back, rise, -fz * back));
    const c1 = from.clone().lerp(c2, 0.45).add(new THREE.Vector3(0, same ? 0.6 : 4, 0));
    fp.fly = { dir: "in", t: 0, dur: same ? 0.9 : Math.min(2.2, 1.3 + from.distanceTo(eye) / 150), p: [from, c1, c2, eye], l0: fromLook, l1: look, fov0: camera.fov, fov1: 70 };
    ui.hud(null);
    ui.flying(true);
    d.invalidate();
  };
  // 落进眼睛：楼层全部落回原位，所有楼层的室内都画出来，换成第一人称的广角
  const land = () => {
    fp.fly = null;
    floors.walkIn();
    camera.near = 0.05;
    ui.veil(0);
    ui.flying(false);
    d.resize();
  };
  // 退出第一人称：从眼睛往他身后上方飞出去，回到进来之前的镜头（进来前打开着哪层就回到那层）
  const exit = (instant = false) => {
    if (!fp.on || fp.fly?.dir === "out") return;
    const w = fp.w;
    fp.keys.clear();
    fp.hud = "";
    unlock();
    ui.hud(null);
    ui.menu(null);
    const to = fp.prevSel >= 0 ? floors.view(fp.prevSel) : { ...fp.prevCam };
    if (instant || !w) return leave(to);
    const from = camera.position.clone();
    const fromLook = camera.getWorldDirection(new THREE.Vector3()).multiplyScalar(6).add(from);
    const [fx, fz] = forwardOf(w.yaw);
    const lobby = w.floor < 0; // 大堂上面压着 2F，从大堂退着出去，不往上穿楼板
    if (!lobby) floors.open(w.floor);
    const c1 = from.clone().add(new THREE.Vector3(-fx * (lobby ? 8 : 3.5), lobby ? 1.5 : 7, -fz * (lobby ? 8 : 3.5)));
    const end = camPos(to);
    const c2 = end.clone().lerp(c1, 0.45).add(new THREE.Vector3(0, 4, 0));
    fp.fly = { dir: "out", t: 0, dur: Math.min(2.2, 1.3 + from.distanceTo(end) / 150), p: [from, c1, c2, end], l0: fromLook, l1: new THREE.Vector3(to.tx, to.ty, to.tz), fov0: camera.fov, fov1: d.overviewFov(), to };
    ui.flying(true);
    d.invalidate();
  };
  const leave = (to: Cam) => {
    fp.fly = null;
    fp.on = false;
    fp.w = null;
    b.inside(false);
    camera.near = 0.5;
    Object.assign(orbit.cam, to);
    floors.walkOut(fp.prevSel);
    ui.veil(0);
    ui.hud(null);
    ui.flying(false);
    d.resize();
  };
  // 站在电梯里时去第 to 层
  const rideTo = (to: number) => {
    const w = fp.w;
    if (!w || shaftAt(w, b.shafts) < 0) return;
    ride(w, b.levels, to);
    d.invalidate();
  };

  // ---- 每帧
  // 飞的那一段：镜头沿一条弧线飞，先看着原来看的地方，再转向他眼前；视角同时从看楼的长焦变成第一人称的广角
  const flyStep = (w: Walker, fly: Fly, dt: number): BLive["fp"] => {
    // 系统要求减少动态效果时不跳过，和楼层切换一样只把过渡缩短（快一半）
    fly.t = Math.min(1, fly.t + (dt / fly.dur) * (reduced() ? 1.5 : 1));
    const t = fly.t, k = t < 0.5 ? 4 * t * t * t : 1 - Math.pow(-2 * t + 2, 3) / 2, u = 1 - k;
    const [a, c1, c2, e] = fly.p;
    camera.position.set(0, 0, 0).addScaledVector(a, u * u * u).addScaledVector(c1, 3 * u * u * k).addScaledVector(c2, 3 * u * k * k).addScaledVector(e, k * k * k);
    const lk = fly.dir === "in" ? smooth(t / 0.8) : smooth((t - 0.2) / 0.8);
    camera.lookAt(flyLook.copy(fly.l0).lerp(fly.l1, lk));
    camera.fov = fly.fov0 + (fly.fov1 - fly.fov0) * (fly.dir === "in" ? k * k : 1 - u * u);
    const dist = camera.position.distanceTo(fly.dir === "in" ? e : a); // 离他的眼睛多远
    camera.near = Math.min(0.5, Math.max(0.05, dist * 0.02));
    camera.updateProjectionMatrix();
    // 钻进眼睛的那一下眼前暗一暗；飞出来时反过来，一开始暗一下
    const v = fly.dir === "in" ? (t - 0.8) / 0.2 : t / 0.2;
    ui.veil(v > 0 && v < 1 ? 0.75 * Math.sin(v * Math.PI) : 0);
    // 镜头离得远时看得见他本人，贴近脑袋时把他藏起来，免得看见脑袋里面
    const live = { seat: fp.seat, x: w.x, y: feetAbs(w, b.levels), z: w.z, yaw: w.yaw, walk: null, show: dist > 1.1, lift: -1, rideTo: null, liftY: levelOf(b.levels, w.floor).baseY, inside: false };
    if (t >= 1) {
      if (fly.dir === "in") land();
      else leave(fly.to ?? orbit.home);
    }
    return live;
  };
  // 走的那一段：按键走一步，摆好镜头，看准星指着谁，更新屏幕上的提示
  const walkStep = (w: Walker, dt: number): BLive["fp"] => {
    const kk = fp.keys;
    // ←→ 原地转身（没锁鼠标也能转），↑↓ 和 W/S 一样前后走
    w.yaw += ((kk.has("ArrowLeft") ? 1 : 0) - (kk.has("ArrowRight") ? 1 : 0)) * 2.2 * dt;
    step(w, { f: kk.has("KeyW") || kk.has("ArrowUp"), b: kk.has("KeyS") || kk.has("ArrowDown"), l: kk.has("KeyA"), r: kk.has("KeyD"), run: kk.has("ShiftLeft") || kk.has("ShiftRight"), jump: fp.jump }, b.levels, dt);
    fp.jump = false;
    const feet = feetAbs(w, b.levels);
    const [fx, fz] = forwardOf(w.yaw);
    const cp = Math.cos(w.pitch), sp = Math.sin(w.pitch);
    if (fp.tp) {
      // 第三人称：镜头在肩膀后上方，退到墙前为止
      const back = backClear(w, b.levels, 3.2, 0.4);
      camera.position.set(w.x - fx * cp * back, feet + EYE + 0.4 - sp * back, w.z - fz * cp * back);
      camera.lookAt(w.x + fx * cp * 2, feet + EYE + sp * 2, w.z + fz * cp * 2);
    } else {
      camera.position.set(w.x, feet + EYE, w.z);
      camera.rotation.set(w.pitch, w.yaw, 0, "YXZ");
    }
    const lift = shaftAt(w, b.shafts);
    const live = { seat: fp.seat, x: w.x, y: feet, z: w.z, yaw: w.yaw, walk: w.speed > 0.3 && w.y < 0.05 && !w.ride ? w.ph : null, show: fp.tp, lift: liftNear(w, b.shafts, 3), rideTo: w.ride ? w.ride.to : null, liftY: w.ride ? w.ride.abs : levelOf(b.levels, w.floor).baseY, inside: !!w.ride || lift >= 0 };
    // 准星指着谁：从镜头沿视线看出去，同一层、20 米以内、离视线不到半米的人里最近的那个
    let best: string | null = null, bestD = 20;
    if (!w.ride) {
      const o = camera.position, dx3 = fx * cp, dy3 = sp, dz3 = fz * cp;
      const base = levelOf(b.levels, w.floor).baseY;
      for (const q of b.people()) {
        if (q.key === fp.seat || q.floor !== w.floor) continue;
        const vx = q.x - o.x, vy = base + 1.0 - o.y, vz = q.z - o.z;
        const t = vx * dx3 + vy * dy3 + vz * dz3;
        if (t < 0.3 || t >= bestD) continue;
        const perp = Math.hypot(vx - dx3 * t, vy - dy3 * t, vz - dz3 * t);
        if (perp > 0.5 + t * 0.012) continue;
        best = q.key;
        bestD = t;
      }
    }
    fp.facing = ui.menuOpen() ? fp.facing : best;
    const L = w.ride ? b.levels.reduce((a, l) => (Math.abs(l.baseY - feet) < Math.abs(a.baseY - feet) ? l : a)) : levelOf(b.levels, w.floor);
    const h: FpHud = { where: `${L.no} ${L.name}`, started: fp.started, locked: fp.locked, tp: fp.tp, lift: w.ride ? -1 : lift, riding: w.ride ? levelOf(b.levels, w.ride.to).no : "", floor: w.floor, facing: fp.facing };
    const key = JSON.stringify(h);
    if (key !== fp.hud) {
      fp.hud = key;
      ui.hud(h);
    }
    return live;
  };
  /** 走一帧。live：给 scene.sync 的附身信息（不在第一人称时是 null）；moving：还要接着画。 */
  const tick = (dt: number): { live: BLive["fp"]; moving: boolean } => {
    const w = fp.on ? fp.w : null;
    if (!w) return { live: null, moving: false };
    return { live: fp.fly ? flyStep(w, fp.fly, dt) : walkStep(w, dt), moving: true };
  };

  // ---- 键盘、鼠标
  const onLock = () => {
    const was = fp.locked;
    fp.locked = document.pointerLockElement === dom;
    if (was && !fp.locked) {
      fp.unlockAt = performance.now();
      fp.keys.clear();
    }
    d.invalidate();
  };
  const onLook = (e: MouseEvent) => {
    const w = fp.w;
    if (!fp.on || !fp.locked || !w || fp.fly) return;
    w.yaw -= e.movementX * 0.0022;
    w.pitch = Math.max(-1.4, Math.min(1.4, w.pitch - e.movementY * 0.0022));
  };
  const onKey = (e: KeyboardEvent) => {
    if (!fp.on || fp.fly || typing(e) || e.ctrlKey || e.metaKey || e.altKey) return;
    const w = fp.w;
    if (e.code === "Escape") {
      if (ui.menuOpen()) {
        ui.menu(null); // 菜单开着时 Esc 只关菜单
        return;
      }
      // 锁着鼠标时 Esc 先松开鼠标（浏览器自己做），再按一次才退出
      if (!fp.locked && performance.now() - fp.unlockAt > 400) ui.exit();
      return;
    }
    if (ui.menuOpen()) return;
    fp.started = true;
    if (MOVE.has(e.code)) {
      fp.keys.add(e.code);
      if (e.code.startsWith("Arrow")) e.preventDefault();
    } else if (e.code === "Space") {
      e.preventDefault();
      if (!e.repeat) fp.jump = true;
    } else if (e.code === "KeyV" && !e.repeat) fp.tp = !fp.tp;
    else if (e.code === "KeyE" && !e.repeat) aimMenu();
    else if (w && /^Digit[1-9]$/.test(e.code)) rideTo(Number(e.code.slice(5)) - 2); // 1 = 大堂，2 = 2F……
    d.invalidate();
  };
  const onKeyUp = (e: KeyboardEvent) => fp.keys.delete(e.code);
  const onBlur = () => fp.keys.clear();
  document.addEventListener("pointerlockchange", onLock);
  document.addEventListener("mousemove", onLook);
  window.addEventListener("keydown", onKey);
  window.addEventListener("keyup", onKeyUp);
  window.addEventListener("blur", onBlur);

  return {
    get on() {
      return fp.on;
    },
    enter,
    exit: () => exit(),
    rideTo,
    /** 用户点了画面或「开始」：锁鼠标 */
    lock: () => {
      fp.started = true;
      lock();
    },
    /** 第一人称时在外面选中了某一层：先记下，退出时再打开那层。返回是否在第一人称里。 */
    remember(i: number): boolean {
      if (fp.on) fp.prevSel = i;
      return fp.on;
    },
    /** 第一人称时画布上按下鼠标：右键弹出准星指着的人的菜单（和看整栋楼时右键小人一样），左键锁鼠标。 */
    pointerDown(e: PointerEvent) {
      if (fp.fly) return;
      fp.started = true;
      if (ui.menuOpen()) return;
      if (e.button === 2) {
        aimMenu();
        return;
      }
      if (!fp.locked) lock();
    },
    tick,
    dispose() {
      unlock();
      document.removeEventListener("pointerlockchange", onLock);
      document.removeEventListener("mousemove", onLook);
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("keyup", onKeyUp);
      window.removeEventListener("blur", onBlur);
    },
  };
}
