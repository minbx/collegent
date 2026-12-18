// 看整栋楼时的镜头：绕一个目标点转。拖动旋转、滚轮或双指缩放、Shift/右键拖动平移，
// 换层、复位时平滑过渡；环绕模式下自己慢慢转。
import * as THREE from "three";

/** 镜头：绕目标点 (tx, ty, tz) 的球坐标。 */
export interface Cam {
  theta: number;
  phi: number;
  r: number;
  tx: number;
  ty: number;
  tz: number;
}

/** 系统要求减少动态效果（比如 Windows 关了「动画效果」）。过渡照样有，只是更快。 */
export const reduced = () => typeof window !== "undefined" && !!window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;

/** 镜头 c 所在的位置。 */
export const camPos = (c: Cam) => new THREE.Vector3(c.tx + c.r * Math.sin(c.phi) * Math.sin(c.theta), c.ty + c.r * Math.cos(c.phi), c.tz + c.r * Math.sin(c.phi) * Math.cos(c.theta));

export type OrbitCamera = ReturnType<typeof createOrbitCamera>;

/** top：楼顶的高度，决定看整栋楼时退多远。 */
export function createOrbitCamera(camera: THREE.PerspectiveCamera, top: number) {
  const home: Cam = { theta: -0.5, phi: 1.16, r: Math.max(110, 60 + top * 2.6), tx: 6, ty: top / 2 - 1, tz: 4 };
  const cam: Cam = { ...home };
  let anim: { from: Cam; to: Cam; t: number; rate: number } | null = null;
  const zoomTo = (r: number) => {
    cam.r = Math.min(500, Math.max(12, r));
  };
  return {
    home,
    cam,
    /** 平滑移到 to。rate：每秒走完全程的几分之几（默认 1.6，约 0.6 秒）。 */
    animTo(to: Cam, rate = 1.6) {
      anim = { from: { ...cam }, to, t: 0, rate };
    },
    stop() {
      anim = null;
    },
    /** 走一帧：有过渡就推进过渡；没有时，spin 为真（环绕模式、没在拖动）就绕目标点转，约 40 秒一圈。返回镜头动没动。 */
    tick(dt: number, spin: boolean): boolean {
      if (anim) {
        // 系统要求减少动态效果时不直接跳过去，只把过渡缩短一半多（平时约 0.6 秒的变成约 0.3 秒）
        anim.t = Math.min(1, anim.t + dt * anim.rate * (reduced() ? 2.1 : 1));
        const k = anim.t < 0.5 ? 2 * anim.t * anim.t : 1 - Math.pow(-2 * anim.t + 2, 2) / 2;
        for (const key of ["theta", "phi", "r", "tx", "ty", "tz"] as const) cam[key] = anim.from[key] + (anim.to[key] - anim.from[key]) * k;
        if (anim.t >= 1) anim = null;
        return true;
      }
      if (spin) {
        cam.theta += dt * ((Math.PI * 2) / 40);
        return true;
      }
      return false;
    },
    /** 把镜头摆到 cam 描述的位置。 */
    apply() {
      camera.position.copy(camPos(cam));
      camera.lookAt(cam.tx, cam.ty, cam.tz);
    },
    /** 拖动：按屏幕上移动的像素转，pan 时改成平移目标点。 */
    drag(dx: number, dy: number, pan: boolean) {
      anim = null;
      if (pan) {
        const k = cam.r * 0.0016;
        cam.tx += -Math.cos(cam.theta) * dx * k;
        cam.tz += Math.sin(cam.theta) * dx * k;
        cam.ty += dy * k;
      } else {
        cam.theta -= dx * 0.006;
        cam.phi = Math.min(1.5, Math.max(0.3, cam.phi - dy * 0.005));
      }
    },
    /** 缩放：距离乘以 k（大于 1 拉远）。 */
    zoom(k: number) {
      anim = null;
      zoomTo(cam.r * k);
    },
  };
}
