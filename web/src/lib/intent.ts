/** 显式打开与普通浏览分开：同页重开仍产生新 key，返回/前进不重放通知。 */
import { useCallback } from "react";
import { useLocation, useNavigate, useNavigationType } from "react-router";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { preloadRouteForPath } from "../routes/preload";
import { uiStore } from "../state/ui";

/** 异步操作开始时记下代次，完成时若已有更新的意图，只提交数据，不抢回页面。 */
let generation = 0;
let pending: { from: string; url: string } | undefined;
let prepare: ((pathname: string) => void) | undefined;

/** 下沉侧栏压了临时历史项。同页点击只发定位信号，让侧栏照常退掉标记，不能把标记 replace 成第二个同页。 */
const reopen = createStore<{ key: string; intent: string } | null>(() => null);

export const SIDEBAR_MARK = "orynSidebar";

/** 只有已鉴权的壳接入数据预热；在意图提交前发起，以免和页面的正式订阅重复。 */
export function onIntentStart(cb: (pathname: string) => void): () => void {
	prepare = cb;
	return () => {
		if (prepare === cb) prepare = undefined;
	};
}

export function commitIntent(key: string): void {
	if (reopen.getState()?.key !== key) reopen.setState(null, true);
	pending = undefined;
}

/** 路由走 transition，401 可能在点击与提交之间到达。 */
export function intentDestination(key: string, fallback: string): string {
	return pending?.from === key ? pending.url : fallback;
}

export function intentGeneration(): number {
	return generation;
}

export function useIntentKey(): string | undefined {
	const location = useLocation();
	const action = useNavigationType();
	const repeat = useStore(reopen, (s) =>
		s?.key === location.key ? s.intent : undefined,
	);
	if (repeat) return repeat;
	return action !== "POP" && location.state?.orynIntent === true
		? location.key
		: undefined;
}

/** 打开对话里某条消息的导航状态：要切到聊天，但不像重新打开那样回到底部（定位由 `revealWhenReady` 做）。 */
export const REVEAL_STATE = { orynReveal: true };

/** 要露出聊天的那次导航：显式打开，或定位到其中一条消息。 */
export function useChatKey(): string | undefined {
	const intent = useIntentKey();
	const { key, state } = useLocation();
	return intent ?? (state?.orynReveal === true ? key : undefined);
}

export function useIntentNavigation(): (
	url: string,
	replace?: boolean,
) => void {
	const navigate = useNavigate();
	const { pathname, search, hash, key } = useLocation();
	const here = pathname + search + hash;
	return useCallback(
		(url, replace = false) => {
			if (!url.startsWith("/") || /^\/[\\/]/.test(url)) return;
			generation++;
			pending = { from: key, url };
			const path = url.split(/[?#]/, 1)[0] ?? "/";
			preloadRouteForPath(path);
			prepare?.(path);
			const ui = uiStore.getState();
			if (
				ui.sidebarOpen &&
				url === here &&
				window.history.state?.[SIDEBAR_MARK]
			) {
				pending = undefined;
				reopen.setState({ key, intent: `reopen-${generation}` });
			} else {
				// 跨页先盖住标记再关闭，否则异步 back 会把目标页弹掉。
				navigate(url, {
					replace: replace || url === here,
					state: { orynIntent: true },
				});
			}
			if (ui.sidebarOpen) ui.setSidebar(false);
		},
		[here, key, navigate],
	);
}
