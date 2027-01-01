/**
 * 收件箱、手机首页、快速作答里的回答先交给服务端存着，3 秒内能撤回，到点由服务端送出（`docs/protocol.md`「暂存的回答」）。
 *
 * - 服务端收下才算数：推送、提交的应答、清单都并进同一份记录，先后乱了也只往前走（`outdated`）。
 * - 没等到应答时不知道存没存下：先对一次清单，里面有这次的键就是存下了；没有就算没交上去，同样的内容再交仍用原来的键。
 * - 不能暂存的、旧控制面没有这个接口的，回 `direct`，由调用方照旧直接送。
 * - 写的内容只在内存里（见 `ask-drafts.ts`），送到了才清，撤回和没送成的都还在。
 */
import { useEffect } from "react";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { ApiError, api, unwrap } from "../api/client";
import {
	type Held,
	type HeldAnswer,
	type HeldMine,
	type HoldBody,
	isActive,
	latest,
	outdated,
	undoUntil,
} from "../lib/held";
import { cardId } from "../lib/inbox";
import { commandKey, type RealtimeClient, realtime } from "../realtime/socket";
import { askSentOf, markAskSent, settleAskDraft } from "./ask-drafts";

/** 送到之后，提问从清单里消失之前留着记录，免得那张卡又冒出来。 */
export const SENT_KEEP_MS = 10_000;

interface State {
	records: ReadonlyMap<string, Held>;
	/** 控制面有没有这组接口；还没问过时不知道 */
	supported: boolean | undefined;
}

const store = createStore<State>(() => ({
	records: new Map(),
	supported: undefined,
}));

/** 这台设备交过、还没有结局的，按幂等键。 */
interface Attempt {
	mine: HeldMine;
	content: string;
	started: number;
}
const attempts = new Map<string, Attempt>();

function write(change: (records: Map<string, Held>) => void): void {
	const records = new Map(store.getState().records);
	change(records);
	store.setState({ records });
}

/**
 * 草稿跟着结局走：存下了就不再问「要不要保存」，送到了才删，撤回、没送成的放回来接着改。别的设备答的不碰；
 * 刷新后没有 `attempts`，靠草稿里留着的键认。
 */
function settleDraft(a: HeldAnswer, mine: boolean): void {
	for (const reqId of [a.requestId, a.notificationId]) {
		if (!reqId || (!mine && askSentOf(a.threadId, reqId)?.key !== a.key))
			continue;
		if (a.state === "sent") settleAskDraft(a.threadId, reqId, a.key);
		else if (isActive(a))
			markAskSent(a.threadId, reqId, { key: a.key, stored: true });
		else if (a.reason === "unconfirmed")
			markAskSent(a.threadId, reqId, { key: a.key });
		else markAskSent(a.threadId, reqId, undefined);
	}
}

/** 并入服务端给的一条，返回现在的记录。 */
function merge(a: HeldAnswer, received: number): Held {
	const prev = store.getState().records.get(a.id);
	if (prev && outdated(a, prev.answer)) return prev;
	const attempt = attempts.get(a.key);
	const mine = prev?.mine ?? attempt?.mine;
	const next: Held = {
		answer: a,
		until: undoUntil(a, received, attempt?.started, prev?.until),
		...(mine ? { mine } : {}),
	};
	write((m) => m.set(a.id, next));
	settleDraft(a, mine !== undefined);
	if (!isActive(a)) attempts.delete(a.key);
	if (a.state === "sent")
		setTimeout(() => write((m) => m.delete(a.id)), SENT_KEEP_MS);
	return next;
}

/** 对一次清单：启动时、每次重新连上、没等到应答时。 */
export async function syncHeldAnswers(): Promise<void> {
	const started = Date.now();
	let answers: HeldAnswer[];
	try {
		({ answers } = await unwrap(api.GET("/api/v1/held-answers")));
	} catch (e) {
		if (!(e instanceof ApiError) || e.status !== 404) throw e;
		store.setState({ supported: false, records: new Map() });
		return;
	}
	store.setState({ supported: true });
	const received = Date.now();
	for (const a of answers) merge(a, received);
	// 清单里没有的已经清理掉了；问的时候才存下的不在里面，留着
	const listed = new Set(answers.map((a) => a.id));
	write((m) => {
		for (const [id, h] of m)
			if (!listed.has(id) && h.until < started) m.delete(id);
	});
}

export type HoldResult =
	/** 存下了（多半还能撤回），状态看记录 */
	| { is: "held"; id: string }
	/** 当场就送到了，没有撤回 */
	| { is: "sent" }
	/** 不能暂存：照旧直接送 */
	| { is: "direct" }
	/** 别处先答了，或提问已过期 */
	| { is: "elsewhere"; expired: boolean }
	| { is: "failed"; error: unknown };

function resultOf(h: Held): HoldResult {
	return h.answer.state === "sent"
		? { is: "sent" }
		: { is: "held", id: h.answer.id };
}

const recordOf = (key: string): Held | undefined =>
	[...store.getState().records.values()].find((h) => h.answer.key === key);

export async function holdAnswer(
	mine: HeldMine,
	body: HoldBody,
): Promise<HoldResult> {
	if (store.getState().supported === false) return { is: "direct" };
	const content = JSON.stringify(body);
	const again = [...attempts].find(
		([, a]) =>
			cardId(a.mine.entry) === cardId(mine.entry) && a.content === content,
	);
	const key = again?.[0] ?? commandKey();
	attempts.set(key, { mine, content, started: Date.now() });
	try {
		const a = await unwrap(
			api.POST("/api/v1/held-answers", { body: { key, ...body } }),
		);
		store.setState({ supported: true });
		return resultOf(merge(a, Date.now()));
	} catch (e) {
		return refused(cardId(mine.entry), key, e);
	}
}

async function refused(
	card: string,
	key: string,
	error: unknown,
): Promise<HoldResult> {
	const status = error instanceof ApiError ? error.status : 0;
	const code = error instanceof ApiError ? error.code : "";
	if (status === 422 || status === 403) {
		attempts.delete(key);
		return { is: "direct" };
	}
	if (status === 409 && code !== "answer_held") {
		attempts.delete(key);
		return { is: "elsewhere", expired: code.endsWith("_expired") };
	}
	// 其余的要看服务端现在有什么：没有这个接口、上一次其实存下了、别的设备刚答了
	await syncHeldAnswers().catch(() => {});
	if (status === 404 && store.getState().supported === false) {
		attempts.delete(key);
		return { is: "direct" };
	}
	const own = recordOf(key);
	if (own) return resultOf(own);
	if (code === "answer_held") {
		attempts.delete(key);
		// 改过内容再交：先前那份没等到应答，其实存下了，以它为准
		for (const [other, a] of attempts) {
			const stored =
				cardId(a.mine.entry) === card ? recordOf(other) : undefined;
			if (stored) return resultOf(stored);
		}
		return { is: "elsewhere", expired: false };
	}
	if (status >= 400 && status < 500) attempts.delete(key);
	return { is: "failed", error };
}

/** `undone` 撤回了；`late` 已经在送或送到了；`unknown` 没连上，不知道撤没撤成 */
export type UndoResult = "undone" | "late" | "unknown";

export async function undoHeldAnswer(id: string): Promise<UndoResult> {
	try {
		const a = await unwrap(
			api.POST("/api/v1/held-answers/{id}/undo", { params: { path: { id } } }),
		);
		merge(a, Date.now());
	} catch {
		await syncHeldAnswers().catch(() => {});
	}
	const now = store.getState().records.get(id)?.answer.state;
	return now === "undone" ? "undone" : now === "held" ? "unknown" : "late";
}

export function useHeldAnswers(): ReadonlyMap<string, Held> {
	return useStore(store, (s) => s.records);
}

/** 现在正存着、正在送的；刚送到的也算，提问还没从清单里消失。 */
export function settling(records: ReadonlyMap<string, Held>): HeldAnswer[] {
	return latest(records.values())
		.map((h) => h.answer)
		.filter((a) => isActive(a) || a.state === "sent");
}

/** 没送出去的那些，主人看过、关掉了的。服务端留 24 小时，刷新后不再冒出来。 */
const DISMISSED = "oryn.heldDismissed";

function loadDismissed(): ReadonlySet<string> {
	try {
		const raw: unknown = JSON.parse(localStorage.getItem(DISMISSED) ?? "[]");
		return new Set(Array.isArray(raw) ? raw.map(String) : []);
	} catch {
		return new Set();
	}
}

const dismissed = createStore<ReadonlySet<string>>(loadDismissed);

export function dismissHeld(id: string): void {
	const next = new Set([...dismissed.getState(), id].slice(-200));
	dismissed.setState(next, true);
	try {
		localStorage.setItem(DISMISSED, JSON.stringify([...next]));
	} catch {
		// 隐私模式：只在这一页里记着
	}
}

export function useDismissedHeld(): ReadonlySet<string> {
	return useStore(dismissed);
}

/** 会话结束时调用，见 `ask-session.ts`。 */
export function clearHeldAnswers(): void {
	attempts.clear();
	store.setState({ records: new Map(), supported: undefined });
}

/** 挂一次就够：应用外壳里。 */
export function useRealtimeHeldAnswersSync(
	client: Pick<
		RealtimeClient,
		"onHeldAnswer" | "onHeldAnswersStale"
	> = realtime,
): void {
	useEffect(() => {
		const sync = () => void syncHeldAnswers().catch(() => {});
		sync();
		const offs = [
			client.onHeldAnswer((a) => merge(a, Date.now())),
			client.onHeldAnswersStale(sync),
		];
		return () => {
			for (const off of offs) off();
		};
	}, [client]);
}
