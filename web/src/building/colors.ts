// 大楼里的颜色。图例和模型共用这一份；这里不引 three.js，图例不用为它多下载。
import type { AgentStatus } from "../timeline";

/** 小人躯干的颜色 = 状态。 */
export const ST_COLOR: Record<AgentStatus, number> = {
  work: 0x2f6fd0,
  computer: 0x0b8a83,
  wait: 0x8a8f98,
  stuck: 0xd2332b,
  silent: 0xc98a1b,
  done: 0x2e8b57,
  idle: 0xb3ab9c,
  off: 0xb3ab9c,
};
/** 电梯和屏幕闪的颜色：派活蓝、汇报绿、消息灰、归档青。 */
export const MOVE_C: Record<string, number> = { mission: 0x2f6fd0, task: 0x2f6fd0, report: 0x2e8b57, msg: 0x8a8f98, archive: 0x0b8a83 };
export const hex = (c: number) => `#${c.toString(16).padStart(6, "0")}`;
