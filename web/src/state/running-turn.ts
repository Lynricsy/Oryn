/**
 * 当前回合，以及此刻的「停止」针对哪一个。
 *
 * 停止只对用户看到的那个回合生效：命令带上它的标识，控制面与 agent 各核对一次，换了回合就什么也不停。上一条刚结束、
 * 排队的下一条刚开始时，用户还没看到已经换了一条，这时的点击仍算针对上一条，由核对拒绝并告诉用户现在在跑哪一条。
 */
import type { Schemas } from "../api/client";

export type RunningTurn = Schemas["RunningTurn"];

/** 换回合之后，仍把停止算作针对上一条的时间：看到变化、改变主意来不及这么快。 */
export const TURN_GRACE_MS = 1_000;

export interface TurnView {
	/** 现在的回合；null = 没有在跑的，undefined = 还没收到快照 */
	current: RunningTurn | null | undefined;
	/** `current` 换成现在这个的时刻 */
	since: number;
	/** `current` 之前、显示满 `TURN_GRACE_MS` 的最后一个 */
	prior: RunningTurn | null | undefined;
}

export const UNKNOWN_TURN: TurnView = {
	current: undefined,
	since: 0,
	prior: undefined,
};

export function trackTurn(
	view: TurnView,
	turn: RunningTurn | undefined,
	now: number,
): TurnView {
	const current = turn ?? null;
	if (current && view.current?.id === current.id)
		return view.current.text === current.text &&
			view.current.verifiable === current.verifiable &&
			view.current.continues === current.continues
			? view
			: { ...view, current };
	if (current === null && view.current === null) return view;
	return {
		current,
		since: now,
		prior: now - view.since >= TURN_GRACE_MS ? view.current : view.prior,
	};
}

/** 此刻的停止针对的回合。undefined = 用户还没看到在跑的是哪一条，不能替他决定；null = 没有在跑的。 */
export function stopTarget(
	view: TurnView,
	now: number,
): RunningTurn | null | undefined {
	// 之前空闲：没有别的回合可混淆，刚开始的就是要停的
	if (now - view.since < TURN_GRACE_MS && view.prior !== null)
		return view.prior;
	return view.current;
}
