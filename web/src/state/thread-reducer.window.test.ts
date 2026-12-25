import { afterEach, describe, expect, it, vi } from "vitest";
import type { Entry, Thread, WsThreadSnapshot } from "../api/client";
import {
	getThreadStore,
	leafBeforeWindow,
	loadEarlierEntries,
	reduceThread,
	type ThreadMessage,
} from "./stores";
import {
	applyEntries,
	applySnapshot,
	applyTranscriptReset,
	initialThreadState,
	prependEntries,
	type ThreadViewState,
} from "./thread-reducer";

const TID = "T-window";

function entry(seq: number): Entry {
	return {
		seq,
		file: "s.jsonl",
		entryId: `e${seq}`,
		type: "message",
		ts: 0,
		payload: { type: "message", id: `e${seq}`, message: { role: "user" } },
	};
}

const range = (from: number, to: number) =>
	Array.from({ length: to - from + 1 }, (_, i) => entry(from + i));

function snapshot(over: Partial<WsThreadSnapshot> = {}): WsThreadSnapshot {
	return {
		type: "thread.snapshot",
		threadId: TID,
		thread: { id: TID } as Thread,
		agent: { status: "none", pendingUi: [], subagents: [], live: [] },
		lastSeq: 1000,
		transcriptRev: 0,
		fullReplay: false,
		...over,
	};
}

/** 尾部订阅：快照开窗 900，随后补发 901..1000。 */
function windowed(): ThreadViewState {
	let s = applySnapshot(
		initialThreadState(TID),
		snapshot({ windowStart: 900 }),
	);
	s = applyEntries(s, { entries: range(901, 1000) });
	return s;
}

describe("尾部窗口（M19）", () => {
	it("快照的 windowStart 落地；不带窗口的快照为 0", () => {
		expect(windowed().windowStart).toBe(900);
		expect(applySnapshot(initialThreadState(TID), snapshot()).windowStart).toBe(
			0,
		);
	});

	it("续传快照（未开窗）保留本地窗口；全量重放以新快照为准", () => {
		const s = windowed();
		expect(applySnapshot(s, snapshot()).windowStart).toBe(900);
		expect(
			applySnapshot(s, snapshot({ fullReplay: true, transcriptRev: 2 }))
				.windowStart,
		).toBe(0);
		expect(applyTranscriptReset(s, 3).windowStart).toBe(0);
	});

	it("并入更早一页：顺序正确、lastSeq 不回退、窗口前移", () => {
		let s = windowed();
		s = reduceThread(s, {
			type: "entries.earlier",
			page: { entries: range(401, 900), hasMore: true },
		});
		expect(s.entries.map((e) => e.seq)).toEqual(
			range(401, 1000).map((e) => e.seq),
		);
		expect(s.lastSeq).toBe(1000);
		expect(s.windowStart).toBe(400);

		s = prependEntries(s, { entries: range(1, 400), hasMore: false });
		expect(s.entries).toHaveLength(1000);
		expect(s.entries[0]?.seq).toBe(1);
		expect(s.entries.at(-1)?.seq).toBe(1000);
		expect(s.lastSeq).toBe(1000);
		expect(s.windowStart).toBe(0);
	});

	it("追加保留批内同序号的到达顺序，前插和重叠页按序号取末条", () => {
		const first = { ...entry(6), entryId: "first" };
		const last = { ...entry(6), entryId: "last" };
		const appended = applyEntries(initialThreadState(TID), {
			entries: [first, entry(5), last],
		});
		expect(appended.entries).toEqual([entry(5), first, last]);
		const earlier = prependEntries(appended, {
			entries: [entry(3), entry(2)],
			hasMore: true,
		});
		expect(earlier.entries).toEqual([entry(2), entry(3), entry(5), last]);
		expect(earlier.windowStart).toBe(1);
		const updated = { ...entry(3), entryId: "new" };
		const merged = applyEntries(earlier, {
			entries: [entry(3), entry(7), updated, entry(4)],
		});
		expect(merged.entries).toEqual([
			entry(2),
			updated,
			entry(4),
			entry(5),
			last,
			entry(7),
		]);
		expect(merged.lastSeq).toBe(7);
	});

	it("并入后新条目照常追加在末尾", () => {
		let s = prependEntries(windowed(), {
			entries: range(401, 900),
			hasMore: true,
		});
		s = applyEntries(s, { entries: [entry(1001)] });
		expect(s.entries.at(-1)?.seq).toBe(1001);
		expect(s.lastSeq).toBe(1001);
		expect(s.windowStart).toBe(400);
	});

	it("整段换掉转录时补发到达前暂留旧条目，首批补发或更早一页到达时丢弃", () => {
		const stale = windowed();
		let s = applySnapshot(
			stale,
			snapshot({ lastSeq: 2000, windowStart: 1900, fullReplay: true }),
		);
		expect(s.awaitingReplay).toBe(true);
		expect(s.entries).toBe(stale.entries);
		expect(s.lastSeq).toBe(0);
		expect(s.windowStart).toBe(1900);

		// 补发前断线重连：暂留的旧条目不作续传基础
		s = applySnapshot(s, snapshot({ lastSeq: 2000, windowStart: 1900 }));
		expect(s.awaitingReplay).toBe(true);
		expect(s.lastSeq).toBe(0);

		const replayed = applyEntries(s, { entries: range(1901, 2000) });
		expect(replayed.awaitingReplay).toBe(false);
		expect(replayed.entries.map((e) => e.seq)).toEqual(
			range(1901, 2000).map((e) => e.seq),
		);

		const paged = prependEntries(s, {
			entries: range(1801, 1900),
			hasMore: true,
		});
		expect(paged.awaitingReplay).toBe(false);
		expect(paged.entries[0]?.seq).toBe(1801);
		expect(paged.entries.at(-1)?.seq).toBe(1900);
	});

	it("补发区间的条目都已删除（lastSeq 不回退）：零条的收尾消息结束等待、丢弃旧条目", () => {
		let s = applySnapshot(
			windowed(),
			snapshot({ lastSeq: 2000, fullReplay: true }),
		);
		expect(s.awaitingReplay).toBe(true);
		s = applyEntries(s, { entries: [] });
		expect(s.awaitingReplay).toBe(false);
		expect(s.entries).toEqual([]);
		expect(s.lastSeq).toBe(0);
	});

	it("更早页抢在补发前到达，空收尾不能把页尾当作续传游标", () => {
		const fresh = applySnapshot(
			initialThreadState(TID),
			snapshot({ windowStart: 900, fullReplay: true }),
		);
		const paged = prependEntries(fresh, {
			entries: range(401, 900),
			hasMore: true,
		});
		expect(applyEntries(paged, { entries: [] }).lastSeq).toBe(0);
	});

	it("批内连续回放保留空叶、稀疏游标与同序号覆盖，不跨重置合并", () => {
		const store = getThreadStore(TID);
		const replay = (entries: Entry[], leafEntryId?: string): ThreadMessage => ({
			type: "entries",
			msg: { entries, leafEntryId },
		});
		const batches: ThreadMessage[][] = [
			[
				replay([entry(1001)], "e1001"),
				replay([], ""),
				replay([entry(1003), entry(1005)]),
			],
			[
				replay([entry(1006)]),
				replay([entry(1008), entry(1007)]),
				replay([{ ...entry(1008), entryId: "replacement" }]),
			],
			[
				replay([entry(1009)]),
				replay([entry(1010)]),
				{ type: "transcript.reset", transcriptRev: 1 },
				replay([]),
				replay([entry(2)], "e2"),
				replay([entry(4)]),
			],
		];
		let expected = windowed();
		store.setState(expected);
		for (const batch of batches) {
			expected = batch.reduce(reduceThread, expected);
			store.getState().apply(batch);
			expect(store.getState()).toMatchObject(expected);
		}
		store.setState(initialThreadState(TID));
	});

	it("没有条目要补发的快照不进入等待", () => {
		const s = applySnapshot(initialThreadState(TID), snapshot({ lastSeq: 0 }));
		expect(s.awaitingReplay).toBe(false);
		expect(windowed().awaitingReplay).toBe(false);
	});
});

describe("loadEarlierEntries（向前翻页）", () => {
	afterEach(() => {
		vi.unstubAllGlobals();
		getThreadStore(TID).setState(initialThreadState(TID));
	});

	it("同一窗口起点的翻页在途时只发一次请求，后来者等同一个结果；页到后窗口前移，下一页照常请求", async () => {
		getThreadStore(TID).setState(windowed());
		const asked: string[] = [];
		vi.stubGlobal("fetch", async (input: RequestInfo | URL) => {
			const url = new URL(
				input instanceof Request ? input.url : String(input),
				"http://x",
			);
			asked.push(url.search);
			const before = Number(url.searchParams.get("before"));
			const from = Math.max(1, before - 500);
			return Response.json({
				entries: range(from, before - 1),
				hasMore: from > 1,
			});
		});
		const a = loadEarlierEntries(TID);
		const b = loadEarlierEntries(TID);
		expect(b).toBe(a);
		await Promise.all([a, b]);
		expect(asked).toEqual(["?before=901&limit=500"]);
		expect(getThreadStore(TID).getState().windowStart).toBe(400);
		await loadEarlierEntries(TID);
		expect(asked).toHaveLength(2);
		expect(getThreadStore(TID).getState().windowStart).toBe(0);
	});
});

describe("活动分支落在尾窗之前", () => {
	/** 分支上的一条：上级缺省是前一条 */
	const linked = (seq: number, parent = seq - 1): Entry => ({
		...entry(seq),
		parentId: parent > 0 ? `e${parent}` : undefined,
	});
	const chain = (from: number, to: number) =>
		Array.from({ length: to - from + 1 }, (_, i) => linked(from + i));
	const view = (entries: Entry[], windowStart: number, leaf: string) => {
		const store = getThreadStore(`T-branch-${windowStart}-${entries.length}`);
		store.setState({
			entries,
			windowStart,
			leafEntryId: leaf,
			lastSeq: entries.at(-1)?.seq ?? 0,
			snapshotLastSeq: entries.at(-1)?.seq ?? 0,
		});
		return leafBeforeWindow(store.getState());
	};

	it("回退到很早的位置又发了新消息：上级在窗口外，要补取；补到上级后停下", () => {
		// 1..18 是上文，19..1000 是被放弃的分支，1001 接在 18 后面
		const latest = linked(1001, 18);
		expect(view([...chain(401, 1000), latest], 400, "e1001")).toBe(true);
		expect(view([...chain(1, 1000), latest], 0, "e1001")).toBe(false);
	});

	it("没有回退过的长对话不补取", () => {
		expect(view(chain(401, 1000), 400, "e1000")).toBe(false);
	});
});
