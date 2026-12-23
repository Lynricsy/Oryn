/**
 * 元素直接编辑的保存队列，按 artifact 一份，放在组件外：换元素、关面板、离开页面之后保存照样完成，失败的改动也还在。
 *
 * 元素用「哪个版本的哪个文件里、哪个字节偏移的什么标签」表示（{@link ElementRef}），在选中那一刻就定下来。自己每保存一次，
 * 文件里排在后面的元素都会整体移动 `delta` 字节，所以真正发请求前才按保存过的步骤把偏移换算到最新一步（{@link rebase}），
 * `baseVersion` 取换算到的那个版本。换算不过去（中间有别人的版本）时仍用旧版本发出：文件被改过服务端会回 409，不会写到别的元素上。
 *
 * 失败与冲突的改动进 `unsaved`，不丢：继续改同一个元素时并进下一次保存（后写的已在排队时直接并进它），也可以重试、
 * 填到另一个元素或放弃。所以 `unsaved` 里不会有比已存上的内容更旧的改动，重试不会盖掉后写的字。
 *
 * 新版本的页面可能比保存请求的应答先到：这时认不出新页面里的元素是不是在途改动的那个（{@link awaitsReply}），
 * 编辑表单等应答到了再显示，免得接着旧内容改、盖掉还在排队的字。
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
import {
	type EditableStyle,
	textElementAt,
} from "../../lib/artifacts/editable";
import { holdsOnUnload } from "../../lib/leave-page";
import { landedEdit } from "./edit-landed";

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

export interface UnsavedEdit {
	id: number;
	el: ElementRef;
	change: ElementChange;
	/** 保存失败的错误；`null` = 冲突（文件在别处改过，已定不了位）。 */
	error: unknown;
}

/** 保存结果，交给界面提示。 */
export type SaveOutcome =
	| { kind: "saved"; version: number }
	| { kind: "conflict" }
	| { kind: "failed"; error: unknown };

export interface ElementEditsState {
	/** 还没有结果的保存个数。 */
	saving: number;
	/** 最近一次保存成功的版本；有新的保存开始或失败时清空。 */
	saved: number | null;
	unsaved: readonly UnsavedEdit[];
	/** 编辑表单里有还没交给 {@link saveElement} 的输入。 */
	typing: boolean;
}

/** 一次成功的保存：`base` 到 `version` 之间 `path` 没有别的改动（服务端按文件检查过冲突）。 */
interface Step {
	path: string;
	base: number;
	version: number;
	offset: number;
	delta: number;
}

interface Job {
	el: ElementRef;
	change: ElementChange;
}

interface Session {
	store: StoreApi<ElementEditsState>;
	steps: Step[];
	jobs: Set<Job>;
	queue: Promise<void>;
}

const IDLE: ElementEditsState = {
	saving: 0,
	saved: null,
	unsaved: [],
	typing: false,
};
const sessions = new Map<string, Session>();
let seq = 0;

// 还没停手、在途与没存上的改动都只在内存里
holdsOnUnload(() =>
	[...sessions.values()].some(({ store }) => {
		const { typing, saving, unsaved } = store.getState();
		return typing || saving > 0 || unsaved.length > 0;
	}),
);

function sessionOf(artifactId: string): Session {
	let s = sessions.get(artifactId);
	if (!s) {
		s = {
			store: createStore<ElementEditsState>(() => IDLE),
			steps: [],
			jobs: new Set(),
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
export function mergeChange(a: ElementChange, b: ElementChange): ElementChange {
	const style = { ...a.style, ...b.style };
	const text = b.text ?? a.text;
	return {
		...(Object.keys(style).length > 0 ? { style } : {}),
		...(text !== undefined ? { text } : {}),
	};
}

/** 对这个元素还没落成版本的改动（失败的、排队的、在途的），后改的优先；没有时为 `null`。 */
export function unsavedChange(
	artifactId: string,
	el: ElementRef,
): ElementChange | null {
	const s = sessionOf(artifactId);
	let out: ElementChange | null = null;
	for (const x of [...s.store.getState().unsaved, ...s.jobs])
		if (sameIn(s.steps, x.el, el)) out = mergeChange(out ?? {}, x.change);
	return out;
}

/**
 * 选中的元素来自比已知步骤更新的版本，而它可能就是还没存完的某次改动的元素：等在途那次保存的应答到了才认得出。
 * 保存一个一个发，新版本里只可能多了在途那一次：它与它前面的元素起点不动，后面的仍在后面，据此排除不可能的。
 * 新版本若是别人写的，这些改动都会冲突，判成哪个都不会写错。
 */
export function awaitsReply(artifactId: string, el: ElementRef): boolean {
	const s = sessionOf(artifactId);
	const now = rebaseIn(s.steps, el);
	let sent: ElementRef | undefined;
	for (const job of s.jobs) {
		if (job.el.path !== el.path) continue;
		const at = rebaseIn(s.steps, job.el);
		sent ??= at;
		if (at.version >= now.version || at.tag !== el.tag) continue;
		if (
			at.offset > sent.offset
				? now.offset > sent.offset
				: now.offset === at.offset
		)
			return true;
	}
	return false;
}

const isRejected = (error: unknown) =>
	error instanceof ApiError && error.status >= 400 && error.status < 500;

/** 保存一次改动（排队，按发起时的元素）。同一元素之前没存上的改动一并带上。 */
export function saveElement(
	artifactId: string,
	el: ElementRef,
	change: ElementChange,
	onDone: (outcome: SaveOutcome) => void,
): void {
	const s = sessionOf(artifactId);
	const job: Job = { el, change };
	s.jobs.add(job);
	s.store.setState((st) => {
		const earlier = st.unsaved.filter((x) => sameIn(s.steps, x.el, el));
		for (const x of earlier.toReversed())
			job.change = mergeChange(x.change, job.change);
		return {
			saving: st.saving + 1,
			saved: null,
			unsaved: earlier.length
				? st.unsaved.filter((x) => !earlier.includes(x))
				: st.unsaved,
		};
	});
	s.queue = s.queue.then(async () => {
		const at = rebaseIn(s.steps, el);
		const body: ArtifactElementEdit = {
			path: at.path,
			offset: at.offset,
			tag: at.tag,
			...job.change,
			baseVersion: at.version,
		};
		let outcome: SaveOutcome;
		let saved: { version: number; delta: number } | null = null;
		try {
			const r = await editArtifactElement(artifactId, body);
			outcome = { kind: "conflict" };
			if (r.kind === "saved") saved = r;
		} catch (error) {
			outcome = { kind: "failed", error };
		}
		// 服务端明确拒绝的不用查；其余可能已经写进去、只是应答丢了
		if (!saved && !(outcome.kind === "failed" && isRejected(outcome.error)))
			saved = await landedEdit(artifactId, body);
		if (saved) {
			s.steps.push({
				path: at.path,
				base: at.version,
				version: saved.version,
				offset: at.offset,
				delta: saved.delta,
			});
			outcome = { kind: "saved", version: saved.version };
		}
		s.jobs.delete(job);
		if (outcome.kind !== "saved") {
			// 同一元素后写的还在排队：并进去由它存，单独留一条会在重试时盖掉后写的
			const later = [...s.jobs].find((x) => sameIn(s.steps, x.el, el));
			if (later) {
				later.change = mergeChange(job.change, later.change);
				s.store.setState((st) => ({ saving: st.saving - 1 }));
				return;
			}
		}
		s.store.setState((st) => ({
			saving: st.saving - 1,
			saved: outcome.kind === "saved" ? outcome.version : null,
			unsaved:
				outcome.kind === "saved"
					? st.unsaved
					: [
							...st.unsaved,
							{
								id: ++seq,
								el,
								change: job.change,
								error: outcome.kind === "failed" ? outcome.error : null,
							},
						],
		}));
		onDone(outcome);
	});
}

/** 存不了的文字（超长）也留下来：与同一元素之前留下的合成一条，回到这个元素时接着改。 */
export function keepText(
	artifactId: string,
	el: ElementRef,
	text: string,
	error: Error,
): void {
	// 刚随样式一起交出去的那次保存已经带着它，失败时自会留下
	if (unsavedChange(artifactId, el)?.text === text) return;
	const s = sessionOf(artifactId);
	s.store.setState((st) => {
		const earlier = st.unsaved.filter((x) => sameIn(s.steps, x.el, el));
		const change = [...earlier.map((x) => x.change), { text }].reduce(
			mergeChange,
		);
		return {
			unsaved: [
				...st.unsaved.filter((x) => !earlier.includes(x)),
				{ id: ++seq, el, change, error },
			],
		};
	});
}

/** 从没保存的改动里拿走一条（放弃，或马上用它重新保存）。 */
export function dropUnsaved(artifactId: string, id: number): void {
	sessionOf(artifactId).store.setState((st) => ({
		unsaved: st.unsaved.filter((x) => x.id !== id),
	}));
}

/** 这一条还在不在没存上的改动里。 */
export function isUnsaved(artifactId: string, id: number): boolean {
	return sessionOf(artifactId)
		.store.getState()
		.unsaved.some((x) => x.id === id);
}

/** 编辑表单里有没有还没交给 {@link saveElement} 的输入。 */
export function setTyping(artifactId: string, typing: boolean): void {
	const { store } = sessionOf(artifactId);
	if (store.getState().typing !== typing) store.setState({ typing });
}

/** 这个元素有没有还没落成版本的输入。 */
export function isEditing(artifactId: string, el: ElementRef): boolean {
	return (
		sessionOf(artifactId).store.getState().typing ||
		unsavedChange(artifactId, el) !== null
	);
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
	return useStore(sessionOf(artifactId).store, (s) => s.unsaved.length > 0);
}

export function resetElementEditsForTest(): void {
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
