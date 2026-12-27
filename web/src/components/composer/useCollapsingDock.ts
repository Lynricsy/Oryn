/**
 * 悬浮输入坞的高度与收起（子 agent 页；线程页见 `useLineDock`）：量出托盘高度给转录底部留白；手机上往上翻历史时收成一条胶囊
 * （`DockPill`），往下翻回来、回到底部或点胶囊时展开。
 */
import {
	type MouseEvent,
	type RefObject,
	useCallback,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useDockCollapse } from "./DockPill";

export interface CollapsingDock {
	dockRef: RefObject<HTMLDivElement | null>;
	trayRef: RefObject<HTMLDivElement | null>;
	bodyRef: RefObject<HTMLDivElement | null>;
	/** 胶囊内容行 */
	pillRef: RefObject<HTMLSpanElement | null>;
	/** 展开时的高度（含软键盘内边距）；收成胶囊时不变 */
	dockH: number;
	/** 胶囊那一档的高度，只给「回到底部」定位用；没收起过为 0 */
	miniH: number;
	mini: boolean;
	setMini: (mini: boolean) => void;
	/** 收起时输入框里有没写完的字 */
	draft: boolean;
	onReadDirection: (dir: "back" | "forward") => void;
	/** 点胶囊展开 */
	onExpand: (e: MouseEvent<HTMLButtonElement>) => void;
}

export function useCollapsingDock({
	resetKey,
	collapsible,
	hold = false,
}: {
	/** 换了就回到展开（线程 id、子 agent id） */
	resetKey: string;
	collapsible: boolean;
	/** 为真时不收起（回退中） */
	hold?: boolean;
}): CollapsingDock {
	// 收成胶囊时不改 dockH（改了会让内容高度跳动、把阅读位置推到底部又触发展开），只另记胶囊那一档的高度
	const dockRef = useRef<HTMLDivElement>(null);
	const trayRef = useRef<HTMLDivElement>(null);
	const bodyRef = useRef<HTMLDivElement>(null);
	const pillRef = useRef<HTMLSpanElement>(null);
	const [dockH, setDockH] = useState(0);
	const [miniH, setMiniH] = useState(0);
	const measureDock = useCallback(() => {
		const el = dockRef.current;
		const tray = trayRef.current;
		if (!el || tray?.hasAttribute("data-morphing")) return;
		if (tray?.dataset.dock === "mini") setMiniH(el.offsetHeight);
		else setDockH(el.offsetHeight);
	}, []);
	useLayoutEffect(() => {
		const el = dockRef.current;
		if (!el) return;
		measureDock();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(measureDock);
		ro.observe(el, { box: "border-box" });
		return () => ro.disconnect();
	}, [measureDock]);

	const [miniWanted, setMini] = useState(false);
	const mini = collapsible && miniWanted && !hold;
	const [draft, setDraft] = useState(false);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换线程或离开手机宽度时回到展开
	useEffect(() => {
		setMini(false);
	}, [resetKey, collapsible]);
	const onReadDirection = useCallback((dir: "back" | "forward") => {
		if (dir === "forward") {
			setMini(false);
			return;
		}
		const dock = dockRef.current;
		setDraft(Boolean(dock?.querySelector("textarea")?.value.trim()));
		// 收起前交出焦点：软键盘随之收起，收进胶囊的输入框不留着焦点
		const focused = document.activeElement;
		if (focused instanceof HTMLElement && dock?.contains(focused))
			focused.blur();
		setMini(true);
	}, []);
	const onExpand = useCallback((e: MouseEvent<HTMLButtonElement>) => {
		setMini(false);
		// 键盘激活（detail 为 0）：焦点交给输入框，不留在要变成 inert 的胶囊上（等托盘内容解除 inert 后）；触屏不弹软键盘
		if (e.detail === 0)
			requestAnimationFrame(() =>
				dockRef.current
					?.querySelector("textarea")
					?.focus({ preventScroll: true }),
			);
	}, []);
	useDockCollapse({
		mini,
		trayRef,
		bodyRef,
		measureRef: pillRef,
		onSettle: measureDock,
	});
	return {
		dockRef,
		trayRef,
		bodyRef,
		pillRef,
		dockH,
		miniH,
		mini,
		setMini,
		draft,
		onReadDirection,
		onExpand,
	};
}
