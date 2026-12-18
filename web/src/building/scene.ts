// 沙盘大楼：一个项目一栋楼。一层一个团队，顶层是主智能体，楼顶机房是知识库，一楼大堂接待访客。
// 这里只管建模和每帧把数据摆上去；相机、输入、React 在 Building3D.tsx。
//
// 每样会动的东西都对应一种平台数据，没有数据就不动：
// - 小人：座位上的成员，躯干颜色 = 状态；在座位上一律坐着（卡住时脚下红圈、头上感叹号）；读知识库或 Skill 时走到资料角再走回来
// - 屏幕：同一层里成员之间的消息不画东西飞，发消息的人屏幕闪一下，收消息的人屏幕亮一下
// - 电梯：在中间的核心筒里，跨楼层的消息坐它。主智能体派活往下（蓝），汇报往上（绿），团队之间的消息（灰）
// - 风管：任务结束时白板归档进知识库，光从那一层送上楼顶；有人读知识库时楼顶风机转快
// - 楼板灯带：这层有人在干活亮蓝，有人卡住亮红；全部交付或空闲时不亮，空闲时关灯
import * as THREE from "three";
import type { AgentStatus } from "../timeline";
import { MOVE_C, ST_COLOR } from "./colors";
import type { Col, Level, Rect } from "./walker";
import { tr } from "../i18n";

export interface BSeat {
  key: string;
  name: string;
  role: string; // leader | member | solo | commander
}
export interface BFloor {
  key: string;
  name: string;
  solo?: boolean;
  seats: BSeat[];
}
/** 一条在路上的消息。from/to 是座位 key，或 "commander"、"kb"。p 从 0 到 1。 */
export interface BMove {
  key: string;
  kind: string; // mission | task | report | msg | archive
  from: string;
  to: string;
  p: number;
}
/** 一个人去资料角读知识库或 Skill 再回来，p 从 0 到 1。 */
export interface BTrip {
  key: string;
  seat: string;
  p: number;
}
export interface BState {
  st: AgentStatus;
  text?: string;
}
/** 第一人称：被附身的那个小人现在在哪、什么姿势、坐着哪部电梯。 */
export interface BFp {
  seat: string;
  x: number;
  y: number; // 脚的世界高度
  z: number;
  yaw: number;
  walk: number | null; // 走路的相位；站着时是 null
  show: boolean; // 第一人称时把自己藏起来，第三人称时显示
  lift: number; // 坐着的电梯（-1 = 没坐）
  rideTo: number | null; // 正在坐电梯去的楼层（-1 = 大堂）
  liftY: number; // 这部电梯该停的高度：你所在那层的地面，坐电梯时是你现在的高度（跳起来不算）
  inside: boolean; // 已经站进井道里（或正在坐）：轿厢直接在你脚下；只是走到门口时，轿厢按电梯的速度开过来
}
export interface BLive {
  states: Map<string, BState>;
  moves: BMove[];
  trips: BTrip[];
  pending: number;
  selSeat: string | null;
  fp?: BFp | null;
}
export interface PickInfo {
  kind: "seat" | "floor" | "commander" | "kb";
  key: string;
}

export const S = 30; // 楼层边长
export const H = 3.4; // 层高
export const BASE = 5; // 大堂高
const HALF = S / 2;
const WH = 2.2; // 室内隔墙高
const MAX_ROW = 6; // 一排最多几张工位
export const WALK = 1.4; // 米/秒


// ---------------------------------------------------------------- small helpers
type Mat = THREE.MeshStandardMaterial;
interface Kit {
  night: boolean;
  font: string;
  mats: Map<string, Mat>;
  owned: THREE.Material[];
  geos: THREE.BufferGeometry[];
  textures: THREE.Texture[];
  texts: THREE.Sprite[]; // 文字标签：默认隐藏，用按钮显示
  labelsOn: boolean;
  box: THREE.BoxGeometry;
}
function mat(k: Kit, color: number, o: THREE.MeshStandardMaterialParameters & { unique?: boolean } = {}): Mat {
  const { unique, ...rest } = o;
  const key = color + JSON.stringify(rest);
  if (!unique && k.mats.has(key)) return k.mats.get(key)!;
  const m = new THREE.MeshStandardMaterial({ color, roughness: 0.82, metalness: 0, ...rest });
  k.owned.push(m);
  if (!unique) k.mats.set(key, m);
  return m;
}
function box(k: Kit, parent: THREE.Object3D, w: number, h: number, d: number, x: number, y: number, z: number, m: THREE.Material, shadow = true) {
  const o = new THREE.Mesh(k.box, m);
  o.scale.set(w, h, d);
  o.position.set(x, y, z);
  o.castShadow = shadow;
  o.receiveShadow = true;
  parent.add(o);
  return o;
}
interface LabelStyle {
  color?: string;
  bg?: string | null;
  border?: string | null;
  weight?: number;
  signal?: boolean; // 不是文字标签（比如卡住的感叹号），不跟着显隐按钮走
}
function label(k: Kit, text: string, worldH: number, st: LabelStyle = {}) {
  const { color = "#1b2124", bg = "rgba(247,248,246,0.92)", border = "#1b2124", weight = 600, signal = false } = st;
  const px = 64, pad = 22;
  const c = document.createElement("canvas");
  const g = c.getContext("2d")!;
  const font = `${weight} ${px}px ${k.font}`;
  g.font = font;
  const w = Math.ceil(g.measureText(text).width) + pad * 2, h = Math.round(px + pad * 1.2);
  c.width = w;
  c.height = h;
  g.font = font;
  if (bg) {
    g.fillStyle = bg;
    g.fillRect(0, 0, w, h);
  }
  if (border) {
    g.strokeStyle = border;
    g.lineWidth = 4;
    g.strokeRect(2, 2, w - 4, h - 4);
  }
  g.fillStyle = color;
  g.textBaseline = "middle";
  g.fillText(text, pad, h / 2 + 3);
  const tex = new THREE.CanvasTexture(c);
  tex.colorSpace = THREE.SRGBColorSpace;
  tex.anisotropy = 4;
  k.textures.push(tex);
  const sm = new THREE.SpriteMaterial({ map: tex, depthTest: true, transparent: true });
  k.owned.push(sm);
  const s = new THREE.Sprite(sm);
  s.scale.set((worldH * w) / h, worldH, 1);
  if (!signal) {
    k.texts.push(s);
    s.visible = k.labelsOn;
  }
  return s;
}
const zoneStyle = (night: boolean): LabelStyle => (night ? { weight: 500, bg: "rgba(24,30,36,0.88)", border: "#5d6a72", color: "#d5dde2" } : { weight: 500, bg: "rgba(247,248,246,0.9)", border: "#9aa3a6", color: "#3b464c" });

// ---------------------------------------------------------------- figures
// 建筑模型里的比例人：真人比例、没有五官、一种中性色，状态色只涂在躯干上。
interface Figure {
  root: THREE.Group;
  pick: THREE.Mesh;
  torso: Mat;
  ring: THREE.Mesh;
  selRing: THREE.Mesh;
  bang: THREE.Sprite;
  name: THREE.Sprite;
  pose: (kind: "sit" | "stand" | "walk", ph?: number) => void;
  top: () => number;
}
function figGeos(k: Kit) {
  const limb = (r: number, h: number) => {
    const g = new THREE.CylinderGeometry(r, r * 0.9, h, 10);
    g.translate(0, -h / 2, 0);
    k.geos.push(g);
    return g;
  };
  const torso = new THREE.CylinderGeometry(0.17, 0.13, 0.58, 16), head = new THREE.SphereGeometry(0.125, 18, 14), foot = new THREE.BoxGeometry(0.1, 0.06, 0.22);
  const ring = new THREE.RingGeometry(0.34, 0.52, 28);
  k.geos.push(torso, head, foot, ring);
  return { thigh: limb(0.075, 0.44), shin: limb(0.062, 0.44), arm: limb(0.05, 0.56), torso, head, foot, ring };
}
type FigGeos = ReturnType<typeof figGeos>;
function figure(k: Kit, G: FigGeos, name: string, layer: number): Figure {
  const neutral = k.night ? 0xd6d1c7 : 0xf4f1ea;
  const root = new THREE.Group();
  root.userData.noCol = true;
  const limbMat = mat(k, neutral, { roughness: 0.62 });
  const mk = (g: THREE.BufferGeometry, m: THREE.Material) => {
    const o = new THREE.Mesh(g, m);
    o.castShadow = true;
    return o;
  };
  const pelvis = new THREE.Group();
  root.add(pelvis);
  const torsoMat = mat(k, ST_COLOR.idle, { roughness: 0.6, unique: true });
  const torso = mk(G.torso, torsoMat);
  torso.position.y = 0.31;
  pelvis.add(torso);
  const head = mk(G.head, limbMat);
  head.position.y = 0.75;
  pelvis.add(head);
  const legs = [-1, 1].map((sx) => {
    const hip = new THREE.Group();
    hip.position.set(sx * 0.085, 0, 0);
    pelvis.add(hip);
    hip.add(mk(G.thigh, limbMat));
    const knee = new THREE.Group();
    knee.position.y = -0.44;
    hip.add(knee);
    knee.add(mk(G.shin, limbMat));
    const foot = mk(G.foot, limbMat);
    foot.position.set(0, -0.44, -0.05);
    knee.add(foot);
    return { hip, knee };
  });
  const arms = [-1, 1].map((sx) => {
    const sh = new THREE.Group();
    sh.position.set(sx * 0.215, 0.55, 0);
    sh.rotation.z = sx * 0.06;
    pelvis.add(sh);
    sh.add(mk(G.arm, limbMat));
    return sh;
  });
  const ringMat = new THREE.MeshBasicMaterial({ color: 0xd2332b, side: THREE.DoubleSide, transparent: true, opacity: 0.9 });
  const selMat = new THREE.MeshBasicMaterial({ color: 0xf0b450, side: THREE.DoubleSide, transparent: true, opacity: 0.95 });
  k.owned.push(ringMat, selMat);
  const ring = new THREE.Mesh(G.ring, ringMat);
  ring.rotation.x = -Math.PI / 2;
  ring.position.y = 0.05;
  const selRing = new THREE.Mesh(G.ring, selMat);
  selRing.rotation.x = -Math.PI / 2;
  selRing.position.y = 0.06;
  selRing.scale.setScalar(1.25);
  const bang = label(k, "!", 0.55, { color: "#ffffff", bg: "#d2332b", border: null, weight: 700, signal: true });
  const nm = label(k, name, 0.34, { weight: 500, bg: k.night ? "rgba(24,30,36,0.85)" : "rgba(247,248,246,0.85)", border: null, color: k.night ? "#e3e8e9" : "#1b2124" });
  nm.layers.set(layer);
  root.add(ring, selRing, bang, nm);
  let cur: "sit" | "stand" | "walk" = "stand";
  const top = () => (cur === "sit" ? 1.62 : 2.0);
  const pose = (kind: "sit" | "stand" | "walk", ph = 0) => {
    cur = kind;
    if (kind === "sit") {
      pelvis.position.y = 0.5;
      for (const l of legs) {
        l.hip.rotation.x = Math.PI / 2;
        l.knee.rotation.x = -Math.PI / 2;
      }
      for (const a of arms) a.rotation.x = 1.05;
    } else if (kind === "walk") {
      const sw = Math.sin(ph);
      pelvis.position.y = 0.89 + Math.abs(Math.cos(ph)) * 0.03;
      legs[0].hip.rotation.x = sw * 0.5;
      legs[1].hip.rotation.x = -sw * 0.5;
      legs[0].knee.rotation.x = -Math.max(0, -sw) * 0.7;
      legs[1].knee.rotation.x = -Math.max(0, sw) * 0.7;
      arms[0].rotation.x = -sw * 0.45;
      arms[1].rotation.x = sw * 0.45;
    } else {
      pelvis.position.y = 0.89;
      for (const l of legs) {
        l.hip.rotation.x = 0;
        l.knee.rotation.x = 0;
      }
      for (const a of arms) a.rotation.x = 0;
    }
    nm.position.y = top();
    bang.position.y = top() + 0.2;
  };
  pose("sit");
  return { root, pick: torso, torso: torsoMat, ring, selRing, bang, name: nm, pose, top };
}

// ---------------------------------------------------------------- floors
interface SeatRig {
  key: string;
  grp: THREE.Group; // 座位所在的那层（附身走开后放回这里）
  floor: number;
  home: [number, number];
  fig: Figure;
  screen: THREE.Mesh | null;
  flash: number;
  out: [number, number][]; // 从座位走到资料角的路
}
export interface FloorRig {
  i: number;
  key: string;
  name: string;
  exec: boolean;
  g: THREE.Group;
  shell: THREE.Group;
  interior: THREE.Group;
  outer: THREE.Group;
  own: Mat[];
  glass: Mat;
  strip: THREE.Group;
  stripMat: Mat;
  tag: THREE.Sprite;
  proxy: THREE.Mesh;
  baseY: number;
  lift: number;
  liftTo: number;
  layer: number;
  seats: string[];
  lamp: THREE.PointLight | null;
  floorMat: Mat;
  state: string;
}

function floorShell(k: Kit, s: THREE.Group, sign: string, tone: number, layer: number) {
  const glassW = mat(k, k.night ? 0x6d7f8f : 0x9db7c4, { transparent: true, opacity: 0.28, roughness: 0.1 });
  const floorMat = mat(k, tone, { unique: true });
  holed(k, s, S, 0.04, S, 0.02, floorMat, false);
  holed(k, s, 14, 0.03, 14, 0.05, mat(k, k.night ? 0x666f7a : 0xcdd0ce), false);
  const wall = (axis: "x" | "z", fixed: number, from: number, to: number, doors: number[] = []) => {
    const cuts = [from, ...doors.flatMap((d) => [d - 0.8, d + 0.8]), to];
    for (let i = 0; i < cuts.length; i += 2) {
      const a = cuts[i], b = cuts[i + 1], len = b - a, mid = (a + b) / 2;
      if (len <= 0.01) continue;
      if (axis === "x") box(k, s, len, WH, 0.06, mid, WH / 2, fixed, glassW, false);
      else box(k, s, 0.06, WH, len, fixed, WH / 2, mid, glassW, false);
    }
  };
  // 外墙玻璃：只在点进这一层时显示（楼体外壳隐藏时补上）
  const outer = new THREE.Group();
  outer.visible = false;
  s.add(outer);
  for (const [w, d, x, z] of [[S, 0.06, 0, -HALF], [S, 0.06, 0, HALF], [0.06, S, -HALF, 0], [0.06, S, HALF, 0]] as const) box(k, outer, w, WH, d, x, WH / 2, z, glassW, false);
  coreBox(k, s, 2.6, 0, mat(k, k.night ? 0x76808b : 0xb7b2a8), glassW);
  const t = label(k, sign, 1.0, { weight: 700 });
  t.position.set(0, 3.6, 0);
  t.layers.set(layer);
  s.add(t);
  const zone = (text: string, x: number, y: number, z: number, h = 0.42) => {
    const z2 = label(k, text, h * 1.4, zoneStyle(k.night));
    z2.position.set(x, y, z);
    z2.layers.set(layer);
    s.add(z2);
  };
  return { wall, zone, outer, floorMat };
}
/** 核心筒：后半是实心的（楼梯、管井），前半是两部电梯的井道，朝前一面是玻璃，看得见轿厢上下。
 *  玻璃在两部电梯门口各留一个 1.4 米宽的门洞，第一人称时从这里进电梯。 */
const LIFT_X = [-1.75, 1.75], LIFT_Z = 2.1, DOOR = 0.7, DOOR_H = 2.2;
function coreBox(k: Kit, parent: THREE.Object3D, h: number, y0: number, wall: THREE.Material, glass: THREE.Material, fy = y0) {
  box(k, parent, 7, h, 4.2, 0, y0 + h / 2, -1.4, wall);
  for (const x of [-3.43, 0, 3.43]) box(k, parent, 0.14, h, 2.8, x, y0 + h / 2, 2.1, wall);
  const cuts = [-3.5, LIFT_X[0] - DOOR, LIFT_X[0] + DOOR, LIFT_X[1] - DOOR, LIFT_X[1] + DOOR, 3.5];
  for (let n = 0; n < cuts.length; n += 2) box(k, parent, cuts[n + 1] - cuts[n], h, 0.06, (cuts[n] + cuts[n + 1]) / 2, y0 + h / 2, 3.5, glass, false);
  // 门洞 2.2 米高，上面是门楣，候梯厅的楼层显示挂在门楣上（fy 是这层地面的高度）
  const top = y0 + h, lb = fy + DOOR_H;
  if (top > lb) for (const x of LIFT_X) box(k, parent, DOOR * 2, top - lb, 0.12, x, (top + lb) / 2, 3.5, wall);
}
/** 电梯井道在楼板上的洞：两部电梯连同中间的隔墙。楼板都在这里开洞，坐电梯时镜头不会穿过楼板。 */
const SHAFT = { x0: -3.5, x1: 3.5, z0: 0.7, z1: 3.5 };
/** 一块中间留出井道洞口的板（楼板、地面、大堂吊顶）：拆成洞口四周的几块。 */
function holed(k: Kit, parent: THREE.Object3D, w: number, h: number, d: number, y: number, m: THREE.Material, shadow = true) {
  const x0 = -w / 2, x1 = w / 2, z0 = -d / 2, z1 = d / 2;
  box(k, parent, SHAFT.x0 - x0, h, d, (x0 + SHAFT.x0) / 2, y, 0, m, shadow);
  box(k, parent, x1 - SHAFT.x1, h, d, (SHAFT.x1 + x1) / 2, y, 0, m, shadow);
  box(k, parent, SHAFT.x1 - SHAFT.x0, h, SHAFT.z0 - z0, 0, y, (z0 + SHAFT.z0) / 2, m, shadow);
  box(k, parent, SHAFT.x1 - SHAFT.x0, h, z1 - SHAFT.z1, 0, y, (SHAFT.z1 + z1) / 2, m, shadow);
}
function desk(k: Kit, s: THREE.Group, x: number, z: number) {
  box(k, s, 1.3, 0.06, 0.7, x, 0.74, z, mat(k, 0xc9a97e));
  box(k, s, 0.06, 0.72, 0.6, x - 0.6, 0.37, z, mat(k, 0xa98a60));
  box(k, s, 0.06, 0.72, 0.6, x + 0.6, 0.37, z, mat(k, 0xa98a60));
  return box(k, s, 0.6, 0.38, 0.04, x, 1.0, z - 0.2, mat(k, 0x2d3943, { roughness: 0.35, unique: true }));
}
function chair(k: Kit, s: THREE.Group, x: number, z: number) {
  const c = mat(k, k.night ? 0x5a636b : 0x4a535b);
  box(k, s, 0.5, 0.06, 0.5, x, 0.45, z, c);
  box(k, s, 0.5, 0.52, 0.06, x, 0.74, z + 0.26, c);
  box(k, s, 0.06, 0.42, 0.06, x, 0.21, z, mat(k, 0x7d868c), false);
}

/** 一个团队的楼层：后面工位，左边讨论桌和白板墙，右边文件室（团队 NAS），前左队长办公室，前右资料角。 */
function teamFloor(k: Kit, G: FigGeos, g: THREE.Group, f: BFloor, sign: string, layer: number, i: number, rigs: Map<string, SeatRig>) {
  const { wall, zone, outer, floorMat } = floorShell(k, g, sign, k.night ? 0x5c6570 : 0xece7dc, layer);
  wall("x", -7, -HALF, HALF, [-3.5, 3.5]);
  wall("x", 7, -HALF, HALF, [0]);
  wall("z", -7, -7, 7, [0]);
  wall("z", 7, -7, 7, [0]);
  wall("z", -3, 7, HALF, [10]);
  wall("z", 3, 7, HALF, [10]);
  const rug = (w: number, d: number, x: number, z: number, c: number) => box(k, g, w, 0.02, d, x, 0.07, z, mat(k, c), false);
  const leader = f.solo ? undefined : f.seats.find((s) => s.role === "leader");
  const crew = f.seats.filter((s) => s !== leader);
  // 工位：一排最多 6 张，最多两排
  const rows = [crew.slice(0, MAX_ROW), crew.slice(MAX_ROW, MAX_ROW * 2)];
  const homes = new Map<string, [number, number]>();
  const screens = new Map<string, THREE.Mesh>();
  rows.forEach((row, r) => {
    const dz = r === 0 ? -13.6 : -10.2;
    row.forEach((s, j) => {
      const x = -((row.length - 1) * 3.6) / 2 + j * 3.6;
      screens.set(s.key, desk(k, g, x, dz));
      homes.set(s.key, [x, dz + 0.95]);
    });
  });
  rug(Math.max(8, Math.min(crew.length, MAX_ROW) * 3.6 + 2), crew.length > MAX_ROW ? 7 : 3.4, 0, crew.length > MAX_ROW ? -11.2 : -12.6, k.night ? 0x6e6350 : 0xf1e6d2);
  zone(f.solo ? tr("工位 · 单智能体各做各的") : tr("工位 · 每人一台自己的电脑"), 0, 0.35, -7.8);
  // 讨论桌 + 白板墙
  const rt = new THREE.Mesh(new THREE.CylinderGeometry(1.2, 1.2, 0.08, 32), mat(k, 0xc9a97e));
  k.geos.push(rt.geometry);
  rt.position.set(-11, 0.74, 0);
  rt.castShadow = true;
  g.add(rt);
  box(k, g, 0.12, 0.7, 0.12, -11, 0.37, 0, mat(k, 0xa98a60));
  box(k, g, 0.05, 1.2, 4.2, -14.85, 1.4, 0, mat(k, 0xfbfcfd), false);
  zone(tr("讨论桌 · 白板墙"), -11, 0.35, 3.6);
  // 文件室 · 团队 NAS
  for (const z of [-2, 0, 2]) {
    box(k, g, 1.0, 2.0, 1.2, 13.6, 1.0, z, mat(k, 0x3a434b, { roughness: 0.5 }));
    for (let n = 0; n < 4; n++) box(k, g, 0.04, 0.06, 0.06, 13.08, 0.5 + n * 0.4, z + 0.35, mat(k, 0x4fd18b, { emissive: 0x2aa866, emissiveIntensity: 0.8 }), false);
  }
  zone(tr("文件室 · 团队 NAS"), 10.6, 0.35, 3.6);
  // 队长办公室
  rug(10, 6.4, -9, 11, k.night ? 0x6e6350 : 0xeee3c6);
  zone(f.solo ? tr("（单智能体没有队长）") : tr("队长办公室"), -9, WH + 0.5, 14.4);
  if (leader) {
    screens.set(leader.key, desk(k, g, -9, 10.6));
    homes.set(leader.key, [-9, 11.85]);
  }
  // 资料角 · Skill 与知识库
  for (const z of [9.4, 12.2]) {
    box(k, g, 0.5, 2.0, 2.4, 14.5, 1.0, z, mat(k, 0x8a6d3b));
    for (let n = 0; n < 4; n++) box(k, g, 0.52, 0.05, 2.42, 14.5, 0.35 + n * 0.5, z, mat(k, 0x6f5730), false);
  }
  box(k, g, 1.0, 0.5, 1.0, 11.6, 0.25, 11.6, mat(k, 0x6f8b7a));
  zone(tr("资料角 · Skill 与知识库"), 9, 0.35, 13.6);

  const SHELF: [number, number][] = [[-5.4, 5.4], [0, 5.4], [0, 8], [1.6, 10], [4.4, 10], [12.6, 10.6]];
  for (const s of f.seats) {
    const home = homes.get(s.key);
    if (!home) continue; // 超过两排的座位不画
    chair(k, g, home[0], home[1]);
    const fig = figure(k, G, s.name, layer);
    fig.root.position.set(home[0], 0, home[1]);
    fig.pick.userData.pick = { kind: "seat", key: s.key } satisfies PickInfo;
    g.add(fig.root);
    // 去资料角的路：出工位区的门 → 环形走廊 → 前面的入口 → 资料角
    const side = home[0] < 0 ? -1 : 1;
    const out: [number, number][] = s === leader
      ? [[-4.4, 10], [-1.6, 10], [1.6, 10], [4.4, 10], [12.6, 10.6]]
      : [[home[0], home[1] + 1.9], [side * 3.5, -8], [side * 3.5, -6.2], [side * 5.4, -5.4], [side * 5.4, 5.4], ...SHELF.slice(1)];
    rigs.set(s.key, { key: s.key, grp: g, floor: i, home, fig, screen: screens.get(s.key) ?? null, flash: 0, out });
  }
  return { outer, floorMat };
}

/** 顶层：主智能体。办公桌上的卡片是等你批准的事；档案柜是选人时查的模型档案；后墙是任务看板；右后是金库。 */
function execFloor(k: Kit, G: FigGeos, g: THREE.Group, sign: string, layer: number, i: number, rigs: Map<string, SeatRig>) {
  const { wall, zone, outer, floorMat } = floorShell(k, g, sign, k.night ? 0x6a6252 : 0xe9e2d2, layer);
  wall("x", 7, -HALF, HALF, [0]);
  box(k, g, 4.4, 0.08, 1.8, -7, 0.78, 10.4, mat(k, 0x8a6d3b));
  box(k, g, 0.12, 0.74, 1.4, -8.9, 0.37, 10.4, mat(k, 0x6f5730));
  box(k, g, 0.12, 0.74, 1.4, -5.1, 0.37, 10.4, mat(k, 0x6f5730));
  const screen = box(k, g, 0.7, 0.42, 0.04, -7, 1.06, 9.8, mat(k, 0x2d3943, { roughness: 0.35, unique: true }));
  zone(tr("主智能体的办公桌 · 等你批准的事放在桌上"), -7, WH + 0.6, 14.4);
  box(k, g, 3.2, 0.08, 1.6, 8, 0.74, 11, mat(k, 0xc9a97e));
  box(k, g, 0.12, 0.7, 1.2, 8, 0.37, 11, mat(k, 0xa98a60));
  zone(tr("你和主智能体对话"), 8, 0.35, 13.6);
  for (const z of [-3, -1, 1, 3]) box(k, g, 1.0, 1.6, 1.6, -13.8, 0.8, z, mat(k, 0x9a9184));
  zone(tr("模型档案 · 选人时查"), -11, 0.35, 4.6);
  box(k, g, 10, 1.6, 0.05, -4, 1.5, -14.85, mat(k, 0xfbfcfd), false);
  zone(tr("任务看板"), -4, 0.35, -11.6);
  box(k, g, 1.8, 1.8, 1.4, 12.6, 0.9, -11.6, mat(k, 0x5d666e, { metalness: 0.5, roughness: 0.35 }));
  zone(tr("金库 · 转账要你批准"), 10.6, 0.35, -8.6);
  chair(k, g, -7, 11.95);
  const fig = figure(k, G, tr("主智能体"), layer);
  fig.root.position.set(-7, 0, 11.95);
  fig.pick.userData.pick = { kind: "seat", key: "commander" } satisfies PickInfo;
  g.add(fig.root);
  rigs.set("commander", { key: "commander", grp: g, floor: i, home: [-7, 11.95], fig, screen, flash: 0, out: [] });
  // 待批准的卡片（最多摆 4 张）和台灯
  const cards = [0, 1, 2, 3].map((n) => box(k, g, 0.9, 0.05, 0.65, -8.4 + n * 1.1, 0.84, 10.6, mat(k, 0xf6d36b), false));
  const lamp = box(k, g, 0.45, 0.45, 0.45, -4.9, 1.05, 10.0, mat(k, 0xf0b450, { emissive: 0xf0b450, emissiveIntensity: 0, unique: true }), false);
  return { outer, floorMat, cards, lamp };
}

// ---------------------------------------------------------------- the building
export interface Building {
  scene: THREE.Scene;
  floors: FloorRig[];
  top: number;
  roofY: number;
  pickables: () => THREE.Object3D[];
  /** 右键菜单用：看得见的每个小人（整栋楼时也算，隔着玻璃也点得到） */
  figurePicks: () => THREE.Object3D[];
  sync: (live: BLive, dt: number, open: number) => boolean; // 返回是否还有东西在动
  setLabels: (on: boolean) => void;
  open: (i: number) => void;
  /** 进场：各层从上方落回原位、边落边变实，越高的层起点越高，像一层层叠上去 */
  intro: () => void;
  floorOfSeat: (key: string) => number;
  seatWorld: (key: string) => THREE.Vector3 | null;
  /** 第一人称用：每层能走的地方和挡路的东西（下标 0 是大堂），两部电梯的井道 */
  levels: Level[];
  shafts: Rect[];
  /** 附身这个人时从哪出发：楼层、位置、朝向 */
  spawnOf: (key: string) => { floor: number; x: number; z: number; yaw: number } | null;
  /** 楼里的人现在在哪（第一人称时看面前是谁） */
  people: () => { key: string; floor: number; x: number; z: number }[];
  /** 第一人称时在楼里：把室内的补光打开，天花板和墙不至于发黑 */
  inside: (on: boolean) => void;
  dispose: () => void;
}

export function buildBuilding(floorsIn: BFloor[], night: boolean, font: string, labelsOn = false): Building {
  const k: Kit = { night, font, mats: new Map(), owned: [], geos: [], textures: [], texts: [], labelsOn, box: new THREE.BoxGeometry(1, 1, 1) };
  k.geos.push(k.box);
  const G = figGeos(k);
  const scene = new THREE.Scene();
  if (night) scene.fog = new THREE.Fog(0x2a3448, 320, 640);
  scene.add(new THREE.HemisphereLight(night ? 0xa9bde0 : 0xffffff, night ? 0x46506a : 0xb9b2a2, night ? 1.5 : 0.7));
  const sun = new THREE.DirectionalLight(night ? 0xbccbee : 0xfff1dc, night ? 0.9 : 1.6);
  // 建筑阴影的老规矩：光从看图人身后、越过左肩照过来
  const th = -0.5;
  sun.position.set(Math.sin(th) - Math.cos(th), 1, Math.cos(th) + Math.sin(th)).normalize().multiplyScalar(110);
  sun.castShadow = true; // 蓝调时刻还有天光，楼和人都留影子
  sun.shadow.mapSize.set(2048, 2048);
  sun.shadow.bias = -0.0004;
  scene.add(sun);
  const fill = new THREE.DirectionalLight(0xdfe8ff, night ? 0.4 : 0.35);
  fill.position.set(40, 20, -30);
  scene.add(fill);

  const nF = floorsIn.length;
  const N = nF; // 顶层（主智能体）的楼层号
  const top = BASE + (nF + 1) * H;
  const RT = top + 3; // 楼顶机房地面
  const shadowSpan = Math.max(70, top * 1.4);
  Object.assign(sun.shadow.camera, { left: -shadowSpan, right: shadowSpan, top: shadowSpan, bottom: -shadowSpan, far: 400 });
  sun.shadow.camera.updateProjectionMatrix();

  // 地面、街道
  const ground = box(k, scene, 260, 0.4, 260, 0, -0.2, 0, mat(k, night ? 0x3d4655 : 0xeceae4), false);
  ground.receiveShadow = true;
  box(k, scene, 260, 0.02, 7, 0, 0.01, HALF + 10, mat(k, night ? 0x4a5463 : 0xb9bbb5), false);
  // 楼在地上的整块影子：沿阳光方向把楼体投到地上取凸包（玻璃楼也要读得出体量）
  const groundShadowMat = new THREE.MeshBasicMaterial({ color: 0x1b2124, transparent: true, opacity: 0.16, depthWrite: false });
  k.owned.push(groundShadowMat);
  const groundShadow = new THREE.Mesh(new THREE.BufferGeometry(), groundShadowMat);
  groundShadow.visible = true;
  scene.add(groundShadow);
  const castGround = (h: number) => {
    const d = sun.position.clone().normalize().multiplyScalar(-1);
    const pts: [number, number][] = [];
    for (const [x, z] of [[-HALF, -HALF], [HALF, -HALF], [HALF, HALF], [-HALF, HALF]]) {
      pts.push([x, z]);
      const kk = h / -d.y;
      pts.push([x + d.x * kk, z + d.z * kk]);
    }
    pts.sort((a, b) => a[0] - b[0] || a[1] - b[1]);
    const cross = (o: number[], a: number[], b: number[]) => (a[0] - o[0]) * (b[1] - o[1]) - (a[1] - o[1]) * (b[0] - o[0]);
    const lower: [number, number][] = [], upper: [number, number][] = [];
    for (const q of pts) {
      while (lower.length >= 2 && cross(lower[lower.length - 2], lower[lower.length - 1], q) <= 0) lower.pop();
      lower.push(q);
    }
    for (const q of [...pts].reverse()) {
      while (upper.length >= 2 && cross(upper[upper.length - 2], upper[upper.length - 1], q) <= 0) upper.pop();
      upper.push(q);
    }
    const hull = lower.slice(0, -1).concat(upper.slice(0, -1));
    groundShadow.geometry.dispose();
    groundShadow.geometry = new THREE.ShapeGeometry(new THREE.Shape(hull.map(([x, z]) => new THREE.Vector2(x, -z))));
    groundShadow.rotation.x = -Math.PI / 2;
    groundShadow.position.y = 0.05;
  };

  // 1F 大堂：访客登记（审计员、以后合作方派来的专员）
  const P2 = (S + 4) / 2;
  const frame = mat(k, night ? 0x5e6976 : 0x7d878d, { metalness: 0.5, roughness: 0.35 });
  const lobby = new THREE.Group();
  scene.add(lobby);
  box(k, lobby, S + 4, 0.2, S + 4, 0, 0.1, 0, mat(k, night ? 0x5a6470 : 0xe9e5dc));
  box(k, lobby, S + 4, BASE - 0.4, 0.3, 0, BASE / 2, -P2, mat(k, night ? 0x505a67 : 0xd8d4cb));
  box(k, lobby, 0.3, BASE - 0.4, S + 4, P2, BASE / 2, 0, mat(k, night ? 0x505a67 : 0xd8d4cb));
  const glassL = mat(k, night ? 0x6d7f8f : 0xa9c3cf, { transparent: true, opacity: night ? 0.3 : 0.16, roughness: 0.1 });
  box(k, lobby, S + 4, BASE - 0.4, 0.06, 0, BASE / 2, P2, glassL, false);
  box(k, lobby, 0.06, BASE - 0.4, S + 4, -P2, BASE / 2, 0, glassL, false);
  for (let x = -P2; x <= P2 + 0.01; x += 4) {
    box(k, lobby, 0.12, BASE - 0.4, 0.12, x, BASE / 2, P2, frame, false);
    box(k, lobby, 0.12, BASE - 0.4, 0.12, -P2, BASE / 2, x, frame, false);
  }
  holed(k, lobby, S + 4, 0.4, S + 4, BASE - 0.2, mat(k, night ? 0x56606c : 0xcfcbc2));
  coreBox(k, lobby, BASE - 0.2, 0.2, mat(k, night ? 0x76808b : 0xb7b2a8), glassL); // 一直通到 2F 楼板底下，井道是连着的
  box(k, lobby, 6, 1.1, 1.3, 4, 0.75, 11, mat(k, 0xe6e2d8));
  box(k, lobby, 4, 0.5, 1.2, -8, 0.45, 10, mat(k, 0x6f8b7a));
  const lobbyTag = label(k, tr("1F  大堂 · 访客登记"), 0.9, { weight: 700 });
  lobbyTag.position.set(-9, 3.4, HALF + 0.5);
  scene.add(lobbyTag);
  if (night) {
    const l = new THREE.PointLight(0xffe2b0, 60, 40, 2);
    l.position.set(0, BASE - 1, 10);
    scene.add(l);
  }

  // 楼层
  const rigs = new Map<string, SeatRig>();
  const defs = [...floorsIn.map((f) => ({ f, exec: false })), { f: { key: "commander", name: tr("主智能体"), seats: [] } as BFloor, exec: true }];
  let execBits: ReturnType<typeof execFloor> | null = null;
  const floors: FloorRig[] = defs.map(({ f, exec }, i) => {
    const g = new THREE.Group();
    g.position.y = BASE + i * H;
    scene.add(g);
    const own: Mat[] = [];
    const mm = (c: number, o: THREE.MeshStandardMaterialParameters = {}) => {
      const m = mat(k, c, { ...o, unique: true });
      own.push(m);
      return m;
    };
    const shell = new THREE.Group();
    g.add(shell);
    holed(k, shell, S, 0.3, S, -0.15, mm(night ? 0x6a7480 : 0xe7e4dd));
    // 核心筒从楼板底下算起，层与层之间的井道墙连成一片
    coreBox(k, shell, H, -0.3, mm(night ? 0x76808b : 0xb7b2a8), mm(night ? 0x8fa3b5 : 0x9db7c4, { transparent: true, opacity: 0.25, roughness: 0.1 }), 0);
    const glass = mm(night ? 0xffe7c2 : 0xa9c3cf, { transparent: true, opacity: night ? 0.3 : 0.14, roughness: 0.15, emissive: night ? 0xffcf86 : 0x000000, emissiveIntensity: night ? 0.18 : 0 });
    for (const [w, d, x, z] of [[S, 0.05, 0, HALF], [S, 0.05, 0, -HALF], [0.05, S, HALF, 0], [0.05, S, -HALF, 0]] as const) box(k, shell, w, H - 0.5, d, x, (H - 0.3) / 2, z, glass, false);
    const fr = mm(night ? 0x5e6976 : 0x7d878d, { metalness: 0.5, roughness: 0.35 }); // 这一层自己的窗框，跟着这层一起变淡
    for (let x = -HALF; x <= HALF + 0.01; x += 3) {
      box(k, shell, 0.08, H - 0.3, 0.1, x, (H - 0.3) / 2, HALF + 0.03, fr, false);
      box(k, shell, 0.08, H - 0.3, 0.1, x, (H - 0.3) / 2, -HALF - 0.03, fr, false);
      box(k, shell, 0.1, H - 0.3, 0.08, -HALF - 0.03, (H - 0.3) / 2, x, fr, false);
      box(k, shell, 0.1, H - 0.3, 0.08, HALF + 0.03, (H - 0.3) / 2, x, fr, false);
    }
    const stripMat = mm(0x2f6fd0, { emissive: 0x2f6fd0, emissiveIntensity: night ? 1.2 : 1.0 });
    const strip = new THREE.Group();
    shell.add(strip);
    for (const [w, d, x, z] of [[S + 0.4, 0.16, 0, HALF + 0.1], [S + 0.4, 0.16, 0, -HALF - 0.1], [0.16, S + 0.4, HALF + 0.1, 0], [0.16, S + 0.4, -HALF - 0.1, 0]] as const) box(k, strip, w, 0.5, d, x, -0.05, z, stripMat, false);
    shell.traverse((o) => {
      if ((o as THREE.Mesh).isMesh) o.castShadow = false;
    });
    const proxyMat = new THREE.MeshBasicMaterial({ visible: false });
    k.owned.push(proxyMat);
    const proxy = new THREE.Mesh(k.box, proxyMat);
    proxy.scale.set(S, H, S);
    proxy.position.set(0, H / 2, 0);
    proxy.userData.pick = (exec ? { kind: "commander", key: "commander" } : { kind: "floor", key: f.key }) satisfies PickInfo;
    g.add(proxy);
    const no = `${i + 2}F`;
    const tag = label(k, `${no}  ${f.name}`, 1.0, night ? { weight: 600, color: "#e9eef2", bg: "rgba(20,26,34,0.85)", border: null } : { weight: 600 });
    tag.position.set(-HALF - 4.5, H / 2, HALF);
    g.add(tag);
    const interior = new THREE.Group();
    g.add(interior);
    const layer = 1 + (i % 30);
    let outer: THREE.Group, floorMat: Mat;
    if (exec) {
      execBits = execFloor(k, G, interior, tr("{no} 主智能体", { no }), layer, i, rigs);
      ({ outer, floorMat } = execBits);
    } else ({ outer, floorMat } = teamFloor(k, G, interior, f, `${no} ${f.name}`, layer, i, rigs));
    let lamp: THREE.PointLight | null = null;
    if (night) {
      // three.js 的点光源按物理单位（坎德拉）算，层高 3.4 米的一盏灯要几十才够亮
      lamp = new THREE.PointLight(0xffe2b0, 80, 30, 2);
      lamp.position.set(0, 2.8, 0);
      interior.add(lamp);
    }
    return { i, key: exec ? "commander" : f.key, name: f.name, exec, g, shell, interior, outer, own, glass, strip, stripMat, tag, proxy, baseY: BASE + i * H, lift: 0, liftTo: 0, layer, seats: exec ? ["commander"] : f.seats.map((s) => s.key), lamp, floorMat, state: "" };
  });

  // 屋顶 + 机房（知识库）
  const roof = new THREE.Group();
  scene.add(roof);
  box(k, roof, S + 0.6, 3, S + 0.6, 0, top + 1.5, 0, mat(k, night ? 0x5c6672 : 0xcfcbc2));
  const steel = mat(k, night ? 0x7a8590 : 0xc3c7c9, { metalness: 0.4, roughness: 0.45 });
  const louver = mat(k, night ? 0x5f6a76 : 0x9aa1a5, { metalness: 0.3, roughness: 0.5 });
  for (const [w, d, x, z] of [[25, 0.12, 0, 10], [25, 0.12, 0, -10], [0.12, 20, 12.5, 0], [0.12, 20, -12.5, 0]] as const) for (let n = 0; n < 4; n++) box(k, roof, w, 0.14, d, x, RT + 0.3 + n * 0.35, z, louver, false);
  const fans: THREE.Group[] = [];
  const ringGeo = new THREE.CylinderGeometry(1.1, 1.1, 0.3, 24);
  k.geos.push(ringGeo);
  const unit = (x: number, z: number, w: number, d: number, text: string) => {
    box(k, roof, w, 2.4, d, x, RT + 1.2, z, steel);
    for (let n = 0; n < Math.floor(w / 3); n++) {
      const fx = x - w / 2 + 1.5 + n * 3;
      const r = new THREE.Mesh(ringGeo, mat(k, 0x2d3943, { roughness: 0.4 }));
      r.position.set(fx, RT + 2.55, z);
      roof.add(r);
      const blades = new THREE.Group();
      blades.position.set(fx, RT + 2.75, z);
      box(k, blades, 1.9, 0.05, 0.3, 0, 0, 0, mat(k, 0xb7bcc0), false);
      box(k, blades, 0.3, 0.05, 1.9, 0, 0, 0, mat(k, 0xb7bcc0), false);
      roof.add(blades);
      fans.push(blades);
    }
    const t = label(k, text, 0.85, { weight: 700 });
    t.position.set(x, RT + 3.9, z);
    roof.add(t);
  };
  unit(-5, -2.5, 9, 4.5, tr("知识库 · 教训"));
  unit(6.5, -2.5, 6, 4.5, "Skill");
  const kbTag = label(k, tr("楼顶 · 知识库（机房层）"), 1.0, { weight: 700 });
  kbTag.position.set(0, RT + 5.6, 4);
  roof.add(kbTag);
  const roofProxyMat = new THREE.MeshBasicMaterial({ visible: false });
  k.owned.push(roofProxyMat);
  const roofProxy = new THREE.Mesh(k.box, roofProxyMat);
  roofProxy.scale.set(S, 6, S);
  roofProxy.position.set(0, top + 3, 0);
  roofProxy.userData.pick = { kind: "kb", key: "kb" } satisfies PickInfo;
  roof.add(roofProxy);
  // 屋顶和楼层一样升起变淡、落下变实：给屋顶上的东西各自一份材质，淡入淡出时不影响楼里别处
  const roofOwn: THREE.Material[] = [];
  {
    const clones = new Map<THREE.Material, THREE.Material>();
    roof.traverse((o) => {
      if (o === roofProxy) return;
      const isSprite = (o as THREE.Sprite).isSprite;
      if (!(o as THREE.Mesh).isMesh && !isSprite) return;
      const holder = o as THREE.Mesh;
      const m0 = holder.material as THREE.Material;
      let c = clones.get(m0);
      if (!c) {
        c = isSprite ? m0 : m0.clone();
        if (c !== m0) k.owned.push(c);
        c.transparent = true;
        c.userData.base = c.opacity;
        c.needsUpdate = true;
        clones.set(m0, c);
        roofOwn.push(c);
      }
      holder.material = c;
    });
  }
  let roofLift = 0, roofLiftTo = 0;

  // 风管和电梯挂在楼外
  const ductX = 11, ductZ = HALF + 1.4;
  const duct = box(k, scene, 1.4, RT, 1.4, ductX, RT / 2, ductZ, steel);
  const pulse = box(k, scene, 1.7, 1.7, 1.7, ductX, RT, ductZ + 0.25, mat(k, 0x0b8a83, { emissive: 0x0b8a83, emissiveIntensity: 1.2 }), false);
  pulse.visible = false;
  const floorY = (i: number) => BASE + i * H + 0.2;
  const TOPY = floorY(N);
  const KIND_TAG: Record<string, [string, string]> = { down: [tr("派活"), "#2f6fd0"], up: [tr("汇报"), "#2e8b57"], msg: [tr("团队消息"), "#6b7480"] };
  // 电梯的楼层显示，照真实电梯的做法（ADA 2010 §407.4.8：轿厢里的显示装在门上方或按钮面板上方；
  // EN 81-70：显示在按钮面板上或上方，中心离地 1.6–1.8 米；每层候梯厅的门上方也有一块，告诉等电梯的人它在哪）
  const LV = ["1F", ...floors.map((fl) => `${fl.i + 2}F`)]; // 下标 0 是大堂
  const levelNo = (y: number) => {
    let best = 0, bd = Math.abs(y - 0.2);
    for (let i = 0; i <= N; i++) {
      const d = Math.abs(y - (BASE + i * H));
      if (d < bd) {
        bd = d;
        best = i + 1;
      }
    }
    return best;
  };
  const screen = (w: number, h: number) => {
    const c = document.createElement("canvas");
    c.width = w;
    c.height = h;
    const tex = new THREE.CanvasTexture(c);
    tex.colorSpace = THREE.SRGBColorSpace;
    tex.anisotropy = 4;
    k.textures.push(tex);
    const m = new THREE.MeshBasicMaterial({ map: tex, toneMapped: false });
    k.owned.push(m);
    return { c, g: c.getContext("2d")!, tex, m };
  };
  const plane = (w: number, h: number, m: THREE.Material) => {
    const g = new THREE.PlaneGeometry(w, h);
    k.geos.push(g);
    const o = new THREE.Mesh(g, m);
    o.userData.noCol = true;
    return o;
  };
  const AMBER = "#ffb238";
  const arrow = (g: CanvasRenderingContext2D, x: number, y: number, s: number, dir: number) => {
    if (!dir) return;
    g.beginPath();
    g.moveTo(x, y - dir * s);
    g.lineTo(x + s * 0.9, y + dir * s * 0.6);
    g.lineTo(x - s * 0.9, y + dir * s * 0.6);
    g.closePath();
    g.fill();
  };
  const drawDisp = (d: ReturnType<typeof screen>, no: string, dir: number) => {
    const { g, c } = d;
    g.fillStyle = "#101418";
    g.fillRect(0, 0, c.width, c.height);
    g.fillStyle = AMBER;
    arrow(g, 46, c.height / 2, 20, dir);
    g.font = `700 64px ${k.font}`;
    g.textAlign = "center";
    g.textBaseline = "middle";
    g.fillText(no, c.width / 2 + 22, c.height / 2 + 4);
    d.tex.needsUpdate = true;
  };
  // 按钮面板：上面是显示，下面一个楼层一个按钮，要去的那层亮着
  const drawCop = (d: ReturnType<typeof screen>, no: string, dir: number, lit: number | null) => {
    const { g, c } = d;
    g.fillStyle = "#aeb4b9";
    g.fillRect(0, 0, c.width, c.height);
    g.fillStyle = "#101418";
    g.fillRect(14, 14, c.width - 28, 64);
    g.fillStyle = AMBER;
    arrow(g, 36, 46, 12, dir);
    g.font = `700 40px ${k.font}`;
    g.textAlign = "center";
    g.textBaseline = "middle";
    g.fillText(no, c.width / 2 + 12, 48);
    const cols = LV.length > 7 ? 2 : 1, rows = Math.ceil(LV.length / cols);
    const top = 104, step = Math.min(44, (c.height - top - 10) / rows);
    LV.forEach((t, n) => {
      const r = Math.floor(n / cols), col = n % cols;
      const cx = cols === 1 ? c.width / 2 : c.width / 2 + (col === 0 ? -26 : 26);
      const cy = top + (rows - 1 - r) * step + step / 2;
      g.beginPath();
      g.arc(cx, cy, Math.min(17, step / 2 - 3), 0, Math.PI * 2);
      g.fillStyle = lit === n ? AMBER : "#d9dde0";
      g.fill();
      g.lineWidth = 3;
      g.strokeStyle = lit === n ? "#c97f10" : "#6b7378";
      g.stroke();
      g.fillStyle = "#1b2124";
      g.font = `700 ${Math.round(Math.min(20, step * 0.45))}px ${k.font}`;
      g.fillText(t.replace("F", ""), cx, cy + 1);
    });
    d.tex.needsUpdate = true;
  };
  // 电梯在中间的核心筒里：两部轿厢并排，隔着幕墙和井道的玻璃看得见它们上下
  const lifts = LIFT_X.map((x) => {
    const m = mat(k, 0xd9dee2, { unique: true, emissive: 0x000000, emissiveIntensity: 0.9 });
    const cab = box(k, scene, 3.0, 2.6, 2.4, x, TOPY + 1.3, LIFT_Z, m, false);
    const disp = screen(256, 96), cop = screen(128, 320);
    // 第一人称时坐的轿厢：照普通客梯做——不锈钢墙、后墙镜面、三面扶手、天花板灯、中分门。
    // 看整栋楼时不画它（那时用上面的方块轿厢，颜色表示送的是哪种消息）
    const car = new THREE.Group();
    car.visible = false;
    scene.add(car);
    const steelW = mat(k, 0xd3d7da, { metalness: 0.25, roughness: 0.42 }); // 场景里没有环境反射，金属感太强会发黑
    const z0 = LIFT_Z - 1.2, z1 = LIFT_Z + 1.2, x0 = x - 1.5, x1 = x + 1.5, CH = 2.6;
    box(k, car, 3.0, 0.05, 2.4, x, 0.025, LIFT_Z, mat(k, 0x6b655e, { roughness: 0.7 }), false); // 地面
    box(k, car, 3.0, 0.05, 2.4, x, CH, LIFT_Z, mat(k, 0xe9e8e4), false); // 吊顶
    box(k, car, 1.6, 0.02, 1.0, x, CH - 0.035, LIFT_Z, mat(k, 0xfff4dc, { emissive: 0xfff1d6, emissiveIntensity: 1.1 }), false); // 灯板
    box(k, car, 3.0, CH, 0.04, x, CH / 2, z0, steelW, false); // 后墙
    box(k, car, 2.2, 1.5, 0.01, x, 1.45, z0 + 0.025, mat(k, 0xc9d3d8, { metalness: 0.15, roughness: 0.12 }), false); // 镜子
    box(k, car, 0.04, CH, 2.4, x0, CH / 2, LIFT_Z, steelW, false); // 侧墙
    box(k, car, 0.04, CH, 2.4, x1, CH / 2, LIFT_Z, steelW, false);
    // 前墙：门两边各一块，门上一道门头
    box(k, car, 1.5 - DOOR, CH, 0.04, (x0 + x - DOOR) / 2, CH / 2, z1, steelW, false);
    box(k, car, 1.5 - DOOR, CH, 0.04, (x + DOOR + x1) / 2, CH / 2, z1, steelW, false);
    box(k, car, DOOR * 2, CH - DOOR_H, 0.04, x, (CH + DOOR_H) / 2, z1, steelW, false);
    // 扶手：后墙和两侧，离地 0.9 米
    const rail = mat(k, 0xe4e7e9, { metalness: 0.45, roughness: 0.25 });
    box(k, car, 2.6, 0.04, 0.04, x, 0.9, z0 + 0.09, rail, false);
    box(k, car, 0.04, 0.04, 1.4, x0 + 0.09, 0.9, LIFT_Z - 0.3, rail, false);
    box(k, car, 0.04, 0.04, 1.4, x1 - 0.09, 0.9, LIFT_Z - 0.3, rail, false);
    // 中分门：两扇，运行时关上，停稳后往两边打开
    const leafM = mat(k, 0xc4c9cd, { metalness: 0.3, roughness: 0.36 });
    const leaves = [-1, 1].map((d) => box(k, car, DOOR, DOOR_H, 0.03, x + d * DOOR / 2, DOOR_H / 2, z1 + 0.04, leafM, false));
    const over = plane(0.56, 0.21, disp.m);
    over.position.set(x, DOOR_H + 0.08, LIFT_Z + 1.15);
    over.rotation.y = Math.PI;
    car.add(over);
    const side = x < 0 ? 1 : -1;
    const panel = plane(0.42, 1.05, cop.m);
    panel.position.set(x + side * 1.47, 1.3, LIFT_Z + 0.7); // 面板上的显示中心离地约 1.73 米
    panel.rotation.y = side > 0 ? -Math.PI / 2 : Math.PI / 2;
    car.add(panel);
    // 每层候梯厅：门楣上一块，和轿厢门上方那块显示的一样
    const hall = (parent: THREE.Object3D, y: number) => {
      const o = plane(0.56, 0.21, disp.m);
      o.position.set(x, y, 3.57);
      parent.add(o);
    };
    hall(lobby, 0.2 + DOOR_H + 0.3);
    for (const fl of floors) hall(fl.interior, DOOR_H + 0.2);
    const tags = Object.fromEntries(Object.entries(KIND_TAG).map(([kk, [t, bg]]) => {
      const s = label(k, t, 0.9, { weight: 700, color: "#ffffff", bg, border: null });
      s.visible = false;
      scene.add(s);
      return [kk, s];
    })) as Record<string, THREE.Sprite>;
    return { x, cab, m, tags, y: TOPY, car, leaves, door: 0, disp, cop, py: TOPY, dir: 0, hold: 0, shown: "" };
  });
  const trimServices = (h: number | null) => {
    for (const m of [duct]) {
      if (m.userData.full === undefined) m.userData.full = m.scale.y;
      const hh = h == null ? (m.userData.full as number) : Math.min(m.userData.full as number, h);
      m.scale.y = Math.max(hh, 0.01);
      m.position.y = hh / 2;
      m.visible = hh > 0.1;
    }
  };

  // 第一人称的碰撞：楼层都落在原位时量一遍每层的家具和墙（大楼建好就不再变）
  scene.updateMatrixWorld(true);
  const bb = new THREE.Box3();
  const colsOf = (root: THREE.Object3D, base: number, skip: Set<THREE.Object3D>) => {
    const out: Col[] = [];
    const walk = (o: THREE.Object3D) => {
      if (skip.has(o) || o.userData.noCol) return;
      const m = o as THREE.Mesh;
      if (m.isMesh && (m.material as THREE.Material).visible !== false) {
        bb.setFromObject(m);
        const y0 = bb.min.y - base, y1 = bb.max.y - base;
        if (y1 >= 0.12) out.push({ x0: bb.min.x, x1: bb.max.x, z0: bb.min.z, z1: bb.max.z, y0, y1 }); // 地板、地毯这些贴地的不算
      }
      for (const c of o.children) walk(c);
    };
    walk(root);
    return out;
  };
  const levels: Level[] = [
    { i: -1, no: "1F", name: tr("大堂"), baseY: 0.2, ceil: BASE - 0.6, cols: colsOf(lobby, 0.2, new Set()) },
    ...floors.map((fl) => ({ i: fl.i, no: `${fl.i + 2}F`, name: fl.exec ? tr("主智能体") : fl.name, baseY: fl.baseY, ceil: H - 0.3, cols: colsOf(fl.g, fl.baseY, new Set<THREE.Object3D>([fl.proxy, fl.outer, fl.strip])) })),
  ];
  const shafts: Rect[] = LIFT_X.map((x) => ({ x0: x - 1.6, x1: x + 1.6, z0: 0.8, z1: 3.45 }));
  const spawnOf = (key: string) => {
    const r = rigs.get(key);
    if (!r) return null;
    // 从椅子后面站起来，面朝自己的桌子
    return { floor: r.floor, x: r.home[0], z: r.home[1] + 0.75, yaw: 0 };
  };
  const people = () => [...rigs.values()].filter((r) => r.fig.root.visible).map((r) => ({ key: r.key, floor: r.floor, x: r.fig.root.position.x, z: r.fig.root.position.z }));

  const seatWorld = (key: string) => {
    const r = rigs.get(key);
    if (!r) return null;
    const f = floors[r.floor];
    return new THREE.Vector3(r.fig.root.position.x, f.g.position.y + r.fig.top() - 0.25, r.fig.root.position.z);
  };
  const floorOfSeat = (key: string) => (key === "commander" ? N : rigs.get(key)?.floor ?? -1);
  const floorOfEnd = (key: string) => (key === "kb" ? N + 1 : floorOfSeat(key));

  // 夜里点进一层时把这层的灯打开，室内看得清
  const roomLight = new THREE.HemisphereLight(0xfff6e8, 0xcfc8b8, 1.1);
  roomLight.visible = false;
  scene.add(roomLight);
  let selected = -1;
  let walking = false;
  const inside = (on: boolean) => {
    walking = on;
    roomLight.visible = on || (night && selected >= 0);
  };
  for (const fl of floors)
    for (const m of fl.own) {
      m.transparent = true;
      m.userData.base = m.opacity;
      m.needsUpdate = true;
    }
  // 打开一层：上面的楼层和屋顶一起边升起边变淡；电梯井和风管跟着缩到这一层（都在 sync 里逐帧算）。
  // 收起：它们一起边落下边变实，电梯井和风管跟着长回去；全部落稳后再放回电梯和楼层牌。
  let settling = false;
  let svcH = RT, svcTo = RT; // 电梯井、风管现在的高度和要去的高度
  trimServices(RT);
  const settle = () => {
    settling = false;
    castGround(top + 3);
    for (const fl of floors) fl.tag.visible = k.labelsOn;
  };
  const open = (i: number) => {
    selected = i;
    roomLight.visible = walking || (night && i >= 0);
    for (const fl of floors) {
      fl.liftTo = i >= 0 && fl.i > i ? 50 : 0;
      fl.shell.visible = fl.i !== i;
      fl.outer.visible = fl.i === i;
      if (i >= 0) fl.tag.visible = false;
    }
    roofLiftTo = i >= 0 ? 50 : 0;
    svcTo = i >= 0 ? BASE + i * H : RT;
    if (i >= 0) {
      settling = false;
      castGround(BASE + (i + 1) * H);
    } else if (floors.every((fl) => fl.lift < 0.05) && roofLift < 0.05) settle();
    else settling = true;
  };
  open(-1);
  // 进场的节奏：每层比下面一层晚 INTRO_STEP 秒出发，用 INTRO_DUR 秒从 INTRO_H 米高处落到位，
  // 边落边变实；没轮到的层先不显示，屋顶最后落下。introT 是进场走到了第几秒，-1 = 不在进场
  const INTRO_STEP = 0.09, INTRO_DUR = 0.6, INTRO_H = 30;
  let introT = -1;
  const introLift = (n: number) => {
    const p = Math.min(1, Math.max(0, (introT - n * INTRO_STEP) / INTRO_DUR));
    return INTRO_H * Math.pow(1 - p, 3); // 先快后慢地落定
  };
  const intro = () => {
    introT = 0;
    for (const fl of floors) {
      fl.lift = INTRO_H;
      fl.liftTo = 0;
      fl.tag.visible = false;
      fl.g.visible = false;
    }
    roofLift = INTRO_H;
    roofLiftTo = 0;
    roof.visible = false;
    settling = true; // 全部落稳后放回楼层牌、电梯和阴影（settle）
  };
  // 显隐文字标签：静态的直接切；楼层牌、人名、电梯牌每次按当前状态重算
  const setLabels = (on: boolean) => {
    k.labelsOn = on;
    for (const t of k.texts) t.visible = on;
    open(selected);
  };

  const fanSpin = { boost: 0 };
  const ease = (p: number) => (p < 0.5 ? 2 * p * p : 1 - Math.pow(-2 * p + 2, 2) / 2);
  const pathLen = (pts: [number, number][]) => {
    let l = 0;
    for (let n = 1; n < pts.length; n++) l += Math.hypot(pts[n][0] - pts[n - 1][0], pts[n][1] - pts[n - 1][1]);
    return l;
  };
  const along = (pts: [number, number][], d: number): [number, number, number] => {
    for (let n = 1; n < pts.length; n++) {
      const a = pts[n - 1], b = pts[n], l = Math.hypot(b[0] - a[0], b[1] - a[1]);
      if (d <= l) {
        const u = l ? d / l : 0;
        return [a[0] + (b[0] - a[0]) * u, a[1] + (b[1] - a[1]) * u, Math.atan2(-(b[0] - a[0]), -(b[1] - a[1]))];
      }
      d -= l;
    }
    const b = pts[pts.length - 1];
    return [b[0], b[1], 0];
  };

  const sync = (live: BLive, dt: number, _openI: number): boolean => {
    let moving = false;
    if (introT >= 0) {
      introT += dt;
      moving = true;
    }
    // 楼层升起 / 落回（进场时按进场的节奏落）
    for (const fl of floors) {
      if (introT >= 0) {
        fl.g.visible = introT >= fl.i * INTRO_STEP;
        fl.lift = introLift(fl.i);
      } else {
        const d = fl.liftTo - fl.lift;
        if (Math.abs(d) > 0.05) moving = true;
        fl.lift = Math.abs(d) < 0.05 ? fl.liftTo : fl.lift + d * Math.min(1, dt * 4);
      }
      fl.g.position.y = fl.baseY + fl.lift;
      const kf = Math.min(1, fl.lift / 50);
      for (const m of fl.own) {
        const base = m.userData.base as number;
        m.opacity = base + (0.06 - base) * kf;
        m.depthWrite = kf < 0.5;
      }
      fl.interior.visible = kf < 0.35;
    }
    // 屋顶跟楼层一样升降、淡入淡出
    {
      if (introT >= 0) roofLift = introLift(floors.length);
      else {
        const d = roofLiftTo - roofLift;
        if (Math.abs(d) > 0.05) moving = true;
        roofLift = Math.abs(d) < 0.05 ? roofLiftTo : roofLift + d * Math.min(1, dt * 4);
      }
      roof.position.y = roofLift;
      const kr = Math.min(1, roofLift / 50);
      for (const m of roofOwn) {
        const base = m.userData.base as number;
        m.opacity = base + (0.06 - base) * kr;
        m.depthWrite = kr < 0.5;
      }
      roof.visible = kr < 0.98 && (introT < 0 || introT >= floors.length * INTRO_STEP);
    }
    // 屋顶也落定了：进场结束，楼层都已在原位（lift 为 0），下面照常 settle
    if (introT >= 0 && introT >= floors.length * INTRO_STEP + INTRO_DUR) {
      introT = -1;
      for (const fl of floors) fl.g.visible = true;
    }
    // 电梯井和风管逐渐伸缩
    if (Math.abs(svcTo - svcH) > 0.02) {
      const d = svcTo - svcH;
      svcH = Math.abs(d) < 0.05 ? svcTo : svcH + d * Math.min(1, dt * 4);
      trimServices(svcH);
      moving = true;
    }
    if (settling && floors.every((fl) => fl.lift < 0.05) && roofLift < 0.05) settle();
    // 人：状态、姿势、走去资料角
    const trips = new Map(live.trips.map((t) => [t.seat, t.p]));
    for (const r of rigs.values()) {
      const s = live.states.get(r.key)?.st ?? "off";
      const f = r.fig;
      f.root.visible = s !== "off";
      f.torso.color.setHex(ST_COLOR[s]);
      f.ring.visible = s === "stuck";
      f.bang.visible = s === "stuck";
      f.name.visible = k.labelsOn && s !== "stuck";
      f.selRing.visible = live.selSeat === r.key;
      const tp = trips.get(r.key);
      const me = live.fp && live.fp.seat === r.key ? live.fp : null;
      if (me) {
        // 被附身：跟着键盘走，换层时一起坐电梯（挂在场景上，用世界坐标）
        if (f.root.parent !== scene) scene.add(f.root);
        f.root.position.set(me.x, me.y, me.z);
        f.root.rotation.y = me.yaw;
        f.root.visible = me.show;
        f.pose(me.walk === null ? "stand" : "walk", me.walk ?? 0);
        moving = true;
      } else if (f.root.parent !== r.grp) r.grp.add(f.root);
      if (me) {
        /* 上面已经摆好 */
      } else if (tp !== undefined && r.out.length && s !== "stuck") {
        // 去：0–0.42，读：0.42–0.58，回：0.58–1
        const path: [number, number][] = [r.home, ...r.out];
        const L = pathLen(path);
        const goP = Math.min(1, tp / 0.42), backP = tp > 0.58 ? (tp - 0.58) / 0.42 : 0;
        const d = tp <= 0.42 ? goP * L : tp <= 0.58 ? L : L * (1 - backP);
        const [x, z, rot] = along(path, d);
        f.root.position.set(x, 0, z);
        const walking = tp <= 0.42 || tp > 0.58;
        f.root.rotation.y = walking ? (tp > 0.58 ? rot + Math.PI : rot) : f.root.rotation.y;
        f.pose(walking ? "walk" : "stand", tp * L * 4.5);
        moving = true;
      } else {
        f.root.position.set(r.home[0], 0, r.home[1]);
        f.root.rotation.y = 0;
        // 在自己的座位上一律坐着；站着只在走路和在资料角读资料时
        f.pose("sit");
      }
      if (r.flash > 0) {
        r.flash -= dt;
        moving = true;
        if (r.flash <= 0 && r.screen) (r.screen.material as Mat).emissiveIntensity = 0;
      }
    }
    // 楼层状态：灯带和灯光
    for (const fl of floors) {
      const sts = fl.seats.map((key) => live.states.get(key)?.st ?? "off");
      const state = sts.some((x) => x === "stuck") ? "stuck" : sts.some((x) => ["work", "computer", "wait", "silent"].includes(x)) ? "run" : sts.some((x) => x === "done") ? "done" : "idle";
      if (state !== fl.state) {
        fl.state = state;
        fl.strip.visible = state === "run" || state === "stuck";
        const c = state === "stuck" ? 0xd2332b : 0x2f6fd0;
        fl.stripMat.color.setHex(c);
        fl.stripMat.emissive.setHex(c);
        const lit = state !== "idle" || fl.exec;
        if (night) {
          // 夜里像真的写字楼：开灯的楼层玻璃是透明的，看得见里面的人；关灯的楼层是暗的
          fl.glass.color.setHex(lit ? 0xffe7c2 : 0x5a6b80);
          fl.glass.emissive.setHex(lit ? 0xffcf86 : 0x000000);
          fl.glass.emissiveIntensity = lit ? 0.18 : 0;
          fl.glass.userData.base = lit ? 0.3 : 0.6;
          fl.floorMat.emissive.setHex(0x7a6440);
          fl.floorMat.emissiveIntensity = lit ? (state === "done" ? 0.45 : 0.75) : 0;
        } else {
          fl.glass.color.setHex(lit ? 0xa9c3cf : 0xc9cfd2);
          fl.glass.userData.base = lit ? 0.14 : 0.88;
        }
        if (fl.lamp) fl.lamp.intensity = lit ? 80 : 0;
      }
    }
    // 待批准的卡片
    if (execBits) {
      const b = execBits as ReturnType<typeof execFloor>;
      b.cards.forEach((c, n) => (c.visible = n < Math.min(4, live.pending)));
      (b.lamp.material as Mat).emissiveIntensity = live.pending ? 1 : 0;
    }
    // 消息：同层只让两个人的屏幕各闪一下，跨层坐电梯，归档走风管
    const cross: BMove[] = [];
    let duct0: { from: number; p: number } | null = null;
    const flashOf = (key: string, kind: string) => {
      const r = rigs.get(key);
      if (!r?.screen) return;
      const m = r.screen.material as Mat;
      m.emissive.setHex(MOVE_C[kind] ?? MOVE_C.msg);
      m.emissiveIntensity = 1.1;
      r.flash = 0.6;
    };
    for (const m of live.moves) {
      if (m.p < 0 || m.p > 1) continue;
      const a = floorOfEnd(m.from), b = floorOfEnd(m.to);
      if (a < 0 || b < 0) continue;
      if (m.to === "kb") {
        if (!duct0 || m.p > duct0.p) duct0 = { from: a, p: m.p };
        continue;
      }
      if (a !== b) cross.push(m);
      // 发出时发件人的屏幕闪，快到时收件人的屏幕亮（跨层的也一样）
      if (m.p < 0.15) flashOf(m.from, m.kind);
      if (m.p > 0.85) flashOf(m.to, m.kind);
      moving = true;
    }
    // 电梯：最多两部，取最早出发的两条跨层消息
    cross.sort((x, y) => (x.key < y.key ? -1 : 1));
    lifts.forEach((L, n) => {
      const mine = live.fp && live.fp.lift === n ? live.fp : null;
      const m = mine ? undefined : cross[n];
      let want = L.y, kind: string | null = null;
      if (mine) {
        // 你叫来或坐着的这部电梯，不再送消息。它只按楼层停靠，不跟着人跳起来、走动
        const to = mine.liftY - 0.05;
        if (mine.inside) L.y = to;
        else {
          const dd = to - L.y, sp2 = 8 * dt;
          L.y = Math.abs(dd) <= sp2 ? to : L.y + Math.sign(dd) * sp2;
          if (Math.abs(dd) > 0.01) moving = true;
        }
        want = L.y;
      } else if (m) {
        const a = floorOfEnd(m.from), b = floorOfEnd(m.to);
        want = floorY(Math.min(a, N)) + (floorY(Math.min(b, N)) - floorY(Math.min(a, N))) * ease(m.p);
        kind = m.from === "commander" ? "down" : m.to === "commander" ? "up" : "msg";
      }
      const d = want - L.y, sp = 40 * dt;
      L.y = Math.abs(d) <= sp ? want : L.y + Math.sign(d) * sp;
      if (Math.abs(d) > 0.01) moving = true;
      L.cab.position.y = L.y + 1.3;
      const c = kind === "down" ? [0x9fc0ee, 0x2f6fd0] : kind === "up" ? [0x9fd3b0, 0x2e8b57] : kind === "msg" ? [0xc7ccd2, 0x6b7480] : [0xd9dee2, 0x000000];
      L.m.color.setHex(c[0]);
      L.m.emissive.setHex(c[1]);
      // 整栋楼时都显示；点进一层时只显示停在这一层（或以下）的轿厢，升起的楼层里不留轿厢
      const show = selected < 0 ? !settling : L.y < floors[selected].baseY + H * 0.5;
      // 看整栋楼时是方块轿厢（颜色一眼看出送的是哪种消息）；第一人称时换成真的轿厢，方块不画
      const walking = !!live.fp;
      L.cab.visible = !walking && show;
      L.car.position.y = L.y;
      L.car.visible = walking;
      const dy = L.y - L.py;
      L.py = L.y;
      if (Math.abs(dy) > 1e-3) {
        L.dir = Math.sign(dy);
        L.hold = 0.4;
      } else if ((L.hold -= dt) <= 0) L.dir = 0;
      // 门：在走就关，停稳了开（你坐着的那部，按了楼层就关门出发）
      const shut = (!!mine && mine.rideTo != null) || L.dir !== 0;
      const dd = (shut ? 0 : 1) - L.door;
      if (Math.abs(dd) > 0.001) {
        L.door += Math.sign(dd) * Math.min(Math.abs(dd), dt * 1.8);
        L.leaves.forEach((o, n) => (o.position.x = L.x + (n ? 1 : -1) * (DOOR / 2 + L.door * DOOR * 0.98)));
        if (walking) moving = true;
      }
      const at = levelNo(L.y);
      const lit = mine ? (mine.rideTo == null ? null : mine.rideTo + 1) : m ? Math.min(floorOfEnd(m.to), N) + 1 : null;
      const sk = `${at}|${L.dir}|${lit}`;
      if (sk !== L.shown) {
        L.shown = sk;
        drawDisp(L.disp, LV[at], L.dir);
        drawCop(L.cop, LV[at], L.dir, lit);
      }
      for (const [kk, t] of Object.entries(L.tags)) {
        t.visible = k.labelsOn && !walking && selected < 0 && show && kk === kind;
        t.position.set(L.x, L.y + 3.4, LIFT_Z);
      }
    });
    // 风管：归档往上送；有人读知识库或 Skill 时风机转快
    if (duct0 && selected < 0 && !settling) {
      pulse.visible = true;
      pulse.position.y = floorY(duct0.from) + (RT - floorY(duct0.from)) * duct0.p;
      fanSpin.boost = 4;
      moving = true;
    } else pulse.visible = false;
    if (live.trips.length) fanSpin.boost = Math.max(fanSpin.boost, 2);
    fanSpin.boost = Math.max(0, fanSpin.boost - dt * 0.5);
    if (fanSpin.boost > 0) {
      for (const f of fans) f.rotation.y += dt * (0.6 + fanSpin.boost * 2);
      moving = true;
    }
    return moving;
  };

  const pickables = () => {
    const out: THREE.Object3D[] = [];
    if (selected < 0) {
      for (const fl of floors) out.push(fl.proxy);
      out.push(roofProxy);
    } else for (const r of rigs.values()) if (r.floor === selected && r.fig.root.visible) out.push(r.fig.pick);
    return out;
  };

  const figurePicks = () => [...rigs.values()].filter((r) => r.fig.root.visible && floors[r.floor].lift < 1 && floors[r.floor].interior.visible).map((r) => r.fig.pick);

  const dispose = () => {
    groundShadow.geometry.dispose();
    for (const g of k.geos) g.dispose();
    for (const m of k.owned) m.dispose();
    for (const t of k.textures) t.dispose();
  };

  return { scene, floors, top, roofY: RT, pickables, figurePicks, sync, setLabels, open, intro, floorOfSeat, seatWorld, levels, shafts, spawnOf, people, inside, dispose };
}
