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
import { type RealtimeClient, realtime } from "../realtime/socket";
import {
	composerMounted,
	enqueueComposerRestore,
	getComposerDraft,
	HOME_COMPOSER,
	patchComposerDraft,
	subscribeComposerContent,
} from "./composer-drafts";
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

interface Rec {
	/** 本机内容基于的服务端版本；null = 还没取过。 */
	rev: number | null;
	/** 本机内容基于的那份内容的键。 */
	baseKey: string;
	/** 服务端最近一份草稿。 */
	remote: ServerComposerDraft | null;
	timer: ReturnType<typeof setTimeout> | null;
	inflight: Promise<void> | null;
	/** 正在发送的那份内容的键：发送途中输入框仍是它时不保存。 */
	sending: string | null;
	loading: Promise<void> | null;
	/** 加载途中又收到推送：结束后再取一次。 */
	reload: boolean;
	/** 草稿超过服务端上限：不再同步（本机照常可用）。 */
	disabled: boolean;
	/** 最近一次保存没有送到（断线等）。 */
	failed: boolean;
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

function localKey(threadId: string): string {
	const c = localContent(threadId);
	return contentKey(c.text, c.state);
}

function remoteKey(d: ServerComposerDraft): string {
	return contentKey(d.text, d.state);
}

function setRemote(threadId: string, r: Rec, d: ServerComposerDraft) {
	applyWithheld(threadId, d.withheld);
	if (r.remote && d.rev < r.remote.rev) return;
	r.remote = d;
	conflictsStore.setState({
		[threadId]: d.conflicts.length > 0 ? d.conflicts : NO_CONFLICTS,
	});
}

/** 把一份内容放进输入框（先对齐基准，再改草稿：内容订阅看到的已是干净状态，不会把它当本机改动保存）。 */
function applyContent(
	threadId: string,
	text: string,
	tokens: TokenTable,
	attachments: readonly SyncedAttachment[],
) {
	// 首页在其它界面也能收到推送，未挂载时只留最新快照，避免下次逐份回放旧附件。
	if (threadId !== HOME_COMPOSER || composerMounted(threadId))
		enqueueComposerRestore(threadId, { kind: "sync", items: attachments });
	patchComposerDraft(threadId, { text, tokens, attachments });
}

function applyRemote(threadId: string, r: Rec, d: ServerComposerDraft) {
	r.rev = d.rev;
	r.baseKey = remoteKey(d);
	if (localKey(threadId) === r.baseKey) return;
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
	if (!r || r.disabled || (threadId === HOME_COMPOSER && r.sending !== null))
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
			else if (rk === EMPTY_CONTENT_KEY) {
				r.rev = d.rev;
				r.baseKey = rk;
			} else {
				r.rev = 0;
				r.baseKey = EMPTY_CONTENT_KEY;
			}
		} else if (d.rev > r.rev) {
			if (local === r.baseKey) applyRemote(threadId, r, d);
			else if (local === rk) {
				r.rev = d.rev;
				r.baseKey = rk;
			}
		}
	}
	if (r.rev !== null && localKey(threadId) !== r.baseKey) schedule(threadId);
}

function schedule(threadId: string) {
	const r = recs.get(threadId);
	if (!r || r.timer) return;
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

/** 有内容存不到服务端（断线、超长、太大赶不及）：刷新、关页面前由浏览器询问。平时 `pagehide` 会存好，不问。 */
holdsOnUnload(() =>
	[...recs].some(([threadId, r]) => {
		const { text, state } = localContent(threadId);
		const key = contentKey(text, state);
		if (key === r.baseKey || key === r.sending) return false;
		return (
			r.rev === null ||
			r.failed ||
			r.disabled ||
			new Blob([text, state]).size * 1.2 >= KEEPALIVE_MAX_BYTES
		);
	}),
);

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
		if (key === r.baseKey || (r.sending !== null && key === r.sending)) return;
		const body = { baseRev: r.rev, text, state, device: composerDeviceId() };
		try {
			const res = keepalive
				? await putNow(threadId, body)
				: await unwrap(
						threadId === HOME_COMPOSER
							? api.PUT("/api/v1/composer/home-draft", { body })
							: api.PUT("/api/v1/threads/{id}/composer-draft", {
									body,
									params: { path: { id: threadId } },
								}),
					);
			r.failed = false;
			if (
				!res.saved &&
				remoteKey(res.draft) === EMPTY_CONTENT_KEY &&
				localKey(threadId) === key
			) {
				// 别的设备已把主草稿发出或清空：没有要保护的内容，输入框照旧，基于新版本重存（服务端随之删掉刚存的冲突副本）
				r.rev = res.draft.rev;
				r.baseKey = EMPTY_CONTENT_KEY;
				return run();
			}
			setRemote(threadId, r, res.draft);
			if (res.saved) {
				r.rev = res.draft.rev;
				r.baseKey = key;
			} else if (localKey(threadId) === key) {
				// 被拒且输入框还是那份：换成主草稿，被拒的内容在冲突副本里等主人处理
				applyRemote(threadId, r, res.draft);
				const held = withheldCount(threadId, res.draft.state);
				if (held > 0)
					showToast({
						text: i18n.t("composer.sync.replacedWithheld", { count: held }),
					});
			}
		} catch (e) {
			if (e instanceof ApiError && e.code === "invalid_composer_draft") {
				r.disabled = true;
				showToast({
					id: `composer-sync-${threadId}`,
					text: i18n.t("composer.sync.tooLarge"),
				});
			}
			// 网络错误：下一次改动、重连对账时再保存
			r.failed = true;
		}
	};
	// 页面正在关掉：没有在途的就当场发出，晚几个微任务都可能不再执行
	const next = r.inflight ? r.inflight.then(run) : run();
	r.inflight = next;
	void next.finally(() => {
		if (r.inflight === next) r.inflight = null;
		// 保存期间又有改动：照常安排下一次
		if (!r.timer && r.rev !== null && localKey(threadId) !== r.baseKey)
			reconcile(threadId);
	});
	return next;
}

async function load(threadId: string): Promise<void> {
	const r = recs.get(threadId);
	if (!r) return;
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
				reconcile(threadId);
			} catch {
				// 取不到（离线、线程已删）：本机照常可用，重连时再取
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
	subscribeComposerContent((threadId) => {
		if (recs.has(threadId)) reconcile(threadId);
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
		inflight: null,
		sending: null,
		loading: null,
		reload: false,
		disabled: false,
		failed: false,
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

/**
 * 发送时认领：返回随消息帧发出的 `orynDraft`（还没同步过时返回 undefined，不认领）。`sent` 是发出的那份草稿
 * （正文、占位表、可同步的附件）。之后基准记为空（服务端认领时清空主草稿），直到 `endComposerSend`。
 */
export function claimComposerSend(
	threadId: string,
	sent: {
		text: string;
		tokens: TokenTable;
		attachments: readonly SyncedAttachment[];
	},
): ComposerDraftClaim | undefined {
	const r = recs.get(threadId);
	if (!r || r.disabled || r.rev === null) return undefined;
	clearTimeout(r.timer ?? undefined);
	r.timer = null;
	const key = contentKey(
		sent.text,
		encodeSyncState(sent.tokens, sent.attachments),
	);
	const claim = {
		rev: r.rev,
		device: composerDeviceId(),
		edited: key !== r.baseKey,
	};
	r.sending = key;
	r.baseKey = EMPTY_CONTENT_KEY;
	return claim;
}

/** 发送结束（成功、失败或被拒为重复）：恢复常规对账。 */
export function endComposerSend(threadId: string): void {
	const r = recs.get(threadId);
	if (!r) return;
	r.sending = null;
	reconcile(threadId);
}

/** 创建和重试都绑定点击时的内容，避免把随后收到的另一版当成已发送。 */
export function homeDraftKey(): string {
	return localKey(HOME_COMPOSER);
}

/**
 * 首页创建由 HTTP 应答确认。创建期间只记录推送，提交成功才清空发出的那份；
 * 失败时沿用原基准，等待期间有新输入则保留并继续同步。
 */
export async function createFromHomeDraft<T>(
	key: string,
	create: (claim?: ComposerDraftClaim) => Promise<T>,
): Promise<T> {
	const r = recs.get(HOME_COMPOSER);
	if (!r) throw new Error(i18n.t("composer.sync.changed"));
	if (r.rev === null && r.loading) await r.loading;
	const saving = settleComposerSave(HOME_COMPOSER);
	if (saving) await saving;
	if (r.sending !== null || homeDraftKey() !== key) {
		reconcile(HOME_COMPOSER);
		throw new Error(i18n.t("composer.sync.changed"));
	}
	const claim =
		r.rev !== null && !r.disabled
			? { rev: r.rev, device: composerDeviceId(), edited: key !== r.baseKey }
			: undefined;
	r.sending = key;
	let sent = false;
	try {
		const result = await create(claim);
		sent = true;
		return result;
	} catch (error) {
		sent = error instanceof ApiError && error.code === "draft_already_sent";
		throw error;
	} finally {
		if (sent) {
			r.baseKey = EMPTY_CONTENT_KEY;
			if (homeDraftKey() === key) applyContent(HOME_COMPOSER, "", [], []);
		}
		r.sending = null;
		reconcile(HOME_COMPOSER);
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
	applyContent(threadId, text, pruneTokens(text, merged.tokens), attachments);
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

/** 仅测试用：清空同步状态。 */
export function resetComposerSync(): void {
	for (const r of recs.values()) clearTimeout(r.timer ?? undefined);
	recs.clear();
	conflictsStore.setState({}, true);
	resetComposerDevice();
	resetWithheld();
}
