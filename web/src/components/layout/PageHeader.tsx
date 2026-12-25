/**
 * 列表类页面（收件箱、项目、统计、算力、Boxes、Artifacts、助手的电脑…）共用的页头。
 * - 浏览器、桌面、Android 与没有原生页头的 iOS 壳：48px 一行（侧栏开关、图标 + 标题或面包屑、动作、窗口控件）。
 * - iOS 26+ 的 App 手机布局（{@link useNativePage}）：换成与线程页同一套悬浮骨架 `CompactHeader`，由原生 Liquid Glass 接管。
 *   `nav` 是给它的纯数据：左钮（侧栏或返回）、标题与第二行、右侧图标钮、标题菜单。内容铺到状态栏下面，
 *   滚动区第一个孩子放 {@link PageTop} 让出页头高度，原来在页头里的标签页、分段也交给它、留在页面里；
 *   正文不整页滚动的页面用 `flow`，页头照常占一行。
 *
 * 原生点击回到网页时没有用户手势：弹软键盘、选文件这类动作不能放进 `tools` / `menu`，要留在页面里的网页按钮上
 * （复制用 `native.copy`，由原生直接写剪贴板）。
 */
import { type ReactNode, useLayoutEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import type { NativeIcon, NativeSeg } from "../../lib/host";
import { SF_ICON, useNativeHeaderAvailable } from "../../lib/native-header";
import { useRail } from "../../lib/rail";
import {
	useBreakpoint,
	useSafeTop,
	useViewportSegments,
} from "../../lib/viewport";
import {
	uiStore,
	usePageChromeLeft,
	useSidebarToggleShown,
} from "../../state/ui";
import { CompactHeader, type HeaderTool } from "../thread/CompactHeader";
import { COMPACT_HEADER_VEIL } from "../thread/ThreadHeader";
import { Icon, type IconName } from "../ui/icons";
import { IconButton, type MenuItem } from "../ui/primitives";
import { ChromeLead, WindowControls } from "./WindowControls";

/** 悬浮页头一行的高度（px）：46px 胶囊 + 8px 下边距；没有安全区时上面再留 8px。 */
const ROW = 54;

/** 原生页头要的纯数据；菜单不能为空（原生标题胶囊点开就是它）。 */
export interface PageNav {
	/** 页面（或它说的对象）的标识：换了就收起标题菜单；字符集同 `valid_header_key` */
	id: string;
	/** 不给时只有左右两侧的钮（首页） */
	title?: string;
	/** 标题前的小图标；`nativeIcon` 是原生画的那一份 */
	glyph?: ReactNode;
	nativeIcon?: NativeIcon | ((dark: boolean) => NativeIcon | undefined);
	/** 从列表进来的详情页：左钮是返回，去这个地址或执行这个回调；不给时左钮开侧栏 */
	back?: string | (() => void);
	/** 标题下的一行小字 */
	meta?: NativeSeg[];
	tools?: HeaderTool[];
	menu?: MenuItem[][];
	/** 右边自己画、自己登记的钮（线程面板的视图菜单） */
	trailing?: ReactNode;
}

/** 这一页的页头是否换成 iOS 悬浮骨架：有原生页头的 App、手机布局、单段视口、没有系统竖栏。 */
export function useNativePage(): boolean {
	const available = useNativeHeaderAvailable();
	const compact = useBreakpoint() === "compact";
	const segments = useViewportSegments();
	const rail = useRail();
	return available && compact && segments === null && rail === null;
}

/** 悬浮骨架本身；调用方保证 {@link useNativePage} 为真。 */
export function NativePageHeader({
	nav,
	flow = false,
	bleed = true,
}: {
	nav: PageNav;
	flow?: boolean;
	/** 由它撤掉外壳的顶部安全区；线程页自己已撤，里面的面板给 false */
	bleed?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const safeTop = useSafeTop();
	const ref = useRef<HTMLDivElement>(null);
	// 页头自己让出顶部安全区：外壳的那一份撤掉（同线程页）
	useLayoutEffect(() => {
		const main = bleed && ref.current?.closest("main");
		if (!main) return;
		main.dataset.safeBleed = "";
		return () => {
			delete main.dataset.safeBleed;
		};
	}, [bleed]);
	const { back, nativeIcon, meta = [] } = nav;
	return (
		<div
			ref={ref}
			className={
				flow ? "relative z-20 shrink-0" : "absolute inset-x-0 top-0 z-20"
			}
		>
			<CompactHeader
				id={nav.id}
				testId="page-header"
				titleTestId="page-title"
				safeTop={safeTop}
				veil={COMPACT_HEADER_VEIL}
				title={nav.title}
				glyph={nav.glyph}
				meta={meta.map((s) => (
					<span key={s.text} className="min-w-0 truncate">
						{s.text}
					</span>
				))}
				groups={
					// 左钮成了返回的页面：侧栏从标题菜单打开
					typeof back === "string"
						? [
								...(nav.menu ?? []),
								[
									{
										key: "sidebar",
										icon: "sidebar",
										label: t("nav.sidebar"),
										onSelect: () => uiStore.getState().toggleSidebar(),
									},
								],
							]
						: nav.menu
				}
				tools={nav.tools}
				trailing={nav.trailing}
				native={({ dark }) => ({
					icon:
						typeof nativeIcon === "function" ? nativeIcon(dark) : nativeIcon,
					meta,
				})}
				back={
					back === undefined
						? undefined
						: {
								label: t("common.back"),
								onSelect: () =>
									typeof back === "string" ? navigate(back) : back(),
							}
				}
			/>
		</div>
	);
}

/** 悬浮页头盖住滚动区顶部的高度（px）；其它宿主为 0。滚动区里有锚点跳转的给它作 `scrollPaddingTop`。 */
export function usePageTopInset(): number {
	const native = useNativePage();
	const safeTop = useSafeTop();
	return native ? (safeTop || 8) + ROW : 0;
}

/** 滚动区的第一个孩子：悬浮页头盖在内容上时让出它的高度；`children`（标签页、分段）只在这时显示，其它宿主它们在页头里。 */
export function PageTop({ children }: { children?: ReactNode }): ReactNode {
	const inset = usePageTopInset();
	if (inset === 0) return null;
	return (
		<>
			<div aria-hidden className="shrink-0" style={{ height: inset }} />
			{children && <div className="mb-3 flex justify-center">{children}</div>}
		</>
	);
}

export function PageHeader({
	icon,
	title,
	heading,
	actions,
	nav,
	flow = false,
}: {
	icon: IconName;
	title: string;
	/** 代替「图标 + 标题」的标题区（面包屑、标签页） */
	heading?: ReactNode;
	actions?: ReactNode;
	/** 与 `title` / `icon` 不同的部分才需要给 `title`、`glyph` */
	nav: PageNav;
	flow?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const native = useNativePage();
	const bp = useBreakpoint();
	const sidebarToggle = useSidebarToggleShown();
	// 桌面 App 无系统标题栏：页头可拖动，两端按需放窗口控件
	const chromeLeft = usePageChromeLeft();
	if (native)
		return (
			<NativePageHeader
				flow={flow}
				nav={{
					title,
					glyph: (
						<Icon
							name={icon}
							size={14}
							aria-hidden
							className="shrink-0 text-muted"
						/>
					),
					nativeIcon: { symbol: SF_ICON[icon] ?? "circle" },
					...nav,
				}}
			/>
		);
	return (
		<header
			data-window-drag=""
			className="flex h-12 shrink-0 items-center gap-2 border-border border-b px-3"
		>
			<ChromeLead show={chromeLeft} />
			{sidebarToggle && (
				<IconButton
					icon={bp === "expanded" ? "sidebar" : "menu"}
					label={t("nav.sidebar")}
					data-sidebar-toggle=""
					onClick={() => uiStore.getState().toggleSidebar()}
				/>
			)}
			{heading ?? (
				<>
					<Icon name={icon} size={16} className="shrink-0 text-faint" />
					<h1 className="min-w-0 truncate font-semibold text-sm">{title}</h1>
				</>
			)}
			<span className="min-w-0 flex-1" />
			{actions}
			<WindowControls side="right" className="-mr-1" />
		</header>
	);
}
