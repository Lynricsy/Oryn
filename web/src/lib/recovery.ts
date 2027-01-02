/**
 * 额度用完、登录失效这类失败之后，线程处在哪一步（`Thread.recovery`，由控制面登记）。
 *
 * 界面各处都从这里判断，不从报错原文里猜：
 * - {@link turnHeld}：这一轮还没收场（在等额度，或停下了等主人定）。过程不折、不写用量、不列改动；
 * - {@link stillWaiting}：还在等，到点会自己接着做。这时发消息等于不等了；
 * - {@link needsOwner}：停下了，要主人定。主人自己停的不算。
 */
import type { Schemas } from "../api/client";

export type Recovery = Schemas["ThreadRecovery"];

/** 主人点了「停止等待」。卡留着，能换角色或手动重试；不算等主人。 */
export const OWNER_STOPPED = "owner_stopped";
/** 主人发了消息或自己接手：不再出卡，只在那条失败后面写「没再等」。 */
export const OWNER_TOOK_OVER = "owner_took_over";

/**
 * 有登记、但不归这张卡说的原因：普通模型报错照旧用原来的出错提示，接手后这一轮已经由新的一轮接替，
 * 归档的线程没有能做的事。
 */
const SILENT: Record<string, true> = {
	model_error: true,
	[OWNER_TOOK_OVER]: true,
	archived: true,
};

/** 这一轮在等额度，或停下了等主人定：还没收场。 */
export function turnHeld(r: Recovery | undefined): r is Recovery {
	return r !== undefined && SILENT[r.reason] !== true;
}

/** 还在等，到点自己接着做。已经发给模型的不算。 */
export function stillWaiting(r: Recovery | undefined): r is Recovery {
	return (
		turnHeld(r) &&
		r.phase !== "stopped" &&
		!(r.phase === "resuming" && r.actions.length === 0)
	);
}

/** 停下了，要主人定。 */
export function needsOwner(r: Recovery | undefined): r is Recovery {
	return turnHeld(r) && r.phase === "stopped" && r.reason !== OWNER_STOPPED;
}
