/**
 * 主人点了刷新，回来还在原处：刷新前把各个滚动区停在哪里记进 sessionStorage，新网页取走用一次。
 * 对话是虚拟列表，高度要量过才准，单独按「顶上是哪一条、离顶边多远」记（`Transcript` 登记），其余按位置记滚动距离。
 */

const KEY = "oryn.reload.place";
/** 刷新用不了这么久；更旧的是没用上的，不要 */
const FRESH_MS = 60_000;
/** 内容陆续加载，等到够高再滚；这么久还没有就算了 */
const WAIT_MS = 6_000;

/** 对话里顶上那一条的序号，和它离视口顶边多远 */
export interface ReadingPlace {
	seq: number;
	top: number;
}

interface Place {
	path: string;
	at: number;
	reading: Record<string, ReadingPlace>;
	boxes: { at: string; top: number }[];
}

const readers = new Map<string, () => ReadingPlace | null>();

/** 登记一条对话停在哪里；跟着最新的时返回 null。 */
export function keepsReading(
	threadId: string,
	read: () => ReadingPlace | null,
): () => void {
	readers.set(threadId, read);
	return () => {
		if (readers.get(threadId) === read) readers.delete(threadId);
	};
}

const here = () => location.pathname + location.search;

/** 从最近的带名字的祖先数下来；新网页换了结构就找不到，当作没记。 */
function locate(el: Element): string | null {
	const steps: string[] = [];
	for (let at: Element | null = el; at; at = at.parentElement) {
		const name = at.getAttribute("data-testid");
		if (name)
			return [`[data-testid="${CSS.escape(name)}"]`, ...steps].join(">");
		const parent: Element | null = at.parentElement;
		if (!parent) return null;
		steps.unshift(`:nth-child(${[...parent.children].indexOf(at) + 1})`);
	}
	return null;
}

export function savePlace(): void {
	const reading: Place["reading"] = {};
	for (const [id, read] of readers) {
		const at = read();
		if (at) reading[id] = at;
	}
	const boxes: Place["boxes"] = [];
	for (const el of document.querySelectorAll("#root *")) {
		if (el.scrollTop <= 0 || el.clientHeight === 0) continue;
		if (el.matches("textarea, [data-testid=transcript]")) continue;
		const at = locate(el);
		if (at) boxes.push({ at, top: el.scrollTop });
	}
	try {
		const place: Place = { path: here(), at: Date.now(), reading, boxes };
		sessionStorage.setItem(KEY, JSON.stringify(place));
	} catch {
		// 存不下就从头看
	}
}

function take(): Place | null {
	try {
		const text = sessionStorage.getItem(KEY);
		sessionStorage.removeItem(KEY);
		const place = JSON.parse(text ?? "null") as Place | null;
		return place && place.path === here() && Date.now() - place.at < FRESH_MS
			? place
			: null;
	} catch {
		return null;
	}
}

const place = typeof sessionStorage === "undefined" ? null : take();

/** 主人一动就不再放：滚、点、打字（手机听写只有 `input`） */
const TOUCHES = ["wheel", "touchstart", "pointerdown", "keydown", "input"];
const waiting = new Set<() => void>();
let left = false;

function giveUp(): void {
	if (!place) return;
	left = true;
	place.reading = {};
	place.boxes = [];
	for (const e of TOUCHES) window.removeEventListener(e, giveUp, true);
	for (const tell of waiting) tell();
}
if (place)
	for (const e of TOUCHES)
		window.addEventListener(e, giveUp, { capture: true, passive: true });

/** 主人已经自己动过，不用放了。 */
export const placeLeft = (): boolean => left;

/** 还没放回去主人就动了：通知一声。返回取消函数。 */
export function onPlaceLeft(tell: () => void): () => void {
	waiting.add(tell);
	return () => waiting.delete(tell);
}

/** 刷新前这条对话停在哪里。外壳刚打开时会重新挂载，放回去了才用 `doneReading` 删。 */
export function readingPlace(threadId: string): ReadingPlace | null {
	if (!place || Date.now() - place.at > FRESH_MS) return null;
	return place.reading[threadId] ?? null;
}

export function doneReading(threadId: string): void {
	if (place) delete place.reading[threadId];
}

/** 把其余滚动区放回去：陆续加载到够高才滚。返回取消函数。 */
export function restoreBoxes(): () => void {
	if (!place?.boxes.length) return () => undefined;
	const from = place;
	const until = Date.now() + WAIT_MS;
	let frame = 0;
	const step = () => {
		from.boxes = from.boxes.filter(({ at, top }) => {
			const el = document.querySelector(at);
			if (!el || el.scrollHeight - el.clientHeight < top) return true;
			el.scrollTop = top;
			return false;
		});
		if (Date.now() > until) from.boxes = [];
		if (from.boxes.length > 0) frame = requestAnimationFrame(step);
	};
	frame = requestAnimationFrame(step);
	return () => cancelAnimationFrame(frame);
}
