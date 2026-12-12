/**
 * 事项查询与服务端对账（M49）：`work_items.changed{botId}` 只失效该 Bot 的列表与单条（事件全部）；重连（null）与
 * `attention.changed` 全部失效；线程索引里被事项链接到的线程状态变了，失效链接到它的单条与含它的列表，别的线程变化不失效。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { threads as fixtureThreads } from "../mock/fixtures";
import { indexStore } from "../state/stores";
import type { Thread } from "./client";
import {
	useRealtimeWorkItemsSync,
	type WorkItem,
	type WorkItemsSyncClient,
	workItemKeys,
} from "./workitem-queries";

function fakeClient() {
	const items = new Set<(botId: string | null) => void>();
	const attention = new Set<() => void>();
	const client: WorkItemsSyncClient = {
		onWorkItemsChanged: (cb) => {
			items.add(cb);
			return () => items.delete(cb);
		},
		onAttentionChanged: (cb) => {
			attention.add(cb);
			return () => attention.delete(cb);
		},
	};
	return {
		client,
		items: (botId: string | null) => {
			for (const cb of items) cb(botId);
		},
		attention: () => {
			for (const cb of attention) cb();
		},
	};
}

const T = fixtureThreads[0] as Thread;

function item(n: number, botId: string, threadId?: string): WorkItem {
	return {
		id: `wit_${n}`,
		number: n,
		botId,
		title: "x",
		description: "",
		doneMeans: "",
		status: "working",
		version: 1,
		lastEventId: 1,
		othersLastEventId: 1,
		createdBy: "bot",
		createdAt: 0,
		updatedAt: 0,
		lastActivityAt: 0,
		links: threadId
			? [{ kind: "thread", ref: threadId, addedEvent: 1, state: "working" }]
			: [],
		openWork: [],
		needsYou: false,
		waitingOn: [],
	};
}

function setup() {
	const qc = new QueryClient();
	const f = fakeClient();
	qc.setQueryData(workItemKeys.list("bot_a", "open"), {
		items: [item(1, "bot_a", T.id)],
	});
	qc.setQueryData(workItemKeys.list("bot_b", "open"), {
		items: [item(2, "bot_b")],
	});
	qc.setQueryData(workItemKeys.item(1), item(1, "bot_a", T.id));
	qc.setQueryData(workItemKeys.item(2), item(2, "bot_b"));
	qc.setQueryData(workItemKeys.events(2), { events: [] });
	render(
		<QueryClientProvider client={qc}>
			<Host client={f.client} />
		</QueryClientProvider>,
	);
	return { qc, f, stale: () => staleKeys(qc) };
}

function Host({ client }: { client: WorkItemsSyncClient }) {
	useRealtimeWorkItemsSync(client);
	return null;
}

function staleKeys(qc: QueryClient): string[] {
	return qc
		.getQueryCache()
		.getAll()
		.filter((q) => q.state.isInvalidated)
		.map((q) => q.queryKey.join("/"))
		.sort();
}

afterEach(() => indexStore.getState().setAll([], 0));

describe("useRealtimeWorkItemsSync", () => {
	it("work_items.changed 只失效该 Bot 的列表与单条，事件全部失效", () => {
		const { f, stale } = setup();
		f.items("bot_b");
		expect(stale()).toEqual([
			"workItems/events/2",
			"workItems/item/2",
			"workItems/list/bot_b/open",
		]);
	});

	it("重连（null）与 attention.changed 全部失效", () => {
		const a = setup();
		a.f.items(null);
		expect(a.stale()).toHaveLength(5);
		const b = setup();
		b.f.attention();
		expect(b.stale()).toHaveLength(5);
	});

	it("只有活动变化时不失效；批量补丁移除被链接的线程时失效", () => {
		indexStore.getState().setAll(fixtureThreads, 1);
		const { stale } = setup();
		indexStore.getState().patch([{ ...T, activity: "更新进度" }], [], 2);
		expect(stale()).toEqual([]);
		indexStore.getState().patch([], [T.id], 3);
		expect(stale()).toEqual(["workItems/item/1", "workItems/list/bot_a/open"]);
	});

	it("被链接的线程状态变了才失效链接到它的单条与列表", () => {
		indexStore.getState().setAll(fixtureThreads, 1);
		const { stale } = setup();
		const other = fixtureThreads[1] as Thread;
		indexStore.getState().upsertThread({ ...other, title: `${other.title}!` });
		expect(stale()).toEqual([]);
		indexStore.getState().upsertThread({
			...T,
			state: T.state === "error" ? "idle" : "error",
		});
		expect(stale()).toEqual(["workItems/item/1", "workItems/list/bot_a/open"]);
	});
});
