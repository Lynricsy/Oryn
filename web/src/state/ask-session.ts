/**
 * 提问的草稿只属于写它的那次登录：退出、会话在别处失效、换了会话（另一个标签页重新登录、换账号）时清掉，不留给下一个会话。
 */
import { UNAUTHORIZED_EVENT } from "../api/client";
import { clearAskDrafts } from "./ask-drafts";
import { clearAskSends } from "./ask-send";
import { connectionStore } from "./stores";

const KEY = "oryn.askSession";

export function clearAskState(): void {
	clearAskDrafts();
	clearAskSends();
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
}

/** 应用启动时装一次。 */
export function installAskSessionGuard(): void {
	window.addEventListener(UNAUTHORIZED_EVENT, clearAskState);
	connectionStore.subscribe((s) => {
		if (s.status === "unauthorized") clearAskState();
	});
}
