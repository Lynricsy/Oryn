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
	/**
	 * `current` 之前、显示满 `TURN_GRACE_MS` 的最后一个；空闲之后都没显示满时是其中第一个。null = `current` 是空闲之后的
	 * 第一个；undefined = 不知道之前跑过什么（刚打开、刚重连）
	 */
	prior: RunningTurn | null | undefined;
	/** 第一次知道状态的时刻：连着很快换了几个回合，也不会一直算「刚打开」 */
	knownAt?: number;
	/** 这一轮是自动续跑的：它开始时线程状态要晚一点才变成运行中，停止按钮不能在这中间消失 */
	continued?: boolean;
	/** 线程是本页建的：服务端证实是首条消息开启的那个回合，就是用户在这里发出、要停的那条 */
	created?: boolean;
}

/** 本页建线程时发出的那条开启的回合。 */
function isOwnFirst(
	view: TurnView,
): view is TurnView & { current: RunningTurn } {
	return !!view.created && !!view.current?.first;
}

export const UNKNOWN_TURN: TurnView = {
	current: undefined,
	since: 0,
	prior: undefined,
};

/** 本页刚建好的线程，还没收到快照。 */
export const NEW_THREAD_TURN: TurnView = { ...UNKNOWN_TURN, created: true };

/** `resync`：来自快照，中间可能有没收到的回合。 */
export function trackTurn(
	view: TurnView,
	turn: RunningTurn | undefined,
	now: number,
	resync = false,
): TurnView {
	const current = turn ?? null;
	if (current && view.current?.id === current.id)
		return view.current.text === current.text &&
			view.current.verifiable === current.verifiable &&
			view.current.continues === current.continues &&
			view.current.first === current.first
			? view
			: { ...view, current };
	if (current === null && view.current === null) return view;
	const knownAt = view.knownAt ?? now;
	const seen =
		now - view.since >= TURN_GRACE_MS ||
		(view.prior === undefined && now - knownAt >= TURN_GRACE_MS);
	const prior =
		seen || view.prior === null || isOwnFirst(view) ? view.current : view.prior;
	return {
		current,
		since: now,
		prior: resync && current && prior === null ? undefined : prior,
		knownAt,
		continued: current !== null && view.current?.continues !== undefined,
		created: view.created,
	};
}

/** 此刻的停止针对的回合。undefined = 用户还没看到在跑的是哪一条，不能替他决定；null = 没有在跑的。 */
export function stopTarget(
	view: TurnView,
	now: number,
): RunningTurn | null | undefined {
	// 两轮自动续跑之间：没有回合在跑，停止只会取消排好的下一轮，不会误停别的
	if (view.current?.continues || isOwnFirst(view)) return view.current;
	// 之前空闲：没有别的回合可混淆，刚开始的就是要停的
	if (now - view.since < TURN_GRACE_MS)
		return view.prior === null ? view.current : view.prior;
	return view.current;
}
