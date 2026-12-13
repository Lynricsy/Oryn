/**
 * 「等你的」查询的对账（M48）：`attention.changed`、定时 / GitHub / Bot 变更与连接建立时失效 `["attention"]`；
 * 索引变化只有影响聚合的字段（状态、归档、种类、所属 / 派出的 Bot）变了才失效；卸载后取消订阅。不轮询。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { indexStore } from "../state/stores";
import {
	type AttentionSyncClient,
	attentionKeys,
	useRealtimeAttentionSync,
} from "./attention-queries";
import type { Thread } from "./client";

function th(id: string, p: Partial<Thread> = {}): Thread {
	return {
		id,
		title: id,
		titleSource: "auto",
		state: "idle",
		stateChangedAt: 1,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 1,
		updatedAt: 1,
		...p,
	};
}

type Cb = () => void;

function fakeClient() {
	const subs: Record<string, Set<Cb>> = {};
	const on = (name: string) => (cb: Cb) => {
		subs[name] ??= new Set();
		subs[name].add(cb);
		return () => subs[name]?.delete(cb);
	};
	return {
		client: {
			onAttentionChanged: on("attention"),
			onSchedulesChanged: on("schedules"),
			onGitHubChanged: on("github"),
			onBotsChanged: on("bots"),
		},
		fire: (name: string) => {
			for (const cb of subs[name] ?? []) cb();
		},
		count: () => Object.values(subs).reduce((n, s) => n + s.size, 0),
	};
}

function Sync({ client }: { client: AttentionSyncClient }): ReactNode {
	useRealtimeAttentionSync(client);
	return null;
}

afterEach(() => {
	indexStore.getState().setAll([], 0);
});

describe("useRealtimeAttentionSync", () => {
	it("推送、索引里相关字段变化时失效；卸载后取消订阅", () => {
		indexStore
			.getState()
			.setAll([th("W-1", { originBotId: "bot_primary" })], 1);
		const qc = new QueryClient();
		const invalidate = vi.spyOn(qc, "invalidateQueries");
		const fake = fakeClient();
		const { unmount } = render(
			<QueryClientProvider client={qc}>
				<Sync client={fake.client} />
			</QueryClientProvider>,
		);
		for (const name of ["attention", "schedules", "github", "bots"])
			fake.fire(name);
		expect(invalidate).toHaveBeenCalledTimes(4);
		expect(invalidate).toHaveBeenLastCalledWith({
			queryKey: attentionKeys.all,
		});
		// 标题、意图变化不失效；状态变化失效
		act(() =>
			indexStore.getState().upsertThread(
				th("W-1", {
					originBotId: "bot_primary",
					title: "改名",
					activity: "x",
				}),
			),
		);
		expect(invalidate).toHaveBeenCalledTimes(4);
		act(() =>
			indexStore
				.getState()
				.upsertThread(
					th("W-1", { originBotId: "bot_primary", state: "awaiting_input" }),
				),
		);
		expect(invalidate).toHaveBeenCalledTimes(5);
		// 补丁中后面的线程也要检查；快照重排不算内容变化，快照删行算。
		const a = th("W-1", {
			originBotId: "bot_primary",
			state: "awaiting_input",
		});
		const b = th("W-2");
		indexStore.getState().patch([a, b], [], 2);
		expect(invalidate).toHaveBeenCalledTimes(6);
		indexStore.getState().setAll([b, a], 3);
		expect(invalidate).toHaveBeenCalledTimes(6);
		indexStore.getState().setAll([a], 4);
		expect(invalidate).toHaveBeenCalledTimes(7);
		unmount();
		expect(fake.count()).toBe(0);
		act(() => indexStore.getState().upsertThread(th("W-2")));
		expect(invalidate).toHaveBeenCalledTimes(7);
	});
});
