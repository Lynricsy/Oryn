import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../i18n";
import { confirmStore, settleConfirm } from "../lib/confirm";
import { OmpCommandError, realtime } from "../realtime/socket";
import {
	NEW_THREAD_TURN,
	type RunningTurn,
	stopTarget,
	TURN_GRACE_MS,
	type TurnView,
	trackTurn,
	UNKNOWN_TURN,
} from "./running-turn";
import { stoppingStore, stopRun } from "./stop-run";
import {
	connectionStore,
	getThreadStore,
	resetThreadStores,
	type ThreadMessage,
} from "./stores";
import { toastsStore } from "./toasts";

const TID = "T-0193a1b2-0000-7000-8000-0000000000c1";
const turn = (id: string, verifiable = true): RunningTurn => ({
	id,
	text: `消息 ${id}`,
	verifiable,
});

/** 依次在各时刻换到各回合之后的状态。 */
function history(...steps: [number, RunningTurn | undefined][]): TurnView {
	return steps.reduce((v, [at, t]) => trackTurn(v, t, at), UNKNOWN_TURN);
}

describe("停止针对哪一个回合", () => {
	const T = 1_000_000;
	it("交接后的一小段时间仍算上一条，不论中间有没有空档、又换了几次", () => {
		const v = history(
			[T, turn("A")],
			[T + 5_000, undefined],
			[T + 5_010, turn("B")],
			[T + 5_300, turn("C")],
		);
		expect(stopTarget(v, T + 5_300 + TURN_GRACE_MS - 1)?.id).toBe("A");
		expect(stopTarget(v, T + 5_300 + TURN_GRACE_MS)?.id).toBe("C");
	});

	it("空闲之后刚开始的就是当前这条，马上停得住", () => {
		const v = history([T, undefined], [T + 5_000, turn("A")]);
		expect(stopTarget(v, T + 5_001)?.id).toBe("A");
	});

	it("上一条不到一秒就结束，仍算上一条；再换也不会落到没看清的新回合", () => {
		const idle: [number, undefined][] = [[T, undefined]];
		const direct = history(
			...idle,
			[T + 2_000, turn("A")],
			[T + 2_500, turn("B")],
		);
		expect(stopTarget(direct, T + 2_600)?.id).toBe("A");
		const gap = history(
			...idle,
			[T + 2_000, turn("A")],
			[T + 2_030, undefined],
			[T + 2_040, turn("B")],
			[T + 2_500, undefined],
			[T + 2_510, turn("C")],
		);
		expect(stopTarget(gap, T + 2_600)?.id).toBe("A");
		expect(stopTarget(gap, T + 2_510 + TURN_GRACE_MS)?.id).toBe("C");
	});

	it("短回合之后空闲满一秒，下一条又是第一条，马上停得住", () => {
		const v = history(
			[T, undefined],
			[T + 2_000, turn("A")],
			[T + 2_100, undefined],
			[T + 3_100, turn("B")],
		);
		expect(stopTarget(v, T + 3_110)?.id).toBe("B");
	});

	it("自动续跑的上一轮很短：下一轮刚开始时仍算上一轮", () => {
		const v = history(
			[T, undefined],
			[T + 2_000, turn("A")],
			[T + 2_300, { ...turn("n1"), continues: "loop" }],
			[T + 2_900, turn("B")],
		);
		expect(stopTarget(v, T + 3_000)?.id).toBe("A");
	});

	it("断线期间换过来的回合不算空闲后的第一个：中间可能有没看到的", () => {
		const idle = history([T, undefined]);
		const v = trackTurn(idle, turn("B"), T + 5_000, true);
		expect(stopTarget(v, T + 5_100)).toBeUndefined();
		// 重连前后是同一个回合的照常一下就停
		const a = trackTurn(idle, turn("A"), T + 5_000);
		expect(
			stopTarget(trackTurn(a, turn("A"), T + 5_200, true), T + 5_300)?.id,
		).toBe("A");
	});

	describe("本页刚建的线程", () => {
		const first = (id: string): RunningTurn => ({ ...turn(id), first: true });
		it("服务端证实是首条消息的回合，第一下就停；临时标识换成 agent 的，仍按看到的那个去核对", () => {
			const running = trackTurn(NEW_THREAD_TURN, first("A"), T, true);
			expect(stopTarget(running, T)?.id).toBe("A");
			const idle = trackTurn(NEW_THREAD_TURN, undefined, T, true);
			const guess = trackTurn(idle, first("cp-1"), T + 100);
			expect(stopTarget(guess, T + 100)?.id).toBe("cp-1");
			const core = trackTurn(guess, turn("A"), T + 150);
			expect(stopTarget(core, T + 160)?.id).toBe("cp-1");
			expect(
				stopTarget(trackTurn(core, first("A"), T + 170), T + 180)?.id,
			).toBe("A");
		});
		it("首条很快结束、下一条已经开始：不论第一份快照先到还是后到，都不停下一条", () => {
			// 快照到的时候已经是 B
			const late = trackTurn(NEW_THREAD_TURN, turn("B"), T, true);
			expect(stopTarget(late, T + 10)).toBeUndefined();
			// 快照到的时候 A 刚结束，随后 B 开始
			const between = trackTurn(NEW_THREAD_TURN, undefined, T, true);
			expect(
				stopTarget(trackTurn(between, turn("B"), T + 50), T + 60),
			).toBeUndefined();
			// 看着 A 开始、结束，再到 B：仍算 A，由控制面拒绝
			const a = trackTurn(NEW_THREAD_TURN, first("A"), T, true);
			const b = trackTurn(trackTurn(a, undefined, T + 40), turn("B"), T + 50);
			expect(stopTarget(b, T + 60)?.id).toBe("A");
		});
		it("别处打开的页面照旧先告诉用户", () => {
			const v = trackTurn(UNKNOWN_TURN, first("A"), T, true);
			expect(stopTarget(v, T + 10)).toBeUndefined();
		});
	});

	it("刚打开时不替用户决定；同一回合的摘要补上来不算换回合", () => {
		let v = history([T, turn("A")]);
		expect(stopTarget(v, T + 10)).toBeUndefined();
		v = trackTurn(v, { ...turn("A"), text: "补上" }, T + 900);
		expect(stopTarget(v, T + TURN_GRACE_MS)).toMatchObject({ text: "补上" });
	});

	it("打开一秒之后，连着很快换回合也不再算刚打开", () => {
		const steps = [0, 400, 800, 1_200, 1_600].map(
			(d, i): [number, RunningTurn] => [T + d, turn(`t${i}`)],
		);
		expect(stopTarget(history(...steps), T + 1_700)).toBeDefined();
	});

	it("刚结束的一瞬间按结束的那条去核对，由 Core 决定后面有没有续跑可取消", () => {
		const v = history(
			[T, undefined],
			[T + 5_000, turn("A")],
			[T + 5_100, undefined],
		);
		expect(stopTarget(v, T + 5_101)?.id).toBe("A");
		expect(stopTarget(v, T + 5_100 + TURN_GRACE_MS)).toBeNull();
	});

	it("自动续跑的间隙里没有歧义，不论刚换过几次都取消排好的下一轮", () => {
		const v = history(
			[T, turn("A")],
			[T + 300, { ...turn("n1"), continues: "loop" }],
		);
		expect(stopTarget(v, T + 301)?.id).toBe("n1");
		// 下一轮刚开始时仍算自动续跑中（停止按钮不消失），再下一条就不算
		const b = trackTurn(v, turn("B"), T + 900);
		expect(b.continued).toBe(true);
		expect(trackTurn(b, turn("C"), T + 950).continued).toBe(false);
	});
});

describe("stopRun", () => {
	const cmd = vi.spyOn(realtime, "cmd");
	const confirmStop = vi.spyOn(realtime, "confirmStop");
	const refuse = (code: string) => new OmpCommandError("abort", code, "");
	const show = (...turns: RunningTurn[]) =>
		getThreadStore(TID).setState({
			turn: { current: turns.at(-1) ?? null, since: 0, prior: null },
		});
	const toast = () => toastsStore.getState().toasts.at(-1);

	beforeEach(() => {
		cmd.mockReset();
		confirmStop.mockReset();
		resetThreadStores();
		toastsStore.setState({ toasts: [] });
	});
	afterEach(() => settleConfirm(false));

	it("带上看到的回合；应答之前显示正在停止、重复点击不再发", async () => {
		show(turn("A"));
		let answer: (v?: undefined) => void = () => undefined;
		const reply = new Promise<undefined>((r) => {
			answer = r;
		});
		cmd.mockReturnValue(reply);
		const done = stopRun(TID, { type: "abort" });
		expect(stoppingStore.getState()[TID]).toBe("A");
		expect(await stopRun(TID, { type: "abort" })).toBeUndefined();
		expect(cmd.mock.calls.map((c) => c[1])).toEqual([
			{ type: "abort", orynTurn: "A" },
		]);
		answer(undefined);
		expect(await done).toEqual({ data: undefined });
		expect(stoppingStore.getState()).toEqual({});
	});

	it("断线时：当场说明没有停止，不留到连上再停", async () => {
		show(turn("A"));
		connectionStore.setState({ status: "reconnecting" });
		try {
			expect(await stopRun(TID, { type: "abort" })).toBeUndefined();
		} finally {
			connectionStore.setState({ status: "idle" });
		}
		expect(cmd).not.toHaveBeenCalled();
		expect(toast()?.text).toBe(i18n.t("stopRun.offline"));
	});

	it("停下时还有排着的：说明它们会接着执行、怎样一起停；没有排着的不说", async () => {
		show(turn("A"));
		cmd.mockResolvedValue(undefined);
		await stopRun(TID, { type: "abort" });
		expect(toast()).toBeUndefined();
		getThreadStore(TID).setState({
			queue: { steering: [], followUp: ["下一条"] },
		} as never);
		await stopRun(TID, { type: "abort" });
		expect(toast()?.text).toBe(i18n.t("stopRun.queueContinues"));
	});

	it("换了回合：没有停，说明现在在跑哪一条，点「停止现在这条」才停它", async () => {
		show(turn("A"));
		cmd.mockImplementationOnce(async () => {
			show(turn("B"));
			throw refuse("turn_changed");
		});
		expect(await stopRun(TID, { type: "abort" })).toBeUndefined();
		expect(toast()?.text).toContain("消息 B");
		expect(cmd).toHaveBeenCalledTimes(1);
		cmd.mockResolvedValue(undefined);
		toast()?.action?.run();
		await vi.waitFor(() => expect(cmd).toHaveBeenCalledTimes(2));
		expect(cmd.mock.calls[1]?.[1]).toEqual({ type: "abort", orynTurn: "B" });
	});

	it("原来那条已结束、没有下一条：只说已结束，没有可停的按钮", async () => {
		show(turn("A"));
		cmd.mockImplementationOnce(async () => {
			getThreadStore(TID).setState({
				turn: { current: null, since: 0, prior: null },
			});
			throw refuse("turn_ended");
		});
		await stopRun(TID, { type: "abort" });
		expect(toast()?.action).toBeUndefined();
	});

	it("还没收到快照：不停也不记下，知道在跑哪一条后告诉用户", async () => {
		await stopRun(TID, { type: "abort" });
		expect(toast()?.busy).toBe(true);
		show(turn("A"));
		expect(toast()).toMatchObject({ busy: false });
		expect(toast()?.text).toContain("消息 A");
		expect(cmd).not.toHaveBeenCalled();
	});

	it("线程在跑、但还没取到是哪个回合（控制面刚重启）：不说没有在跑，取到后告诉用户", async () => {
		show();
		getThreadStore(TID).setState({ running: true });
		await stopRun(TID, { type: "abort" });
		expect(cmd).not.toHaveBeenCalled();
		expect(toast()?.busy).toBe(true);
		show(turn("A"), turn("B"));
		expect(toast()?.text).toContain("消息 B");
		expect(cmd).not.toHaveBeenCalled(); // 等的时候换了一条也只提示
	});

	it("一直取不到在跑的是哪个回合：到时限就说没有停，不一直转圈", async () => {
		vi.useFakeTimers();
		try {
			show();
			getThreadStore(TID).setState({ running: true });
			await stopRun(TID, { type: "abort" });
			vi.advanceTimersByTime(14_900);
			expect(toast()?.busy).toBe(true);
			vi.advanceTimersByTime(200);
			expect(toast()?.busy).toBe(false);
			expect(toast()?.text).toContain("没有停止");
			show(turn("A"));
			expect(toast()?.text).not.toContain("消息 A");
			expect(cmd).not.toHaveBeenCalled();
		} finally {
			vi.useRealTimers();
		}
	});

	it("刚打开时告诉过在跑的是哪一条，再点就停它；同一下连点、换了一条都不算", async () => {
		vi.useFakeTimers();
		try {
			cmd.mockResolvedValue({});
			// 刚打开页面：换到这条之前什么都不知道
			const justOpened = (id: string) =>
				getThreadStore(TID).setState({
					turn: { current: turn(id), since: Date.now(), prior: undefined },
				});
			justOpened("A");
			await stopRun(TID, { type: "abort" });
			vi.advanceTimersByTime(100);
			await stopRun(TID, { type: "abort" });
			expect(cmd).not.toHaveBeenCalled();
			vi.advanceTimersByTime(600);
			justOpened("B");
			await stopRun(TID, { type: "abort" });
			expect(cmd).not.toHaveBeenCalled();
			vi.advanceTimersByTime(600);
			await stopRun(TID, { type: "abort" });
			expect(cmd.mock.calls.map((c) => c[1])).toEqual([
				{ type: "abort", orynTurn: "B" },
			]);
		} finally {
			vi.useRealTimers();
		}
	});

	it("上一条很快结束：没有停下一条，告诉用户之后马上再点就停它", async () => {
		vi.useFakeTimers();
		try {
			const idle = trackTurn(UNKNOWN_TURN, undefined, Date.now());
			vi.advanceTimersByTime(2_000);
			const a = trackTurn(idle, turn("short"), Date.now());
			vi.advanceTimersByTime(300);
			const b = trackTurn(a, turn("next"), Date.now());
			getThreadStore(TID).setState({ turn: b });
			vi.advanceTimersByTime(30);
			cmd.mockRejectedValueOnce(refuse("turn_changed"));
			await stopRun(TID, { type: "abort" });
			expect(toast()?.text).toContain("消息 next");
			cmd.mockResolvedValue(undefined);
			vi.advanceTimersByTime(600);
			await stopRun(TID, { type: "abort" });
			expect(
				cmd.mock.calls.map((c) => (c[1] as { orynTurn?: string }).orynTurn),
			).toEqual(["short", "next"]);
		} finally {
			vi.useRealTimers();
		}
	});

	it.each([
		{ when: "回合里自动压缩", kind: "auto", during: true },
		{ when: "空闲时手动压缩之后", kind: "manual", during: false },
	])("$when，这一条很快结束：停止仍算它，不落到下一条", async (c) => {
		vi.useFakeTimers();
		try {
			const push = (m: ThreadMessage) =>
				getThreadStore(TID).getState().apply([m]);
			const show = (t?: RunningTurn) => push({ type: "agent.turn", turn: t });
			const compact = () => {
				push({
					type: "frame",
					frame: { type: `${c.kind}_compaction_start`, reason: "threshold" },
				});
				expect(getThreadStore(TID).getState().compaction).not.toBeNull();
				vi.advanceTimersByTime(200);
				push({
					type: "frame",
					frame: { type: `${c.kind}_compaction_end`, aborted: false },
				});
				expect(getThreadStore(TID).getState().compaction).toBeNull();
			};
			const [a, b] = [turn(`${c.kind}-a`), turn(`${c.kind}-b`)];
			show();
			vi.advanceTimersByTime(2_000);
			if (!c.during) compact();
			show(a);
			vi.advanceTimersByTime(100);
			if (c.during) compact();
			show({ ...a, text: "摘要补上来" });
			vi.advanceTimersByTime(100);
			show();
			vi.advanceTimersByTime(10);
			show(b);
			vi.advanceTimersByTime(100);
			cmd.mockRejectedValueOnce(refuse("turn_changed"));
			await stopRun(TID, { type: "abort" });
			vi.advanceTimersByTime(600);
			cmd.mockResolvedValue(undefined);
			await stopRun(TID, { type: "abort" });
			expect(cmd.mock.calls.map((x) => x[1])).toEqual([
				{ type: "abort", orynTurn: a.id },
				{ type: "abort", orynTurn: b.id },
			]);
		} finally {
			vi.useRealTimers();
		}
	});

	it("agent 不能核对：先问；取消就不停，确认后换票只发一次", async () => {
		show(turn("A", false));
		let done = stopRun(TID, { type: "abort" });
		expect(confirmStore.getState().pending?.body).toContain("消息 A");
		settleConfirm(false);
		expect(await done).toBeUndefined();
		expect(cmd).not.toHaveBeenCalled();

		confirmStop.mockResolvedValue("tk");
		cmd.mockResolvedValue(undefined);
		done = stopRun(TID, { type: "abort" });
		settleConfirm(true);
		expect(await done).toEqual({ data: undefined });
		expect(confirmStop).toHaveBeenCalledExactlyOnceWith(TID, "A");
		expect(cmd.mock.calls).toEqual([
			[TID, { type: "abort", orynTurn: "A", orynForce: "tk" }, undefined, true],
		]);
	});

	it("确认框开着时换了回合：不停新的，按新的重新问", async () => {
		show(turn("A", false));
		confirmStop.mockRejectedValueOnce(refuse("turn_changed"));
		const done = stopRun(TID, { type: "abort" });
		show(turn("B", false));
		settleConfirm(true);
		await vi.waitFor(() =>
			expect(confirmStore.getState().pending?.body).toContain("消息 B"),
		);
		expect(cmd).not.toHaveBeenCalled();
		settleConfirm(false);
		expect(await done).toBeUndefined();
		expect(cmd).not.toHaveBeenCalled();
		expect(stoppingStore.getState()).toEqual({});
	});

	it.each(["disconnected", "timeout", "stop_expired"])(
		"%s：告诉用户，不自动重试",
		async (code) => {
			show(turn("A", false));
			confirmStop.mockResolvedValue("tk");
			cmd.mockRejectedValue(refuse(code));
			const done = stopRun(TID, { type: "abort" });
			settleConfirm(true);
			expect(await done).toBeUndefined();
			expect(cmd).toHaveBeenCalledTimes(1);
			expect(toast()?.tone).toBe("err");
		},
	);

	it("两轮自动续跑之间也停得住，并说明取消的是接下来的自动继续", async () => {
		show({ ...turn("n1"), continues: "goal" });
		cmd.mockResolvedValue({ orynCancelled: "goal" } as never); // 钉住的 Core 的类型里还没有这个字段
		await stopRun(TID, { type: "abort" });
		expect(cmd.mock.calls[0]?.[1]).toMatchObject({ orynTurn: "n1" });
		expect(toast()?.text).toContain("已取消接下来的自动继续");
	});

	it("停的那条已结束、下一轮即将自动开始：说明将要继续的是哪一条", async () => {
		show({ ...turn("n1"), continues: "loop" });
		cmd.mockRejectedValue(refuse("turn_changed"));
		await stopRun(TID, { type: "abort" }).catch(() => undefined);
		expect(toast()?.text).toContain("即将自动继续");
	});
});
