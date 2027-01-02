/**
 * 元素直接编辑的内容与保存队列，按 artifact 一份，放在组件外：换元素、关面板、换布局、离开页面之后字还在，保存照样完成。
 *
 * 每个元素一条 {@link ElementEdit}，装着主人写过、服务端还没确认收下的全部内容；一个字段只有在「服务端收下的正是现在这份」
 * 时才从里面拿走。续写、换了表单、重试都以它为准，不论它此刻处在哪一步：
 * - 刚打的（`typed`）：每次输入立即写进来，停手 {@link EDIT_SAVE_DELAY_MS} 或离开这个元素时才交出去；
 * - 排队（`queued`）、在途（`sending`）：一个一个发，发的是轮到那一刻的最新内容，在途时又写的留着接着发；
 * - 没存上（`failed`）：请求失败、冲突（文件在别处改过，定不了位），或超长存不了。列在面板里，可以重试、填到别的元素或放弃；
 * - 还没并进原文（`early`）：完整的原文没取到时写的，取到并进去才算刚打的；取不到也列在没存上的改动里，重试就是再取一次；
 * - 不知道存上没有（`lost`）：应答丢了、当时也查不了。下次发请求前，或有表单在等时再查，查清前不当作失败过时。
 *
 * 元素用「哪个版本的哪个文件里、哪个字节偏移的什么标签」表示（{@link ElementRef}），在选中那一刻就定下来。自己每保存一次，
 * 文件里排在后面的元素都会整体移动 `delta` 字节，所以真正发请求前才按保存过的步骤把偏移换算到最新一步（{@link rebase}），
 * `baseVersion` 取换算到的那个版本。换算不过去（中间有别人的版本）时仍用旧版本发出：文件被改过服务端会回 409，不会写到别的元素上。
 *
 * 新版本的页面可能比保存请求的应答先到：这时认不出新页面里的元素是不是已经写过字的那个（{@link awaitsReply}），
 * 编辑表单等应答到了再显示，免得接着旧内容改、盖掉没存上的字。
 */

import { useStore } from "zustand";
import { createStore, type StoreApi } from "zustand/vanilla";
import type { PageSelection } from "../../../sandbox/runtime/messages";
import {
	type ArtifactElementEdit,
	editArtifactElement,
	fetchArtifactFileBytes,
} from "../../api/artifact-queries";
import { ApiError } from "../../api/client";
import i18n from "../../i18n";
import {
	type EditableProp,
	type EditableStyle,
	MAX_EDIT_TEXT_RUNES,
	sourceTextAt,
	textElementAt,
	validEditText,
} from "../../lib/artifacts/editable";
import { holdsOnUnload } from "../../lib/leave-page";
import { showToast } from "../../state/toasts";
import { describeError } from "../ui/primitives";
import { decodeEntities, landedEdit, mergeTyped } from "./edit-landed";

/** 停手多久后保存。 */
export const EDIT_SAVE_DELAY_MS = 800;

/** 一个版本里的一个元素。 */
export interface ElementRef {
	version: number;
	path: string;
	offset: number;
	tag: string;
}

/** 对一个元素的改动。 */
export interface ElementChange {
	style?: Partial<EditableStyle>;
	text?: string;
}

/** 一个元素上还没确认收下的内容。 */
export interface ElementEdit {
	id: number;
	el: ElementRef;
	/** 还没停手的输入；组字时先占住，可以是空的。 */
	typed: ElementChange | null;
	/** 已经交出去的。 */
	change: ElementChange;
	queued: boolean;
	/** 在途的那次请求。 */
	sending: ArtifactElementEdit | null;
	/** 没存上的原因；`error` 为 `null` = 冲突。 */
	failed: { error: unknown } | null;
	/** 还没并进原文的文字。 */
	early: EarlyText | null;
}

/** 完整的原文还没取到时，对着页面摘录写的文字：并进原文之后才能存。 */
interface EarlyText {
	/** 取哪个版本的原文。 */
	at: ElementRef;
	excerpt: string;
	text: string;
	/** 取到了、等表单来并的原文。 */
	source: string | null;
	/** 没取到原文的原因。 */
	failed: { error: unknown } | null;
	/** 表单正开着：由它来并，光标和组字要它照看。没开着的取到就并。 */
	open: boolean;
}

export interface ElementEditsState {
	edits: readonly ElementEdit[];
	/** 不知道写进去没有的请求。 */
	lost: readonly LostEdit[];
	/** 最近一次保存成功的版本；有新的保存开始或失败时清空。 */
	saved: number | null;
}

interface LostEdit {
	/** 它是哪一条 {@link ElementEdit} 发的。 */
	id: number;
	body: ArtifactElementEdit;
}

/** 一次成功的保存：`base` 到 `version` 之间 `path` 没有别的改动（服务端按文件检查过冲突）。 */
interface Step {
	path: string;
	base: number;
	version: number;
	offset: number;
	delta: number;
}

interface Session {
	artifactId: string;
	store: StoreApi<ElementEditsState>;
	/** 按版本排。 */
	steps: Step[];
	/** 停手计时，按 {@link ElementEdit} 的 id。 */
	timers: Map<number, number>;
	/** 开着的面板数：没有面板列着时，没存上要另外提示。 */
	panels: number;
	queue: Promise<void>;
}

const sessions = new Map<string, Session>();
let seq = 0;

// 只在内存里
holdsOnUnload(() =>
	[...sessions.values()].some((s) => s.store.getState().edits.length > 0),
);

function sessionOf(artifactId: string): Session {
	let s = sessions.get(artifactId);
	if (!s) {
		s = {
			artifactId,
			store: createStore<ElementEditsState>(() => ({
				edits: [],
				lost: [],
				saved: null,
			})),
			steps: [],
			timers: new Map(),
			panels: 0,
			queue: Promise.resolve(),
		};
		sessions.set(artifactId, s);
	}
	return s;
}

/** 按保存过的步骤把元素换算到尽可能新、但不超过 `until` 的版本；换算不动时原样返回。 */
function rebaseIn(
	steps: readonly Step[],
	el: ElementRef,
	until = Number.POSITIVE_INFINITY,
): ElementRef {
	let { version, offset } = el;
	for (const s of steps) {
		if (s.version <= version || s.version > until) continue;
		if (version < s.base) break;
		if (s.path === el.path) {
			// 改动落在这个起始标签与它的文字里：它自己与前面的元素不动
			if (offset > s.offset) offset += s.delta;
		} else if (s.version !== s.base + 1) break; // 中间别人的版本可能改过这个文件
		version = s.version;
	}
	return version === el.version ? el : { ...el, version, offset };
}

export function rebase(
	artifactId: string,
	el: ElementRef,
	until?: number,
): ElementRef {
	return rebaseIn(sessionOf(artifactId).steps, el, until);
}

function sameIn(steps: readonly Step[], a: ElementRef, b: ElementRef): boolean {
	if (a.path !== b.path || a.tag !== b.tag) return false;
	const x = rebaseIn(steps, a);
	const y = rebaseIn(steps, b);
	return x.version === y.version && x.offset === y.offset;
}

/** 两处是不是同一个元素；定不了位时按不是算。 */
export function sameElement(
	artifactId: string,
	a: ElementRef,
	b: ElementRef,
): boolean {
	return sameIn(sessionOf(artifactId).steps, a, b);
}

/** 选中的元素；没有源码偏移（脚本生成）的为 `null`。`shown` 用于没带版本号的旧页面。 */
export function refOf(sel: PageSelection, shown: number): ElementRef | null {
	return sel.src === null
		? null
		: {
				version: sel.version ?? shown,
				path: sel.path,
				offset: sel.src,
				tag: sel.tag,
			};
}

/** 两次改动合成一次，`b` 优先。 */
function mergeChange(a: ElementChange, b: ElementChange): ElementChange {
	const style = { ...a.style, ...b.style };
	const text = b.text ?? a.text;
	return {
		...(Object.keys(style).length > 0 ? { style } : {}),
		...(text !== undefined ? { text } : {}),
	};
}

/** 去掉与 `sent` 一样的字段：之后又改过的留着。 */
function withoutSent(
	change: ElementChange,
	sent: ElementChange,
): ElementChange {
	const style = Object.entries(change.style ?? {}).filter(
		([prop, value]) => sent.style?.[prop as EditableProp] !== value,
	);
	return mergeChange(
		{ style: Object.fromEntries(style) },
		change.text === sent.text ? {} : { text: change.text },
	);
}

const isEmpty = ({ style, text }: ElementChange) =>
	!style && text === undefined;

/** 存得了的部分：超长的文字除外。 */
function sendable(change: ElementChange): ElementChange {
	return change.text === undefined || validEditText(change.text)
		? change
		: mergeChange({ style: change.style }, {});
}

/** 一条里可以存的内容，后写的优先。 */
const writtenIn = (e: ElementEdit): ElementChange =>
	mergeChange(e.change, e.typed ?? {});

/** 一条里的全部内容，连同还没并进原文的文字。 */
export const contentOf = (e: ElementEdit): ElementChange =>
	e.early ? mergeChange(writtenIn(e), { text: e.early.text }) : writtenIn(e);

/** 这一条没存上的原因；`null` = 没有失败。 */
export const failureOf = (e: ElementEdit): ElementEdit["failed"] =>
	e.failed ?? e.early?.failed ?? null;

const editsOf = (s: Session) => s.store.getState().edits;
const byId = (s: Session, id: number) => editsOf(s).find((e) => e.id === id);
const editAt = (s: Session, el: ElementRef) =>
	editsOf(s).find((e) => sameIn(s.steps, e.el, el));

function patch(s: Session, id: number, next: Partial<ElementEdit>): void {
	s.store.setState((st) => ({
		edits: st.edits.map((e) => (e.id === id ? { ...e, ...next } : e)),
	}));
}

function remove(s: Session, id: number): void {
	clearTimeout(s.timers.get(id));
	s.timers.delete(id);
	s.store.setState((st) => ({ edits: st.edits.filter((e) => e.id !== id) }));
}

/** 这个元素还没确认收下的内容；没有时为 `null`。还没并进原文的文字另见 {@link earlyText}。 */
export function unsavedChange(
	artifactId: string,
	el: ElementRef,
): ElementChange | null {
	const e = editAt(sessionOf(artifactId), el);
	return e ? writtenIn(e) : null;
}

/**
 * 选中的元素来自比已知步骤更新的版本，而它可能就是某个还有内容没确认收下的元素：等新版本是不是自己写的有了结论才认得出。
 * 保存一个一个发，新版本里只可能多了在途（或没有应答）那一次：它与它前面的元素起点不动，后面的仍在后面，据此排除不可能的。
 * 新版本若是别人写的，这些改动都会冲突，判成哪个都不会写错。
 */
export function awaitsReply(artifactId: string, el: ElementRef): boolean {
	const s = sessionOf(artifactId);
	const { edits, lost } = s.store.getState();
	const now = rebaseIn(s.steps, el);
	const asked = [...edits.map((e) => e.sending), ...lost.map((x) => x.body)];
	return asked.some(
		(sent) =>
			sent?.path === el.path &&
			sent.baseVersion < now.version &&
			edits.some((e) => {
				if (e.el.path !== el.path || e.el.tag !== el.tag) return false;
				const at = rebaseIn(s.steps, e.el);
				if (at.version < sent.baseVersion || at.version >= now.version)
					return false;
				return at.offset > sent.offset
					? now.offset > sent.offset
					: now.offset === at.offset;
			}),
	);
}

function addEdit(s: Session, el: ElementRef): ElementEdit {
	const e: ElementEdit = {
		id: ++seq,
		el,
		typed: null,
		change: {},
		queued: false,
		sending: null,
		failed: null,
		early: null,
	};
	s.store.setState((st) => ({ edits: [...st.edits, e] }));
	return e;
}

/** 主人在表单里改了这个元素：立即留下，停手后保存。`change` 为空 = 正在组字，先占住、不计时。 */
export function writeElement(
	artifactId: string,
	el: ElementRef,
	change: ElementChange,
): void {
	const s = sessionOf(artifactId);
	const e = editAt(s, el) ?? addEdit(s, el);
	const { id } = e;
	patch(s, id, { typed: mergeChange(e.typed ?? {}, change) });
	clearTimeout(s.timers.get(id));
	if (isEmpty(change)) return;
	s.timers.set(
		id,
		window.setTimeout(() => commit(s, id), EDIT_SAVE_DELAY_MS),
	);
}

/** 离开这个元素：刚打的字立即交出去保存；超长、存不了的列进没存上的改动里。 */
export function leaveElement(artifactId: string, el: ElementRef): void {
	const s = sessionOf(artifactId);
	const e = editAt(s, el);
	if (!e) return;
	commit(s, e.id, true);
	if (!e.early) return;
	patchEarly(s, e.id, { open: false });
	landAlone(s, e.id);
}

/** 正在取的原文，按版本与位置记：表单和早写的文字合用一次请求。 */
const sources = new Map<string, Promise<string | null>>();

/** 一个元素的完整原文（实体已解码）；文件里对不上这个元素时为 `null`，取不到时抛错。 */
export function fetchSource(
	artifactId: string,
	{ version, path, offset, tag }: ElementRef,
): Promise<string | null> {
	const key = [artifactId, version, path, offset].join("\n");
	let source = sources.get(key);
	if (!source) {
		source = fetchArtifactFileBytes(artifactId, version, path)
			.then((bytes) => {
				const raw = sourceTextAt(bytes, offset, tag);
				// 换行与文字框里的写法一致，位置才对得上
				return raw && decodeEntities(raw).replace(/\r\n?/g, "\n");
			})
			.finally(() => sources.delete(key));
		sources.set(key, source);
	}
	return source;
}

/** 这个元素还没并进原文的文字。 */
export function earlyText(
	artifactId: string,
	el: ElementRef,
): EarlyText | null {
	return editAt(sessionOf(artifactId), el)?.early ?? null;
}

function patchEarly(s: Session, id: number, next: Partial<EarlyText>): void {
	const early = byId(s, id)?.early;
	if (early) patch(s, id, { early: { ...early, ...next } });
}

/** 原文还没取到时写的文字：立即留下，同时去取原文。 */
export function writeEarly(
	artifactId: string,
	el: ElementRef,
	excerpt: string,
	text: string,
): void {
	const s = sessionOf(artifactId);
	const e = editAt(s, el) ?? addEdit(s, el);
	if (e.early) {
		patchEarly(s, e.id, { text });
		return;
	}
	patch(s, e.id, {
		early: { at: el, excerpt, text, source: null, failed: null, open: true },
	});
	void loadEarly(s, e.id);
}

/** 表单接手这个元素早写的文字。 */
export function openEarly(artifactId: string, el: ElementRef): void {
	const s = sessionOf(artifactId);
	const e = editAt(s, el);
	if (e) patchEarly(s, e.id, { open: true });
}

async function loadEarly(s: Session, id: number): Promise<void> {
	const at = byId(s, id)?.early?.at;
	if (!at) return;
	patchEarly(s, id, { failed: null });
	let source: string | null = null;
	let failed: ElementEdit["failed"] = null;
	try {
		source = await fetchSource(s.artifactId, at);
		if (source === null)
			failed = { error: new Error(i18n.t("artifacts.edit.sourceMissing")) };
	} catch (error) {
		failed = { error };
	}
	if (!byId(s, id)?.early) return;
	patchEarly(s, id, { source, failed });
	if (failed) tellUnsaved(s, failed);
	else landAlone(s, id);
}

/** 原文到了：把早写的文字并进去，停手后保存。还没到时为 `null`。 */
export function landEarly(
	artifactId: string,
	el: ElementRef,
): { text: string; at(position: number): number } | null {
	const s = sessionOf(artifactId);
	const e = editAt(s, el);
	if (!e?.early || e.early.source === null) return null;
	const { source, excerpt, text } = e.early;
	const merged = mergeTyped(source, excerpt, text);
	patch(s, e.id, { early: null });
	writeElement(artifactId, e.el, { text: merged.text });
	return merged;
}

/** 表单没开着时由这里并，并完立即保存。 */
function landAlone(s: Session, id: number): void {
	const e = byId(s, id);
	if (!e?.early || e.early.open) return;
	if (landEarly(s.artifactId, e.el)) commit(s, id, true);
}

/** 刚打的字交出去保存。超长的文字还开着表单时留在 `typed` 里，等主人改短。 */
function commit(s: Session, id: number, leaving = false): void {
	clearTimeout(s.timers.get(id));
	s.timers.delete(id);
	const e = byId(s, id);
	if (!e?.typed) return;
	const given = leaving ? e.typed : sendable(e.typed);
	const typed = withoutSent(e.typed, given);
	patch(s, id, {
		change: mergeChange(e.change, given),
		typed: isEmpty(typed) ? null : typed,
	});
	if (isEmpty(given)) settle(s, id);
	else enqueue(s, id);
}

function enqueue(s: Session, id: number): void {
	const e = byId(s, id);
	if (!e) return;
	if (isEmpty(sendable(e.change))) settle(s, id);
	else if (!e.queued) {
		patch(s, id, { queued: true, failed: null });
		s.store.setState({ saved: null });
		s.queue = s.queue.then(() => send(s, id));
	}
}

/** 没有请求可等时定下这一条的去留；还在排队或在途的由那次请求来定。 */
function settle(s: Session, id: number): void {
	const e = byId(s, id);
	if (e && !e.queued && !e.sending) finish(s, id, null);
}

/** 一次请求有了结果（或用不着发）：没有内容了就撤掉；还有内容又没在排队的就是没存上。 */
function finish(s: Session, id: number, failed: ElementEdit["failed"]): void {
	const e = byId(s, id);
	if (!e) return;
	if (isEmpty(e.change)) {
		if (e.typed || e.early) patch(s, id, { sending: null, failed: null });
		else remove(s, id);
		return;
	}
	if (e.queued) {
		// 后写的已在排队，由它一并存
		patch(s, id, { sending: null });
		return;
	}
	const tooLong = isEmpty(sendable(e.change));
	patch(s, id, {
		sending: null,
		failed: tooLong
			? {
					error: new Error(
						i18n.t("artifacts.edit.textTooLong", { max: MAX_EDIT_TEXT_RUNES }),
					),
				}
			: (failed ?? e.failed),
	});
	if (failed) tellUnsaved(s, failed);
}

/** 没有面板列着时另外提示。 */
function tellUnsaved(
	s: Session,
	failed: NonNullable<ElementEdit["failed"]>,
): void {
	if (s.panels > 0) return;
	showToast({
		id: `element-edit:${s.artifactId}`,
		tone: "err",
		text:
			failed.error === null
				? i18n.t("artifacts.edit.conflict")
				: i18n.t("artifacts.edit.failedClosed", {
						reason: describeError(failed.error, i18n.t),
					}),
	});
}

/** 确认收下了：记下这一步，从那一条里拿走已经存上的内容。 */
function confirm(
	s: Session,
	{ id, body }: LostEdit,
	{ version, delta }: { version: number; delta: number },
): void {
	const { path, offset, baseVersion: base } = body;
	s.steps = [...s.steps, { path, base, version, offset, delta }].toSorted(
		(a, b) => a.version - b.version,
	);
	s.store.setState((st) => ({
		saved: version,
		// 同一个底稿上别的请求不可能也写进去了
		lost: st.lost.filter(
			(x) => x.body.path !== path || x.body.baseVersion !== base,
		),
	}));
	const e = byId(s, id);
	if (!e) return;
	patch(s, id, { change: withoutSent(e.change, body) });
	settle(s, id);
}

/** 查一查没有应答的那些请求写进去没有；返回写进去了的。 */
async function checkLost(s: Session): Promise<ArtifactElementEdit[]> {
	const landed: ArtifactElementEdit[] = [];
	for (const x of s.store.getState().lost) {
		const r = await landedEdit(s.artifactId, x.body);
		if (r === undefined) continue;
		s.store.setState((st) => ({ lost: st.lost.filter((y) => y !== x) }));
		if (!r) continue;
		confirm(s, x, r);
		landed.push(x.body);
	}
	return landed;
}

/** 有没有应答的请求就再查一次（排在正在发的后面）。 */
export function recheckLost(artifactId: string): void {
	const s = sessionOf(artifactId);
	if (s.store.getState().lost.length > 0)
		s.queue = s.queue.then(async () => {
			await checkLost(s);
		});
}

const isRejected = (error: unknown) =>
	error instanceof ApiError && error.status >= 400 && error.status < 500;

/** 发一次保存：元素的位置与内容都取这一刻的。 */
async function send(s: Session, id: number): Promise<void> {
	await checkLost(s);
	for (;;) {
		const e = byId(s, id);
		if (!e?.queued) return;
		// 刚查明已经存上了，或只剩存不了的
		if (isEmpty(sendable(e.change))) {
			patch(s, id, { queued: false });
			finish(s, id, null);
			return;
		}
		const at = rebaseIn(s.steps, e.el);
		const body: ArtifactElementEdit = {
			path: at.path,
			offset: at.offset,
			tag: at.tag,
			...sendable(e.change),
			baseVersion: at.version,
		};
		patch(s, id, { queued: false, sending: body });
		let error: unknown = null;
		try {
			const r = await editArtifactElement(s.artifactId, body);
			if (r.kind === "saved") {
				confirm(s, { id, body }, r);
				finish(s, id, null);
				return;
			}
		} catch (err) {
			error = err;
		}
		// 服务端明确拒绝的不用查；其余可能已经写进去、只是应答丢了
		if (!isRejected(error)) {
			s.store.setState((st) => ({ lost: [...st.lost, { id, body }] }));
			const landed = await checkLost(s);
			if (landed.includes(body)) {
				finish(s, id, null);
				return;
			}
			// 挡住它的是自己先前写进去、没收到应答的那次：换算到新版本再发
			if (error === null && landed.length > 0) {
				patch(s, id, { sending: null, queued: true });
				continue;
			}
		}
		s.store.setState({ saved: null });
		finish(s, id, { error });
		return;
	}
}

/** 重试一条没存上的改动，连同之后写的一起。 */
export function retryEdit(artifactId: string, id: number): void {
	const s = sessionOf(artifactId);
	commit(s, id);
	enqueue(s, id);
	if (byId(s, id)?.early?.failed) void loadEarly(s, id);
}

/** 放弃一条没存上的改动；之后又打的字不在其中，照样保存。 */
export function discardEdit(artifactId: string, id: number): void {
	const s = sessionOf(artifactId);
	const e = byId(s, id);
	// 还在等原文的文字不算没存上
	const early = e?.early?.failed ? null : (e?.early ?? null);
	if (!e?.typed && !early) {
		remove(s, id);
		return;
	}
	patch(s, id, { change: {}, failed: null, early });
	commit(s, id);
}

/** 把一条没存上的改动改为写到 `el`。 */
export function moveEdit(artifactId: string, id: number, el: ElementRef): void {
	const s = sessionOf(artifactId);
	const e = byId(s, id);
	if (!e) return;
	remove(s, id);
	writeElement(artifactId, el, contentOf(e));
	leaveElement(artifactId, el);
}

/** 这个元素有没有还没落成版本的输入。 */
export function isEditing(artifactId: string, el: ElementRef): boolean {
	const s = sessionOf(artifactId);
	return (
		editsOf(s).some((e) => e.typed || (e.early && !e.early.failed)) ||
		editAt(s, el) !== undefined
	);
}

/** 面板登记自己正列着没存上的改动；返回注销函数。 */
export function watchElementEdits(artifactId: string): () => void {
	const s = sessionOf(artifactId);
	s.panels++;
	return () => {
		s.panels--;
	};
}

/**
 * 页面重载到 `version` 后，原来选中的元素在哪个偏移。自己的保存按步骤换算；别人的版本按内容核对（{@link relocate}）。
 * `null` = 定不了位；`undefined` = 保持现状（这个元素还有没保存的输入，或读不到文件）。
 */
export async function locateElement(
	artifactId: string,
	el: ElementRef,
	version: number,
): Promise<number | null | undefined> {
	const s = sessionOf(artifactId);
	let at = rebaseIn(s.steps, el, version);
	if (at.version !== version) {
		// 新版本的消息可能比保存请求的应答先到
		await s.queue;
		at = rebaseIn(s.steps, el, version);
	}
	if (at.version === version) return at.offset;
	if (isEditing(artifactId, el)) return undefined;
	try {
		const [before, after] = await Promise.all([
			fetchArtifactFileBytes(artifactId, at.version, el.path),
			fetchArtifactFileBytes(artifactId, version, el.path),
		]);
		return relocate(before, after, at);
	} catch {
		return undefined;
	}
}

export function useElementEdits(artifactId: string): ElementEditsState {
	return useStore(sessionOf(artifactId).store);
}

export function useHasUnsavedEdits(artifactId: string): boolean {
	return useStore(sessionOf(artifactId).store, (s) =>
		s.edits.some((e) => failureOf(e) !== null),
	);
}

export function resetElementEditsForTest(): void {
	for (const s of sessions.values())
		for (const id of s.timers.values()) clearTimeout(id);
	sessions.clear();
}

/**
 * 别人改过文件之后，旧内容里 `offset` 处的 `tag` 在新内容里的偏移。只认整个都在改动范围之外的元素：在共同的结尾里（整体平移），
 * 或连结束标签都在共同的开头里（不动；含子元素的没有结束位置可比，不认）。其余情况，或内容重复到两种都说得通时，回 `null`。
 */
export function relocate(
	before: Uint8Array,
	after: Uint8Array,
	{ offset, tag }: { offset: number; tag: string },
): number | null {
	const max = Math.min(before.length, after.length);
	let head = 0;
	while (head < max && before[head] === after[head]) head++;
	let tail = 0;
	while (
		tail < max &&
		before[before.length - 1 - tail] === after[after.length - 1 - tail]
	)
		tail++;
	const shift = after.length - before.length;
	const inHead = (textElementAt(before, offset, tag)?.end ?? max) < head;
	const inTail = offset >= before.length - tail;
	if (inHead && inTail) return shift === 0 ? offset : null;
	if (inHead) return offset;
	return inTail ? offset + shift : null;
}
