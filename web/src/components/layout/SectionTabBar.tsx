/**
 * 底栏（M9.6，全端同一个）：线程 / 助手 / 项目 / 更多。点一项 = 切分区（侧栏内容与主区路由一起换，导航到该分区记住的路径）；
 * 手机下沉侧栏里点后侧栏保持打开，再点一次已选中的分区收起侧栏。选中项是强调色文字 + 一块滑动底板（四等分，按序号定位，
 * 200ms `--ease`，与分区轨道同步；减少动效时由全局规则压掉过渡）。
 * 助手项是 Bots 分区：固定「Bots」+ sparkle，不再取主 Bot（全局助手）的名字与头像（分区里有多个 Bot，各自的身份在侧栏的 Bot 选择条上）；
 * 任一助手对话未读时带未读点。
 * 「更多」项在连接不是 open 时带状态点。
 * 底栏悬浮在分区内容之上（绝对定位贴侧栏底边）：列表照常滚到它下面、从玻璃胶囊后面透出来，不再被一条实底截断；
 * 各分区滚动区底部按 `--tabbar-h`（`tabBarHeight`，由侧栏外壳设置）留白，最后一行能滚到胶囊上方。
 * 胶囊两种场合都是玻璃（`.glass`，自带模糊）：`tone="glass"` 是手机下沉侧栏层，底部让出安全区；`inset` 是列侧栏 / 双段抽屉，
 * `safeBottom` 时再让出底部安全区。外层不接收指针（胶囊两侧露出的列表仍可点）。底栏不带 `data-window-drag`（不能拖动窗口）。
 * iOS 原生底栏（`lib/native-tab-bar.ts`，只在 `tone="glass"`）：量好胶囊的视口矩形，连同四项、选中项、深浅、强调色
 * 与角标整份交给控制器（`setSpec`，内容变了才真正发）；原生浮在 WebView 之上（玻璃折射下面的侧栏列表），
 * 原生看得见时网页胶囊换成 `opacity-0` 并对读屏与 Tab 隐藏，但仍可命中（遮挡探测靠它）；被菜单、弹层盖住时原生让位、
 * 网页胶囊顶上。原生点击经 `host.onTabBar` 回来，走与网页按钮同一个 `switchSection`；卸载时撤掉原生栏。
 * `tone="rail"`：iPhone Duo 竖栏（`Rail.tsx`）里的网页版本（壳没有原生竖栏时）：同样四项竖着排成一根玻璃胶囊，跟在竖栏的
 * 页头按钮下面；此时侧栏里不再放底栏，原生底栏随之撤掉。四项的数据（`useSectionTabs`）与
 * 点按（`useSectionTap`）也给原生竖栏用。底栏原本是「换侧栏里的列表」：手机下沉侧栏收着时点竖栏的一项 = 先展开侧栏、
 * 再切到该分区（主区照常跳到它上次停留的页面），等同于打开侧栏后点侧栏里的底栏；侧栏开着时与侧栏里的底栏一样
 * （换分区，再点当前分区收起）。列侧栏常驻（内屏横放）时侧栏本来就看得见，也与侧栏里的底栏一样。
 */
import {
	type ReactNode,
	useCallback,
	useContext,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { flushSync } from "react-dom";
import { useTranslation } from "react-i18next";
import { useLocation } from "react-router";
import {
	actionById,
	effectiveCombos,
	SECTION_ACTIONS,
	useKeymap,
} from "../../lib/actions";
import { host, type NativeTabBarSpec } from "../../lib/host";
import { toHexColor } from "../../lib/host-chrome";
import {
	buildTabBarSpec,
	hasNativeTabBar,
	nativeTabBar,
	useNativeTabBarShown,
} from "../../lib/native-tab-bar";
import {
	SECTION_LABEL_KEYS,
	SECTION_ORDER,
	type SectionId,
	sectionOf,
} from "../../lib/sections";
import { formatCombo } from "../../lib/shortcuts";
import { followPlacement } from "../../lib/viewport";
import { useConnection, useIndex } from "../../state/stores";
import { uiStore, useUi } from "../../state/ui";
import { useWaitingQueue } from "../attention/waiting-queue";
import { StatusDot } from "../ui/data";
import { Icon, type IconName } from "../ui/icons";
import {
	isPageSidebar,
	isSinkLayout,
	preloadSection,
	SectionPreview,
	useSection,
	useSwitchSection,
} from "./useSection";

export const ICONS = {
	threads: "chats",
	assistant: "sparkle",
	projects: "folder",
	more: "more",
} as const satisfies Record<SectionId, IconName>;

/** 胶囊高度与上下外边距：与下面 `outer` 的类名一致，供侧栏外壳设 `--tabbar-h`。 */
const PILL = "52px";
export function tabBarHeight(
	tone: "glass" | "inset",
	safeBottom: boolean,
): string {
	const bottom =
		tone === "glass"
			? "max(var(--safe-bottom), 0.5rem)"
			: safeBottom
				? "calc(0.5rem + var(--safe-bottom))"
				: "0.5rem";
	return `calc(${PILL} + 0.375rem + ${bottom})`;
}

type Frame = NativeTabBarSpec["frame"];

const TAB_DOT =
	"absolute -top-0.5 -right-1 h-[7px] w-[7px] rounded-full bg-accent ring-2 ring-[var(--panel)]";

/** 保留两位小数：亚像素抖动不算矩形变了。 */
const round2 = (v: number) => Math.round(v * 100) / 100;

/** 底栏四项的数据（网页底栏、原生底栏、原生竖栏共用）。 */
export function useSectionTabs() {
	const { t } = useTranslation();
	const section = useSection();
	const conn = useConnection((s) => s.status);
	const assistantUnread = useIndex((s) => {
		for (const id in s.threads) {
			const th = s.threads[id];
			if (th?.kind === "assistant" && th.unread && !th.archivedAt) return true;
		}
		return false;
	});
	// 收件箱那一行在「线程」「Bot」两个分区里；看不到它的分区才在「线程」上点小点
	const waiting =
		useWaitingQueue().length > 0 &&
		section !== "threads" &&
		section !== "assistant";
	const labels = useMemo<Record<SectionId, string>>(
		() => ({
			threads: t(SECTION_LABEL_KEYS.threads),
			assistant: t(SECTION_LABEL_KEYS.assistant),
			projects: t(SECTION_LABEL_KEYS.projects),
			more: t(SECTION_LABEL_KEYS.more),
		}),
		[t],
	);
	return {
		section,
		labels,
		conn,
		/** 「更多」上状态点的色调（连接不是 open 时显示）。 */
		connTone: conn === "unauthorized" ? ("err" as const) : ("warn" as const),
		assistantUnread,
		waiting,
	};
}

/**
 * 点一项分区。`rail`（竖栏）且手机下沉侧栏收着时先展开再导航：侧栏的历史标记要压在原页面上、新页面压在标记之上
 * （flushSync 让打开时压标记的副作用在导航前跑完）。反过来的话标记落在新页面那条记录上，分区页的重定向
 * （`/assistant` → `/assistant/<id>`，replace）会把它连同标记一起改写掉。其余情况与侧栏里的底栏一样（再点当前分区收起）。
 */
export function useSectionTap(rail: boolean): (key: SectionId) => void {
	const switchSection = useSwitchSection();
	const { pathname } = useLocation();
	return useCallback(
		(key: SectionId) => {
			if (rail && isPageSidebar()) {
				const ui = uiStore.getState();
				const at = ui.phoneSection ?? sectionOf(pathname);
				if (ui.sidebarOpen && at === key) return ui.setSidebar(false);
				ui.setPhoneSection(key);
				ui.setSidebar(true);
				return;
			}
			if (rail && isSinkLayout() && !uiStore.getState().sidebarOpen) {
				flushSync(() => uiStore.getState().setSidebar(true));
				switchSection(key);
				return;
			}
			switchSection(key, { toggleSink: true });
		},
		[rail, switchSection, pathname],
	);
}

export function SectionTabBar({
	tone,
	safeBottom = false,
}: {
	tone: "glass" | "inset" | "rail";
	safeBottom?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const { section, labels, conn, connTone, assistantUnread, waiting } =
		useSectionTabs();
	const rail = tone === "rail";
	const map = useKeymap();
	const tap = useSectionTap(rail);
	const picked = useUi((s) => s.phoneSection);
	const preview = useContext(SectionPreview);
	const selected = picked ?? preview ?? section;
	const index = SECTION_ORDER.indexOf(selected);
	// 浏览器与 Android 没有原生底栏，不读布局、取色或订阅尺寸变化。
	const sink = tone === "glass" && hasNativeTabBar;
	const shown = useNativeTabBarShown();
	const hidden = sink && shown;
	const slotRef = useRef<HTMLDivElement>(null);
	const inkRef = useRef<HTMLSpanElement>(null);
	const [frame, setFrame] = useState<Frame | null>(null);
	const [paint, setPaint] = useState<{
		dark: boolean;
		accent: string | null;
	} | null>(null);

	// 胶囊矩形：侧栏层不随卡片移动，与开合无关；位置或尺寸变了就重量（安全区可能晚到），值没变不 set
	useLayoutEffect(() => {
		const el = slotRef.current;
		if (!sink || !el) return;
		const measure = () => {
			const r = el.getBoundingClientRect();
			const next = {
				x: round2(r.left),
				y: round2(r.top),
				width: round2(r.width),
				height: round2(r.height),
			};
			setFrame((prev) =>
				prev &&
				prev.x === next.x &&
				prev.y === next.y &&
				prev.width === next.width &&
				prev.height === next.height
					? prev
					: next,
			);
		};
		return followPlacement(el, measure);
	}, [sink]);

	// 深浅与强调色：跟随 <html> 的属性（主题、强调色变量）与系统明暗。强调色读不带过渡的隐藏探针，
	// 不读选中按钮（它有 150ms 颜色过渡，换主题的那一刻读到的是旧色）
	useLayoutEffect(() => {
		if (!sink) return;
		const root = document.documentElement;
		const read = () => {
			const dark = root.dataset.theme === "dark";
			const ink = inkRef.current;
			const accent = ink ? toHexColor(getComputedStyle(ink).color) : null;
			setPaint((p) =>
				p && p.dark === dark && p.accent === accent ? p : { dark, accent },
			);
		};
		read();
		const mo = new MutationObserver(read);
		mo.observe(root, {
			attributes: true,
			attributeFilter: ["data-theme", "data-accent", "class"],
		});
		const mq = window.matchMedia?.("(prefers-color-scheme: dark)");
		mq?.addEventListener("change", read);
		return () => {
			mo.disconnect();
			mq?.removeEventListener("change", read);
		};
	}, [sink]);

	useEffect(() => {
		if (!sink || !frame || !paint || frame.width <= 0 || frame.height <= 0)
			return;
		nativeTabBar.setSpec(
			buildTabBarSpec({
				labels,
				selected: section,
				frame,
				dark: paint.dark,
				accent: paint.accent,
				assistant: { image: null, glyph: null, unread: assistantUnread },
				waiting,
				conn: conn === "open" ? null : connTone,
			}),
		);
	}, [
		sink,
		frame,
		paint,
		labels,
		section,
		assistantUnread,
		waiting,
		conn,
		connTone,
	]);

	// 离开手机布局、壳的加载 / 错误页：撤掉原生栏
	useEffect(
		() => (sink ? () => nativeTabBar.setSpec(null) : undefined),
		[sink],
	);

	// 原生点击：与网页按钮同一调用（点已选中项在下沉侧栏里收起）
	useEffect(
		() =>
			sink
				? host.onTabBar((id) => {
						const s = SECTION_ORDER.find((k) => k === id);
						if (s) tap(s);
					})
				: undefined,
		[sink, tap],
	);

	const outer =
		tone === "glass"
			? "px-3 pt-1.5 pb-[max(var(--safe-bottom),0.5rem)]"
			: `px-2 pt-1.5 ${safeBottom ? "pb-[calc(0.5rem+var(--safe-bottom))]" : "pb-2"}`;
	return (
		<nav
			aria-label={t("tabBar.label")}
			data-testid="section-tabbar"
			data-tone={tone}
			className={
				rail
					? "pointer-events-none flex shrink-0 justify-center"
					: `pointer-events-none absolute inset-x-0 bottom-0 z-10 ${outer}`
			}
		>
			{sink && <span ref={inkRef} hidden className="text-accent-ink" />}
			<div
				ref={slotRef}
				data-tabbar-slot
				aria-hidden={hidden || undefined}
				className={`${hidden ? "opacity-0" : "glass"} pointer-events-auto rounded-full p-1 ${rail ? "h-[232px] w-[52px]" : "h-[52px]"}`}
			>
				<div
					className={`relative grid h-full ${rail ? "grid-rows-4" : "grid-cols-4"}`}
				>
					<span
						aria-hidden
						data-testid="section-tabbar-plate"
						className={`absolute top-0 left-0 rounded-full bg-[var(--sb-sel)] transition-[translate] duration-200 ease-[var(--ease)] ${rail ? "h-1/4 w-full" : "h-full w-1/4"}`}
						style={
							rail
								? { translate: `0 ${index * 100}%` }
								: { translate: `${index * 100}%` }
						}
					/>
					{SECTION_ORDER.map((key) => {
						const on = key === selected;
						const label = labels[key];
						const combo = effectiveCombos(
							actionById(SECTION_ACTIONS[key]),
							map,
						)[0];
						return (
							<button
								key={key}
								type="button"
								data-tab={key}
								tabIndex={hidden ? -1 : undefined}
								aria-current={on ? "true" : undefined}
								title={
									combo
										? t("sections.tabTitle", {
												label,
												keys: formatCombo(combo),
											})
										: label
								}
								onPointerEnter={() => preloadSection(key)}
								onFocus={() => preloadSection(key)}
								onClick={() => tap(key)}
								className={`relative z-10 flex min-h-11 min-w-0 flex-col items-center justify-center gap-0.5 rounded-full text-2xs leading-none transition-colors duration-150 ${on ? "font-semibold text-accent-ink" : "font-medium text-muted hover:text-fg"}`}
							>
								<span className="relative inline-flex">
									<Icon
										name={ICONS[key]}
										size={20}
										weight={on ? "fill" : "regular"}
										aria-hidden
									/>
									{key === "threads" && waiting && (
										<span
											role="img"
											data-testid="tabbar-waiting"
											aria-label={t("attention.tab")}
											className={TAB_DOT}
										/>
									)}
									{key === "assistant" && assistantUnread && (
										<span
											role="img"
											data-testid="tabbar-unread"
											aria-label={t("sidebar.unread")}
											className={TAB_DOT}
										/>
									)}
									{key === "more" && conn !== "open" && (
										<span
											data-testid="tabbar-conn"
											className="absolute -top-0.5 -right-1 inline-flex"
										>
											<StatusDot
												tone={connTone}
												label={t(`connection.${conn}`)}
											/>
										</span>
									)}
								</span>
								<span className="max-w-full truncate px-1">{label}</span>
							</button>
						);
					})}
				</div>
			</div>
		</nav>
	);
}
