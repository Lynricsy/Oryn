/**
 * 自绘标题栏的窗口控件（无系统标题栏的桌面 App，布局与状态见 `lib/window-chrome.ts`）。
 * 按钮只有一组，由 `WindowControls` 固定在窗口左上或右上角，挂在路由与错误边界之外、盖在弹窗之上：任何页面、加载中、
 * 出错、整屏浮层里都在，切页面与开合面板时不动。页面只负责让出位置：每个页头左端放 `ChromeLead`、右端放 `ChromeTail`，
 * 都按页头此刻的位置自己量要让多宽，离那一角远时不占地方。没有页头的状态（加载中、读取失败）由外壳
 * 自动补一条标题行（`ShellChromeBar`），页面不用管；登录这类外壳之外的整页自己放 `ChromeBar`。
 * 侧栏展开时左上角归侧栏：macOS 原生红绿灯与品牌行合为一行（`SidebarBrandRow`），左侧自绘按钮下面留单独一行（`SidebarChromeRow`）。
 * 按钮是低调的圆角 ghost：悬停出底色，关闭悬停变 err 色；窗口失焦时整组变淡；全屏时隐藏。
 * macOS 全屏时壳藏起原生红绿灯（`chrome.fullscreenLights`），页面在原位置自绘一组（`FullscreenLights`），指针移到左上角才出现；
 * 页头仍按红绿灯让位，侧栏品牌区平时左移占住那块、红绿灯出现时让回。
 * 浏览器与移动壳里 `useWindowChrome()` 为 null，这里全部渲染为空，留白不变。
 */
import {
	type ReactNode,
	type RefObject,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
	useSyncExternalStore,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { OVER_MODAL } from "../../lib/modal";
import { useBreakpoint, useViewportSegments } from "../../lib/viewport";
import {
	useWindowChrome,
	type WindowAction,
	type WindowButton,
	type WindowChromeView,
} from "../../lib/window-chrome";
import { useSidebarShown, useUi } from "../../state/ui";
import { BrandMark } from "../ui/data";
import { Icon, type IconName } from "../ui/icons";

export type ChromeSide = "left" | "right";

/**
 * 两侧此刻各由谁占着：`native` = 红绿灯（原生，或 macOS 全屏时页面自绘的那组），`custom` = 页面自绘按钮；
 * 不在桌面壳里时都为 null，全屏时除自绘红绿灯外也为 null。
 */
export function useChromeSides(): {
	left: "native" | "custom" | null;
	right: "custom" | null;
} {
	const v = useWindowChrome();
	if (!v) return { left: null, right: null };
	const c = v.chrome.controls;
	if (v.flags.fullscreen)
		return {
			left: c === "native-left" && v.chrome.fullscreenLights ? "native" : null,
			right: null,
		};
	return {
		left:
			c === "native-left" ? "native" : c === "custom-left" ? "custom" : null,
		right: c === "custom-right" ? "custom" : null,
	};
}

const ACTION = {
	minimize: "minimize",
	maximize: "toggleMaximize",
	close: "close",
} as const satisfies Record<WindowButton, WindowAction>;

/** 自绘按钮的边长与间距（px，不随文字大小缩放：让位宽度按它算）。 */
const BUTTON = 32;
const BUTTON_GAP = 2;
/** 让位宽度在按钮组之外再留的空隙（px）。 */
const CLEAR = 6;

/**
 * 自绘按钮此刻的位置：离窗口侧边与上缘多远。三栏纸面离窗口边 8px（expanded）、或左上角是同样留边的停靠侧栏时，
 * 随它们一起内缩，竖直中线对齐 48px 页头；窄窗口页头贴边，跟着贴边。
 */
function useControlsAt(): { side: ChromeSide; x: number; y: number } | null {
	const { left, right } = useChromeSides();
	const bp = useBreakpoint();
	const segments = useViewportSegments();
	const framed = bp === "expanded" && segments === null;
	const docked = useSidebarShown(left === "custom" && bp === "medium");
	if (left === "custom")
		return framed || docked
			? { side: "left", x: 18, y: 16 }
			: { side: "left", x: 8, y: 8 };
	if (right === "custom")
		return framed
			? { side: "right", x: 16, y: 16 }
			: { side: "right", x: 8, y: 8 };
	return null;
}

/** 控件从窗口侧边量起一共占多宽、从上缘量起占多高；这一侧没有控件时为 null。 */
function useCorner(side: ChromeSide): { edge: number; top: number } | null {
	const v = useWindowChrome();
	const sides = useChromeSides();
	const at = useControlsAt();
	if (!v) return null;
	if (side === "left" && sides.left === "native")
		return { edge: v.chrome.inset.left, top: v.chrome.inset.top };
	if (at?.side !== side) return null;
	const n = v.chrome.buttons.length;
	return {
		edge: at.x + n * BUTTON + (n - 1) * BUTTON_GAP + CLEAR,
		top: at.y + BUTTON,
	};
}

/**
 * 整个窗口唯一的一组自绘按钮（macOS 全屏时是自绘红绿灯）；全屏、原生控件与不在桌面壳里时为空。
 * 挂在 body 下并带 `OVER_MODAL`：弹窗开着时背后整页 `inert`，窗口仍要能最小化、关闭。
 */
export function WindowControls(): ReactNode {
	const { t } = useTranslation();
	const v = useWindowChrome();
	const at = useControlsAt();
	if (!v) return null;
	if (v.flags.fullscreen) return <FullscreenLights />;
	if (!at) return null;
	const { maximized, focused } = v.flags;
	return createPortal(
		<div
			id="window-controls"
			{...{ [OVER_MODAL]: "" }}
			data-window-controls={at.side}
			data-focused={focused ? "" : undefined}
			className={`fixed z-[55] flex items-center transition-opacity duration-150 ${focused ? "" : "opacity-50 hover:opacity-100"}`}
			style={{ top: at.y, [at.side]: at.x, gap: BUTTON_GAP }}
		>
			{v.chrome.buttons.map((b) => {
				const label =
					b === "minimize"
						? t("window.minimize")
						: b === "close"
							? t("window.close")
							: maximized
								? t("window.restore")
								: t("window.maximize");
				const icon: IconName =
					b === "minimize"
						? "windowMinimize"
						: b === "close"
							? "close"
							: maximized
								? "windowRestore"
								: "windowMaximize";
				return (
					<button
						key={b}
						type="button"
						aria-label={label}
						title={label}
						data-window-control={b}
						className={`inline-flex shrink-0 items-center justify-center rounded-md text-muted transition-[background-color,color,scale] duration-150 ease-out active:scale-95 ${b === "close" ? "hover:bg-err/12 hover:text-err" : "hover:bg-hover hover:text-fg"}`}
						style={{ width: BUTTON, height: BUTTON }}
						onClick={() => v.act(ACTION[b])}
					>
						<Icon name={icon} size={b === "close" ? 15 : 14} />
					</button>
				);
			})}
		</div>,
		document.body,
	);
}

/**
 * 元素在窗口里的布局位置（`[left, top]`，CSS px）：沿 offsetParent 链累加 offsetLeft / offsetTop 与各级的边框宽，
 * 不含 transform / translate。侧栏收起时只是整块平移出屏，按 getBoundingClientRect 量会得到负的横坐标，
 * 让位宽度随之变成三百多像素、把品牌行推回屏幕里（收起后左上角漏出 logo 与第二个侧栏按钮）；按布局位置量，
 * 开合途中与收起后都等于侧栏展开时的位置。`active` 时测量，窗口缩放、侧栏 / 面板列 260ms 的宽度过渡结束后重测。
 */
function layoutPos(el: HTMLElement): [number, number] {
	let x = 0;
	let y = 0;
	for (let n: HTMLElement | null = el; n; ) {
		x += n.offsetLeft;
		y += n.offsetTop;
		const parent: Element | null = n.offsetParent;
		if (!(parent instanceof HTMLElement)) break;
		x += parent.clientLeft;
		y += parent.clientTop;
		n = parent;
	}
	return [x, y];
}

function useWindowPos(
	ref: { current: HTMLElement | null },
	active: boolean,
): [number, number] {
	const [pos, setPos] = useState<[number, number]>([0, 0]);
	useLayoutEffect(() => {
		const el = ref.current;
		if (!active || !el) return;
		const update = () => {
			const [x, y] = layoutPos(el);
			setPos((p) => (p[0] === x && p[1] === y ? p : [x, y]));
		};
		const afterLayout = (e: TransitionEvent) => {
			if (LAYOUT_TRANSITION.test(e.propertyName)) update();
		};
		update();
		window.addEventListener("resize", update);
		document.addEventListener("transitionend", afterLayout, true);
		return () => {
			window.removeEventListener("resize", update);
			document.removeEventListener("transitionend", afterLayout, true);
		};
	}, [ref, active]);
	return pos;
}

/** 会挪动页头位置的过渡属性：侧栏 / 面板列的宽度与外边距、玻璃栏的平移。颜色、透明度、缩放不影响位置，不跟。 */
const LAYOUT_TRANSITION =
	/^(width|margin|translate|transform|left|right|inset|flex)/;
/** 一次布局过渡开始后逐帧跟多久（ms）：侧栏 / 面板开合是 260ms，留足余量；transitionend 时会再算一次。 */
const FOLLOW_MS = 600;

/** 按页头（`el` 的父元素）此刻的布局位置写让位宽度；页头不在顶部标题行里、或离控件那一角够远时不让位。 */
function placeGap(
	el: HTMLElement,
	side: ChromeSide,
	corner: { edge: number; top: number },
) {
	const host = el.parentElement;
	if (!host) return;
	const css = getComputedStyle(host);
	const [x, y] = layoutPos(host);
	const start = x + host.clientLeft;
	const free =
		side === "left"
			? start + (Number.parseFloat(css.paddingLeft) || 0)
			: window.innerWidth -
				(start + host.clientWidth - (Number.parseFloat(css.paddingRight) || 0));
	const width =
		y < corner.top ? Math.max(0, Math.round(corner.edge - free)) : 0;
	const px = `${width}px`;
	const display = width > 0 ? "" : "none";
	if (el.style.width !== px) el.style.width = px;
	if (el.style.display !== display) el.style.display = display;
}

/**
 * 给控件让位：宽度 = 控件占到的位置 − 所在页头内容区那一侧离窗口边的距离；不需要让位时（页头离那一角够远，或不在顶部标题行里）
 * 不显示，也不占页头的 gap。侧栏 / 面板开合时页头跟着卡片滑动，过渡期间逐帧重算并直接写到元素上（不经 React 重渲染）：
 * 页头内容始终停在控件旁边，不会先滑到控件底下、过渡结束时再跳过去。量的是页头（父元素），不是让位块自己——它隐藏时量不到位置。
 * 过渡事件不是唯一触发：减少动效时过渡时长为 0，一个过渡事件都没有，所以 `layout`（侧栏 / 面板状态）每次提交后
 * 也在 layout effect 里同步重算一次，绘制前就落位；页头自己变宽或从隐藏变为可见（面板晚一拍才收走、切换标签）由 ResizeObserver 重算。
 */
function useGapWidth(
	ref: { current: HTMLElement | null },
	side: ChromeSide,
	corner: { edge: number; top: number } | null,
): void {
	const active = corner !== null;
	const edge = corner?.edge ?? 0;
	const top = corner?.top ?? 0;
	// 会挪动页头的状态：侧栏展开 / 收起 / 抽屉、面板开合 / 最大化 / 宽度
	const layout = useUi((s) =>
		active
			? `${s.sidebarCollapsed}|${s.sidebarOpen}|${s.panelOpen}|${s.panelMax}|${s.panelWidth}|${s.botSideOpen}|${s.spaceSideOpen}|${s.spaceSideWidth}`
			: "",
	);
	// 过渡跟随：transitionrun 起逐帧重算，resize / transitionend / transitioncancel 各算一次
	useLayoutEffect(() => {
		const el = ref.current;
		if (!active || !el) return;
		const apply = () => placeGap(el, side, { edge, top });
		let raf = 0;
		let until = 0;
		const tick = () => {
			apply();
			raf = performance.now() < until ? requestAnimationFrame(tick) : 0;
		};
		const follow = (e: Event) => {
			if (
				e instanceof TransitionEvent &&
				!LAYOUT_TRANSITION.test(e.propertyName)
			)
				return;
			// 仅跟随真正可能推动页头位置的容器过渡（侧栏列、面板列、下沉卡片或页头祖先），忽略无关按钮/进度条/标签指示器过渡
			const host = el.parentElement;
			const target = e.target;
			if (target instanceof Element && host) {
				if (host.contains(target)) return;
				const relevant =
					target.contains(host) ||
					target.hasAttribute("data-sidebar") ||
					target.hasAttribute("data-panel") ||
					target.classList.contains("sink-card");
				if (!relevant) return;
			}
			if (e.type !== "transitionrun") {
				apply();
				return;
			}
			until = performance.now() + FOLLOW_MS;
			if (!raf) raf = requestAnimationFrame(tick);
		};
		const events = ["transitionrun", "transitionend", "transitioncancel"];
		window.addEventListener("resize", apply);
		for (const type of events) document.addEventListener(type, follow, true);
		const ro =
			typeof ResizeObserver === "undefined" ? null : new ResizeObserver(apply);
		if (el.parentElement) ro?.observe(el.parentElement);
		return () => {
			ro?.disconnect();
			cancelAnimationFrame(raf);
			window.removeEventListener("resize", apply);
			for (const type of events)
				document.removeEventListener(type, follow, true);
		};
	}, [ref, side, edge, top, active]);
	// 每次布局状态提交后同步落位（含挂载）：没有过渡（减少动效）时这是唯一的触发
	// biome-ignore lint/correctness/useExhaustiveDependencies: layout 变化 = 页头可能已挪位，需要重新量
	useLayoutEffect(() => {
		const el = ref.current;
		if (active && el) placeGap(el, side, { edge, top });
	}, [ref, side, edge, top, active, layout]);
}

/**
 * 页头最左端给左上角控件留的空白（宽度见 `useGapWidth`）。总是挂着，用不着时自己隐藏——侧栏开合途中页头从
 * 控件底下滑过时也能一路让开。页头本身是拖动区，这块空白也能拖。
 */
export function ChromeLead(): ReactNode {
	useLayoutEffect(() => {
		setHeaders(headers + 1);
		return () => setHeaders(headers - 1);
	}, []);
	return <LeadGap />;
}

// 此刻挂着的页头数（每个页头左端都有一个 ChromeLead）：为 0 时外壳补标题行
let headers = 0;
const headerSubs = new Set<() => void>();
function setHeaders(n: number) {
	headers = n;
	for (const cb of [...headerSubs]) cb();
}
function subscribeHeaders(cb: () => void): () => void {
	headerSubs.add(cb);
	return () => headerSubs.delete(cb);
}

function LeadGap(): ReactNode {
	const ref = useRef<HTMLSpanElement>(null);
	const { left } = useChromeSides();
	const corner = useCorner("left");
	useGapWidth(ref, "left", corner);
	return left ? (
		<span ref={ref} aria-hidden data-chrome-lead={left} className="shrink-0" />
	) : null;
}

/** 页头最右端给右上角自绘按钮留的空白，规则同 `ChromeLead`；控件不在右边时为空。 */
export function ChromeTail(): ReactNode {
	const ref = useRef<HTMLSpanElement>(null);
	const corner = useCorner("right");
	useGapWidth(ref, "right", corner);
	return corner ? (
		<span ref={ref} aria-hidden data-chrome-tail="" className="shrink-0" />
	) : null;
}

/** 侧栏顶部的标题行：只给左侧自绘按钮让位（Linux 左侧布局，三个 32px 按钮与品牌行排不进 256px 宽的一行），整行可拖动。 */
export function SidebarChromeRow(): ReactNode {
	const { left } = useChromeSides();
	if (left !== "custom") return null;
	return (
		<div
			data-window-drag=""
			data-chrome-row="sidebar"
			data-chrome-lead="custom"
			className="h-12 shrink-0"
		/>
	);
}

/** macOS 红绿灯的竖直中线（窗口坐标）：chrome.rs 的 TRAFFIC_LIGHT_Y 24 + 按钮框高 16 的一半。 */
const LIGHTS_MID = 32;
/** 红绿灯模式下品牌行高：与页头同为 48px，侧栏玻璃离窗口上缘 8px 时中线正好落在红绿灯中线上。 */
const LIGHTS_ROW = 48;
/**
 * 红绿灯与品牌标之间分隔线区的宽度：红绿灯右缘在 76，inset.left = 84；
 * 分隔线放在 86（离红绿灯 10px），品牌标从 97 开始（离分隔线 10px），两侧等距。
 */
const LIGHTS_DIVIDER = 13;

/**
 * 侧栏顶部的品牌行（品牌标 + 字标 + `children` 里的小按钮），整行可拖动。
 * macOS 原生红绿灯（`native-left`）时与红绿灯合为一行：行高 48、竖直中线对齐红绿灯（侧栏贴着窗口上缘时补上内边距），
 * 左端让出到红绿灯右侧（`inset.left`），按钮间距收紧；字标只在品牌区放得下它的实际宽度时显示（`useBrandFits`），
 * 放不下（红绿灯更宽的 macOS 26、窄侧栏）只留品牌标，连品牌标也放不下就都不画，不压住右边的按钮。
 * 全屏时红绿灯收起：品牌区用 transform 平移到红绿灯原来的位置（260ms、`--ease`），退出全屏时平移回来；
 * 进入全屏延后 180ms 再走（壳报告全屏时系统的全屏过渡刚开始，红绿灯随标题栏淡出，先让它们走），退出不延后
 * （退出过渡结束时红绿灯才重新出现，260ms 早已让出空间）。全屏时指针移到左上角唤出页面自绘的红绿灯（`FullscreenLights`）
 * 期间，品牌区同样平移回来让出位置。减少动效时直接切换。
 * 其它环境（浏览器、移动壳、Windows / Linux）与以前完全相同：56px 行高，字标同样按实际宽度决定显隐。
 */
export function SidebarBrandRow({
	compact = false,
	children,
}: {
	/** 手机下沉侧栏：上方已有 pt-safe，品牌行收紧高度避免状态栏下留白过大。 */
	compact?: boolean;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const v = useWindowChrome();
	const native = v?.chrome.controls === "native-left";
	const lightsShown = useLightsShown();
	// 品牌区此刻占着红绿灯的位置：全屏、且没有唤出自绘红绿灯
	const shifted =
		native &&
		!!v?.flags.fullscreen &&
		!(v.chrome.fullscreenLights && lightsShown);
	const row = useRef<HTMLDivElement>(null);
	const spacer = useRef<HTMLSpanElement>(null);
	const brand = useRef<HTMLSpanElement>(null);
	const word = useRef<HTMLSpanElement>(null);
	const fits = useBrandFits(brand, word);
	const [, rowTop] = useWindowPos(row, native);
	const [spacerX] = useWindowPos(spacer, native);
	const reserve = native
		? Math.max(0, (v?.chrome.inset.left ?? 0) - spacerX)
		: 0;
	// 品牌区整体左移的距离：红绿灯让位 + 分隔线区
	const shiftBy = reserve + LIGHTS_DIVIDER;
	const padTop = native ? Math.max(0, LIGHTS_MID - LIGHTS_ROW / 2 - rowTop) : 0;
	return (
		<div
			ref={row}
			data-window-drag=""
			data-brand-row={native ? "lights" : undefined}
			className={`flex shrink-0 items-center pr-2.5 pl-4 ${native ? "gap-1" : compact ? "h-11 gap-2" : "h-14 gap-2"}`}
			style={
				native ? { height: LIGHTS_ROW + padTop, paddingTop: padTop } : undefined
			}
		>
			{native && (
				// 抵掉与品牌区之间的 gap-1：红绿灯让位到 inset.left，之后是分隔线区，品牌标紧随其后
				<span
					ref={spacer}
					aria-hidden
					data-lights-reserve=""
					className="relative -mr-1 shrink-0 self-stretch"
					style={{ width: shiftBy }}
				>
					{/* 红绿灯与品牌之间的发丝分隔线（macOS 常见做法）；全屏红绿灯消失时随之淡出，退出全屏等品牌区回位后再淡入 */}
					<span
						data-lights-divider=""
						className={`absolute top-1/2 h-4 w-px -translate-y-1/2 bg-border transition-opacity duration-150 motion-reduce:transition-none ${shifted ? "opacity-0 delay-0" : "opacity-100 delay-[260ms]"}`}
						style={{ left: reserve + 2 }}
					/>
				</span>
			)}
			<span
				ref={brand}
				data-brand-shift={
					native ? (shifted ? "fullscreen" : "lights") : undefined
				}
				className={`flex min-w-0 flex-[1_1_24px] items-center ${native ? "gap-1.5" : "gap-2"} ${native ? `transition-transform duration-[260ms] ease-[var(--ease)] motion-reduce:transition-none ${shifted ? "delay-[180ms]" : "delay-0"}` : ""}`}
				style={shifted ? { transform: `translateX(${-shiftBy}px)` } : undefined}
			>
				<span className={`flex shrink-0 ${fits === "none" ? "invisible" : ""}`}>
					<BrandMark size={24} />
				</span>
				{/* 不加 truncate：overflow 裁切会切掉 leading-none 下 y 的降部。shrink-0：量到的总是完整宽度。
				    放不下时脱离文档流并隐藏（不占位、不进无障碍树），仍留在 DOM 里供下次量宽 */}
				<span
					ref={word}
					data-wordmark={fits === "word" ? "shown" : "hidden"}
					className={`wordmark shrink-0 whitespace-nowrap text-[24px] leading-none ${fits === "word" ? "" : "invisible absolute"}`}
				>
					{t("app.name")}
				</span>
			</span>
			{children}
		</div>
	);
}

/**
 * 品牌区放得下什么：品牌标加字标（`word`）、只有品牌标（`mark`）、都放不下（`none`）。
 * 品牌区的宽度不随内容变，跟品牌标 + gap + 字标的实际宽度比。
 * 不写死阈值：红绿灯让位随系统版本变（macOS 26 的工具栏红绿灯更宽），字体加载、语言切换也会改字标宽度。
 * 同时观察品牌区与字标：侧栏宽度、红绿灯让位变化改前者，字体换完改后者。用 getBoundingClientRect 取小数宽度，
 * 不让 offsetWidth 的取整在临界宽度上误判；transform 平移不改宽度。
 */
function useBrandFits(
	box: RefObject<HTMLElement | null>,
	word: RefObject<HTMLElement | null>,
): "word" | "mark" | "none" {
	const [fits, setFits] = useState<"word" | "mark" | "none">("word");
	useLayoutEffect(() => {
		const b = box.current;
		const w = word.current;
		const mark = b?.firstElementChild;
		if (!b || !w || !mark) return;
		const check = () => {
			const gap = Number.parseFloat(getComputedStyle(b).columnGap) || 0;
			const room = b.getBoundingClientRect().width;
			const m = mark.getBoundingClientRect().width;
			const need = m + gap + w.getBoundingClientRect().width;
			setFits(need <= room ? "word" : m <= room + 0.5 ? "mark" : "none");
		};
		check();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(check);
		ro.observe(b);
		ro.observe(w);
		return () => ro.disconnect();
	}, [box, word]);
	return fits;
}

/** 占一行的空标题行：整屏内容从顶边铺起、没有页头又不能被盖住时（演示模式）放在最上面。 */
export function ChromeStrip(): ReactNode {
	const v = useWindowChrome();
	return v && !v.flags.fullscreen ? (
		<div data-window-drag="" className="h-12 shrink-0" />
	) : null;
}

/** 主区顶边的标题行：页面自己没有页头时才出现，否则为空（见 `ChromeLead`）。放在 `<main>` 最前面，不占高度。 */
export function ShellChromeBar(): ReactNode {
	const bare = useSyncExternalStore(
		subscribeHeaders,
		() => headers === 0,
		() => false,
	);
	return bare ? (
		<div className="relative z-20 h-0 shrink-0">
			<ChromeBar />
		</div>
	) : null;
}

/**
 * 没有页头的整页（登录 / 配对 / 连接页、加载中）：贴着所在表面的顶边一条透明标题行，整条可拖动，给控件留出位置。
 * 父元素要是定位元素。
 */
export function ChromeBar(): ReactNode {
	const v = useWindowChrome();
	if (!v || v.flags.fullscreen) return null;
	return (
		<div
			data-window-drag=""
			data-chrome-row="bar"
			className="absolute inset-x-0 top-0 z-10 flex h-12 items-center px-2"
		>
			<LeadGap />
			<span className="min-w-0 flex-1" />
			<ChromeTail />
		</div>
	);
}

/** 自绘红绿灯的关闭按钮左缘：与原生一致（chrome.rs 的 TRAFFIC_LIGHT_X）。 */
const LIGHTS_X = 22;
/** 按钮框边长：14px 一个、间距 6（中心距 20，与原生相同）。 */
const LIGHT_BOX = 14;
/** 指针离开后多久收起（ms）：在按钮之间滑过、稍微出界时不闪。 */
const LIGHTS_LINGER = 300;

// 自绘红绿灯此刻是否唤出：侧栏品牌行据此让位（各处只有一组红绿灯，模块级状态即可）
let lightsShown = false;
const lightsSubs = new Set<() => void>();
function setLightsShown(on: boolean) {
	if (on === lightsShown) return;
	lightsShown = on;
	for (const cb of [...lightsSubs]) cb();
}
function subscribeLights(cb: () => void): () => void {
	lightsSubs.add(cb);
	return () => lightsSubs.delete(cb);
}
function useLightsShown(): boolean {
	return useSyncExternalStore(
		subscribeLights,
		() => lightsShown,
		() => false,
	);
}

/** 全屏、且壳把红绿灯交给页面画（`chrome.fullscreenLights`）时返回视图，否则 null。 */
function useFullscreenLights(): WindowChromeView | null {
	const v = useWindowChrome();
	return v?.flags.fullscreen &&
		v.chrome.controls === "native-left" &&
		v.chrome.fullscreenLights
		? v
		: null;
}

/**
 * macOS 全屏时页面自绘的红绿灯：位置与原生红绿灯相同，平时隐藏；指针进入左上角（红绿灯让位宽 × 标题行）或键盘聚焦时淡入，
 * 离开 300ms 后淡出。关闭 = 原生关闭；最小化在全屏里不可用（与系统一致，置灰）；绿灯退出全屏。
 * 热区下面只有页头的让位空白或侧栏品牌区（都不可交互），不会挡住按钮。
 */
function FullscreenLights(): ReactNode {
	const { t } = useTranslation();
	const v = useFullscreenLights();
	const shown = useLightsShown();
	const timer = useRef(0);
	const active = !!v;
	// 退出全屏或卸载时收起：下次进全屏从隐藏开始
	// biome-ignore lint/correctness/useExhaustiveDependencies: active 变化 = 进出全屏，需要复位
	useEffect(
		() => () => {
			window.clearTimeout(timer.current);
			setLightsShown(false);
		},
		[active],
	);
	if (!v) return null;
	const show = () => {
		window.clearTimeout(timer.current);
		setLightsShown(true);
	};
	const hide = () => {
		window.clearTimeout(timer.current);
		timer.current = window.setTimeout(
			() => setLightsShown(false),
			LIGHTS_LINGER,
		);
	};
	return (
		// biome-ignore lint/a11y/noStaticElementInteractions: 悬停热区只负责唤出；按钮本身可聚焦，聚焦同样唤出
		<div
			data-fullscreen-lights={shown ? "shown" : "hidden"}
			className="fixed top-0 left-0 z-50"
			style={{
				width: v.chrome.inset.left,
				height: LIGHTS_MID + LIGHTS_ROW / 2,
			}}
			onPointerEnter={show}
			onPointerLeave={hide}
			onFocus={show}
			onBlur={hide}
		>
			<div
				className={`group/lights absolute flex gap-1.5 transition-opacity duration-150 motion-reduce:transition-none ${shown ? "opacity-100" : "pointer-events-none opacity-0"}`}
				style={{ left: LIGHTS_X, top: LIGHTS_MID - LIGHT_BOX / 2 }}
			>
				<Light
					kind="close"
					label={t("window.close")}
					onClick={() => v.act("close")}
				/>
				<Light kind="minimize" label={t("window.minimize")} />
				<Light
					kind="fullscreen"
					label={t("window.exitFullscreen")}
					onClick={() => v.act("toggleFullscreen")}
				/>
			</div>
		</div>
	);
}

/** 一颗红绿灯：12px 圆点，整组悬停时显示符号；没有 `onClick` 即不可用（灰）。 */
function Light({
	kind,
	label,
	onClick,
}: {
	kind: "close" | "minimize" | "fullscreen";
	label: string;
	onClick?: () => void;
}): ReactNode {
	const color = !onClick
		? "bg-fg/20"
		: kind === "close"
			? "bg-[#ff5f57]"
			: "bg-[#28c840]";
	return (
		<button
			type="button"
			aria-label={label}
			title={label}
			disabled={!onClick}
			data-fullscreen-light={kind}
			className="inline-flex shrink-0 items-center justify-center rounded-full focus-visible:outline-2 focus-visible:outline-accent"
			style={{ width: LIGHT_BOX, height: LIGHT_BOX }}
			onClick={onClick}
		>
			<span
				className={`flex h-3 w-3 items-center justify-center rounded-full text-black/55 ring-1 ring-black/10 ring-inset ${color}`}
			>
				{onClick && (
					<svg
						viewBox="0 0 12 12"
						aria-hidden
						className="h-3 w-3 opacity-0 transition-opacity duration-100 group-hover/lights:opacity-100"
					>
						{kind === "close" ? (
							<path
								d="M4 4l4 4M8 4l-4 4"
								stroke="currentColor"
								strokeWidth="1.2"
								strokeLinecap="round"
							/>
						) : (
							<path
								d="M5.6 5.6V2.6L2.6 5.6ZM6.4 6.4V9.4L9.4 6.4Z"
								fill="currentColor"
							/>
						)}
					</svg>
				)}
			</span>
		</button>
	);
}
