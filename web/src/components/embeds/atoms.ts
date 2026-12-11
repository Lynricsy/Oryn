/**
 * `$$IMG<n>$$` 等回指令牌的对号（M51）：按本线程转录里该条助手消息之前的用户消息 `richText` 找到被指的原子，
 * 语义同 Core `buildWireReferenceResolver`（`atoms/wire-reference.ts`）：
 * - `image` / `video` 原子：`IMG` / `VID`，编号取 `ref ?? n`，图片取该消息 `content` 里第 `n` 张图片块，原路径取 `link`；
 * - 包成块的 `paste`（`wrapped`）：`ATT`，编号取 `ref ?? n`，并递归进它的内容；
 * - `model` 原子：`MDL`，编号取 `agent`（`m<n>`）的数字，同号先到先得；
 * - 没有对应原子的图片块：`IMG`，编号是它在该消息里的序号（已有同号时不覆盖）；
 * - 另外（Core 的解析器不含，Web 补上）：带编号 `n` 的 `secret` 原子记作 `SEC`，只留 id 与编号，从不含值。
 * 后来的消息覆盖同号的旧原子（Core 的编号在会话里递增，正常不会重号）。
 *
 * 转录可能分页（只加载了最近一段），更早的用户消息不在时令牌找不到，原样显示文字。
 * 结果按 `entries` 数组缓存：同一份转录的每条助手消息共用一次扫描。
 */
import type { Entry } from "../../api/client";
import type { AtomKind } from "../../lib/embed-target";

export interface AtomEntry {
	kind: AtomKind;
	n: number;
	/** richText 里的原子（只读需要的字段） */
	atom: Readonly<Record<string, unknown>>;
	/** IMG：用户消息里的图片块 */
	image?: { data: string; mimeType: string };
	/** IMG / VID：附件在 orb 上的原路径（Core 的 `link`） */
	link?: string;
}

export type AtomTable = ReadonlyMap<string, AtomEntry>;

export const EMPTY_ATOMS: AtomTable = new Map();

type Rec = Record<string, unknown>;

const isRec = (v: unknown): v is Rec =>
	typeof v === "object" && v !== null && !Array.isArray(v);
const str = (v: unknown): string | undefined =>
	typeof v === "string" && v ? v : undefined;
const pos = (v: unknown): number | undefined =>
	typeof v === "number" && Number.isSafeInteger(v) && v > 0 ? v : undefined;

/** Core `Mt`：richText 可以是字符串、片段数组或单个片段。 */
function parts(v: unknown): unknown[] {
	if (Array.isArray(v)) return v;
	return v === undefined || v === null ? [] : [v];
}

function imageBlocks(content: unknown): { data: string; mimeType: string }[] {
	if (!Array.isArray(content)) return [];
	const out: { data: string; mimeType: string }[] = [];
	for (const b of content)
		if (
			isRec(b) &&
			b.type === "image" &&
			typeof b.data === "string" &&
			typeof b.mimeType === "string"
		)
			out.push({ data: b.data, mimeType: b.mimeType });
	return out;
}

/** 一条用户消息里的原子（同一消息内的先后规则已处理好）。 */
export function userMessageAtoms(message: Rec): AtomEntry[] {
	const table = new Map<string, AtomEntry>();
	const images = imageBlocks(message.content);
	const set = (e: AtomEntry) => table.set(`${e.kind}${e.n}`, e);
	const walk = (rich: unknown) => {
		for (const p of parts(rich)) {
			if (!isRec(p)) continue;
			switch (p.type) {
				case "image":
				case "video": {
					const idx = pos(p.n);
					const n = pos(p.ref) ?? idx;
					if (!n) break;
					const image = p.type === "image" && idx ? images[idx - 1] : undefined;
					set({
						kind: p.type === "video" ? "VID" : "IMG",
						n,
						atom: p,
						...(image ? { image } : {}),
						...(str(p.link) ? { link: str(p.link) } : {}),
					});
					break;
				}
				case "paste": {
					const n = pos(p.ref) ?? pos(p.n);
					if (p.wrapped === true && n) set({ kind: "ATT", n, atom: p });
					walk(p.content);
					break;
				}
				case "model": {
					const m = /^m([1-9][0-9]*)$/.exec(str(p.agent) ?? "");
					const n = m ? pos(Number(m[1])) : undefined;
					if (n && !table.has(`MDL${n}`)) set({ kind: "MDL", n, atom: p });
					break;
				}
				case "secret": {
					const n = pos(p.n);
					if (n)
						set({
							kind: "SEC",
							n,
							// 只留显示需要的字段：值从不在 richText 里，这里也不复制未知字段
							atom: {
								type: "secret",
								id: str(p.id) ?? "",
								n,
								ephemeral: p.ephemeral === true,
							},
						});
					break;
				}
			}
		}
	};
	walk(message.richText);
	images.forEach((image, i) => {
		const n = i + 1;
		if (!table.has(`IMG${n}`))
			set({ kind: "IMG", n, atom: { type: "image", n }, image });
	});
	return [...table.values()];
}

interface EntryIndex {
	/** entryId → 下标 */
	at: Map<string, number>;
	/** 用户消息（下标升序）与其原子 */
	users: { at: number; atoms: AtomEntry[] }[];
	/** Core 会话条目（`type: "session"`）的工作目录（下标升序） */
	cwds: { at: number; cwd: string }[];
}

const indexCache = new WeakMap<readonly Entry[], EntryIndex>();

function entryIndex(entries: readonly Entry[]): EntryIndex {
	const cached = indexCache.get(entries);
	if (cached) return cached;
	const idx: EntryIndex = { at: new Map(), users: [], cwds: [] };
	entries.forEach((e, i) => {
		idx.at.set(e.entryId, i);
		const p = e.payload as unknown;
		if (!isRec(p)) return;
		if (p.type === "session" && str(p.cwd)?.startsWith("/"))
			idx.cwds.push({ at: i, cwd: p.cwd as string });
		if (p.type !== "message" || !isRec(p.message)) return;
		if (p.message.role !== "user") return;
		const atoms = userMessageAtoms(p.message);
		if (atoms.length > 0) idx.users.push({ at: i, atoms });
	});
	indexCache.set(entries, idx);
	return idx;
}

/** 该条目之前的用户消息里的原子，键是 `IMG1` 这样的令牌名。 */
export function atomsBefore(
	entries: readonly Entry[],
	entryId: string | undefined,
): AtomTable {
	const idx = entryIndex(entries);
	// 不在转录里（未加载、子 agent 转录）时按整个转录之后算
	const at =
		(entryId !== undefined ? idx.at.get(entryId) : undefined) ?? entries.length;
	const table = new Map<string, AtomEntry>();
	for (const u of idx.users) {
		if (u.at >= at) break;
		for (const a of u.atoms) table.set(`${a.kind}${a.n}`, a);
	}
	return table.size > 0 ? table : EMPTY_ATOMS;
}

/** 该条目所在 Core 会话的工作目录（它之前最近的一个 session 条目）；没有时 undefined。 */
export function sessionCwdBefore(
	entries: readonly Entry[],
	entryId: string | undefined,
): string | undefined {
	const idx = entryIndex(entries);
	const at =
		(entryId !== undefined ? idx.at.get(entryId) : undefined) ?? entries.length;
	let cwd: string | undefined;
	for (const c of idx.cwds) {
		if (c.at > at) break;
		cwd = c.cwd;
	}
	return cwd;
}

/** 该条目的快照（`Entry.embeds`）；没有时为空。 */
export function entryEmbedsOf(
	entries: readonly Entry[],
	entryId: string | undefined,
): NonNullable<Entry["embeds"]> {
	if (entryId === undefined) return NO_EMBEDS;
	const i = entryIndex(entries).at.get(entryId);
	return (i !== undefined ? entries[i]?.embeds : undefined) ?? NO_EMBEDS;
}

const NO_EMBEDS: NonNullable<Entry["embeds"]> = [];
