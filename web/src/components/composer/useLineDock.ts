/**
 * 线程页悬浮输入坞的高度与收放：量出托盘高度给转录底部留白；手机上输入框平时只有一行，点进去展开，离开后收回。
 *
 * - `line`：输入框是一行还是展开的。同一个输入框换排版，点一下就能打字；收回时草稿留在里面。
 * - `folded`：往上翻历史时，输入框之上的各节（提问、提示、排队等）收成一行，翻回来再铺开；桌面上只收等着回答的卡片。
 * - 往上翻着的时候高度变矮不改底部留白：留白一短，阅读位置会被推回底部。
 */
import {
	type RefObject,
	useCallback,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { reducedMotion } from "../../lib/motion";

/** 收回一行、折起各节时托盘变矮用多久 */
const SHRINK_MS = 180;
/** 点了坞里的按钮之后这么久内失焦，不算离开（iOS 点按钮时焦点直接没了） */
const TOOL_TAP_MS = 500;
/** 抬手之后最多等这么久的点击 */
const CLICK_MS = 150;

export interface LineDock {
	dockRef: RefObject<HTMLDivElement | null>;
	trayRef: RefObject<HTMLDivElement | null>;
	/** 转录底部留白用的高度（含软键盘内边距） */
	dockH: number;
	/** 量 `dockH` 那一刻状态行在不在 */
	statusOn: boolean;
	/** 状态行出现、撤走的同一次提交里就量，不等 ResizeObserver */
	measure: () => void;
	/** 往上翻时坞的实际高度，只给「回到底部」定位用；没折过为 0 */
	foldedH: number;
	line: boolean;
	folded: boolean;
	/** 铺开各节；`write` 时连输入框一起展开（带回草稿、收到引用） */
	unfold: (write?: boolean) => void;
	onReadDirection: (dir: "back" | "forward") => void;
}

/** 坞外面开着菜单、对话框：在里面点选不算离开输入框 */
const overlayOutside = (dock: HTMLElement): boolean =>
	[
		...document.querySelectorAll(
			"[data-floating], [role=dialog], [role=menu], [role=listbox]",
		),
	].some((el) => el.matches("[data-floating]") || !dock.contains(el));

export function useLineDock({
	resetKey,
	collapsible,
	deciding = false,
	hold = false,
}: {
	/** 换了就回到收起（线程 id） */
	resetKey: string;
	/** 手机宽度 */
	collapsible: boolean;
	/** 有卡片等着回答：不是手机宽度时，往上翻也把卡片收起 */
	deciding?: boolean;
	/** 为真时不折起（回退中） */
	hold?: boolean;
}): LineDock {
	const dockRef = useRef<HTMLDivElement>(null);
	const trayRef = useRef<HTMLDivElement>(null);
	const [dockH, setDockH] = useState(0);
	const [statusOn, setStatusOn] = useState(false);
	const [foldedH, setFoldedH] = useState(0);
	const [writing, setWriting] = useState(false);
	const [wantFold, setFold] = useState(false);
	const line = collapsible && !writing;
	const folded = (collapsible || deciding) && wantFold && !hold;

	const foldedRef = useRef(folded);
	foldedRef.current = folded;
	const trayH = useRef(0);
	const measure = useCallback(() => {
		const el = dockRef.current;
		const tray = trayRef.current;
		if (!el || tray?.hasAttribute("data-shrinking")) return;
		trayH.current = tray?.offsetHeight ?? 0;
		if (foldedRef.current) setFoldedH(el.offsetHeight);
		else {
			setDockH(el.offsetHeight);
			setStatusOn(el.querySelector("[data-status-line]") !== null);
		}
	}, []);
	useLayoutEffect(() => {
		const el = dockRef.current;
		if (!el) return;
		measure();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(measure);
		ro.observe(el, { box: "border-box" });
		return () => ro.disconnect();
	}, [measure]);
	// 变高（点进输入框）一步到位，和软键盘合成一次；变矮时玻璃收拢过去。留白都在这一刻就按最终高度算好
	const first = useRef(true);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在收放变化时量一次
	useLayoutEffect(() => {
		if (first.current) {
			first.current = false;
			return;
		}
		const tray = trayRef.current;
		const from = trayH.current;
		measure();
		if (!tray || from <= tray.offsetHeight || reducedMotion()) return;
		if (typeof tray.animate !== "function") return;
		const to = tray.offsetHeight;
		tray.setAttribute("data-shrinking", "");
		const anim = tray.animate(
			[{ height: `${from}px` }, { height: `${to}px` }],
			{ duration: SHRINK_MS, easing: "cubic-bezier(0.2, 0.8, 0.2, 1)" },
		);
		const settle = () => {
			tray.removeAttribute("data-shrinking");
			measure();
		};
		anim.onfinish = settle;
		return () => {
			anim.onfinish = null;
			anim.cancel();
			tray.removeAttribute("data-shrinking");
		};
	}, [line, folded, measure]);

	// 换线程、跨过手机宽度时重新判断：正写着（旋转、缩窄窗口）就接着展开
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在这两种变化时重来
	useEffect(() => {
		const focused = document.activeElement;
		setFold(false);
		setWriting(
			focused instanceof HTMLTextAreaElement &&
				dockRef.current?.contains(focused) === true &&
				focused.closest("[data-composer]") !== null,
		);
	}, [resetKey, collapsible]);

	useEffect(() => {
		const dock = dockRef.current;
		if (!collapsible || !dock) return;
		let tappedAt = Number.NEGATIVE_INFINITY;
		/** 手指或鼠标正按在坞外面 */
		let pressed = false;
		let timer: ReturnType<typeof setTimeout> | undefined;
		const leaveIn = (ms: number, from?: Element) => {
			clearTimeout(timer);
			timer = setTimeout(() => {
				// 焦点所在的附件被换掉了（编辑完图片），不是主人离开
				if (from && !from.isConnected) return;
				if (!dock.contains(document.activeElement) && !overlayOutside(dock))
					setWriting(false);
			}, ms);
		};
		const onFocusIn = (e: FocusEvent) => {
			const composer = (e.target as Element).closest("[data-composer]");
			if (composer && e.target instanceof HTMLTextAreaElement) setWriting(true);
		};
		const onFocusOut = (e: FocusEvent) => {
			if (pressed || performance.now() - tappedAt < TOOL_TAP_MS) return;
			leaveIn(0, e.target as Element);
		};
		// 收回会让贴底的正文挪位：等这一下点完再收，不然点的图片、链接会从手指下滑开
		const onDown = (e: PointerEvent) => {
			pressed = !dock.contains(e.target as Node);
			tappedAt = pressed ? Number.NEGATIVE_INFINITY : performance.now();
		};
		const onUp = () => {
			if (pressed) leaveIn(CLICK_MS);
			pressed = false;
		};
		const onClick = (e: MouseEvent) => {
			if (!dock.contains(e.target as Node)) leaveIn(0);
		};
		dock.addEventListener("focusin", onFocusIn);
		dock.addEventListener("focusout", onFocusOut);
		document.addEventListener("pointerdown", onDown, true);
		document.addEventListener("pointerup", onUp, true);
		document.addEventListener("pointercancel", onUp, true);
		document.addEventListener("click", onClick, true);
		return () => {
			clearTimeout(timer);
			dock.removeEventListener("focusin", onFocusIn);
			dock.removeEventListener("focusout", onFocusOut);
			document.removeEventListener("pointerdown", onDown, true);
			document.removeEventListener("pointerup", onUp, true);
			document.removeEventListener("pointercancel", onUp, true);
			document.removeEventListener("click", onClick, true);
		};
	}, [collapsible]);

	const unfold = useCallback((write = false) => {
		setFold(false);
		if (write) setWriting(true);
	}, []);
	const phone = useRef(collapsible);
	phone.current = collapsible;
	const onReadDirection = useCallback((dir: "back" | "forward") => {
		if (dir === "forward") {
			setFold(false);
			return;
		}
		const dock = dockRef.current;
		const focused = document.activeElement;
		if (phone.current) {
			// 交出焦点：软键盘随之收起
			if (focused instanceof HTMLElement && dock?.contains(focused))
				focused.blur();
		} else if (focused?.closest("[data-dock-decision]")) {
			// 正在卡片里写回答
			return;
		}
		setWriting(false);
		setFold(true);
	}, []);
	return {
		dockRef,
		trayRef,
		dockH,
		statusOn,
		measure,
		foldedH,
		line,
		folded,
		unfold,
		onReadDirection,
	};
}
