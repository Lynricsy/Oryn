/**
 * 手机（compact）的侧栏占满整页：侧栏常驻底层（全屏高、页面底色），内容（页头、转录、输入区）是一张卡片，打开时整张滑到
 * 屏幕外。「对话」钮、往左滑、返回键、Esc 都回到刚才那段对话；底下那页一直挂着，滚动位置与没发的字都在。
 * - 打开：卡片左缘起手右滑，或卡片中部横向明显占优的右滑（代码块、表格、终端这些自己要横滑的地方除外）。
 * - 历史：打开时压一条标记，返回键先收侧栏；在侧栏里导航留下的标记，之后前进、后退都跳过。
 * - 焦点：打开时移入侧栏，关闭后还原；盖着的那层 inert。
 * - 减少动效（lib/motion）：不做过渡，直接切换。过渡与拖动期间卡片带 `data-moving`，和侧栏分得开。
 * - iOS 根滚动模式（bridge 8，`lib/native-sink.ts`）：挂载即请求原生跟随根滚动；接管后 `<html data-sink-native>`，
 *   文档可横向滚动；拖动与减速由系统处理，原生给松手落点，不装上面的 JS 手势。根滚动停稳后提交到 `sidebarOpen`；
 *   `sidebarOpen` 由别处改变时请求原生滚到对应一端；非本页引起的横向位移立即拉回。原生只认文档的宽度，侧栏多宽由网页定。
 *   不接管（浏览器、Android、旧壳、iOS < 26）时走 JS 手势。
 * - iOS 原生底栏（`phone/use-native-tab-bar.ts`）浮在 WebView 之上，右缘由原生按根滚动裁到卡片左缘。这里只在侧栏打开且静止时
 *   定时探测底栏位置是否被菜单、弹层、软键盘盖住（`setCovered`，盖住时原生隐藏、网页底栏顶上）。
 * - `sink = false`（medium / expanded / 双段）：同一棵元素树退化成普通外框——根换成 `frame` 类名，侧栏层换成 `aside`，
 *   卡片与内容两层包装改为 `display: contents`，手势、历史标记、焦点、原生跟随全部停用。`children` 在 React 树里的位置
 *   不随断点变化，折叠屏折叠 / 展开跨 600px 时应用壳的 `<main>` 不重挂载（焦点、滚动位置、页内状态都留着）。
 */
import {
	Fragment,
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useRef,
} from "react";
import { isSwappingPage } from "../../lib/back-guard";
import { isImeKeyEvent } from "../../lib/ime";
import { SIDEBAR_MARK } from "../../lib/intent";
import { useReducedMotion } from "../../lib/motion";
import {
	createSinkScroll,
	nativeSink,
	type SinkRest,
	type SinkScroll,
	sinkRest,
	useNativeSinkEngaged,
} from "../../lib/native-sink";
import {
	COVER_POLL_MS,
	nativeTabBar,
	slotCovered,
	useNativeTabBarEngaged,
} from "../../lib/native-tab-bar";
import { setMinScale } from "../../lib/viewport";
import { uiStore, useUi } from "../../state/ui";

/** 左缘起手区宽度（px）。 */
export const SINK_EDGE = 24;
/** 判定为横向拖动前的最小位移（px）。 */
const SLOP = 8;
/** 非左缘起手时，横向位移至少是纵向的这么多倍才算横滑。 */
const DOMINANT = 1.5;
/** 起手点在这些元素里时不接管：它们自己要横滑、拖选或编辑（代码块、表格、终端、同级标签条、输入框）。 */
const OWN_GESTURE =
	'pre, table, input, textarea, select, [contenteditable]:not([contenteditable="false"]), .cm-editor, .xterm, [data-testid="terminal-view"], [data-testid="thread-tabs"], [role="tablist"]';
/** 整页侧栏里自己要横滑、拖选的地方。 */
const PAGE_OWN = "input, textarea, [data-own-swipe]";
/** 会弹出软键盘的元素：触屏上关闭侧栏时不把焦点还原到它们。 */
const TEXT_ENTRY =
	'input, textarea, [contenteditable]:not([contenteditable="false"])';

/**
 * 卡片中部起手的右滑是否该让给元素自己：命中 `OWN_GESTURE`，或从起手点到卡片之间有可横滚且没滚到最左的容器
 * （右滑会先把它往左滚）。
 */
export function blocksSwipe(target: Element | null, stop: Element): boolean {
	if (!target) return false;
	const own = target.closest(OWN_GESTURE);
	if (own && stop.contains(own)) return true;
	for (
		let el: Element | null = target;
		el && el !== stop;
		el = el.parentElement
	) {
		if (el.scrollLeft <= 0 || el.scrollWidth <= el.clientWidth) continue;
		const ox = getComputedStyle(el).overflowX;
		if (ox === "auto" || ox === "scroll") return true;
	}
	return false;
}

/** 速度阈值（px/ms）：快速一甩即按方向吸附。 */
const FLING = 0.3;

/** 松手吸附：速度够快按方向，否则按过半与否。返回是否停在打开。 */
export function settleSink(progress: number, velocity: number): boolean {
	if (velocity > FLING) return true;
	if (velocity < -FLING) return false;
	return progress >= 0.5;
}

/** 拖动进度：起始进度加上位移占侧栏宽度的比例，夹到 [0, 1]。 */
export function sinkProgress(start: number, dx: number, width: number): number {
	if (width <= 0) return start;
	return Math.min(1, Math.max(0, start + dx / width));
}

function marked(): boolean {
	const st = window.history.state as Record<string, unknown> | null;
	return !!st && st[SIDEBAR_MARK] === true;
}

/**
 * 原生模式：卡片离开关闭位而 store 还是关着（拖动、程序化开合途中）时带 `data-dragging`，显示边线与投影。
 * 由网页发起的收起途中带 `data-leaving`（手指按下后是 `held`），到关闭位或重新打开才撤：留住屏幕外的内容（见 index.css），画好（`afterPaint`）原生才起步。
 */
function markMoving(card: HTMLElement, open: boolean) {
	const rest = sinkRest(window);
	card.toggleAttribute("data-dragging", !open && rest !== "closed");
	if (rest === "closed") card.removeAttribute("data-leaving");
}

/** 眼下的改动画出来之后调一次 `cb`：第一帧回调排在这次绘制之前，第二帧回调时它已经交给系统。返回取消。 */
function afterPaint(cb: () => void): () => void {
	let id = requestAnimationFrame(() => {
		id = requestAnimationFrame(cb);
	});
	return () => cancelAnimationFrame(id);
}

/** 横着挪过这么多就是在拖，不是点一下。 */
const TAP_SLOP = 10;

/** 过渡时长（index.css `.sink-card` 的 translate 320ms）加余量：没等到 transitionend（没有实际位移）也按时撤标记。 */
const GLIDE_MS = 400;

/**
 * JS 模式：卡片过渡到静止位期间带 `data-moving`（保持边线与投影），
 * 卡片自己的 translate 过渡结束即撤。返回立即结束的函数（再次开合、开始拖动、退出下沉模式时调用）。
 */
function glide(card: HTMLElement): () => void {
	card.setAttribute("data-moving", "");
	const finish = () => {
		window.clearTimeout(timer);
		card.removeEventListener("transitionend", onEnd);
		card.removeAttribute("data-moving");
	};
	// 后代（输入坞等）也有 translate 过渡，事件会冒泡上来：只认卡片自己的
	const onEnd = (e: TransitionEvent) => {
		if (e.target === card && e.propertyName === "translate") finish();
	};
	const timer = window.setTimeout(finish, GLIDE_MS);
	card.addEventListener("transitionend", onEnd);
	return finish;
}

export function SinkLayout({
	sink = true,
	sidebar,
	aside,
	frame,
	children,
}: {
	/** false = 普通外框：只渲染 `aside` 与 `children`，下沉侧栏的行为全部停用。 */
	sink?: boolean;
	/** 下沉侧栏层的内容（只在 `sink` 时渲染）。 */
	sidebar: ReactNode;
	/** 普通外框时排在内容之前的部分（列侧栏、悬浮抽屉）。 */
	aside?: ReactNode;
	/** 普通外框时根元素的类名。 */
	frame?: string;
	children: ReactNode;
}): ReactNode {
	const open = useUi((s) => sink && s.sidebarOpen);
	const reduce = useReducedMotion();
	const engaged = useNativeTabBarEngaged();
	const native = useNativeSinkEngaged();
	const scrollRef = useRef<SinkScroll | null>(null);
	const cardRef = useRef<HTMLDivElement>(null);
	const sideRef = useRef<HTMLDivElement>(null);
	const rootRef = useRef<HTMLDivElement>(null);
	const restore = useRef<HTMLElement | null>(null);
	const gliding = useRef<(() => void) | null>(null);
	const settled = useRef(open);
	const openRef = useRef(open);
	openRef.current = open;
	// 历史标记：打开时压入；关闭时若标记仍在栈顶（没有因导航被盖住）就弹掉
	/** 侧栏关着时，上次后退 / 前进停在哪一页（React Router 写进历史状态的 `idx`）；之后压过标记就作废 */
	const landed = useRef<unknown>(null);
	/** 收起侧栏时自己退掉标记的那一步：标记上面没有别的页，之后再前进落到它也没有地方可跳 */
	const unwinding = useRef(false);
	useEffect(() => {
		if (!sink) return;
		if (open) {
			landed.current = null;
			if (!marked())
				window.history.pushState(
					{ ...(window.history.state ?? {}), [SIDEBAR_MARK]: true },
					"",
				);
			return;
		}
		if (!marked()) return;
		unwinding.current = true;
		window.history.back();
	}, [open, sink]);

	useEffect(() => {
		if (!sink) return;
		const onPop = () => {
			if (isSwappingPage()) return;
			if (openRef.current) {
				if (!marked()) uiStore.getState().setSidebar(false);
				return;
			}
			// 关闭状态落到标记上（打开时在侧栏里导航留下的）：顺着原来的方向再走一步跳过它。标记的 idx 与它下面那一页相同，
			// 刚才就停在那一页说明是前进
			const idx: unknown = window.history.state?.idx ?? null;
			if (!marked()) landed.current = unwinding.current ? null : idx;
			else if (idx !== null && landed.current === idx) window.history.forward();
			else window.history.back();
			unwinding.current = false;
		};
		window.addEventListener("popstate", onPop);
		return () => window.removeEventListener("popstate", onPop);
	}, [sink]);

	// 卡片过渡期间（JS 模式）带 data-moving；挂载时不算移动，减少动效时一步到位也不算
	useLayoutEffect(() => {
		const card = cardRef.current;
		const moved = settled.current !== open;
		settled.current = open;
		if (!sink || native || !card) return;
		if (reduce) {
			gliding.current?.();
			gliding.current = null;
		} else if (moved) {
			gliding.current?.();
			gliding.current = glide(card);
		}
	}, [open, reduce, native, sink]);

	// 收起（或离开手机布局）后，侧栏回到所在页面的分区；等它滑出屏幕再换
	useEffect(() => {
		if (open) return;
		const timer = setTimeout(
			() => uiStore.getState().setPhoneSection(null),
			GLIDE_MS,
		);
		return () => clearTimeout(timer);
	}, [open]);

	// 焦点：打开时移入侧栏，关闭后还原
	useLayoutEffect(() => {
		// 退出下沉模式等同卸载：丢掉待还原的焦点，回来时不会把焦点拉回很久以前的元素
		if (!sink) {
			restore.current = null;
			return;
		}
		if (open) {
			const active = document.activeElement;
			restore.current =
				active instanceof HTMLElement && !sideRef.current?.contains(active)
					? active
					: null;
			sideRef.current?.focus({ preventScroll: true });
			return;
		}
		const back = restore.current;
		restore.current = null;
		if (!back?.isConnected) return;
		if (
			back.matches(TEXT_ENTRY) &&
			window.matchMedia?.("(pointer: coarse)").matches
		)
			return;
		back.focus({ preventScroll: true });
	}, [open, sink]);

	useEffect(() => {
		if (!sink || !open) return;
		const onKey = (e: KeyboardEvent) => {
			if (e.key !== "Escape" || e.defaultPrevented || isImeKeyEvent(e)) return;
			e.preventDefault();
			uiStore.getState().setSidebar(false);
		};
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	}, [open, sink]);

	// 原生底栏的遮挡探测：只在打开且接管时；卡片停在打开位才判定（开合途中卡片还压在槽位上，命中卡片不是被弹层盖住）。
	// 定时探测，抬手 / 松键 / 软键盘变化 / 根滚动之后下一帧补探
	useEffect(() => {
		if (!sink || !open || !engaged) return;
		let frame = 0;
		const check = () => {
			if (document.visibilityState === "hidden") return;
			if (sinkRest(window) !== "open") return;
			const slot = sideRef.current?.querySelector("[data-tabbar-slot]");
			if (slot) nativeTabBar.setCovered(slotCovered(slot, window));
		};
		const soon = () => {
			if (frame) return;
			frame = requestAnimationFrame(() => {
				frame = 0;
				check();
			});
		};
		check();
		const poll = window.setInterval(check, COVER_POLL_MS);
		const vv = window.visualViewport;
		document.addEventListener("pointerup", soon, true);
		document.addEventListener("keyup", soon, true);
		window.addEventListener("scroll", soon, { passive: true });
		vv?.addEventListener("resize", soon);
		return () => {
			window.clearInterval(poll);
			cancelAnimationFrame(frame);
			document.removeEventListener("pointerup", soon, true);
			document.removeEventListener("keyup", soon, true);
			window.removeEventListener("scroll", soon);
			vv?.removeEventListener("resize", soon);
			nativeTabBar.setCovered(false);
		};
	}, [open, engaged, sink]);

	// 根滚动跟随：进入下沉模式即请求（没有原生能力时是空操作），退出时撤掉
	useEffect(() => {
		if (!sink) return;
		nativeSink.setOn(true);
		return () => nativeSink.setOn(false);
	}, [sink]);

	// 原生滚动模式：文档可横滚（index.css 的 `:root[data-sink-native]`），根滚动与 sidebarOpen 互相同步
	useLayoutEffect(() => {
		const card = cardRef.current;
		if (!sink || !native || !card) return;
		const root = document.documentElement;
		root.setAttribute("data-sink-native", "");
		setMinScale(true);
		// 根滚动位置就是开合状态。关闭时 history.back() 弹掉同文档的历史标记，不能恢复标记记录的打开位。
		const restoration = window.history.scrollRestoration;
		window.history.scrollRestoration = "manual";
		const max = () => root.scrollWidth - window.innerWidth;
		const jump = (to: SinkRest) =>
			window.scrollTo({
				left: to === "open" ? 0 : max(),
				behavior: "instant",
			});
		const here = (): SinkRest => (openRef.current ? "open" : "closed");
		jump(here());
		const s = createSinkScroll(
			{
				rest: () => sinkRest(window),
				scrollTo: (to, smooth) => nativeSink.show(to === "open", smooth),
				pull: jump,
				drawn: afterPaint,
				setTimeout: (cb, ms) => window.setTimeout(cb, ms),
				clearTimeout: (id) => window.clearTimeout(id),
			},
			here(),
			(rest) => {
				const next = rest === "open";
				if (next !== openRef.current) uiStore.getState().setSidebar(next);
			},
		);
		scrollRef.current = s;
		const onScroll = () => {
			markMoving(card, openRef.current);
			s.scrolled();
		};
		let startX = 0;
		const onTouch = (e: TouchEvent) => {
			const x = e.changedTouches?.[0]?.clientX ?? 0;
			if (e.type === "touchstart") startX = x;
			// 手指要接管：撤掉途中的动画，不然侧栏会偏；左缘那一丝留着
			if (e.type === "touchstart" && card.hasAttribute("data-leaving"))
				card.setAttribute("data-leaving", "held");
			s.touch(
				e.touches.length > 0,
				e.type === "touchcancel",
				Math.abs(x - startX) > TAP_SLOP,
			);
		};
		const onResize = () => jump(here());
		const opts = { passive: true };
		window.addEventListener("scroll", onScroll, opts);
		window.addEventListener("touchstart", onTouch, opts);
		window.addEventListener("touchend", onTouch, opts);
		window.addEventListener("touchcancel", onTouch, opts);
		window.addEventListener("resize", onResize);
		return () => {
			window.removeEventListener("scroll", onScroll);
			window.removeEventListener("touchstart", onTouch);
			window.removeEventListener("touchend", onTouch);
			window.removeEventListener("touchcancel", onTouch);
			window.removeEventListener("resize", onResize);
			s.dispose();
			scrollRef.current = null;
			card.removeAttribute("data-dragging");
			card.removeAttribute("data-leaving");
			root.removeAttribute("data-sink-native");
			setMinScale(false);
			window.history.scrollRestoration = restoration;
			window.scrollTo(0, 0);
		};
	}, [native, sink]);

	// sidebarOpen 由别处改变（按钮、Esc、返回键、选线程）：请求滚到对应一端；根滚动自己提交的变化在这里是空操作
	useLayoutEffect(() => {
		if (!sink || !native) return;
		const card = cardRef.current;
		scrollRef.current?.request(open ? "open" : "closed", !reduce);
		if (!card) return;
		card.toggleAttribute("data-leaving", !open && sinkRest(window) === "open");
		markMoving(card, open);
	}, [open, reduce, native, sink]);

	// 触摸手势（非原生模式）：跟手写 --sink-p，松手吸附
	useEffect(() => {
		const card = cardRef.current;
		const root = rootRef.current;
		if (!sink || !card || !root || native) return;
		// 整页侧栏打开时卡片在屏幕外，往左滑回对话的手势起在侧栏上
		const pad = root;
		let start: {
			x: number;
			y: number;
			p: number;
			target: Element | null;
			edge: boolean;
		} | null = null;
		let dragging = false;
		let last = { x: 0, t: 0, v: 0 };
		let progress = 0;
		let width = 0;
		const end = () => {
			start = null;
			if (!dragging) return;
			dragging = false;
			card.removeAttribute("data-dragging");
			sideRef.current?.removeAttribute("data-dragging");
			card.style.removeProperty("--sink-p");
			// 状态变更由布局副作用启动吸附；仅原位回弹需要在这里启动。
			const next = settleSink(progress, last.v);
			if (reduce) card.removeAttribute("data-moving");
			if (next !== openRef.current) uiStore.getState().setSidebar(next);
			else if (!reduce) gliding.current = glide(card);
		};
		const onStart = (e: TouchEvent) => {
			const touch = e.touches[0];
			if (!touch || e.touches.length > 1) {
				start = null;
				return;
			}
			const isOpen = openRef.current;
			// 轻点与纵滚不读布局；只有判定为横滑后才检查祖先是否还能横滚。
			const edge = !isOpen && touch.clientX <= SINK_EDGE;
			const now = e.timeStamp || performance.now();
			start = {
				x: touch.clientX,
				y: touch.clientY,
				p: isOpen ? 1 : 0,
				target: e.target instanceof Element ? e.target : null,
				edge,
			};
			last = { x: touch.clientX, t: now, v: 0 };
			progress = -1; // 首次接管总要写入，哪怕恰好落在端点
		};
		const onMove = (e: TouchEvent) => {
			const touch = e.touches[0];
			if (!start || !touch) return;
			const dx = touch.clientX - start.x;
			const dy = touch.clientY - start.y;
			const now = e.timeStamp || performance.now();
			if (!dragging) {
				if (Math.abs(dx) < SLOP && Math.abs(dy) < SLOP) return;
				// 竖向为主：交给滚动；关闭时卡片中部起手还要求横向明显占优且向右
				const mid = start.p === 0 && !start.edge;
				if (
					Math.abs(dy) > Math.abs(dx) ||
					(mid && (dx <= 0 || Math.abs(dx) < Math.abs(dy) * DOMINANT))
				) {
					start = null;
					return;
				}
				// 整页侧栏里起手：要横向明显占优且往左；要横滑的地方让给它自己
				if (start.p === 1) {
					if (
						dx >= 0 ||
						Math.abs(dx) < Math.abs(dy) * DOMINANT ||
						start.target?.closest(PAGE_OWN)
					) {
						start = null;
						return;
					}
				}
				if (mid) {
					const sel = window.getSelection?.();
					if ((sel && !sel.isCollapsed) || blocksSwipe(start.target, card)) {
						start = null;
						return;
					}
				}
				// 横滑确定后、写入样式前只量一次，避免后续每个触摸事件强制刷新布局。
				const side = sideRef.current?.getBoundingClientRect();
				width = side?.width || window.innerWidth;
				if (side?.width && card.hasAttribute("data-moving")) {
					// 反向接住正在吸附的卡片：进度以当前画面为准，不是 store 的目标端点。
					start.p = (card.getBoundingClientRect().left - side.left) / width;
				}
				dragging = true;
				gliding.current?.();
				gliding.current = null;
				card.setAttribute("data-dragging", "");
				sideRef.current?.setAttribute("data-dragging", "");
				card.setAttribute("data-moving", "");
			}
			e.preventDefault();
			const dt = now - last.t;
			if (dt > 0)
				last = { x: touch.clientX, t: now, v: (touch.clientX - last.x) / dt };
			const next = sinkProgress(start.p, dx, width);
			if (progress === next) return;
			progress = next;
			card.style.setProperty("--sink-p", String(progress));
		};
		pad.addEventListener("touchstart", onStart, { passive: true });
		pad.addEventListener("touchmove", onMove, { passive: false });
		pad.addEventListener("touchend", end);
		pad.addEventListener("touchcancel", end);
		return () => {
			pad.removeEventListener("touchstart", onStart);
			pad.removeEventListener("touchmove", onMove);
			pad.removeEventListener("touchend", end);
			pad.removeEventListener("touchcancel", end);
			// 手势没等到 touchend / touchcancel 就被打断（折叠屏展开退出下沉模式、转入原生滚动）：卡片元素留着，
			// 清掉拖动标记与进度，否则回来时 .sink-card 读到旧进度卡在半开；不走 end()，打断不提交开合
			if (dragging) {
				card.removeAttribute("data-dragging");
				sideRef.current?.removeAttribute("data-dragging");
				card.style.removeProperty("--sink-p");
			}
			gliding.current?.();
			gliding.current = null;
			card.removeAttribute("data-moving");
		};
	}, [native, sink, reduce]);

	// 两种模式的元素树逐层同构（根 → 卡片 → 内容 → children），只换类名与属性：children 不随断点重挂载
	return (
		<div
			ref={rootRef}
			className={
				sink ? "sink-root relative h-dvh w-full overflow-hidden text-fg" : frame
			}
		>
			{sink ? (
				<div
					key="sink"
					ref={sideRef}
					tabIndex={-1}
					inert={!open}
					data-testid="sink-sidebar"
					data-open={open ? "" : undefined}
					// isolate：栏内带 z-index 的元素（fork 树引导线）不得越过上层卡片
					className="sink-sidebar absolute inset-y-0 left-0 isolate flex w-[var(--sink-w)] flex-col outline-none"
				>
					<div className="min-h-0 flex-1">{sidebar}</div>
				</div>
			) : (
				<Fragment key="aside">{aside}</Fragment>
			)}
			<div
				ref={cardRef}
				data-testid={sink ? "sink-card" : undefined}
				data-open={sink && open ? "" : undefined}
				data-instant={sink && reduce ? "" : undefined}
				className={sink ? "sink-card absolute inset-0 flex" : "contents"}
			>
				{/* 壁纸晕染是半透明渐变：垫在卡片的不透明底色上，底层侧栏不会透上来 */}
				{sink && (
					<div
						aria-hidden
						className="shell-wash pointer-events-none absolute inset-0"
					/>
				)}
				<div
					inert={sink && open}
					data-testid={sink ? "sink-content" : undefined}
					className={
						sink
							? "relative flex h-full min-w-0 flex-1 overflow-clip"
							: "contents"
					}
				>
					{children}
				</div>
			</div>
		</div>
	);
}
