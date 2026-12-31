/**
 * 输入框草稿的跨设备同步（服务端规则见 `internal/threads/composer_drafts.go`）。
 *
 * 每个线程记下「本机内容基于的版本」（`rev` + 内容键 `baseKey`）与服务端最近一份草稿：
 * - 本机内容变了 → 500 ms 防抖后 `PUT {baseRev}`；切走页面时立刻发出（`keepalive`）。
 * - 服务端推 `composer.draft` → 重取。本机没有未保存的改动（内容仍等于 `baseKey`）才把远端内容放进输入框；
 *   内容恰好相同只对齐版本；有未保存的改动时不动，下一次保存基于旧版本，服务端把它存成冲突副本。
 * - 保存被拒时主草稿已空（别的设备发出或清空了它）→ 输入框照旧，基于新版本重存。
 * - 主草稿有内容、保存被拒（`saved: false`）且输入框仍是被拒的那份 → 输入框换成服务端的主草稿，被拒的内容留在冲突副本里，
 *   由主人在输入框上方选择插到光标处、替换当前或丢弃。从不自动合并：两边都在末尾追加时合并的顺序没有意义。
 *   哪些附件不可发送（T28）不在草稿里，另有一份记录（`state/withheld.ts`），随草稿一起取回。
 * - 发送：`beginComposerSend` 等在途保存落地、取消待发保存，给出 `orynDraft`（发出的是哪一版、发出前有没有未保存的改动）；
 *   之后把基准内容记为空（服务端认领时清空），发送途中输入框仍是发出的那份时不保存（不把发出的内容写回去）。
 *   `endComposerSend` 后按常规对账：失败放回的草稿照常保存（服务端允许发出设备基于发出的版本接着保存）。
 * - 底稿：内容与服务端确认收下的不一样（待发、在途、失败、应答丢失、在途时又改）就同步写进本机（`composer-journal.ts`），
 *   对上了才删。重开页面、取回服务端草稿与不可发送记录之后放回：本机没有别的改动就进输入框，否则另存成冲突副本。
 *   附件能不能发只看服务端的记录，底稿里不带标记。
 */

import { useEffect } from "react";
import { createStore, useStore } from "zustand";
import { ApiError, api, rawFetch, type Schemas, unwrap } from "../api/client";
import i18n from "../i18n";
import { composerDeviceId, resetComposerDevice } from "../lib/composer-device";
import {
	contentKey,
	decodeSyncState,
	EMPTY_CONTENT_KEY,
	encodeSyncState,
	type SyncedAttachment,
} from "../lib/composer-sync-state";
import {
	mergeTokenTables,
	pruneTokens,
	snapToTokenEdge,
	type TokenTable,
} from "../lib/composer-tokens";
import { holdsOnUnload } from "../lib/leave-page";
import { textHash } from "../lib/text-hash";
import { type RealtimeClient, realtime } from "../realtime/socket";
import {
	composerMounted,
	enqueueComposerRestore,
	getComposerDraft,
	HOME_COMPOSER,
	type InFlightDraft,
	patchComposerDraft,
	subscribeComposerContent,
	withoutSent,
} from "./composer-drafts";
import {
	holdPageLock,
	type JournalContent,
	type JournalSend,
	orphanEntries,
	removeEntry,
	reopenJournalPage,
	watchOrphans,
	writeJournal,
} from "./composer-journal";
import { clearDraftHistory } from "./draft-history";
import { showToast } from "./toasts";
import {
	applyWithheld,
	getWithheld,
	isUnsure,
	resetWithheld,
	resumeWithheld,
	withheldMarks,
} from "./withheld";

export type ServerComposerDraft = Schemas["ComposerDraft"];
export type ComposerConflict = Schemas["ComposerConflict"];
type DraftEvent = Schemas["WsServerComposerDraft"];

/** 随消息帧发出的认领（`orynDraft`）。 */
export type ComposerDraftClaim = Schemas["ComposerDraftClaim"];

const SAVE_DEBOUNCE_MS = 500;
/** keepalive 请求体的上限（浏览器对 keepalive 请求的合计上限是 64 KiB）。 */
const KEEPALIVE_MAX_BYTES = 60_000;
/** 草稿一次都没取到时，隔多久再取。 */
const RELOAD_MS = 3_000;
/** 记住多少次没等到应答的保存。 */
const MAX_TRIED = 20;
/** 离线时放回底稿的基准：与任何内容都不同，一定会再保存一次（内容相同时服务端视同已保存）。 */
const UNCONFIRMED = "\u0001";

interface Rec {
	/** 本机内容基于的服务端版本；null = 还没取过。 */
	rev: number | null;
	/** 本机内容基于的那份内容的键。 */
	baseKey: string;
	/** 服务端最近一份草稿。 */
	remote: ServerComposerDraft | null;
	timer: ReturnType<typeof setTimeout> | null;
	/** 一次都没取到草稿时，等着再取 */
	reloadTimer: ReturnType<typeof setTimeout> | null;
	inflight: Promise<void> | null;
	/**
	 * 正在发送、还没有结果的，按发出先后：输入框仍是其中某一份（`key`）时不保存。`entry` 记进底稿，首页取到草稿之前
	 * 发出的没有。
	 */
	sending: readonly { key: string; entry?: JournalSend }[];
	loading: Promise<void> | null;
	/** 取过一次了（不论取没取到）：可以放回底稿 */
	fetched: boolean;
	/** 加载途中又收到推送：结束后再取一次。 */
	reload: boolean;
	/** 草稿超过服务端上限：不再同步（本机照常可用）。 */
	disabled: boolean;
	/** 已经发出、不知道存上没有的内容（摘要）：服务端出现它就是自己存下的，不算别人的改动 */
	tried: readonly string[];
	/** 接着写的这份内容上一次被拒后存成的冲突副本：再被拒时由新的顶替它 */
	conflict: string | null;
	/** 上一次认领的版本 */
	sentRev: number | null;
}

const recs = new Map<string, Rec>();

/** 冲突副本（输入框上方的提示条读它）。 */
const conflictsStore = createStore<Record<string, ComposerConflict[]>>(
	() => ({}),
);
const NO_CONFLICTS: ComposerConflict[] = [];

/** 本机草稿的内容（正文 + state）。 */
function localContent(threadId: string): { text: string; state: string } {
	const d = getComposerDraft(threadId);
	return { text: d.text, state: encodeSyncState(d.tokens, d.attachments) };
}

/** 同上；首页刚发出、还没从输入框里去掉的那份不算，刷新后不会再放回来。 */
function unsentContent(threadId: string): { text: string; state: string } {
	if (
		threadId !== HOME_COMPOSER ||
		!handingOver ||
		getComposerDraft(threadId).inFlight !== handingOver.marker
	)
		return localContent(threadId);
	const rest = homeRest(handingOver.marker, handingOver.kept);
	return {
		text: rest.text,
		state: encodeSyncState(rest.tokens, rest.attachments),
	};
}

function localKey(threadId: string): string {
	const c = localContent(threadId);
	return contentKey(c.text, c.state);
}

/** 服务端这一版就是自己发出、没等到应答的那次保存。 */
function isOwnSave(r: Rec, d: ServerComposerDraft): boolean {
	return (
		d.device === composerDeviceId() && r.tried.includes(textHash(remoteKey(d)))
	);
}

/** 服务端存着的就是这份内容。有不知道存上没有的保存时，改回原样也不算：服务端可能已经是改之前的那份。 */
function isSaved(r: Rec, key: string): boolean {
	return key === r.baseKey && r.tried.length === 0;
}

/** 本机内容改成基于服务端这一版。 */
function rebase(r: Rec, d: ServerComposerDraft) {
	r.rev = d.rev;
	r.baseKey = remoteKey(d);
	r.tried = [];
}

/**
 * 更新本机的底稿：内容（或正在发送的那份）还没被服务端确认收下就写进本机，否则删掉。返回 false：该留底但没有存住。
 */
function record(threadId: string): boolean {
	const r = recs.get(threadId);
	if (!r) return true;
	const { text, state } = unsentContent(threadId);
	const key = contentKey(text, state);
	const saved = isSaved(r, key) || isSending(r, key);
	const sending = r.sending.flatMap((s) => s.entry ?? []);
	if (saved && sending.length === 0) return writeJournal(threadId, null);
	return writeJournal(threadId, {
		rev: r.rev,
		text: saved ? "" : text,
		state: saved ? "" : state,
		tried: r.tried,
		conflict: r.conflict ?? undefined,
		sending,
	});
}

function isSending(r: Rec, key: string): boolean {
	return r.sending.some((s) => s.key === key);
}

function remoteKey(d: ServerComposerDraft): string {
	return contentKey(d.text, d.state);
}

function setRemote(threadId: string, r: Rec, d: ServerComposerDraft) {
	applyWithheld(threadId, d.withheld);
	if (r.remote && d.rev < r.remote.rev) return;
	r.remote = d;
	const copies = [...d.conflicts, ...(d.autoCopies ?? [])];
	conflictsStore.setState({
		[threadId]:
			copies.length > 0
				? copies.sort((a, b) => a.createdAt - b.createdAt)
				: NO_CONFLICTS,
	});
}

/** 把一份内容放进输入框（先对齐基准，再改草稿：内容订阅看到的已是干净状态，不会把它当本机改动保存）。 */
function applyContent(
	threadId: string,
	text: string,
	tokens: TokenTable,
	attachments: readonly SyncedAttachment[],
	rewrite = true,
) {
	// 首页在其它界面也能收到推送，未挂载时只留最新快照，避免下次逐份回放旧附件。
	if (threadId !== HOME_COMPOSER || composerMounted(threadId))
		enqueueComposerRestore(threadId, { kind: "sync", items: attachments });
	patchComposerDraft(threadId, { text, tokens, attachments }, rewrite, false);
	clearDraftHistory(threadId);
}

/** 别的设备同时改了这份草稿：记在正要发出的那份上。 */
function markReplaced(threadId: string) {
	const { inFlight } = getComposerDraft(threadId);
	if (inFlight) inFlight.replaced = true;
}

function applyRemote(threadId: string, r: Rec, d: ServerComposerDraft) {
	rebase(r, d);
	r.conflict = null;
	if (localKey(threadId) === r.baseKey) return;
	markReplaced(threadId);
	const s = decodeSyncState(d.state);
	// 同一设备上带着内联副本的附件：保留本机内存里的副本（远端 state 不带图片数据）
	const mine = new Map(
		getComposerDraft(threadId).attachments.map((a) => [a.key, a]),
	);
	const attachments = s.attachments.map((a) => {
		const local = mine.get(a.key);
		return local?.image ? { ...a, image: local.image } : a;
	});
	applyContent(threadId, d.text, s.tokens, attachments);
}

/** 按服务端最近一份草稿对齐本机（见文件头）；本机有未保存的改动时安排保存。 */
function reconcile(threadId: string) {
	const r = recs.get(threadId);
	if (
		!r ||
		r.disabled ||
		(threadId === HOME_COMPOSER && (r.sending.length > 0 || handingOver))
	)
		return;
	const d = r.remote;
	const local = localKey(threadId);
	if (d) {
		const rk = remoteKey(d);
		if (r.rev === null) {
			// 第一次取到：输入框空着或恰好相同 → 用服务端的；本机已经有别的内容 → 当作基于空稿（版本 0）的改动，
			// 服务端有内容时这次保存会成为冲突副本，不覆盖别的设备
			if (local === EMPTY_CONTENT_KEY || local === rk)
				applyRemote(threadId, r, d);
			else if (rk === EMPTY_CONTENT_KEY) rebase(r, d);
			else {
				r.rev = 0;
				r.baseKey = EMPTY_CONTENT_KEY;
			}
		} else if (d.rev > r.rev) {
			if (local === rk || isOwnSave(r, d)) rebase(r, d);
			else if (local === r.baseKey) applyRemote(threadId, r, d);
			else if (rk !== EMPTY_CONTENT_KEY) markReplaced(threadId);
		}
	}
	if (r.rev !== null && !isSaved(r, localKey(threadId))) schedule(threadId);
}

function schedule(threadId: string) {
	const r = recs.get(threadId);
	if (!r || r.timer) return;
	// 首页正在发送：接着打的字等发完再存，否则一直打字就一直有保存要等
	if (threadId === HOME_COMPOSER && getComposerDraft(threadId).inFlight) return;
	r.timer = setTimeout(() => {
		r.timer = null;
		void save(threadId);
	}, SAVE_DEBOUNCE_MS);
}

/** 页面正在关掉时的保存：`api` 发出前要等中间件，那时脚本已经停了；`rawFetch` 当场就调 `fetch`。 */
async function putNow(
	threadId: string,
	body: Schemas["ComposerDraftInput"],
): Promise<Schemas["ComposerDraftSaveResult"]> {
	const json = JSON.stringify(body);
	const res = await rawFetch(
		threadId === HOME_COMPOSER
			? "/api/v1/composer/home-draft"
			: `/api/v1/threads/${threadId}/composer-draft`,
		{
			method: "PUT",
			headers: { "Content-Type": "application/json" },
			body: json,
			keepalive: new Blob([json]).size < KEEPALIVE_MAX_BYTES,
		},
	);
	return res.json();
}

function put(
	threadId: string,
	body: Schemas["ComposerDraftInput"],
): Promise<Schemas["ComposerDraftSaveResult"]> {
	return unwrap(
		threadId === HOME_COMPOSER
			? api.PUT("/api/v1/composer/home-draft", { body })
			: api.PUT("/api/v1/threads/{id}/composer-draft", {
					body,
					params: { path: { id: threadId } },
				}),
	);
}

// 本机留了底稿的重开就会放回，不打扰；存不住的（没有存储、存满、认出密钥）刷新、关页面前由浏览器询问
holdsOnUnload(() => [...recs.keys()].some((id) => !record(id)));

/** 立刻保存本机内容（排在在途保存之后）。 */
function save(threadId: string, keepalive = false): Promise<void> {
	const r = recs.get(threadId);
	if (!r) return Promise.resolve();
	if (r.timer) {
		clearTimeout(r.timer);
		r.timer = null;
	}
	const run = async (): Promise<void> => {
		if (r.disabled || r.rev === null) return;
		const { text, state } = localContent(threadId);
		const key = contentKey(text, state);
		if (isSaved(r, key) || isSending(r, key)) return;
		const body = {
			baseRev: r.rev,
			text,
			state,
			device: composerDeviceId(),
			replaces: r.conflict ?? undefined,
		};
		const hash = textHash(key);
		if (!r.tried.includes(hash)) r.tried = [...r.tried, hash].slice(-MAX_TRIED);
		record(threadId);
		try {
			const res = await (keepalive ? putNow : put)(threadId, body);
			// 主草稿已被别的设备发出或清空（没有要保护的内容）、就是自己上一次没等到应答的保存、或等应答时已经换了基准：重存
			if (
				!res.saved &&
				(remoteKey(res.draft) === EMPTY_CONTENT_KEY ||
					isOwnSave(r, res.draft) ||
					r.rev !== body.baseRev)
			) {
				rebase(r, res.draft);
				r.conflict = res.conflictId ?? null;
				return run();
			}
			setRemote(threadId, r, res.draft);
			if (res.saved) {
				r.rev = res.draft.rev;
				r.baseKey = key;
				r.tried = [];
				// 被拒时存下的是这份内容的前身，已经接着写完、存进了主草稿
				const old = r.conflict;
				r.conflict = null;
				if (old && res.draft.conflicts.some((c) => c.id === old))
					void dropConflict(threadId, old);
			} else {
				r.conflict = res.conflictId ?? null;
				markReplaced(threadId);
				if (localKey(threadId) !== key) return;
				// 被拒且输入框还是那份：换成主草稿，被拒的内容在冲突副本里等主人处理
				applyRemote(threadId, r, res.draft);
				const held = withheldCount(threadId, res.draft.state);
				if (held > 0)
					showToast({
						text: i18n.t("composer.sync.replacedWithheld", { count: held }),
					});
			}
		} catch (e) {
			const tooLarge =
				e instanceof ApiError && e.code === "invalid_composer_draft";
			if (tooLarge) r.disabled = true;
			// 网络错误：稍后、下一次改动、重连对账时再保存
			const kept = record(threadId);
			if (tooLarge || !kept)
				showToast({
					id: `composer-sync-${threadId}`,
					text: i18n.t(
						tooLarge ? "composer.sync.tooLarge" : "composer.sync.notKept",
					),
				});
		}
	};
	// 页面正在关掉：没有在途的就当场发出，晚几个微任务都可能不再执行
	const next = r.inflight ? r.inflight.then(run) : run();
	r.inflight = next;
	void next.finally(() => {
		if (r.inflight === next) r.inflight = null;
		record(threadId);
		// 保存期间又有改动：照常安排下一次
		if (!r.timer && r.rev !== null && !isSaved(r, localKey(threadId)))
			reconcile(threadId);
	});
	return next;
}

/**
 * 放回别的页面（刷新前的、关掉的、崩溃的）留下的底稿。本机没有别的改动、它又接得上服务端这一版时进输入框；接不上的、
 * 以及发出后不知道送到没有的，另存成冲突副本由主人决定。带附件的要等取到不可发送记录（随草稿取回）之后才放回。
 */
function restoreEntries(threadId: string, r: Rec) {
	const d = r.remote;
	for (const { key: entryKey, entry } of orphanEntries(threadId)) {
		const { tokens, attachments } = decodeSyncState(entry.state);
		const sending = entry.sending ?? [];
		if (!d && (sending.length > 0 || attachments.length > 0)) continue;
		const key = contentKey(entry.text, entry.state);
		const spare: JournalContent[] = [];
		// 正在发送时留下的空内容只表示「没有别的」；平时的空内容是主人清空了，要照样生效
		if (
			!(sending.length > 0 && key === EMPTY_CONTENT_KEY) &&
			!(d && key === remoteKey(d)) &&
			(key !== localKey(threadId) || isSaved(r, key))
		) {
			const follows =
				!d ||
				entry.rev === d.rev ||
				remoteKey(d) === EMPTY_CONTENT_KEY ||
				(d.device === composerDeviceId() &&
					entry.tried?.includes(textHash(remoteKey(d))));
			if (follows && isSaved(r, localKey(threadId))) {
				r.rev = d ? d.rev : entry.rev;
				if (d) r.baseKey = remoteKey(d);
				else if (entry.rev !== null) r.baseKey = UNCONFIRMED;
				r.tried = entry.tried ?? [];
				r.conflict = entry.conflict ?? null;
				applyContent(threadId, entry.text, tokens, attachments);
			} else if (key !== EMPTY_CONTENT_KEY) spare.push(entry);
		}
		for (const sent of sending) {
			const delivered =
				!sent.again &&
				d?.sentRev === sent.rev &&
				d.sentDevice === composerDeviceId();
			if (!delivered) spare.push(sent);
		}
		if (spare.length > 0) void keepSpare(threadId, r, spare, entryKey);
		else if (record(threadId)) removeEntry(entryKey);
	}
}

/** 把放不进输入框的底稿存成冲突副本；存好才删底稿，没存上的下次再来。 */
async function keepSpare(
	threadId: string,
	r: Rec,
	spare: readonly JournalContent[],
	entryKey: string,
) {
	// 先存输入框里的：主草稿有了更新的版本，下面这些才不会顶掉它
	await save(threadId);
	try {
		for (const { text, state } of spare)
			setRemote(
				threadId,
				r,
				(
					await put(threadId, {
						baseRev: 0,
						text,
						state,
						device: composerDeviceId(),
					})
				).draft,
			);
	} catch {
		return;
	}
	if (record(threadId)) removeEntry(entryKey);
	reconcile(threadId);
}

async function load(threadId: string): Promise<void> {
	const r = recs.get(threadId);
	if (!r) return;
	clearTimeout(r.reloadTimer ?? undefined);
	if (r.loading) {
		r.reload = true;
		return r.loading;
	}
	const run = async () => {
		do {
			r.reload = false;
			try {
				const d = await unwrap(
					threadId === HOME_COMPOSER
						? api.GET("/api/v1/composer/home-draft")
						: api.GET("/api/v1/threads/{id}/composer-draft", {
								params: { path: { id: threadId } },
							}),
				);
				setRemote(threadId, r, d);
				r.fetched = true;
				restoreEntries(threadId, r);
				reconcile(threadId);
				record(threadId);
			} catch (e) {
				// 取不到（离线、线程已删）：本机照常可用，重连时再取
				r.fetched = true;
				restoreEntries(threadId, r);
				if (!r.remote && !(e instanceof ApiError && e.status === 404))
					r.reloadTimer = setTimeout(() => void load(threadId), RELOAD_MS);
				return;
			}
		} while (r.reload);
	};
	r.loading = run().finally(() => {
		r.loading = null;
	});
	return r.loading;
}

/** 一份草稿里不可发送的附件数。 */
export function withheldCount(threadId: string, state: string): number {
	const record = getWithheld(threadId);
	return decodeSyncState(state).attachments.filter(
		(a) => withheldMarks(record, a).length > 0,
	).length;
}

/** 草稿与冲突副本里因为无法确认来源而不发送的图片：条目 key → 文件名。 */
export function unsureImages(threadId: string): Map<string, string> {
	const record = getWithheld(threadId);
	const all = [
		...getComposerDraft(threadId).attachments,
		...(conflictsStore.getState()[threadId] ?? NO_CONFLICTS).flatMap(
			(c) => decodeSyncState(c.state).attachments,
		),
	];
	return new Map(
		all
			.filter((a) => isUnsure(withheldMarks(record, a)))
			.map((a) => [a.key, a.name]),
	);
}

/**
 * 取回最新的草稿、存好本机的改动：别的设备先改过草稿的话，输入框在这里就换成那一版，之后的操作基于它。
 * 标注完成、副本放进草稿之前调用，免得副本刚放进去就随被拒的保存一起换掉。
 */
export async function settleComposerSync(threadId: string): Promise<void> {
	await load(threadId);
	await save(threadId);
}

let installed = false;

function install() {
	if (installed) return;
	installed = true;
	holdPageLock();
	subscribeComposerContent((threadId) => {
		if (!recs.has(threadId)) return;
		reconcile(threadId);
		record(threadId);
	});
	if (typeof window !== "undefined") {
		const flush = () => {
			for (const [id, r] of recs) if (r.timer) void save(id, true);
		};
		window.addEventListener("pagehide", flush);
		document.addEventListener("visibilitychange", () => {
			if (document.visibilityState === "hidden") flush();
		});
	}
}

/** 开始同步这个线程的草稿（输入区挂上时调用；同一线程只取一次，之后靠推送与重连）。 */
export function ensureComposerSync(threadId: string): void {
	install();
	resumeWithheld(threadId);
	if (recs.has(threadId)) {
		void load(threadId);
		return;
	}
	recs.set(threadId, {
		rev: null,
		baseKey: EMPTY_CONTENT_KEY,
		remote: null,
		timer: null,
		reloadTimer: null,
		inflight: null,
		sending: [],
		loading: null,
		fetched: false,
		reload: false,
		disabled: false,
		tried: [],
		conflict: null,
		sentRev: null,
	});
	record(threadId);
	watchOrphans(() => {
		for (const [id, r] of recs)
			if (r.fetched) {
				restoreEntries(id, r);
				reconcile(id);
			}
	});
	void load(threadId);
}

/** 重取草稿与不可发送记录。 */
export function refreshComposer(threadId: string): void {
	void load(threadId);
}

/** 重取一份正在同步的草稿与不可发送记录。 */
export function refetchComposerDraft(threadId: string): void {
	if (recs.has(threadId)) void load(threadId);
}

/** 处理 `composer.draft` 推送；`null` = 连接（重新）建立，重取全部在同步的线程。 */
export function onComposerDraftEvent(msg: DraftEvent | null): void {
	if (msg === null) {
		for (const id of recs.keys()) {
			resumeWithheld(id);
			void load(id);
		}
		return;
	}
	const r = recs.get(msg.threadId);
	if (!r) return;
	// 自己保存写入的、自己登记或恢复的：应答里已经有了
	if (
		msg.device === composerDeviceId() &&
		(msg.cause === "withheld" ||
			(msg.cause === "saved" && r.rev !== null && msg.rev <= r.rev))
	)
		return;
	void load(msg.threadId);
}

/** 应用壳里调用一次：订阅 `composer.draft` 与重连。 */
export function useRealtimeComposerDraftSync(
	client: Pick<RealtimeClient, "onComposerDraft"> = realtime,
): void {
	useEffect(() => client.onComposerDraft(onComposerDraftEvent), [client]);
}

/**
 * 发送前调用：取消待发保存；有在途保存时返回它（发送路径等它落地，认领才基于它写入后的版本），否则返回 undefined，
 * 发送保持同步。
 */
export function settleComposerSave(
	threadId: string,
): Promise<void> | undefined {
	const r = recs.get(threadId);
	if (!r) return undefined;
	clearTimeout(r.timer ?? undefined);
	r.timer = null;
	return r.inflight ?? undefined;
}

export interface ComposerClaim {
	/** 随消息帧发出的 `orynDraft`；还没同步过时没有 */
	claim?: ComposerDraftClaim;
	/** 那次发送结束（成功、失败或被拒为重复）：恢复常规对账。 */
	end(): void;
}

/**
 * 发送时认领草稿的这一版。还没同步过的（断网时第一次打开）认领不了，照样记进本机底稿，刷新后找得回来。`sent` 是发出的那份草稿
 * （正文、占位表、可同步的附件），`kept` 是其中没有随消息发出的附件，服务端认领时留下它们。之后基准记为空，直到 `end`：
 * 留在输入框的 `kept` 仍算没有确认的内容，主草稿已被别的设备改过时存成冲突副本，不会被换掉。
 */
export function claimComposerSend(
	threadId: string,
	sent: {
		text: string;
		tokens: TokenTable;
		attachments: readonly SyncedAttachment[];
		kept: readonly SyncedAttachment[];
	},
): ComposerClaim {
	const r = recs.get(threadId);
	if (!r || r.disabled) return { end() {} };
	clearTimeout(r.timer ?? undefined);
	r.timer = null;
	const state = encodeSyncState(sent.tokens, sent.attachments);
	const key = contentKey(sent.text, state);
	const left = encodeSyncState([], sent.kept);
	const claim =
		r.rev === null
			? undefined
			: {
					rev: r.rev,
					device: composerDeviceId(),
					edited: !isSaved(r, key),
					...(left ? { kept: left } : {}),
				};
	const sending = {
		key,
		entry: {
			// 没有版本的不会被当成已经送达
			rev: r.rev ?? -1,
			text: sent.text,
			state,
			again: r.sentRev === r.rev,
		},
	};
	r.sending = [...r.sending, sending];
	if (claim) {
		r.sentRev = claim.rev;
		r.baseKey = EMPTY_CONTENT_KEY;
	}
	record(threadId);
	return {
		claim,
		end() {
			const now = recs.get(threadId);
			if (!now) return;
			now.sending = now.sending.filter((s) => s !== sending);
			reconcile(threadId);
			record(threadId);
		},
	};
}

/** 这个附件还在没有结果的发送或冲突副本里：输入框里没有了，之后仍可能放回来。 */
export function referencedElsewhere(threadId: string, key: string): boolean {
	const r = recs.get(threadId);
	return (
		r !== undefined &&
		[...r.sending.map((s) => s.entry), ...(r.remote?.conflicts ?? [])].some(
			(x) => x?.state.includes(key),
		)
	);
}

/** 新建成了、首页还没离开：输入框里剩下的都要带进新线程，这期间不换成别的设备的版本。 */
let handingOver: {
	marker: InFlightDraft;
	kept: readonly SyncedAttachment[];
} | null = null;

/** 剩下的已经带走，首页恢复对账。 */
export function endHomeHandOver(): void {
	handingOver = null;
	reconcile(HOME_COMPOSER);
}

/** 点发送那一刻的首页草稿：之后接着打的字不算在内。 */
export interface HomeSend {
	content: { text: string; state: string };
	marker: InFlightDraft;
	/** 上一次没建成时输入框的内容：从冲突对话框重发时要还是它。已经发出过的没有，不能再发 */
	rest?: string;
	/** 还在框里打字：这时改写输入框会挪动光标，选到一半的拼音也会变成正文。发出的那份等交接时再去掉 */
	typing?: () => boolean;
}

/** 上一次发送还没有结果时返回 undefined。 */
export function holdHomeSend(): HomeSend | undefined {
	const { text, attachments, inFlight } = getComposerDraft(HOME_COMPOSER);
	if (inFlight) return undefined;
	const marker: InFlightDraft = {
		text,
		body: text,
		keys: attachments.map((a) => a.key),
		end: text.length,
	};
	patchComposerDraft(HOME_COMPOSER, { inFlight: marker });
	return { content: localContent(HOME_COMPOSER), marker };
}

/** 这次发送结束了（建成、没建成，或还没发就停下）。 */
export function releaseHomeSend({ marker }: HomeSend): void {
	if (handingOver) return;
	if (getComposerDraft(HOME_COMPOSER).inFlight === marker)
		patchComposerDraft(HOME_COMPOSER, { inFlight: null });
	reconcile(HOME_COMPOSER);
}

/** 首页输入框里除了已经发出的那份，还剩什么：`kept` 与接着写的。 */
function homeRest(marker: InFlightDraft, kept: readonly SyncedAttachment[]) {
	const now = getComposerDraft(HOME_COMPOSER);
	const text = withoutSent(marker, now.text);
	return {
		text,
		tokens: pruneTokens(text, now.tokens),
		attachments: now.attachments.filter(
			(a) => !marker.keys.includes(a.key) || kept.some((k) => k.key === a.key),
		),
	};
}

/** 从首页输入框去掉已经发出的那份，留下 `kept` 与接着写的。去过了就什么都不做。 */
export function dropHomeSent(
	{ marker }: HomeSend,
	kept: readonly SyncedAttachment[],
	/** 附件条已经由调用方对齐 */
	aligned = false,
): void {
	if (getComposerDraft(HOME_COMPOSER).inFlight !== marker) return;
	const { text, tokens, attachments } = homeRest(marker, kept);
	const { edited } = marker;
	if (aligned)
		patchComposerDraft(
			HOME_COMPOSER,
			{ text, tokens, attachments },
			true,
			false,
		);
	else applyContent(HOME_COMPOSER, text, tokens, attachments);
	clearDraftHistory(HOME_COMPOSER);
	patchComposerDraft(HOME_COMPOSER, { inFlight: null });
	if (edited) showToast({ text: i18n.t("composer.sentStillHere") });
}

/**
 * 首页创建由 HTTP 应答确认，发出的是 `send` 那一刻的内容。先等在途的保存落地，期间别的设备改了草稿就不发。
 * 建成后首页不对账，直到 `endHomeHandOver`。创建期间只记录推送，提交成功才去掉发出的那份，留下没有随它发出的附件 `kept` 与等待期间接着写的
 * （同线程输入框，见 `composer-drafts.ts` 的 `withoutSent`）；失败时沿用原基准，等待期间有新输入则保留并继续同步。
 */
export async function createFromHomeDraft<T>(
	send: HomeSend,
	create: (claim?: ComposerDraftClaim) => Promise<T>,
	kept: readonly SyncedAttachment[],
): Promise<T> {
	const r = recs.get(HOME_COMPOSER);
	if (!r) throw new Error(i18n.t("composer.sync.changed"));
	const { content, marker } = send;
	const key = contentKey(content.text, content.state);
	const { inFlight } = getComposerDraft(HOME_COMPOSER);
	if (inFlight !== marker) {
		if (inFlight || localKey(HOME_COMPOSER) !== send.rest)
			throw new Error(i18n.t("composer.sync.changed"));
		patchComposerDraft(HOME_COMPOSER, { inFlight: marker });
	}
	if (r.rev === null && r.loading) await r.loading;
	const saving = settleComposerSave(HOME_COMPOSER);
	if (saving) await saving;
	if (r.sending.length > 0 || marker.replaced) {
		releaseHomeSend(send);
		reconcile(HOME_COMPOSER);
		throw new Error(i18n.t("composer.sync.changed"));
	}
	const left = encodeSyncState([], kept);
	const claim =
		r.rev !== null && !r.disabled
			? {
					rev: r.rev,
					device: composerDeviceId(),
					edited: !isSaved(r, key),
					...(left ? { kept: left } : {}),
				}
			: undefined;
	r.sending = [
		{
			key,
			...(claim ? { entry: { rev: claim.rev, ...content } } : {}),
		},
	];
	record(HOME_COMPOSER);
	let sent = false;
	try {
		const result = await create(claim);
		sent = true;
		handingOver = { marker, kept };
		return result;
	} catch (error) {
		sent = error instanceof ApiError && error.code === "draft_already_sent";
		throw error;
	} finally {
		if (sent) {
			r.baseKey = EMPTY_CONTENT_KEY;
			if (!handingOver || !send.typing?.()) dropHomeSent(send, kept);
		}
		releaseHomeSend(send);
		send.rest = sent ? undefined : localKey(HOME_COMPOSER);
		r.sending = [];
		reconcile(HOME_COMPOSER);
		record(HOME_COMPOSER);
	}
}

export function useComposerConflicts(threadId: string): ComposerConflict[] {
	return useStore(conflictsStore, (s) => s[threadId] ?? NO_CONFLICTS);
}

async function dropConflict(threadId: string, id: string) {
	conflictsStore.setState((s) => ({
		[threadId]: (s[threadId] ?? NO_CONFLICTS).filter((c) => c.id !== id),
	}));
	try {
		if (threadId === HOME_COMPOSER) {
			await api.DELETE("/api/v1/composer/home-draft/conflicts/{conflictId}", {
				params: { path: { conflictId: id } },
			});
		} else {
			await api.DELETE(
				"/api/v1/threads/{id}/composer-draft/conflicts/{conflictId}",
				{ params: { path: { id: threadId, conflictId: id } } },
			);
		}
	} catch {
		// 删不掉：下次重取时还会出现，主人可以再处理一次
	}
}

/**
 * 冲突副本插到光标处：占位表合并（撞号的 `#n` 重新编号，正文跟着改写），副本里的附件按 key 并进附件条，然后删掉副本。
 * 返回插入后光标应在的位置。
 */
export function insertComposerConflict(
	threadId: string,
	c: ComposerConflict,
	caret: number,
): number {
	const cur = getComposerDraft(threadId);
	const s = decodeSyncState(c.state);
	const merged = mergeTokenTables(cur.tokens, s.tokens, c.text);
	// 光标在占位中间时插到占位边上：切开占位会让它认不出来，折叠粘贴的原文随之丢失
	const at = snapToTokenEdge(
		cur.text,
		cur.tokens,
		Math.max(0, Math.min(caret, cur.text.length)),
	);
	const text = cur.text.slice(0, at) + merged.text + cur.text.slice(at);
	const have = new Set(cur.attachments.map((a) => a.key));
	const attachments = [
		...cur.attachments,
		...s.attachments.filter((a) => !have.has(a.key)),
	];
	const table = pruneTokens(text, merged.tokens);
	const inSent = at < (cur.inFlight?.end ?? 0);
	applyContent(threadId, text, table, attachments, inSent);
	void dropConflict(threadId, c.id);
	return at + merged.text.length;
}

/** 用冲突副本替换当前输入框内容，然后删掉副本。 */
export function replaceWithComposerConflict(
	threadId: string,
	c: ComposerConflict,
): void {
	const s = decodeSyncState(c.state);
	applyContent(threadId, c.text, s.tokens, s.attachments);
	void dropConflict(threadId, c.id);
}

/** 丢弃冲突副本。 */
export function dismissComposerConflict(
	threadId: string,
	c: ComposerConflict,
): void {
	void dropConflict(threadId, c.id);
}

/** 仅测试用：清空同步状态，相当于重新打开页面（本机的底稿还在）。 */
export function resetComposerSync(): void {
	handingOver = null;
	for (const r of recs.values()) {
		clearTimeout(r.timer ?? undefined);
		clearTimeout(r.reloadTimer ?? undefined);
	}
	reopenJournalPage();
	recs.clear();
	conflictsStore.setState({}, true);
	resetComposerDevice();
	resetWithheld();
}
