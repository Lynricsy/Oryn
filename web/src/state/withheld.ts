/**
 * 不可发送的附件（T28）：给图片打码后，同一张图里不包含这次打码的版本（原图、别的打码副本）不再交给 agent，直到主人明确确认。
 * 服务端规则见 `internal/threads/withheld.go`、`lineage.go`：哪个版本缺哪次打码由服务端按登记的来源算，本机只登记标记与来源。
 *
 * 记录按输入框（线程或首页）存在服务端，与草稿分开；这里是它的本机副本，加上还没存上的登记：
 * - 登记（`withholdAttachments`）当即在本机生效，随后存到服务端，失败会重试；没存上之前 `settleWithheld` 一直拒绝，
 *   输入区据此既不发送、也不让打码副本进草稿。没存上的登记另记在 localStorage，刷新、关页面后接着存。
 * - 确认（`confirmAttachment`）只对那一份、对确认框里显示的那组标记生效；之后又有过打码时服务端整个拒绝，主人重新看。
 * - 放弃没有画完的打码（`withdrawMarks`）让点名的标记从全部同源版本上作废，别的打码不动。
 * - 来源（`recordDerivation`）在标注副本进附件条、上传之前存好：之后不论哪个版本、在哪台设备上打码，服务端都找得到它。
 * ref 是附件条目的 key（上传完成前就能登记）或线程附件 / 文件库文件的 id，两者都记。
 */
import { createStore, useStore } from "zustand";
import { ApiError, api, type Schemas, unwrap } from "../api/client";
import i18n from "../i18n";
import { composerDeviceId } from "../lib/composer-device";
import { HOME_COMPOSER } from "./composer-drafts";
import { showToast } from "./toasts";

/** ref → 还有效的标记。 */
export type WithheldRecord = ReadonlyMap<string, readonly string[]>;
type ServerRecord = Schemas["WithheldAttachments"];

/** 附件条目里与记录有关的部分。 */
export interface WithheldTarget {
	key: string;
	attachment?: { id: string };
	libraryFile?: { id: string };
}

interface Pending {
	id: string;
	scope: string;
	refs: readonly string[];
	marks: readonly string[];
}

const EMPTY: WithheldRecord = new Map();
const PENDING_KEY = "oryn.withheld:";
const RETRY_MS = 5_000;
/** 一次请求的时限：过了就当没存上（发送停下来提示，可以重试）。 */
const REQUEST_TIMEOUT_MS = 15_000;

const server = new Map<string, ServerRecord>();
let pending: Pending[] | null = null;
const flushing = new Map<string, Promise<void>>();
const retries = new Map<string, ReturnType<typeof setTimeout>>();
/** 上一次发布时各次打码的说明，它变了也要重新显示。 */
const details = new Map<string, string>();
const records = createStore<Record<string, WithheldRecord>>(() => ({}));
export type WithheldRecall = Schemas["WithheldRecall"];
const NO_RECALLS: readonly WithheldRecall[] = [];
const recallStore = createStore<Record<string, readonly WithheldRecall[]>>(
	() => ({}),
);

/** 还没存上的登记；第一次用时接上以前页面留下的（重放是安全的：撤销过的标记在服务端不会复活）。 */
function pendingList(): Pending[] {
	if (pending) return pending;
	pending = [];
	try {
		for (let i = 0; i < localStorage.length; i++) {
			const k = localStorage.key(i);
			if (!k?.startsWith(PENDING_KEY)) continue;
			const p = JSON.parse(localStorage.getItem(k) ?? "null") as Pending | null;
			if (p?.id && p.scope && p.refs?.length && p.marks?.length)
				pending.push(p);
		}
	} catch {
		// 存储不可用：只在本页内重试
	}
	return pending;
}

function persist(p: Pending, keep: boolean) {
	try {
		if (keep) localStorage.setItem(PENDING_KEY + p.id, JSON.stringify(p));
		else localStorage.removeItem(PENDING_KEY + p.id);
	} catch {
		// 同上
	}
}

function publish(scope: string) {
	const all = new Map<string, Set<string>>();
	const add = (ref: string, marks: readonly string[]) => {
		const s = all.get(ref) ?? new Set();
		for (const m of marks) s.add(m);
		all.set(ref, s);
	};
	for (const i of server.get(scope)?.items ?? []) add(i.ref, i.marks);
	for (const p of pendingList())
		if (p.scope === scope) for (const ref of p.refs) add(ref, p.marks);
	const cur = records.getState()[scope] ?? EMPTY;
	const {
		items = [],
		redactions = [],
		recalls = NO_RECALLS,
	} = server.get(scope) ?? {};
	if (
		JSON.stringify(recalls) !==
		JSON.stringify(recallStore.getState()[scope] ?? NO_RECALLS)
	)
		recallStore.setState({ [scope]: recalls });
	const detail = JSON.stringify([items.map((i) => i.redacted), redactions]);
	const same =
		details.get(scope) === detail &&
		cur.size === all.size &&
		[...all].every(([ref, marks]) => {
			const m = cur.get(ref);
			return m?.length === marks.size && m.every((x) => marks.has(x));
		});
	// 没有变化时保持同一个对象：附件列表据此判断要不要重算
	if (same) return;
	details.set(scope, detail);
	records.setState({
		[scope]: new Map([...all].map(([ref, marks]) => [ref, [...marks]])),
	});
}

/** 服务端的记录到了（随草稿取回、推送后重取、登记与确认的应答）；比手上旧的丢弃。 */
export function applyWithheld(scope: string, rec: ServerRecord): void {
	const cur = server.get(scope);
	if (cur && rec.rev < cur.rev) return;
	server.set(scope, rec);
	publish(scope);
}

export function withheldRefs(item: WithheldTarget): string[] {
	return [item.key, item.attachment?.id, item.libraryFile?.id].filter(
		(r): r is string => !!r,
	);
}

export function withheldMarks(
	record: WithheldRecord,
	item: WithheldTarget,
): string[] {
	return [
		...new Set(withheldRefs(item).flatMap((ref) => record.get(ref) ?? [])),
	];
}

export function getWithheld(scope: string): WithheldRecord {
	pendingList();
	return records.getState()[scope] ?? EMPTY;
}

/** 一个输入框的记录；不给 `scope`（不带草稿的输入框）时恒为空。 */
export function useWithheld(scope: string | undefined): WithheldRecord {
	return useStore(records, (s) => (scope && s[scope]) || EMPTY);
}

/** 没有遮住的图已经交给 agent、没能确定撤回的消息。 */
export function useRecalls(scope: string): readonly WithheldRecall[] {
	return useStore(recallStore, (s) => s[scope] ?? NO_RECALLS);
}

/** 主人看过一条撤回结果。 */
export async function dismissRecall(scope: string, key: string): Promise<void> {
	try {
		await unwrap(
			api.DELETE("/api/v1/threads/{id}/composer-draft/recalls/{recallKey}", {
				params: { path: { id: scope, recallKey: key } },
			}),
		);
	} catch (e) {
		if (!(e instanceof ApiError) || e.code !== "recall_not_found") throw e;
	}
	const cur = server.get(scope);
	if (!cur) return;
	server.set(scope, {
		...cur,
		recalls: cur.recalls.filter((r) => r.key !== key),
	});
	publish(scope);
}

/** 服务端无法确认是不是同源（没有来源记录的旧副本）时加的标记的开头。 */
const UNSURE = "unsure:";

/** 只因为无法确认来源才不发送：主人看过之后可以确认发送。 */
export function isUnsure(marks: readonly string[]): boolean {
	return marks.length > 0 && marks.every((m) => m.startsWith(UNSURE));
}

export type Redaction = Schemas["WithheldRedaction"];

/** 一份不可发送的图片眼下的情况；确认框打开时取一份，确认只对它生效。 */
export interface WithheldDetail {
	refs: readonly string[];
	marks: readonly string[];
	/** 取的时候记录的版本 */
	rev: number;
	/** 它自己打过码，只是缺了别的打码 */
	redacted: boolean;
	/** 它缺的、已经画完的打码 */
	missing: readonly Redaction[];
	/** 还没画完的打码 */
	unfinished: readonly Redaction[];
}

export function withheldDetail(
	scope: string,
	item: WithheldTarget,
): WithheldDetail {
	const refs = withheldRefs(item);
	const marks = withheldMarks(getWithheld(scope), item);
	const rec = server.get(scope);
	const known = marks
		.filter((m) => !m.startsWith(UNSURE))
		.map(
			(mark): Redaction =>
				rec?.redactions.find((r) => r.mark === mark) ?? {
					// 还没存到服务端的登记
					mark,
					done: false,
					at: Date.now(),
					name: "",
				},
		);
	return {
		refs,
		marks,
		rev: rec?.rev ?? 0,
		redacted: !!rec?.items.some((i) => i.redacted && refs.includes(i.ref)),
		missing: known.filter((r) => r.done),
		unfinished: known.filter((r) => !r.done),
	};
}

/** 附件条上怎么说明：来源不明、有打码没画完、自己打过码但缺了别的打码、没打码。 */
export type WithheldKind = "unsure" | "unfinished" | "partial" | "plain";

export function withheldKind(d: WithheldDetail): WithheldKind {
	if (isUnsure(d.marks)) return "unsure";
	if (d.missing.length === 0 && d.unfinished.length > 0) return "unfinished";
	return d.redacted ? "partial" : "plain";
}

/**
 * 接着标注一份不可发送的图片时用的底图：同一张图里唯一一份包含全部打码的副本，在它上面补遮不需要再确认。没有、或不止一份时
 * 返回 undefined，用主人点的那份。
 */
export function completeCopy(
	scope: string,
	item: WithheldTarget,
): Redaction | undefined {
	const record = getWithheld(scope);
	const whole = withheldDetail(scope, item).missing.filter(
		(r) => r.ref && !record.has(r.ref),
	);
	return whole.length === 1 ? whole[0] : undefined;
}

/** 这个条目是不是一份打好码的副本。 */
export function isRedactedCopy(scope: string, item: WithheldTarget): boolean {
	const refs = withheldRefs(item);
	return !!server
		.get(scope)
		?.redactions.some(
			(r) => r.mark === `copy:${item.key}` || (!!r.ref && refs.includes(r.ref)),
		);
}

const DRAWING_KEY = "oryn.redacting:";

/** 记下（或去掉）这个浏览器正在画的打码：页面关掉、崩溃之后再打开，接着打码时知道哪次没画完的是自己的。 */
export function noteDrawing(mark: string, drawing: boolean): void {
	try {
		if (drawing) localStorage.setItem(DRAWING_KEY + mark, "1");
		else localStorage.removeItem(DRAWING_KEY + mark);
	} catch {
		// 存储不可用：主人在附件条上放弃那一次
	}
}

/** 这份图片上，这个浏览器以前没画完的打码：再画完一次就由新的接替。别的设备没画完的不算，它可能正在画。 */
export function interruptedMarks(
	scope: string,
	item: WithheldTarget,
): string[] {
	return withheldDetail(scope, item)
		.unfinished.map((r) => r.mark)
		.filter((m) => {
			try {
				return localStorage.getItem(DRAWING_KEY + m) !== null;
			} catch {
				return false;
			}
		});
}

let seq = 0;
const PREFIX = Math.random().toString(36).slice(2, 12);
/** 一次打码用的标记：各设备、各次互不相同；撤销过的不能再用。 */
export const newWithholdMark = () => `w-${PREFIX}-${++seq}`;

function post(
	scope: string,
	refs: readonly string[],
	marks: readonly string[],
	release?: { withdraw: true } | { seenRev: number },
): Promise<ServerRecord> {
	const options = {
		body: {
			refs: [...refs],
			marks: [...marks],
			device: composerDeviceId(),
			...release,
		},
		// 画完紧接着关页面也要送到
		keepalive: true,
		signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
	};
	if (scope === HOME_COMPOSER)
		return unwrap(
			release
				? api.POST("/api/v1/composer/home-draft/withheld/release", options)
				: api.POST("/api/v1/composer/home-draft/withheld", options),
		);
	const thread = { ...options, params: { path: { id: scope } } };
	return unwrap(
		release
			? api.POST("/api/v1/threads/{id}/composer-draft/withheld/release", thread)
			: api.POST("/api/v1/threads/{id}/composer-draft/withheld", thread),
	);
}

/** 服务端说不存在的附件 id（已删除，发不出去）；不是这种错误时返回空。 */
function missingRefs(e: unknown): string[] {
	if (!(e instanceof ApiError) || e.code !== "attachment_not_found") return [];
	const ids = (e.body as { attachmentIds?: unknown } | null)?.attachmentIds;
	return Array.isArray(ids)
		? ids.filter((x): x is string => typeof x === "string")
		: [];
}

/** 用 `refs` 发请求；服务端说已不存在的附件从中去掉再试（条目 key 总在）。全都不在了返回 null。 */
async function withoutMissing(
	refs: readonly string[],
	send: (refs: readonly string[]) => Promise<ServerRecord>,
): Promise<ServerRecord | null> {
	let left = refs;
	while (left.length > 0) {
		try {
			return await send(left);
		} catch (e) {
			const gone = missingRefs(e);
			const rest = left.filter((r) => !gone.includes(r));
			if (rest.length === left.length) throw e;
			left = rest;
		}
	}
	return null;
}

/** 逐条存上登记；已不存在的附件从中去掉（key 照记）。 */
async function flush(scope: string): Promise<void> {
	for (;;) {
		const p = pendingList().find((x) => x.scope === scope);
		if (!p) {
			// 与「没有了」的判断同一拍放开：紧接着的新登记会另起一轮，不会挂在已结束的这一轮上
			flushing.delete(scope);
			return;
		}
		const saved = await withoutMissing(p.refs, (refs) =>
			post(scope, refs, p.marks),
		);
		pending = pendingList().filter((x) => x !== p);
		persist(p, false);
		if (saved) applyWithheld(scope, saved);
		publish(scope);
	}
}

function startFlush(scope: string): Promise<void> {
	const running = flushing.get(scope);
	if (running) return running;
	clearTimeout(retries.get(scope));
	retries.delete(scope);
	const run = flush(scope).catch((e: unknown) => {
		flushing.delete(scope);
		retries.set(
			scope,
			setTimeout(() => void startFlush(scope).catch(() => undefined), RETRY_MS),
		);
		throw e;
	});
	flushing.set(scope, run);
	return run;
}

/** 登记为不可发送：本机当即生效，后台存到服务端。 */
export function withholdAttachments(
	scope: string,
	refs: readonly string[],
	marks: readonly string[],
): void {
	const have = getWithheld(scope);
	const todo = refs.filter((r) => marks.some((m) => !have.get(r)?.includes(m)));
	if (todo.length === 0 || marks.length === 0) return;
	const p = { id: newWithholdMark(), scope, refs: todo, marks: [...marks] };
	pendingList().push(p);
	persist(p, true);
	publish(scope);
	void startFlush(scope).catch(() => undefined);
}

/** 全部登记存上才完成；存不上时以可读的错误拒绝（登记留着，稍后与下次调用时重试）。没有时返回 undefined。 */
function settlePending(scope: string): Promise<void> | undefined {
	if (!pendingList().some((p) => p.scope === scope)) return undefined;
	// 正在跑的那一轮可能就要失败：失败了当即再试一次，不让主人等到下次重试
	const running = flushing.get(scope);
	const run = running
		? running.catch(() => startFlush(scope))
		: startFlush(scope);
	return run.catch(() => {
		throw new Error(i18n.t("attachments.withheldUnsaved"));
	});
}

/** 在途的确认与放弃。 */
const releasing = new Map<string, Promise<unknown>>();

/**
 * 有没存上的登记或在途的确认时返回一个 Promise：都存好才完成，存不上时拒绝，调用方不发送、不清草稿。
 * 都存好了返回 undefined，调用方保持同步。
 */
export function settleWithheld(scope: string): Promise<void> | undefined {
	const release = releasing.get(scope);
	if (!release) return settlePending(scope);
	return release.then(() => settlePending(scope));
}

/** 接着存以前没存上的登记（开始同步这个输入框、重新连上时调用）。 */
export function resumeWithheld(scope: string): void {
	publish(scope);
	void settlePending(scope)?.catch(() => undefined);
}

/** 一份图片由哪个版本而来。`refs` 为空：来源是聊天里没有 id 的图片，由服务端按 `image` 与 `near` 认。 */
export interface ImageOrigin {
	refs: readonly string[];
	/** 聊天里那张图字节的 sha256 */
	image?: string;
	/** 同一条消息里可能就是它的附件 */
	near?: readonly string[];
	/** 副本里画了打码 */
	redacted: boolean;
	/** 画着的时候登记的标记：画完后作废，由绑定在副本上的标记接替 */
	marks?: readonly string[];
}

const origins = new WeakMap<File, ImageOrigin>();

/** 记下一份还没加入附件条的图片文件的来源（聊天里标注、引用的图片），加入时登记。 */
export function setFileOrigin(file: File, origin: ImageOrigin): void {
	origins.set(file, origin);
}

export const fileOrigin = (file: File): ImageOrigin | undefined =>
	origins.get(file);

const registered = new WeakMap<File, string>();

/** 这份副本已经以附件条目 `key` 登记过来源：进附件条时沿用这个 key，不再登记。 */
export function setRegisteredKey(file: File, key: string): void {
	registered.set(file, key);
}

export const registeredKey = (file: File): string | undefined =>
	registered.get(file);

/** 来源认到了没有；服务端没说（旧控制面）时按没认到算。 */
export type SourceMatch = NonNullable<ServerRecord["source"]>;

/**
 * 登记一个标注副本的来源，存好才完成：之后它才能进附件条、上传。存不上时以可读的错误拒绝，副本不要用。返回来源认到了没有。
 * 打码副本让同一张图里不包含这次打码的版本都不可发送；没打码的副本包含的打码与来源相同，应答生效后本机就能看出来。
 */
export async function recordDerivation(
	threadId: string,
	child: { key: string; name: string },
	origin: ImageOrigin,
): Promise<SourceMatch> {
	await settleWithheld(threadId);
	const seenRev = server.get(threadId)?.rev ?? 0;
	const send = (parents: readonly string[]) => {
		const options = {
			body: {
				child: child.key,
				name: child.name,
				parents: [...parents],
				image: origin.image,
				near: origin.near ? [...origin.near] : undefined,
				redacted: origin.redacted,
				marks: origin.redacted ? [...(origin.marks ?? [])] : undefined,
				seenRev,
				device: composerDeviceId(),
			},
			signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
		};
		return unwrap(
			threadId === HOME_COMPOSER
				? api.POST("/api/v1/composer/home-draft/derivations", options)
				: api.POST("/api/v1/threads/{id}/composer-draft/derivations", {
						...options,
						params: { path: { id: threadId } },
					}),
		);
	};
	try {
		const rec = (await withoutMissing(origin.refs, send)) ?? (await send([]));
		applyWithheld(threadId, rec);
		// 对话里也会写一条；标注的人多半没看着那里
		if (rec.sentToSubagents?.length)
			showToast({
				tone: "err",
				text: i18n.t("imageAnnotator.sentToSubagents", {
					names: rec.sentToSubagents.join(", "),
				}),
			});
		return rec.source ?? "source_unmatched";
	} catch (cause) {
		throw new Error(i18n.t("attachments.withheldUnsaved"), { cause });
	}
}

async function release(
	scope: string,
	refs: readonly string[],
	marks: readonly string[],
	how: { withdraw: true } | { seenRev: number },
): Promise<void> {
	if (refs.length === 0 || marks.length === 0) return;
	const prev = releasing.get(scope);
	const run = (async () => {
		await prev?.catch(() => undefined);
		await settlePending(scope);
		const rec = await withoutMissing(refs, (left) =>
			post(scope, left, marks, how),
		);
		if (rec) applyWithheld(scope, rec);
	})();
	releasing.set(scope, run);
	try {
		await run;
	} finally {
		if (releasing.get(scope) === run) releasing.delete(scope);
	}
}

/**
 * 主人看过 `seen` 之后确认发送这一份。返回 false：确认框打开之后又有过打码，没有生效，本机已换成最新情况。
 * 服务端应答后才生效，没存上时抛出、附件仍不可发送。
 */
export async function confirmAttachment(
	scope: string,
	seen: WithheldDetail,
): Promise<boolean> {
	try {
		await release(scope, seen.refs, seen.marks, { seenRev: seen.rev });
		return true;
	} catch (e) {
		if (!(e instanceof ApiError) || e.code !== "withheld_changed") throw e;
		applyWithheld(scope, (e.body as Schemas["WithheldChangedError"]).withheld);
		return false;
	}
}

/** 放弃没有画完的打码：这些标记从全部同源版本上作废，别的打码不动。 */
export const withdrawMarks = (
	scope: string,
	refs: readonly string[],
	marks: readonly string[],
): Promise<void> => release(scope, refs, marks, { withdraw: true });

/** 仅测试用。 */
export function resetWithheld(): void {
	for (const t of retries.values()) clearTimeout(t);
	retries.clear();
	flushing.clear();
	releasing.clear();
	server.clear();
	details.clear();
	pending = null;
	records.setState({}, true);
	recallStore.setState({}, true);
}
