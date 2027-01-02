/** 项目主页的线程排法：谁在上面、谁进「最近」、旧错误何时下沉、定时只留哪几次。 */
import { describe, expect, it } from "vitest";
import type { Thread } from "../../../api/client";
import { waitingQueue } from "../../../lib/inbox";
import type { AppNotification } from "../../../state/notifications";
import { homeThreads } from "./home-threads";

const H = 3600_000;
const NOW = 1_000 * H;

const th = (id: string, p: Partial<Thread> = {}): Thread => ({
	id,
	title: id,
	titleSource: "auto",
	state: "idle",
	stateChangedAt: NOW - H,
	pinned: false,
	labels: [],
	unread: false,
	createdAt: 1,
	updatedAt: NOW - H,
	projectId: "p",
	...p,
});

function sort(list: Thread[], notes: AppNotification[] = []) {
	const threads = Object.fromEntries(list.map((t) => [t.id, t]));
	const { focus, recent } = homeThreads(
		list,
		waitingQueue({ threads }, notes, NOW),
		NOW,
	);
	return {
		focus: focus.map((h) => h.thread.id),
		recent: recent.map((h) => h.thread.id),
		unlisted: Object.fromEntries(
			[...focus, ...recent]
				.filter((h) => h.unlisted)
				.map((h) => [h.thread.id, h.unlisted]),
		),
	};
}

describe("homeThreads", () => {
	it("等你的最前（等得最久的先），再是出错、在跑；其余按最后活动新的在前", () => {
		const got = sort([
			th("old", { lastMessageAt: NOW - 9 * H }),
			th("run", { state: "working" }),
			th("setup", { state: "provisioning", createdAt: 2 }),
			th("new", { lastMessageAt: NOW - 2 * H, lastPromptAt: 5 }),
			th("err", { state: "error" }),
			th("wait1", { state: "awaiting_input", stateChangedAt: NOW - H }),
			th("wait9", { state: "awaiting_input", stateChangedAt: NOW - 9 * H }),
		]);
		expect(got.focus).toEqual(["wait9", "wait1", "err", "setup", "run"]);
		expect(got.recent).toEqual(["new", "old"]);
	});

	it("错误满 72 小时还留在上面，再久就按时间进「最近」；等你的多旧都在上面", () => {
		const got = sort([
			th("idle", { lastMessageAt: NOW - 80 * H }),
			th("edge", { state: "error", lastMessageAt: NOW - 72 * H }),
			th("stale", { state: "error", lastMessageAt: NOW - 72 * H - 1 }),
			th("wait", {
				state: "awaiting_input",
				stateChangedAt: NOW - 400 * H,
				lastMessageAt: NOW - 400 * H,
			}),
		]);
		expect(got.focus).toEqual(["wait", "edge"]);
		expect(got.recent).toEqual(["stale", "idle"]);
	});

	it("定时只留最新一次；较早的在等、在跑、出错没看过照样列出，没列的次数只写一处", () => {
		const run = (n: number, p: Partial<Thread> = {}) =>
			th(`n${n}`, {
				scheduleRun: { scheduleId: "s", run: n },
				lastMessageAt: NOW - (20 - n) * H,
				...p,
			});
		const got = sort([
			run(1, { state: "error", unread: true }),
			run(2, { state: "error" }),
			run(3),
			run(4, { state: "awaiting_input" }),
			run(5, { state: "working" }),
			run(6),
			run(7),
			th("other", { scheduleRun: { scheduleId: "x", run: 1 } }),
		]);
		expect(got.focus).toEqual(["n4", "n1", "n5"]);
		expect(got.recent).toEqual(["other", "n7"]);
		expect(got.unlisted).toEqual({ n4: 3 });
	});

	it("较早一次没看过的错误放旧了也不藏起来", () => {
		const got = sort([
			th("n1", {
				state: "error",
				unread: true,
				lastMessageAt: NOW - 100 * H,
				scheduleRun: { scheduleId: "s", run: 1 },
			}),
			th("n2", { scheduleRun: { scheduleId: "s", run: 2 } }),
		]);
		expect(got.focus).toEqual([]);
		expect(got.recent).toEqual(["n2", "n1"]);
		expect(got.unlisted).toEqual({});
	});

	it("推迟的不顶在上面；已经在别处答了的不再算等你", () => {
		const got = sort(
			[
				th("later", { state: "awaiting_input", snoozedUntil: NOW + H }),
				th("answered", { state: "awaiting_input" }),
				th("wait", { state: "awaiting_input" }),
			],
			[
				{
					id: "n",
					kind: "input",
					threadId: "answered",
					createdAt: NOW - H,
					resolvedAt: NOW,
				} as AppNotification,
			],
		);
		expect(got.focus).toEqual(["wait", "answered"]);
		expect(got.recent).toEqual(["later"]);
	});
});
