/**
 * 还没送到服务端的输入框草稿，在本机的底稿。
 *
 * 每次改动都同步写进 localStorage，服务端确认收下才删：刷新、崩溃、断网、关掉标签页都不丢。什么时候写、什么时候删、重开后怎么放回，
 * 由 `composer-sync.ts` 决定；这里只管存取：
 * - 按页面分开存（键里带 `PAGE`），两个标签页同时写同一个线程时互不覆盖。页面活着时一直握着一把 Web Lock，别的页面拿到它才说明那个页面
 *   已经不在，底稿可以接手。
 * - 只属于写它的那次登录：退出、会话失效、换了会话就全部删掉，也不再写；过期的不要。
 * - 内容里认出密钥时不写。写不下、存储不可用时返回 false，由调用方在离开前询问。
 */
import { decodeSyncState } from "../lib/composer-sync-state";
import {
	detectEmbeddedTokens,
	detectPastedSecrets,
} from "../lib/secret-detect";

export interface JournalContent {
	text: string;
	state: string;
}

export interface JournalEntry extends JournalContent {
	/** 内容基于的服务端版本；null = 写的时候还没取到过 */
	rev: number | null;
	/** 已经发出、不知道存上没有的内容（摘要） */
	tried?: readonly string[];
	/** 同一份内容上一次被拒后存成的冲突副本 */
	conflict?: string;
	/** 正在随消息发出、还没有结果的，按发出先后（断线时可以攒下几条） */
	sending?: readonly JournalSend[];
}

/** `rev` 是认领的版本；`again`：同一版已经认领过一次，服务端的发送记录说明不了这次送到没有 */
export type JournalSend = JournalContent & { rev: number; again?: boolean };

interface Stored extends JournalEntry {
	session: string;
	at: number;
}

export interface OrphanEntry {
	key: string;
	entry: JournalEntry;
}

const PREFIX = "oryn.composerJournal:";
const LOCK = "oryn.page:";
const MAX_AGE_MS = 30 * 86_400_000;
/** 全部底稿合计的上限（字符）：浏览器给每个站点约 5M 字符，还有别的内容要存 */
const MAX_TOTAL = 2_000_000;

let page = newPage();
let session: string | null = null;
/** 已经不在的页面 */
const gone = new Set<string>();
const watched = new Set<string>();
/** 本页写下的内容，与上次相同就不再写 */
const written = new Map<string, string>();

function newPage(): string {
	return `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 10)}`;
}

const pageOf = (key: string) =>
	key.slice(PREFIX.length, key.indexOf(":", PREFIX.length));

function keys(): string[] {
	try {
		return Object.keys(localStorage).filter((k) => k.startsWith(PREFIX));
	} catch {
		return [];
	}
}

/** 删掉一份底稿（别的页面留下的，接手完了调用）。 */
export function removeEntry(key: string): void {
	try {
		localStorage.removeItem(key);
	} catch {
		// 存储不可用：本来也没写进去
	}
}

function read(key: string): Stored | null {
	try {
		const v = JSON.parse(localStorage.getItem(key) ?? "null") as Stored | null;
		if (typeof v?.text === "string" && typeof v.state === "string")
			// 0.4.0 的页面留下的是单独一份，不是数组
			return { ...v, sending: [v.sending ?? []].flat() };
	} catch {
		// 坏数据当作没有
	}
	return null;
}

/** 本页眼下的会话；null = 没有登录。换了会话，别的会话留下的底稿全部删掉。 */
export function setJournalSession(tag: string | null): void {
	if (tag === session) return;
	session = tag;
	written.clear();
	for (const key of keys())
		if (tag === null || read(key)?.session !== tag) removeEntry(key);
}

/** 正文或折叠的粘贴原文里认出了密钥。保存成密钥的占位只有 id，不算。 */
const holdsSecret = ({ text, state }: JournalContent) =>
	// 自己打的字里用空格隔开的也要认；折叠的大段粘贴（日志、代码）里编号很多，只认有把握的
	detectEmbeddedTokens(text).length > 0 ||
	[
		text,
		...decodeSyncState(state).tokens.map((t) =>
			t.kind === "paste" ? t.text : "",
		),
	].some((s) => detectPastedSecrets(s).length > 0);

/** 写下（null 为删掉）本页这份草稿的底稿。返回 false：没有存住。 */
export function writeJournal(
	scope: string,
	entry: JournalEntry | null,
): boolean {
	const key = `${PREFIX}${page}:${scope}`;
	if (entry === null) {
		if (written.delete(scope)) removeEntry(key);
		return true;
	}
	const body = JSON.stringify(entry);
	if (written.get(scope) === body) return true;
	// 旧的那份不能留：里面可能有之后删掉的附件
	const drop = () => {
		if (written.delete(scope)) removeEntry(key);
		return false;
	};
	if (
		session === null ||
		holdsSecret(entry) ||
		entry.sending?.some(holdsSecret)
	)
		return drop();
	const stored: Stored = { ...entry, session, at: Date.now() };
	const json = JSON.stringify(stored);
	try {
		let total = json.length;
		for (const k of keys())
			if (k !== key) total += localStorage.getItem(k)?.length ?? 0;
		if (total > MAX_TOTAL) return drop();
		localStorage.setItem(key, json);
	} catch {
		return drop();
	}
	written.set(scope, body);
	return true;
}

/** 已经不在的页面给这份草稿留下的底稿，旧的在前。 */
export function orphanEntries(scope: string): OrphanEntry[] {
	return keys()
		.filter(
			(k) => k === `${PREFIX}${pageOf(k)}:${scope}` && gone.has(pageOf(k)),
		)
		.map((key) => ({ key, entry: read(key) }))
		.filter((o): o is { key: string; entry: Stored } => {
			if (
				o.entry &&
				o.entry.session === session &&
				Date.now() - o.entry.at < MAX_AGE_MS
			)
				return true;
			removeEntry(o.key);
			return false;
		})
		.sort((a, b) => a.entry.at - b.entry.at);
}

/**
 * 找出别的页面留下的底稿；写它的页面不在了（或之后关掉时）调用 `onGone`，那时 {@link orphanEntries} 才给出它。
 * 没有 Web Locks（非安全来源）时分不出来，当作都不在：最多多出一份内容相同的保存，服务端认得出。
 */
export function watchOrphans(onGone: () => void): void {
	const locks = globalThis.navigator?.locks;
	const pages = new Set(keys().map(pageOf));
	pages.delete(page);
	for (const p of pages) {
		if (gone.has(p) || watched.has(p)) continue;
		if (!locks) {
			gone.add(p);
			continue;
		}
		watched.add(p);
		void locks
			.request(LOCK + p, () => {
				gone.add(p);
				watched.delete(p);
				onGone();
			})
			.catch(() => watched.delete(p));
	}
	if (!locks) onGone();
}

/** 应用启动时调用一次，要早于第一次写。 */
export function holdPageLock(): void {
	void globalThis.navigator?.locks
		?.request(LOCK + page, () => new Promise<never>(() => {}))
		.catch(() => undefined);
}

/** 仅测试用：换成一个新打开的页面（本机存着的不动）。 */
export function reopenJournalPage(): void {
	page = newPage();
	session = null;
	written.clear();
	watched.clear();
	gone.clear();
}
