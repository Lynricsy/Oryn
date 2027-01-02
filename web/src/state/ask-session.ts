/**
 * 提问的草稿只属于写它的那次登录：退出、会话在别处失效、换了会话（另一个标签页重新登录、换账号）时清掉，不留给下一个会话。
 */

import { UNAUTHORIZED_EVENT } from "../api/client";
import { clearInlineImages } from "../lib/inline-image-cache";
import { clearAskDrafts } from "./ask-drafts";
import { clearAskSends } from "./ask-send";
import { setJournalSession } from "./composer-journal";
import { clearHeldAnswers } from "./held-answers";
import { clearKeptDrafts } from "./kept-drafts";
import { connectionStore } from "./stores";

const KEY = "oryn.askSession";
/** 同一浏览器此刻登录着的会话（所有标签页共用）；没有登录时不存在。改动经 `storage` 事件通知其他标签页。 */
const CURRENT = "oryn.askSession.current";

export function clearAskState(): void {
	clearAskDrafts();
	clearAskSends();
	clearHeldAnswers();
	clearKeptDrafts();
	clearInlineImages();
	setJournalSession(null);
}

function announce(tag: string | null): void {
	try {
		if (tag) globalThis.localStorage?.setItem(CURRENT, tag);
		else globalThis.localStorage?.removeItem(CURRENT);
	} catch {
		// 存储不可用：别的标签页等自己发现会话变了再清
	}
}

/** 退出登录，或会话已在别处失效：清掉本页的，并让其他标签页也清掉。 */
export function endAskSession(): void {
	clearAskState();
	announce(null);
}

/** 取到当前身份时、页面用它之前调用。`tag` 是服务端给的会话标识（不是凭据）；旧服务端没有，不比对。 */
export function bindAskSession(tag: string | undefined): void {
	if (!tag) return;
	try {
		const prev = globalThis.sessionStorage?.getItem(KEY);
		if (prev && prev !== tag) clearAskState();
		globalThis.sessionStorage?.setItem(KEY, tag);
	} catch {
		// 隐私模式：草稿也只在内存里，刷新就没了
	}
	setJournalSession(tag);
	announce(tag);
}

function onStorage(e: StorageEvent): void {
	// key 为 null：整个存储被清空，不说明会话变了
	if (e.key === CURRENT) follow(e.newValue);
}

/** 同一浏览器的另一个标签页登录好了。返回取消函数。 */
export function onSignedInElsewhere(cb: () => void): () => void {
	const listen = (e: StorageEvent) => {
		if (e.key === CURRENT && e.newValue) cb();
	};
	window.addEventListener("storage", listen);
	return () => window.removeEventListener("storage", listen);
}

/** 冻结过、从前进后退缓存回来的标签页可能没收到通知：回到前台时核对一次。 */
function onResume(): void {
	if (document.visibilityState !== "visible" || !boundTag()) return;
	try {
		const tag = globalThis.localStorage?.getItem(CURRENT);
		// 没有值不说明会话变了（存储可能被清空）：真退出了，连接与接口会报未登录
		if (tag) follow(tag);
	} catch {
		// 存储不可用
	}
}

/** 浏览器已换成会话 `tag`（null 为退出）：清掉本页属于上一个会话的，并记下新的，免得重取身份时把此后写的也清掉。 */
function follow(tag: string | null): void {
	if (tag !== null && tag === boundTag()) return;
	clearAskState();
	try {
		if (tag) globalThis.sessionStorage?.setItem(KEY, tag);
		else globalThis.sessionStorage?.removeItem(KEY);
	} catch {
		// 隐私模式
	}
}

function boundTag(): string | null {
	try {
		return globalThis.sessionStorage?.getItem(KEY) ?? null;
	} catch {
		return null;
	}
}

/** 应用启动时装一次。 */
export function installAskSessionGuard(): void {
	window.addEventListener(UNAUTHORIZED_EVENT, endAskSession);
	window.addEventListener("storage", onStorage);
	window.addEventListener("pageshow", onResume);
	document.addEventListener("visibilitychange", onResume);
	connectionStore.subscribe((s) => {
		if (s.status === "unauthorized") endAskSession();
	});
}
