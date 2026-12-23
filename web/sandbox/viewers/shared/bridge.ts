// 查看器 bundle 读帧运行时的评论桥（`window.__orynViewer`，见 sandbox/runtime/viewer.ts）：父页面的评论模式、
// 要画的图钉、要定位的锚点，以及把点选报回父页面。没有运行时（顶层帧、发布页、渲染模式）时全部为空。

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type {
	AnchorPin,
	SelectMode,
	ViewerAnchor,
} from "../../runtime/messages";
import type { ViewerBridge } from "../../runtime/viewer";

export interface ViewerComments {
	/** 父页面的模式；`"comment"` 时查看器响应点选。 */
	mode: SelectMode;
	/** 要画的图钉（未解决的评论串）。 */
	pins: readonly AnchorPin[];
	/** 最近一次要定位到的锚点；每次请求都是新对象，同一锚点再点也会重新定位。 */
	locate: ViewerAnchor | null;
	/** 报一次点选（`anchor` 为空表示整篇）；没有桥时为空。 */
	pick:
		| ((anchor: ViewerAnchor | null, at: { x: number; y: number }) => void)
		| null;
}

const NO_PINS: readonly AnchorPin[] = Object.freeze([]);

function bridgeOf(win: Window): ViewerBridge | null {
	const b = (win as Window & { __orynViewer?: unknown }).__orynViewer;
	return typeof b === "object" &&
		b !== null &&
		typeof (b as ViewerBridge).onMode === "function"
		? (b as ViewerBridge)
		: null;
}

export function useViewerBridge(): ViewerComments {
	const [bridge] = useState(() => bridgeOf(window));
	const [mode, setMode] = useState<SelectMode>(null);
	const [pins, setPins] = useState<readonly AnchorPin[]>(NO_PINS);
	const [locate, setLocate] = useState<ViewerAnchor | null>(null);

	useEffect(() => {
		if (!bridge) return;
		// 注册时桥立即重放最近一次的模式与图钉
		const offs = [
			bridge.onMode(setMode),
			bridge.onPins(setPins),
			bridge.onLocate(setLocate),
		];
		return () => {
			for (const off of offs) off();
		};
	}, [bridge]);

	const pick = useMemo(
		() =>
			bridge
				? (anchor: ViewerAnchor | null, at: { x: number; y: number }) =>
						bridge.pick(anchor, at)
				: null,
		[bridge],
	);

	return useMemo(
		() => ({ mode, pins, locate, pick }),
		[mode, pins, locate, pick],
	);
}

const EDITABLE = "textarea, [contenteditable]";

/** 焦点在正在改的文字上。 */
export function editingFocused(): boolean {
	return document.activeElement?.matches(EDITABLE) ?? false;
}

/**
 * 告诉父页面有没有没保存的修改（草稿只在这一帧里，父页面据此先不换成新版本）。`changed`：草稿与已保存的不同；还没失焦、没并入草稿的
 * 字也算，所以另外听 `input`。
 */
export function useReportUnsaved(changed: boolean): void {
	const [bridge] = useState(() => bridgeOf(window));
	const state = useRef({ typed: false, changed: false, told: false });

	const tell = useCallback(() => {
		const s = state.current;
		const on = s.typed || s.changed;
		if (on === s.told) return;
		s.told = on;
		bridge?.unsaved(on);
	}, [bridge]);

	useEffect(() => {
		state.current.changed = changed;
		tell();
	}, [changed, tell]);

	useEffect(() => {
		let timer: ReturnType<typeof setTimeout> | undefined;
		const onInput = (e: Event) => {
			if (!(e.target instanceof Element) || !e.target.matches(EDITABLE)) return;
			state.current.typed = true;
			tell();
		};
		// 失焦时字并入草稿：等 `changed` 算出来再放下，中间不能有一刻报成「没有」
		const onOut = () => {
			clearTimeout(timer);
			timer = setTimeout(() => {
				if (editingFocused()) return;
				state.current.typed = false;
				tell();
			});
		};
		window.addEventListener("input", onInput, true);
		window.addEventListener("focusout", onOut, true);
		return () => {
			clearTimeout(timer);
			window.removeEventListener("input", onInput, true);
			window.removeEventListener("focusout", onOut, true);
		};
	}, [tell]);
}
