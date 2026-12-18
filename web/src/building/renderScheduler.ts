// 按需渲染调度器：只在"画面真的变了"或"有连续动画（飞行中的信封）"时渲染。
// 改造前是 rAF 无条件常开 + 每帧 render（Diorama3D.tsx:750-801），实测页面完全静止
// 时 3.5 s 也渲染了 358 帧。这里把它换成脏标记 + 连续模式 + 后台自动暂停。
export interface SchedulerStats {
  /** 最近 1 s 窗口内的渲染帧率。 */
  fps: number;
  /** 累计渲染帧数。 */
  frames: number;
  /** 上一次 render() 的耗时（毫秒）。 */
  lastRenderMs: number;
  continuous: boolean;
  dirty: boolean;
  running: boolean;
  paused: boolean;
}

export class RenderScheduler {
  private renderFn: () => void;
  private raf = 0;
  private dirty = false;
  private continuous = false;
  private paused = false;
  private started = false;
  private frames = 0;
  private lastRenderMs = 0;
  private stamps: number[] = [];
  private onVisibility = () => {
    if (typeof document === "undefined") return;
    if (document.hidden) {
      this.paused = true;
      this.cancel();
    } else {
      this.paused = false;
      // 回到前台先渲染一帧，避免画布是旧的。
      this.invalidate();
    }
  };
  private onPageHide = () => {
    this.paused = true;
    this.cancel();
  };

  constructor(render: () => void) {
    this.renderFn = render;
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", this.onVisibility);
      window.addEventListener("pagehide", this.onPageHide);
    }
  }

  /** 标脏：下一帧渲染一次。 */
  invalidate(): void {
    this.dirty = true;
    this.schedule();
  }

  /** 连续模式：有飞行中的信封/动画时打开，静止后关掉。 */
  setContinuous(on: boolean): void {
    if (this.continuous === on) return;
    this.continuous = on;
    if (on) this.schedule();
  }

  start(): void {
    this.started = true;
    this.invalidate();
  }

  stop(): void {
    this.started = false;
    this.cancel();
  }

  get stats(): SchedulerStats {
    return {
      fps: this.fps(),
      frames: this.frames,
      lastRenderMs: this.lastRenderMs,
      continuous: this.continuous,
      dirty: this.dirty,
      running: this.raf !== 0,
      paused: this.paused,
    };
  }

  dispose(): void {
    this.stop();
    if (typeof document !== "undefined") {
      document.removeEventListener("visibilitychange", this.onVisibility);
      window.removeEventListener("pagehide", this.onPageHide);
    }
  }

  private fps(): number {
    const now = performance.now();
    while (this.stamps.length && now - this.stamps[0] > 1000) this.stamps.shift();
    return this.stamps.length;
  }

  private schedule(): void {
    if (!this.started || this.paused || this.raf !== 0) return;
    this.raf = requestAnimationFrame(this.tick);
  }

  private cancel(): void {
    if (this.raf !== 0) {
      cancelAnimationFrame(this.raf);
      this.raf = 0;
    }
  }

  private tick = (): void => {
    this.raf = 0;
    if (this.paused) return;
    if (!this.dirty && !this.continuous) return;
    this.dirty = false;
    const t0 = performance.now();
    this.renderFn();
    this.lastRenderMs = performance.now() - t0;
    this.frames++;
    this.stamps.push(t0);
    if (this.stamps.length > 240) this.stamps.shift();
    // 连续模式下继续排帧；否则等下一次 invalidate。
    if (this.continuous) this.schedule();
  };
}
