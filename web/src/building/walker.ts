// 第一人称：附身一个智能体，用键盘在楼里走、跳、坐电梯换层。
// 这里只算位置和碰撞，不碰 three.js 的场景；碰撞体由 scene.ts 建模时从每层的家具和墙算出来。
//
// 碰撞是"两维半"的：每样东西是一个平放的长方体（x/z 范围 + 离本层地面的高低）。
// 比脚高出一个台阶（STEP）以上、又比头低的东西挡路；矮于一个台阶的可以直接踩上去；跳起来能站到桌子上。

/** 一样挡路或能踩的东西：x/z 范围，y0/y1 是离本层地面的高度。 */
export interface Col {
  x0: number;
  x1: number;
  z0: number;
  z1: number;
  y0: number;
  y1: number;
}
/** 一层：i 是楼层号（-1 = 一楼大堂，0.. = 团队，最后一个是主智能体）。 */
export interface Level {
  i: number;
  no: string; // 「2F」这样的楼层号
  name: string;
  baseY: number; // 地面的世界高度
  ceil: number; // 天花板离地面多高
  cols: Col[];
}
export interface Rect {
  x0: number;
  x1: number;
  z0: number;
  z1: number;
}
export interface Walker {
  floor: number;
  x: number;
  z: number;
  y: number; // 脚离本层地面多高（跳起来、站到桌上时大于 0）
  vy: number;
  yaw: number; // 0 = 朝 -z
  pitch: number;
  ride: { to: number; abs: number } | null; // 正在坐电梯：去哪层、脚现在的世界高度
  ph: number; // 走路摆腿的相位
  speed: number;
}
export interface Input {
  f: boolean;
  b: boolean;
  l: boolean;
  r: boolean;
  run: boolean;
  jump: boolean;
}

export const EYE = 1.6; // 眼睛离脚的高度
export const BODY = 1.75; // 身高
const RAD = 0.28; // 身体半径
const STEP = 0.35; // 一步能迈上去的高度
const WALK_V = 2.8, RUN_V = 5.2; // 米/秒（Shift 跑）
const G = 16, JUMP_V = 5.6; // 跳起来大约 1 米高，够站上桌子
const LIFT_V = 5; // 电梯 米/秒

export const levelOf = (levels: Level[], i: number) => levels[i + 1];
export const feetAbs = (w: Walker, levels: Level[]) => (w.ride ? w.ride.abs : levelOf(levels, w.floor).baseY + w.y);
export const forwardOf = (yaw: number): [number, number] => [-Math.sin(yaw), -Math.cos(yaw)];

const blocks = (c: Col, y: number) => c.y1 > y + STEP && c.y0 < y + BODY;

/** 把身体从挡路的东西里推出来。 */
function push(w: Walker, cols: Col[]) {
  for (const c of cols) {
    if (!blocks(c, w.y)) continue;
    const px = Math.max(c.x0, Math.min(w.x, c.x1)), pz = Math.max(c.z0, Math.min(w.z, c.z1));
    const dx = w.x - px, dz = w.z - pz, d2 = dx * dx + dz * dz;
    if (d2 >= RAD * RAD) continue;
    if (d2 > 1e-8) {
      const d = Math.sqrt(d2), k = (RAD - d) / d;
      w.x += dx * k;
      w.z += dz * k;
    } else {
      // 身体中心已经在里面了：从最近的一边出去
      const opts: [number, number][] = [[c.x0 - RAD - w.x, 0], [c.x1 + RAD - w.x, 0], [0, c.z0 - RAD - w.z], [0, c.z1 + RAD - w.z]];
      opts.sort((a, b) => Math.abs(a[0] + a[1]) - Math.abs(b[0] + b[1]));
      w.x += opts[0][0];
      w.z += opts[0][1];
    }
  }
}
/** 脚下最高的、迈得上去的东西有多高（地面是 0）。 */
function groundAt(w: Walker, cols: Col[]) {
  let g = 0;
  const m = RAD * 0.5;
  for (const c of cols) {
    if (c.y1 > w.y + STEP) continue;
    if (w.x > c.x0 - m && w.x < c.x1 + m && w.z > c.z0 - m && w.z < c.z1 + m) g = Math.max(g, c.y1);
  }
  return g;
}

/** 站在第几部电梯的井道里（-1 = 不在）。 */
export const shaftAt = (w: Walker, shafts: Rect[]) => shafts.findIndex((s) => w.x > s.x0 && w.x < s.x1 && w.z > s.z0 && w.z < s.z1);

/** 走到哪部电梯门口（门前 reach 米以内）或已经在井道里：这部电梯就停到你这层、开着门等你。 */
export const liftNear = (w: Walker, shafts: Rect[], reach: number) => {
  const i = shaftAt(w, shafts);
  if (i >= 0 || w.ride) return i;
  return shafts.findIndex((s) => Math.abs(w.x - (s.x0 + s.x1) / 2) < 1.4 && w.z >= s.z1 && w.z < s.z1 + reach);
};

/** 出生：站到这个位置，被家具卡住就推出来。 */
export function spawn(levels: Level[], floor: number, x: number, z: number, yaw: number): Walker {
  const w: Walker = { floor, x, z, y: 0, vy: 0, yaw, pitch: -0.08, ride: null, ph: 0, speed: 0 };
  const L = levelOf(levels, floor);
  for (let n = 0; n < 4; n++) push(w, L.cols);
  return w;
}

/** 走一帧。返回这一帧有没有动。 */
export function step(w: Walker, inp: Input, levels: Level[], dt: number): boolean {
  if (w.ride) {
    const to = levelOf(levels, w.ride.to).baseY, d = to - w.ride.abs, sp = LIFT_V * dt;
    if (Math.abs(d) <= sp) {
      w.floor = w.ride.to;
      w.y = 0;
      w.vy = 0;
      w.ride = null;
    } else w.ride.abs += Math.sign(d) * sp;
    w.speed = 0;
    return true;
  }
  const L = levelOf(levels, w.floor);
  let mx = (inp.r ? 1 : 0) - (inp.l ? 1 : 0), mz = (inp.b ? 1 : 0) - (inp.f ? 1 : 0);
  const len = Math.hypot(mx, mz);
  const v = inp.run ? RUN_V : WALK_V;
  let dx = 0, dz = 0;
  if (len) {
    mx /= len;
    mz /= len;
    const s = Math.sin(w.yaw), c = Math.cos(w.yaw);
    dx = (mx * c + mz * s) * v * dt;
    dz = (-mx * s + mz * c) * v * dt;
  }
  // 分小步走，玻璃隔墙只有 6 厘米厚，一步跨太大会穿过去
  const n = Math.max(1, Math.ceil(Math.hypot(dx, dz) / 0.08));
  const x0 = w.x, z0 = w.z;
  for (let k = 0; k < n; k++) {
    w.x += dx / n;
    w.z += dz / n;
    push(w, L.cols);
    push(w, L.cols);
  }
  const g = groundAt(w, L.cols);
  if (inp.jump && w.y <= g + 0.01 && w.vy <= 0) w.vy = JUMP_V;
  if (w.vy !== 0 || w.y > g + 0.001) {
    w.vy -= G * dt;
    w.y += w.vy * dt;
    if (w.y <= g) {
      w.y = g;
      w.vy = 0;
    }
  } else if (g > w.y) w.y = g; // 迈上矮的东西
  if (w.y + BODY > L.ceil) {
    w.y = L.ceil - BODY;
    if (w.vy > 0) w.vy = 0;
  }
  const moved = Math.hypot(w.x - x0, w.z - z0);
  w.speed = dt > 0 ? moved / dt : 0;
  w.ph += moved * 4.5;
  return len > 0 || w.vy !== 0;
}

/** 坐电梯去 to 层。 */
export function ride(w: Walker, levels: Level[], to: number) {
  if (w.ride || to === w.floor || !levelOf(levels, to)) return;
  w.ride = { to, abs: feetAbs(w, levels) };
  w.vy = 0;
}

/** 第三人称时镜头往后退多远才不穿墙。 */
export function backClear(w: Walker, levels: Level[], want: number, lift: number) {
  if (w.ride) return want;
  const L = levelOf(levels, w.floor);
  const [fx, fz] = forwardOf(w.yaw);
  const cy = w.y + EYE + lift;
  for (let d = 0.2; d <= want; d += 0.1) {
    const x = w.x - fx * d, z = w.z - fz * d;
    for (const c of L.cols) if (cy > c.y0 && cy < c.y1 && x > c.x0 - 0.12 && x < c.x1 + 0.12 && z > c.z0 - 0.12 && z < c.z1 + 0.12) return Math.max(0.35, d - 0.3);
  }
  return want;
}
