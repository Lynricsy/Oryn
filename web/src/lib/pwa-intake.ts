/**
 * PWA 的分享目标（M52 计划 4.3）：manifest 的 `share_target` 把分享以 `multipart/form-data` POST 到 `/intake`，
 * Service Worker（`public/sw.js`）接住后把表单存进 Cache Storage 的 `oryn-intake`，再 303 到 `/intake?pwa=<id>`。
 * 页面在这里按 id 取回并随即删掉（同一份只取一次，StrictMode 的二次挂载拿到同一个结果）。
 *
 * 存法（与 sw.js 一致）：`<origin>/__oryn_intake/<id>/meta` 是 JSON `{createdAt, title, text, url, files, dropped}`（`files` 是文件个数，
 * `dropped` 是超出 20 个没存的文件名），`<origin>/__oryn_intake/<id>/<序号>` 是第几个文件，响应头 `x-oryn-name` 是百分号编码的文件名。
 */

export const INTAKE_CACHE = "oryn-intake";
export const INTAKE_PREFIX = "/__oryn_intake/";
const ID = /^[A-Za-z0-9_-]{8,64}$/;

/** 分享表单的内容（文件按表单顺序）。 */
export interface PwaShare {
	title: string;
	text: string;
	url: string;
	files: File[];
	/** 超出个数上限、SW 没存的文件名 */
	dropped: string[];
}

const taking = new Map<string, Promise<PwaShare | null>>();

/** 按 id 取回 SW 存下的分享并删掉；不存在（已取走、被清理、id 不合法、浏览器没有 Cache Storage）为 null。 */
export function takePwaIntake(id: string): Promise<PwaShare | null> {
	let p = taking.get(id);
	if (!p) {
		p = take(id);
		taking.set(id, p);
	}
	return p;
}

async function take(id: string): Promise<PwaShare | null> {
	if (!ID.test(id) || typeof caches === "undefined") return null;
	const cache = await caches.open(INTAKE_CACHE);
	const prefix = `${location.origin}${INTAKE_PREFIX}${id}/`;
	const meta = await cache.match(`${prefix}meta`);
	if (!meta) return null;
	const m = (await meta.json()) as Partial<Record<keyof PwaShare, unknown>>;
	const str = (v: unknown) => (typeof v === "string" ? v : "");
	const count = typeof m.files === "number" ? Math.min(m.files, 20) : 0;
	const files: File[] = [];
	for (let i = 0; i < count; i++) {
		const r = await cache.match(`${prefix}${i}`);
		if (!r) continue;
		const blob = await r.blob();
		let name = "";
		try {
			name = decodeURIComponent(r.headers.get("x-oryn-name") ?? "");
		} catch {
			// 名字解不开就用序号兜底
		}
		files.push(
			new File([blob], name || `file-${i + 1}`, {
				type: blob.type || r.headers.get("content-type") || "",
			}),
		);
	}
	const keys = await cache.keys();
	await Promise.all(
		keys.filter((k) => k.url.startsWith(prefix)).map((k) => cache.delete(k)),
	);
	return {
		title: str(m.title),
		text: str(m.text),
		url: str(m.url),
		files,
		dropped: Array.isArray(m.dropped)
			? m.dropped.filter((n): n is string => typeof n === "string")
			: [],
	};
}

/**
 * 预填的正文：分享的文字在中间；标题（文字里没有它、也不等于网址时）放前面，网址（文字里没有它时）放后面，各占一段。
 * Android 常把网址放在 `text` 里，所以按包含关系去重。都没有时为 null。
 */
export function pwaShareText(s: Pick<PwaShare, "title" | "text" | "url">) {
	const title = s.title.trim();
	const text = s.text.trim();
	const url = s.url.trim();
	const parts: string[] = [];
	if (title && title !== url && !text.includes(title)) parts.push(title);
	if (text) parts.push(text);
	if (url && !text.includes(url)) parts.push(url);
	return parts.join("\n\n") || null;
}
