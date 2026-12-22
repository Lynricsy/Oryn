/**
 * 输入框草稿跨设备同步的内容编码（纯函数，状态机在 `state/composer-sync.ts`）。
 * 一份草稿 = 正文 + state；state 是占位表与可同步附件的 JSON（键按字典序编码，同样的内容在任何设备上得到同样的字节，
 * 控制面与各设备据此判断两份内容是否相同）。没有占位也没有附件时 state 是空串（与控制面「没有草稿」一致）。
 * 附件只同步已上传的引用（线程附件 / 助手文件库文件，带 `inline` 表示随消息内联）；助手对话里只内联、不上传的图片
 * 标 `local`：别的设备只能显示「在另一台设备上」，发送时不带。`image`（本机压缩好的内联副本）只留在本机内存，不编码。
 */
import type { AssistantFile, Attachment } from "./attachments";
import type { ComposerToken, TokenTable } from "./composer-tokens";
import type { PreparedImage } from "./images";

/** 草稿里一项可同步的附件（附件条目 key 跨设备唯一，占位按它指向附件）。 */
export interface SyncedAttachment {
	key: string;
	name: string;
	size: number;
	attachment?: Attachment;
	libraryFile?: AssistantFile;
	/** 随消息内联（模型直接看到）：接收端按已上传的内容重新压缩内联副本。 */
	inline?: boolean;
	/** 只在来源设备上（没有上传，别的设备发不出去）。 */
	local?: boolean;
	/** 回退带回的旧消息附件（附件条目的批次标记）：属于已发出的消息，任何设备移除时都不能删除上传。 */
	restoredTag?: string;
	/**
	 * 打码没有完成的原图（T28）：每次标注各加一个标记，还有标记就任何设备都不随消息发送。撤销打码只去掉自己加的那个，
	 * 主人明确恢复才全部清掉；没有标记时省略（不写空数组）。
	 */
	withheld?: readonly string[];
	/** 这份打码副本替换掉的原图 key：别的草稿版本把原图带回来时，据此仍标为不可发送。 */
	supersedes?: readonly string[];
	/** 仅本机内存：同一设备重新挂载输入区时直接复用，不编码进 state。 */
	image?: PreparedImage;
}

export interface SyncState {
	tokens: TokenTable;
	attachments: SyncedAttachment[];
}

/** 键按字典序、省略 undefined 的 JSON（同样的值在任何设备上得到同样的字节）。 */
export function stableStringify(value: unknown): string {
	const norm = (v: unknown): unknown => {
		if (Array.isArray(v)) return v.map(norm);
		if (v !== null && typeof v === "object") {
			const out: Record<string, unknown> = {};
			for (const k of Object.keys(v).sort()) {
				const child = (v as Record<string, unknown>)[k];
				if (child !== undefined) out[k] = norm(child);
			}
			return out;
		}
		return v;
	};
	return JSON.stringify(norm(value));
}

/** 编码 state：没有占位也没有附件时为空串。 */
export function encodeSyncState(
	tokens: TokenTable,
	attachments: readonly SyncedAttachment[],
): string {
	if (tokens.length === 0 && attachments.length === 0) return "";
	return stableStringify({
		tokens,
		attachments: attachments.map(({ image: _, ...rest }) => rest),
	});
}

const TOKEN_KINDS: Record<string, true> = {
	paste: true,
	secret: true,
	image: true,
	file: true,
	mention: true,
};

function isToken(v: unknown): v is ComposerToken {
	if (v === null || typeof v !== "object") return false;
	const t = v as { kind?: unknown; display?: unknown };
	return (
		typeof t.kind === "string" &&
		TOKEN_KINDS[t.kind] === true &&
		typeof t.display === "string" &&
		t.display !== ""
	);
}

function isSyncedAttachment(v: unknown): v is SyncedAttachment {
	if (v === null || typeof v !== "object") return false;
	const a = v as { key?: unknown; name?: unknown; size?: unknown };
	return (
		typeof a.key === "string" &&
		a.key !== "" &&
		typeof a.name === "string" &&
		typeof a.size === "number"
	);
}

/** 解码 state；空串、坏数据都当作没有占位与附件（别的设备写的，按不可信数据处理）。 */
export function decodeSyncState(state: string): SyncState {
	if (state === "") return { tokens: [], attachments: [] };
	try {
		const v = JSON.parse(state) as { tokens?: unknown; attachments?: unknown };
		return {
			tokens: Array.isArray(v.tokens) ? v.tokens.filter(isToken) : [],
			attachments: Array.isArray(v.attachments)
				? v.attachments.filter(isSyncedAttachment)
				: [],
		};
	} catch {
		return { tokens: [], attachments: [] };
	}
}

/** 附件 key → 不可发送标记。 */
export type WithheldMarks = ReadonlyMap<string, readonly string[]>;

/** 一批附件里的不可发送标记，连同打码副本替换掉的原图（那些原图不一定在这批里）。 */
export function withheldMarks(
	items: readonly Pick<SyncedAttachment, "key" | "withheld" | "supersedes">[],
): WithheldMarks {
	const out = new Map<string, string[]>();
	const add = (key: string, marks: readonly string[]) =>
		out.set(key, [...(out.get(key) ?? []), ...marks]);
	for (const i of items) {
		if (i.withheld) add(i.key, i.withheld);
		for (const key of i.supersedes ?? []) add(key, [`copy:${i.key}`]);
	}
	return out;
}

/** 把标记并进附件（只加不减，按字典序，各设备得到同样的字节）；没有新标记时原样返回。 */
export function addWithheld<
	T extends { key: string; withheld?: readonly string[] },
>(items: readonly T[], marks: WithheldMarks): readonly T[] {
	let changed = false;
	const out = items.map((i) => {
		const all = new Set([...(i.withheld ?? []), ...(marks.get(i.key) ?? [])]);
		if (all.size === (i.withheld?.length ?? 0)) return i;
		changed = true;
		return { ...i, withheld: [...all].sort() };
	});
	return changed ? out : items;
}

/** 一份草稿内容的比较键（正文 + state）。 */
export function contentKey(text: string, state: string): string {
	return `${text}\u0000${state}`;
}

export const EMPTY_CONTENT_KEY = contentKey("", "");
