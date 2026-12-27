/** 角色的一种画法。播放器决定什么时候做什么，它负责画出来。 */
import type { CharacterAction } from "./format";
import type { Look } from "./pose";

/** 平静时、有动作时两帧隔多久。 */
export const CALM_MS = 64;
export const BUSY_MS = 32;

export interface Art {
	/** 闲着时会做的小动作。 */
	readonly rests: readonly CharacterAction[];
	/** 设备画不动了，只能停在姿势上。 */
	readonly worn: boolean;
	/** 只播一遍的动作有多长；一直做的没有。 */
	once(action: CharacterAction): number | undefined;
	/** 从现在起做这个动作。`still` 时直接换姿势，不过渡。 */
	go(action: CharacterAction, now: number, still: boolean): void;
	/** 画一帧，返回多少毫秒后要下一帧。 */
	paint(now: number, look: Look, still: boolean): number;
	destroy(): void;
}
