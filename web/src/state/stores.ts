/**
 * zustand 状态：连接、线程索引、orb 表、按线程作用域的视图 store。
 * 线程 store 只经 reducer（`thread-reducer.ts`）变更，便于测试与回放。
 */
import { useStore } from "zustand";
import { createStore, type StoreApi } from "zustand/vanilla";
import {
	type AgentStatus,
	api,
	type Entry,
	type Orb,
	type Thread,
	unwrap,
	type WsEntries,
	type WsThreadSnapshot,
} from "../api/client";
import type { ContextBreakdown } from "../lib/context-segments";
import type { OptimisticAttachmentMeta } from "../lib/queue-message";
import type { ImageContent, SessionState } from "../omp/types";
import {
	applyMessageUpdateBatch,
	type JsonRecord,
	startLiveMessage,
} from "./message-builder";
import { NEW_THREAD_TURN, type RunningTurn, trackTurn } from "./running-turn";
import {
	applyAgentStatus,
	applyEntries,
	applyFrame,
	applyLiveReset,
	applyPlanResolved,
	applySnapshot,
	applyTranscriptReset,
	applyUiResolved,
	type HeldReason,
	initialThreadState,
	type OmpFrame,
	type OptimisticQueuedMessage,
	prependEntries,
	type QueueLane,
	strictlyOrdered,
	type ThreadViewState,
} from "./thread-reducer";

// ---------------------------------------------------------------- 连接

export type ConnectionStatus =
	| "idle"
	| "connecting"
	| "open"
	| "reconnecting"
	| "unauthorized";

export interface ConnectionState {
	status: ConnectionStatus;
	attempts: number;
	lastError?: string;
	/** 没连着时，最后一次收到服务端消息的时刻：页面上的内容停在这时。连上就清掉 */
	heardAt?: number | undefined;
	/** 服务端 `error` 消息（非命令引起的），供全局提示。 */
	errors: { key: number; code: string; message: string; threadId?: string }[];
}

export const connectionStore = createStore<ConnectionState>(() => ({
	status: "idle",
	attempts: 0,
	errors: [],
}));

export function useConnection<T>(selector: (s: ConnectionState) => T): T {
	return useStore(connectionStore, selector);
}

/** 正在重连：这时提交的消息可以留到连上再发。 */
export function isReconnecting(): boolean {
	const { status } = connectionStore.getState();
	return status === "connecting" || status === "reconnecting";
}

// ---------------------------------------------------------------- 线程索引

export interface IndexState {
	threads: Record<string, Thread>;
	/** 本次补丁触及的线程；全量快照为 null。只供订阅者与紧邻的上一个状态比较。 */
	threadPatch: readonly string[] | null;
	orbs: Record<string, Orb>;
	rev: number;
	loaded: boolean;
	/** 已删除、或订阅时服务端答复「不存在」的线程；之后又出现在索引里的以索引为准，见 `useThreadGone` */
	gone: ReadonlySet<string>;
	setAll(threads: Thread[], rev: number): void;
	patch(upsert: Thread[], remove: string[], rev: number): void;
	upsertThread(thread: Thread): void;
	upsertOrb(orb: Orb): void;
	removeThread(id: string): void;
	markGone(id: string): void;
}

export const indexStore = createStore<IndexState>((set) => ({
	threads: {},
	threadPatch: null,
	orbs: {},
	rev: 0,
	loaded: false,
	gone: new Set(),
	setAll: (threads, rev) =>
		set({
			threads: Object.fromEntries(threads.map((t) => [t.id, t])),
			threadPatch: null,
			rev,
			loaded: true,
		}),
	patch: (upsert, remove, rev) =>
		set((s) => {
			if (!upsert.length && !remove.length) return { rev };
			const threads = { ...s.threads };
			const threadPatch: string[] = [];
			for (const t of upsert) {
				threads[t.id] = t;
				threadPatch.push(t.id);
			}
			for (const id of remove) {
				delete threads[id];
				threadPatch.push(id);
			}
			return {
				threads,
				threadPatch,
				rev,
				// 线程只在删除时移出索引：正开着它的页面随即换成「找不到」
				gone: remove.length > 0 ? new Set([...s.gone, ...remove]) : s.gone,
			};
		}),
	upsertThread: (thread) =>
		set((s) =>
			s.threads[thread.id] === thread
				? s
				: {
						threads: { ...s.threads, [thread.id]: thread },
						threadPatch: [thread.id],
					},
		),
	upsertOrb: (orb) => set((s) => ({ orbs: { ...s.orbs, [orb.id]: orb } })),
	removeThread: (id) =>
		set((s) => {
			if (!s.threads[id]) return s;
			const threads = { ...s.threads };
			delete threads[id];
			return { threads, threadPatch: [id], gone: new Set(s.gone).add(id) };
		}),
	markGone: (id) => set((s) => ({ gone: new Set(s.gone).add(id) })),
}));

/** 增量推送直接用补丁；重连全量替换时也要检查从快照消失的线程。 */
export function changedThreadIds(s: IndexState, prev: IndexState) {
	if (s.threadPatch && s.threadPatch !== prev.threadPatch) return s.threadPatch;
	const ids = Object.keys(s.threads);
	for (const id in prev.threads) if (!s.threads[id]) ids.push(id);
	return ids;
}

export function useIndex<T>(selector: (s: IndexState) => T): T {
	return useStore(indexStore, selector);
}

/** 这个线程不存在（已删除或链接不对）。 */
export function useThreadGone(threadId: string): boolean {
	return useIndex((s) => !s.threads[threadId] && s.gone.has(threadId));
}

/**
 * 每台 orb 经 WS 推送（`orb`、`thread.snapshot`）落地的次数，供 REST 变更判断应答是否过期。
 * 同一生命周期内的桌面更新不改 `stateChangedAt`，比时间戳分不出新旧；WS 推送按服务端顺序到达，
 * 变更本身的结果也会随后推来，所以在途期间只要来过推送，就丢弃应答里的 orb 快照。
 */
const orbPushes = new Map<string, number>();

/** WS 推来的 orb：写入索引并计数。 */
export function acceptOrbPush(orb: Orb): void {
	orbPushes.set(orb.id, (orbPushes.get(orb.id) ?? 0) + 1);
	indexStore.getState().upsertOrb(orb);
}

/** 发 REST 变更前记下的推送计数。 */
export function orbPushMark(orbId: string): number {
	return orbPushes.get(orbId) ?? 0;
}

/** 全部 orb 的推送计数；没有的是 0。 */
export function orbPushMarks(): ReadonlyMap<string, number> {
	return new Map(orbPushes);
}

/** REST 变更的应答：发请求后没有新的推送才写入索引（否则推送更新）。 */
export function acceptOrbReply(orb: Orb, mark: number): void {
	if (orbPushMark(orb.id) === mark) indexStore.getState().upsertOrb(orb);
}

// ---------------------------------------------------------------- 线程视图

/** 线程 store 收到的消息（WS 消息去掉 threadId 后的子集）。 */
export type ThreadMessage =
	| { type: "thread.snapshot"; snapshot: WsThreadSnapshot }
	| {
			type: "entries";
			msg: Pick<WsEntries, "entries" | "leafEntryId">;
	  }
	| { type: "entries.earlier"; page: { entries: Entry[]; hasMore: boolean } }
	| { type: "frame"; frame: OmpFrame }
	| { type: "ui.resolved"; requestId: string }
	| { type: "live.reset"; processEnded: boolean }
	| { type: "transcript.reset"; transcriptRev: number }
	| { type: "agent.waiting"; waiting: ThreadViewState["waiting"] }
	| { type: "plan.resolved" }
	| { type: "agent.status"; status: AgentStatus }
	| { type: "agent.turn"; turn?: RunningTurn }
	| { type: "orb"; orb: Orb }
	| { type: "thread"; thread: Thread }
	| { type: "state"; state: SessionState }
	/** 回合进行中的 `get_context_report`：整份分项入库，并据其 `usedTokens` 改写 `state.contextUsage`（state 还没取到时只存分项）。 */
	| { type: "context"; breakdown: ContextBreakdown };

export interface ThreadStore extends ThreadViewState {
	/** 最近一次 `thread.snapshot` 的 lastSeq（本次订阅的补发目标）：本地 `lastSeq` 追上它即补发完毕。 */
	snapshotLastSeq: number;
	apply(messages: readonly ThreadMessage[]): void;
	patchLocal(patch: Partial<ThreadViewState>): void;
}

/** 纯 reducer：把一条线程消息应用到视图状态。 */
export function reduceThread(
	s: ThreadViewState,
	m: ThreadMessage,
): ThreadViewState {
	switch (m.type) {
		case "thread.snapshot":
			return applySnapshot(s, m.snapshot);
		case "entries":
			return applyEntries(s, m.msg);
		case "entries.earlier":
			return prependEntries(s, m.page);
		case "frame":
			return applyFrame(s, m.frame);
		case "ui.resolved":
			return applyUiResolved(s, m.requestId);
		case "live.reset":
			return applyLiveReset(s, m.processEnded);
		case "transcript.reset":
			return applyTranscriptReset(s, m.transcriptRev);
		case "agent.waiting":
			// 取回了全部消息就不再重试；再发一条从头算
			return {
				...s,
				waiting: m.waiting,
				startSlow: s.startSlow && m.waiting.length > 0,
			};
		case "plan.resolved":
			return applyPlanResolved(s);
		case "agent.turn":
			return { ...s, turn: trackTurn(s.turn, m.turn, Date.now()) };
		case "agent.status":
			return applyAgentStatus(s, m.status);
		case "orb": {
			const resumed =
				m.orb.state === "ready" &&
				s.orb !== undefined &&
				s.orb.state !== "ready";
			return resumed
				? {
						...s,
						orb: m.orb,
						orbResumeRev: s.orbResumeRev + 1,
						activityRev: s.activityRev + 1,
					}
				: { ...s, orb: m.orb };
		}
		case "thread":
			// 叶子也随线程摘要推送（switch_leaf / navigate_tree 由控制面改写叶子后经 index.patch 广播）
			return {
				...s,
				thread: m.thread,
				leafEntryId: m.thread.leafEntryId ?? s.leafEntryId,
			};
		case "state":
			return {
				...s,
				state: m.state,
				running: m.state.isStreaming || (s.running && !m.state.isSettled),
			};
		case "context": {
			const { usedTokens: tokens, contextWindow } = m.breakdown;
			return {
				...s,
				contextBreakdown: m.breakdown,
				// 与 omp `getContextUsage` 同一口径（同一个 usedTokens 计算）
				state: s.state && {
					...s.state,
					contextUsage: {
						tokens,
						contextWindow,
						percent: contextWindow > 0 ? (tokens / contextWindow) * 100 : 0,
					},
				},
			};
		}
	}
}

/**
 * 线程 store 表，Map 插入序即最近使用序（最旧在前）。有消费者（zustand 监听或 WS 订阅钉住）的 store 是活跃的，
 * 永不淘汰；非活跃的只保留最近使用的 `IDLE_THREAD_STORES` 个，更早的连同转录一并丢弃（WS1-01）。
 * 被淘汰的线程再次打开时 `peekThreadStore` 为空，订阅以 afterSeq=0 从头补发。
 */
const threadStores = new Map<string, ThreadStoreSlot>();

interface ThreadStoreSlot {
	store: StoreApi<ThreadStore>;
	/** zustand 监听数（`useThread`、`store.subscribe`）。 */
	listeners: number;
}

/** 非活跃线程 store 的保留个数。 */
const IDLE_THREAD_STORES = 8;

/** WS 订阅中的线程：其 store 是续传游标的来源，不可淘汰。 */
const pinnedThreads = new Set<string>();

function isIdle(threadId: string, slot: ThreadStoreSlot): boolean {
	return slot.listeners === 0 && !pinnedThreads.has(threadId);
}

/** 标记为最近使用（移到表尾）。 */
function touch(threadId: string, slot: ThreadStoreSlot) {
	threadStores.delete(threadId);
	threadStores.set(threadId, slot);
}

/** 非活跃 store 超出保留个数时，从最久未用的开始淘汰。 */
function trimIdleThreadStores() {
	let excess = -IDLE_THREAD_STORES;
	for (const [id, slot] of threadStores) if (isIdle(id, slot)) excess++;
	for (const [id, slot] of threadStores) {
		if (excess <= 0) return;
		if (isIdle(id, slot)) {
			threadStores.delete(id);
			excess--;
		}
	}
}

/** 消费者刚走完：变为非活跃时记为最近使用，再按上限淘汰。 */
function released(threadId: string) {
	const slot = threadStores.get(threadId);
	if (!slot || !isIdle(threadId, slot)) return;
	touch(threadId, slot);
	trimIdleThreadStores();
}

/** 登记本页刚建好的线程。 */
export function addCreatedThread(thread: Thread): Thread {
	indexStore.getState().upsertThread(thread);
	const store = getThreadStore(thread.id);
	if (store.getState().turn.current === undefined)
		store.setState({ turn: NEW_THREAD_TURN });
	return thread;
}

export function getThreadStore(threadId: string): StoreApi<ThreadStore> {
	const slot = threadStores.get(threadId);
	if (slot) {
		// 渲染期取到、订阅尚未挂上的 store 也算最近使用，免得同一提交里别处释放时把它淘汰
		if (isIdle(threadId, slot)) touch(threadId, slot);
		return slot.store;
	}
	const store = createStore<ThreadStore>((set, get) => ({
		...initialThreadState(threadId),
		snapshotLastSeq: 0,
		apply(messages) {
			const prev = get();
			let s: ThreadViewState = prev;
			let snapshotLastSeq: number | undefined;
			let i = 0;
			while (i < messages.length) {
				const m = messages[i];
				if (!m) {
					i++;
					continue;
				}
				// 连续补发只复制一次已加载的前缀。只合并严格递增的追加段；重叠或乱序
				// 仍逐帧归约，保留同序号覆盖与行键交接的先后关系。
				if (m.type === "entries" && messages[i + 1]?.type === "entries") {
					let last = s.awaitingReplay ? 0 : (s.entries.at(-1)?.seq ?? 0);
					let leafEntryId = m.msg.leafEntryId;
					const pages: Entry[][] = [];
					for (let j = i; j < messages.length; j++) {
						const page = messages[j];
						if (page?.type !== "entries") break;
						const { entries } = page.msg;
						if (!strictlyOrdered(entries, last)) break;
						pages.push(entries);
						last = entries.at(-1)?.seq ?? last;
						leafEntryId = page.msg.leafEntryId ?? leafEntryId;
					}
					if (pages.length > 1) {
						const entries: Entry[] = [];
						for (const page of pages) {
							for (const entry of page) entries.push(entry);
						}
						s = applyEntries(s, { entries, leafEntryId });
						i += pages.length;
						continue;
					}
				}
				// 同批连续多条 message_update 合并为一次浅拷贝与批末 JSON 解析
				if (
					m.type === "frame" &&
					m.frame.type === "message_update" &&
					!s.liveSuppressed
				) {
					let j = i + 1;
					while (
						j < messages.length &&
						messages[j]?.type === "frame" &&
						(messages[j] as Extract<ThreadMessage, { type: "frame" }>).frame
							.type === "message_update"
					) {
						j++;
					}
					if (j - i > 1) {
						const batchFrames: JsonRecord[] = [];
						for (let k = i; k < j; k++) {
							batchFrames.push(
								(messages[k] as Extract<ThreadMessage, { type: "frame" }>)
									.frame as unknown as JsonRecord,
							);
						}
						const firstBatch = batchFrames[0];
						if (!firstBatch) {
							i = j;
							continue;
						}
						const live =
							s.liveMessage ??
							startLiveMessage(firstBatch, `live-${s.liveSerial}`);
						const nextLive = applyMessageUpdateBatch(live, batchFrames);
						if (nextLive !== s.liveMessage) {
							s = {
								...s,
								liveMessage: nextLive,
								liveSerial: s.liveMessage ? s.liveSerial : s.liveSerial + 1,
							};
						}
						i = j;
						continue;
					}
				}
				s = reduceThread(s, m);
				if (m.type === "thread.snapshot") snapshotLastSeq = m.snapshot.lastSeq;
				i++;
			}
			if (s === prev && snapshotLastSeq === undefined) return;
			set(snapshotLastSeq === undefined ? s : { ...s, snapshotLastSeq });
		},
		patchLocal(patch) {
			set(patch);
		},
	}));
	const created: ThreadStoreSlot = { store, listeners: 0 };
	const subscribe = store.subscribe;
	store.subscribe = (listener) => {
		const off = subscribe(listener);
		created.listeners++;
		let done = false;
		return () => {
			if (done) return;
			done = true;
			off();
			created.listeners--;
			if (threadStores.get(threadId) === created) released(threadId);
		};
	};
	threadStores.set(threadId, created);
	trimIdleThreadStores();
	return store;
}

export function peekThreadStore(
	threadId: string,
): StoreApi<ThreadStore> | undefined {
	return threadStores.get(threadId)?.store;
}

/** WS 订阅开始：钉住线程 store，订阅期间不淘汰。 */
export function pinThreadStore(threadId: string) {
	pinnedThreads.add(threadId);
}

/** WS 订阅结束：解除钉住，store 转为非活跃时参与有界保留。 */
export function unpinThreadStore(threadId: string) {
	pinnedThreads.delete(threadId);
	released(threadId);
}

/** 线程已删除：立即丢弃其 store。 */
export function dropThreadStore(threadId: string) {
	threadStores.delete(threadId);
}

export function useThread<T>(
	threadId: string,
	selector: (s: ThreadStore) => T,
): T {
	return useStore(getThreadStore(threadId), selector);
}

/**
 * agent 此刻能应答只读查询（`get_*`）：agent 就绪且所在 orb 为 `ready`。orb 挂起（冻结 / 停机）期间 agent 状态
 * 仍是 ready，但控制面会以 `agent_unavailable` 拒绝只读查询且不会重放；以此为条件的查询在 orb 恢复后自然重发。
 * 线程 store 还没有 orb（尚未收到快照）时只看 agent 状态。
 */
export function agentQueryable(s: ThreadViewState): boolean {
	return (
		s.agentStatus === "ready" &&
		(s.orb === undefined || s.orb.state === "ready")
	);
}

/** agent 进程确定不在：已退出，或线程没有 orb，或 orb 已停机 / 失败 / 删除。此时进程内的后台任务与子 agent 不可能还在跑。 */
export function agentGone(s: ThreadViewState): boolean {
	if (!s.snapshotReceived) return false;
	if (s.agentStatus === "exited" || s.orb === undefined) return true;
	const st = s.orb.state;
	return (
		st === "stopped" || st === "failed" || st === "deleting" || st === "deleted"
	);
}

/** 尾部订阅的窗口（M19）：对话页（线程、助手对话、Space 聊天）从头补发时只收最近这么多条，更早的在转录顶部逐页加载。 */
export const TAIL_ENTRIES = 600;

/** 向前翻页每页条数（M19）。 */
export const EARLIER_PAGE_SIZE = 500;

/**
 * 在途的向前翻页：顶部按钮、滚到顶、定位条目、原位 Rewind 的过滤都可能同时要求翻页，
 * 同一线程同一窗口起点（同一转录版本）只发一次请求，后来者等同一个结果。
 */
const earlierLoads = new Map<string, { key: string; run: Promise<void> }>();

/** 加载 `windowStart` 之前的一页条目并入线程 store（M19 向前翻页）；没有开窗时不发请求。 */
export function loadEarlierEntries(threadId: string): Promise<void> {
	const store = getThreadStore(threadId);
	const { windowStart, transcriptRev } = store.getState();
	if (windowStart <= 0) return Promise.resolve();
	const key = `${windowStart}:${transcriptRev}`;
	const running = earlierLoads.get(threadId);
	if (running?.key === key) return running.run;
	const run = (async () => {
		const page = await unwrap(
			api.GET("/api/v1/threads/{id}/entries", {
				params: {
					path: { id: threadId },
					query: { before: windowStart + 1, limit: EARLIER_PAGE_SIZE },
				},
			}),
		);
		// 请求在途期间转录被重置或窗口已前移：丢弃过期的页
		const now = store.getState();
		if (now.windowStart !== windowStart || now.transcriptRev !== transcriptRev)
			return;
		store.getState().apply([{ type: "entries.earlier", page }]);
	})().finally(() => {
		if (earlierLoads.get(threadId)?.run === run) earlierLoads.delete(threadId);
	});
	earlierLoads.set(threadId, { key, run });
	return run;
}

/** 活动分支已加载这么多条就算有得看（工具多的回合折成一行，取得宽一些）。 */
const BRANCH_MIN_ENTRIES = 100;

/** 缓存 (entries, leafEntryId) 的查询，避免每次流式 liveMessage 增量扫描整条 entries 数组。 */
const branchCutCache = new WeakMap<
	readonly Entry[],
	{ leaf: string; cut: boolean }
>();

/** 从叶子沿 `parentId` 往上走，不到 `BRANCH_MIN_ENTRIES` 条就断在已加载范围之外（上级总排在下级之前，倒着扫一遍即可）。 */
function branchCut(entries: readonly Entry[], leaf: string): boolean {
	let want: string | undefined = leaf;
	let found = 0;
	for (let i = entries.length - 1; i >= 0; i--) {
		const entry = entries[i] as Entry;
		if (entry.entryId !== want) continue;
		want = entry.parentId;
		if (!want || ++found >= BRANCH_MIN_ENTRIES) return false;
	}
	return true;
}

/**
 * 活动分支大半落在尾窗之前（M19）：补发已追上快照，叶子是明确的非空 id，窗口前还有更早的页，而叶子或它不远处的上级
 * 不在已加载的条目里。尾窗按最新条目的 seq 截取、不看分支：回退到很早的位置后（不论有没有再发新消息）重订阅即是这样，
 * 窗口里装的几乎全是被放弃的分支，对话看起来是空的。
 */
export function leafBeforeWindow(s: ThreadStore): boolean {
	const leaf = s.leafEntryId;
	if (s.windowStart <= 0 || !leaf || s.lastSeq < s.snapshotLastSeq)
		return false;
	const cached = branchCutCache.get(s.entries);
	if (cached && cached.leaf === leaf) return cached.cut;
	const cut = branchCut(s.entries, leaf);
	branchCutCache.set(s.entries, { leaf, cut });
	return cut;
}

/** 正在为活动叶向前补页的线程：同一线程同时只跑一轮。 */
const leafFills = new Map<string, Promise<void>>();

/**
 * 活动分支落在尾窗之前时逐页向前补取，直到够看或到了开头。页被丢弃（期间转录重置或窗口已前移）后
 * 按最新状态重新判断；一页之后窗口与版本都没变就停下。
 */
export function loadEarlierUntilLeaf(threadId: string): Promise<void> {
	const running = leafFills.get(threadId);
	if (running) return running;
	const run = (async () => {
		const store = getThreadStore(threadId);
		let s = store.getState();
		while (leafBeforeWindow(s)) {
			await loadEarlierEntries(threadId);
			const now = store.getState();
			if (
				now.windowStart === s.windowStart &&
				now.transcriptRev === s.transcriptRev
			)
				return;
			s = now;
		}
	})().finally(() => leafFills.delete(threadId));
	leafFills.set(threadId, run);
	return run;
}

let optimisticQueueSeq = 0;

/**
 * 往线程本地乐观队列压入一条引导 / 排队消息，记录提交时刻的权威基线以便精确去重。
 * `held`：暂存的消息及其原因（orb 搬迁 / 工作区恢复 / 断网，见 `OptimisticQueuedMessage.held`）。
 */
export function addOptimisticQueue(
	threadId: string,
	lane: QueueLane,
	text: string,
	images?: ImageContent[],
	attachments?: OptimisticAttachmentMeta[],
	held?: HeldReason,
	cancel?: () => void,
): string {
	const id = `__opt_q_${++optimisticQueueSeq}`;
	const store = getThreadStore(threadId);
	const state = store.getState();
	const baselineIds = (state.queueItems?.[lane] ?? []).map((x) => x.id);
	const baselineCount =
		state.queueItems?.[lane].length ?? state.queue?.[lane].length ?? 0;
	const item: OptimisticQueuedMessage = {
		id,
		lane,
		text,
		...(images && images.length > 0 ? { images } : {}),
		...(attachments && attachments.length > 0 ? { attachments } : {}),
		baselineIds,
		baselineCount,
		timestamp: Date.now(),
		...(held ? { held } : {}),
		...(cancel ? { cancel } : {}),
	};
	store.getState().patchLocal({
		optimisticQueue: [...state.optimisticQueue, item],
	});
	return id;
}

/** 命令已应答：标记乐观项为 settled，若已被权威 `queue_update` 接管则无操作。 */
export function settleOptimisticQueue(threadId: string, id: string): void {
	const store = peekThreadStore(threadId);
	if (!store) return;
	const prev = store.getState().optimisticQueue;
	if (!prev.some((o) => o.id === id)) return;
	store.getState().patchLocal({
		optimisticQueue: prev.map((o) =>
			o.id === id ? { ...o, settled: true } : o,
		),
	});
}

/** 断网时留着的那条写出去了：不再是「恢复连接后发送」，也不能取消。 */
export function releaseOptimisticQueue(threadId: string, id: string): void {
	const store = peekThreadStore(threadId);
	store?.getState().patchLocal({
		optimisticQueue: store
			.getState()
			.optimisticQueue.map((o) =>
				o.id === id ? { ...o, held: undefined, cancel: undefined } : o,
			),
	});
}

/** 发送失败或兜底清理：移除指定的本地乐观排队项。 */
export function removeOptimisticQueue(threadId: string, id: string): void {
	const store = peekThreadStore(threadId);
	if (!store) return;
	const prev = store.getState().optimisticQueue;
	const next = prev.filter((o) => o.id !== id);
	if (next.length !== prev.length)
		store.getState().patchLocal({ optimisticQueue: next });
}
/** 仅测试用：清空所有线程 store。 */
export function resetThreadStores() {
	threadStores.clear();
	pinnedThreads.clear();
	leafFills.clear();
}
