/**
 * 对话旁边打开线程：点对话里的线程卡、线程链接，那条线程在右边打开，左边对话留在原位。
 *
 * 在对话容器上统一接住点击，不逐个改链接：线程卡、实况卡、正文里的引用都是普通链接，读屏、右键、新标签页打开照旧。
 * 状态是 `uiStore.beside`，盖在右侧栏上面，不动右侧栏自己的开合；三种对话页都用 `WorkerLayer` 画它。
 */
import { type MouseEvent, useCallback, useEffect, useRef } from "react";
import { indexStore } from "../../state/stores";
import { uiStore, useUi } from "../../state/ui";

/** 工作线程页的地址（见 `workThreadPath`）。 */
const THREAD_PATH = /^(?:\/assistant\/b\/[^/]+)?\/t\/([^/]+)$/;

/** 这次点击要打开哪条线程；带修饰键、指到某条消息、不是工作线程的照常跳转。 */
function clickedThread(e: MouseEvent<HTMLElement>): string | null {
	if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)
		return null;
	const { target } = e;
	// 从对话里打开的弹窗挂在别处，事件经 React 树也会到这里
	if (!(target instanceof Element) || !e.currentTarget.contains(target))
		return null;
	const a = target.closest("a");
	if (!a || a.target === "_blank" || a.origin !== window.location.origin)
		return null;
	if (a.search || a.hash) return null;
	const id = THREAD_PATH.exec(a.pathname)?.[1];
	if (!id) return null;
	const kind = indexStore.getState().threads[id]?.kind ?? "work";
	return kind === "work" ? id : null;
}

/** 给对话容器的 `onClickCapture`；`on` 为假（右边没有地方）时不接。 */
export function useBesideClick(
	host: string,
	on: boolean,
): ((e: MouseEvent<HTMLElement>) => void) | undefined {
	const from = useRef<HTMLElement | null>(null);
	const open = useBeside(host) !== null;
	// 关掉后焦点回到点开它的链接；手机上那一层连同整页一起卸载，没有别处来还
	useEffect(() => {
		if (open) return;
		const el = from.current;
		from.current = null;
		const at = document.activeElement;
		if (at === document.body || at?.closest("[inert],[hidden]"))
			el?.focus({ preventScroll: true });
	}, [open]);
	const onClick = useCallback(
		(e: MouseEvent<HTMLElement>) => {
			const id = clickedThread(e);
			if (id === null || id === host) return;
			// 先于链接自己的处理：路由的 Link 见到已取消就不跳
			e.preventDefault();
			from.current = (e.target as Element).closest("a");
			uiStore.getState().openBeside(host, id);
		},
		[host],
	);
	return on ? onClick : undefined;
}

/** 这段对话旁边打开着的线程；没有时为 null。 */
export function useBeside(host: string): string | null {
	return useUi((s) => (s.beside?.host === host ? s.beside.id : null));
}
