/** 各分区侧栏共用的小件：行样式、标题卡图标、未读点、计数签、分组图标与可折叠分组、跳转后收起手机侧栏、分钟时钟。 */
import {
	createContext,
	type MouseEvent,
	type ReactNode,
	useCallback,
	useContext,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
	useSyncExternalStore,
} from "react";
import { useTranslation } from "react-i18next";
import {
	createPath,
	type Location,
	type NavigateFunction,
	useHref,
	useLocation,
	useNavigate,
} from "react-router";
import type { Thread } from "../../api/client";
import { useSharedClock } from "../../lib/clock";
import { indexStore } from "../../state/stores";
import { sidebarCovers, uiStore } from "../../state/ui";
import { Icon, type IconName } from "../ui/icons";
import { describeError } from "../ui/primitives";
import type { ReadQuery } from "../ui/QueryState";
import { hoverCard } from "./hover-card/target";

/**
 * 把当前页那一行（`aria-current`）滚进 `box` 的可视范围，已经看得到就不动。
 * 只滚这一个滚动区（scrollIntoView 会带动外壳）；底部让出 scroll-padding（悬浮底栏的高度）。
 */
export function revealCurrentRow(box: HTMLElement | null): void {
	const row = box?.querySelector("[aria-current=page]");
	if (!box || !row) return;
	const b = box.getBoundingClientRect();
	const r = row.getBoundingClientRect();
	const s = getComputedStyle(box);
	const top = b.top + (Number.parseFloat(s.scrollPaddingTop) || 0);
	const bottom = b.bottom - (Number.parseFloat(s.scrollPaddingBottom) || 0);
	if (r.top < top) box.scrollTop -= top - r.top;
	else if (r.bottom > bottom) box.scrollTop += r.bottom - bottom;
}

/** 侧栏里的导航行（Space、助手对话）：与线程行同高同底色。 */
export const NAV_ROW = ({ isActive }: { isActive: boolean }) =>
	`flex h-8 items-center gap-2 rounded-lg pr-2 pl-2 text-sm transition-colors duration-150 ${isActive ? "bg-[var(--sb-sel)] font-medium text-fg" : "text-fg hover:bg-[var(--sb-hover)]"}`;

/** 列表行（项目、「更多」条目、各分区首行的新建按钮）：比线程行高，图标在左。 */
export const LIST_ROW =
	"flex min-h-10 w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-fg text-sm transition-colors duration-150 hover:bg-[var(--sb-hover)]";

/** 选中态的列表行（NavLink 的 className）。 */
export const LIST_LINK = ({ isActive }: { isActive: boolean }) =>
	`${LIST_ROW} ${isActive ? "bg-[var(--sb-sel)] font-medium" : ""}`;

/**
 * 分区滚动区：底部让出悬浮底栏的高度（`--tabbar-h`，侧栏外壳设置）再留 1rem，最后一行能滚到胶囊上方；
 * scroll-padding 同步让出这段，Tab 聚焦与 scrollIntoView 把行停在胶囊上方而不是压在胶囊底下。
 * 桌面上列表在胶囊后面淡出，胶囊下缘不再露出半行（手机的原生底栏自己带模糊，不加）。
 */
export const PANE_SCROLL =
	"min-[840px]:[mask-image:linear-gradient(to_top,transparent_calc(var(--tabbar-h,0px)*0.4),#000_calc(var(--tabbar-h,0px)*1.15))] min-h-0 flex-1 overflow-y-auto px-2 pt-1 pb-[calc(var(--tabbar-h,0px)+1rem)] scroll-pb-[calc(var(--tabbar-h,0px)+0.5rem)]";

/** 标题卡图标：外观同 `TitleGlyph`，但字形放在伪元素里，不进链接的 textContent。 */
export function CardGlyph({
	icon,
	bare = false,
}: {
	icon: string;
	/** 放在别的方块图里：不带自己的底框，大一号 */
	bare?: boolean;
}): ReactNode {
	return (
		<span
			aria-hidden
			data-glyph={icon}
			className={`${bare ? "text-lg" : "title-glyph h-4 w-4 rounded-xs text-[11px]"} inline-flex shrink-0 items-center justify-center leading-none before:content-[attr(data-glyph)]`}
		/>
	);
}

/** 与线程行同款的未读点。 */
export function UnreadDot(): ReactNode {
	const { t } = useTranslation();
	return (
		<span
			role="img"
			className="mr-0.5 h-[7px] w-[7px] shrink-0 rounded-full bg-accent ring-[3px] ring-accent/20"
			aria-label={t("sidebar.unread")}
		/>
	);
}

/** 侧栏、弹层等窄处的读取失败：一行小字加「重试」（放不下 `LoadError` 的整块提示）；已有上次的内容时不出现。 */
export function PaneLoadError({
	query,
}: {
	query: ReadQuery<unknown>;
}): ReactNode {
	const { t } = useTranslation();
	if (!query.error || query.data !== undefined) return null;
	return (
		<div
			role="alert"
			title={describeError(query.error, t)}
			className="flex items-start gap-2 px-3 py-1 text-err text-xs"
		>
			<span className="min-w-0 flex-1 break-words">
				{t("loadState.failed")}
			</span>
			<button
				type="button"
				className="shrink-0 font-medium text-fg hover:underline"
				onClick={() => void query.refetch()}
			>
				{t("loadState.retry")}
			</button>
		</div>
	);
}

export function CountPill({ n }: { n: number }): ReactNode {
	return (
		<span className="inline-grid h-[18px] min-w-5 shrink-0 place-items-center rounded-sm border border-fg/12 px-1.5 font-semibold text-2xs text-muted tabular-nums leading-none">
			{n}
		</span>
	);
}

export function GroupIcon({ name }: { name: IconName }): ReactNode {
	return (
		<Icon name={name} size={14} aria-hidden className="shrink-0 text-faint" />
	);
}

/** 侧栏里跳转之后：抽屉 / 下沉侧栏收起；medium 的推入式侧边栏保持用户的开关选择。 */
export function closeOnCompact(): void {
	if (sidebarCovers()) uiStore.getState().setSidebar(false);
}

// 列表链接只用站内绝对路径。每个分区只订阅一次路由，按路径通知旧、新选中行；
// 同一线程在「需要你」和项目下可同时出现。只在布局提交时切换，不能提前暴露 transition 的目标。
class RowLinks {
	private readonly listeners = new Map<string, Set<() => void>>();
	private current: string;
	path: string;
	navigate: NavigateFunction;
	readonly base: string;

	constructor(location: Location, navigate: NavigateFunction, base: string) {
		this.current = location.pathname.toLowerCase();
		this.path = createPath(location);
		this.navigate = navigate;
		this.base = base;
	}

	private notify(pathname: string) {
		// 同 NavLink 的非 end 匹配：完整路径或以 / 为界的父路径。
		for (
			let end = pathname.length;
			end > 0;
			end = pathname.lastIndexOf("/", end - 1)
		) {
			const set = this.listeners.get(pathname.slice(0, end));
			if (set) for (const fn of set) fn();
		}
	}

	commit(location: Location, navigate: NavigateFunction) {
		this.navigate = navigate;
		this.path = createPath(location);
		const prev = this.current;
		this.current = location.pathname.toLowerCase();
		if (prev === this.current) return;
		this.notify(prev);
		this.notify(this.current);
	}

	/** `end`：只认完整路径（同 NavLink 的 `end`，容许末尾的 `/`），子路径不算选中。 */
	matches(key: string, end = false) {
		if (this.current === key) return true;
		if (!this.current.startsWith(key) || this.current[key.length] !== "/")
			return false;
		return !end || this.current.length === key.length + 1;
	}

	subscribe(key: string, fn: () => void) {
		const set = this.listeners.get(key) ?? new Set();
		this.listeners.set(key, set);
		set.add(fn);
		return () => {
			set.delete(fn);
			if (!set.size) this.listeners.delete(key);
		};
	}
}

export const PaneLinksContext = createContext<RowLinks | null>(null);

export function PaneLinks({ children }: { children: ReactNode }) {
	const location = useLocation();
	const navigate = useNavigate();
	const base = useHref("/").replace(/\/$/, "");
	const [links] = useState(() => new RowLinks(location, navigate, base));
	useLayoutEffect(() => {
		links.commit(location, navigate);
	}, [links, location, navigate]);
	return (
		<PaneLinksContext.Provider value={links}>
			{children}
		</PaneLinksContext.Provider>
	);
}

/**
 * 站内导航只接管普通的左键单击：已被处理、非左键、带组合键（新标签 / 新窗口 / 下载）或另有 target 的点击交给浏览器原生行为。
 */
export function isPlainClick(event: MouseEvent<HTMLAnchorElement>): boolean {
	return !(
		event.defaultPrevented ||
		event.button !== 0 ||
		event.metaKey ||
		event.ctrlKey ||
		event.shiftKey ||
		event.altKey ||
		(event.currentTarget.target && event.currentTarget.target !== "_self")
	);
}

export function usePaneLink(to: string, end = false) {
	const links = useContext(PaneLinksContext);
	if (!links) throw new Error("usePaneLink requires PaneLinks");
	const key = to.toLowerCase();
	const isActive = useSyncExternalStore(
		useCallback((fn) => links.subscribe(key, fn), [links, key]),
		() => links.matches(key, end),
	);
	return {
		links,
		isActive,
		anchor: {
			href: links.base + to,
			"aria-current": isActive ? ("page" as const) : undefined,
			onClick(event: MouseEvent<HTMLAnchorElement>) {
				closeOnCompact();
				if (!isPlainClick(event)) return;
				event.preventDefault();
				links.navigate(to, { replace: links.path === to });
			},
		},
	};
}

/** 相对时间的基准时刻：共享全局 60s 可见性时钟（后台暂停、非当前侧栏分区不订阅）。 */
export function useNow(active = true): number {
	return useSharedClock(60_000, active);
}

const inactive = () => () => {};

/** 首批索引到达后，离屏分区保留上次显示的快照，重新激活时直接取最新索引。
 * 有筛选条件的列表只因相关补丁更新：新旧两侧都要看，移出分区也应更新。
 */
export function useActiveThreads(
	active: boolean,
	includes?: (th: Thread) => boolean,
): Record<string, Thread> {
	const initial = indexStore.getState();
	const last = useRef(initial.loaded ? initial.threads : null);
	const live = active || !last.current;
	const source = useMemo(() => {
		// 只有订阅期间连续收到的补丁才可跳过；换 Bot、全量替换、漏过推送都取新快照。
		let seen = indexStore.getState().threads;
		let snapshot = seen;
		return {
			subscribe(onChange: () => void) {
				return indexStore.subscribe((next, prev) => {
					if (next.threads === prev.threads) return;
					if (
						includes &&
						prev.loaded &&
						seen === prev.threads &&
						next.threadPatch &&
						next.threadPatch !== prev.threadPatch &&
						!next.threadPatch.some((id) => {
							const a = prev.threads[id];
							const b = next.threads[id];
							return a !== b && ((a && includes(a)) || (b && includes(b)));
						})
					) {
						seen = next.threads;
						return;
					}
					onChange();
				});
			},
			read() {
				if (!active && last.current) return last.current;
				const { threads, loaded } = indexStore.getState();
				if (threads !== seen) {
					seen = threads;
					snapshot = threads;
				}
				if (loaded) last.current = snapshot;
				return snapshot;
			},
		};
	}, [active, includes]);
	return useSyncExternalStore(live ? source.subscribe : inactive, source.read);
}

/**
 * 分组：标题行可折叠，箭头都在标题之后、计数签之前。主分组（置顶、项目）展开时箭头悬停才显现；
 * `fold` 分组（未活动、稍后提醒、已归档）箭头常驻、默认收起。箭头不放在行首：行首那一列是线程行的状态图标，
 * 空闲线程是一个 ✓，向下的箭头和它叠在同一列里分不清。
 * 计数签贴行尾、右缘距侧栏内容边 8px，与导航行（`NAV_ROW` 的 pr-2）和线程行行尾对齐。
 */
export function Group({
	title,
	icon,
	children,
	defaultOpen = true,
	open: openProp,
	onOpenChange,
	action,
	count,
	fold,
	projectId,
}: {
	title: string;
	icon: ReactNode;
	children: ReactNode | (() => ReactNode);
	defaultOpen?: boolean;
	/** 受控展开（已归档按展开与否决定是否拉取） */
	open?: boolean;
	onOpenChange?: (open: boolean) => void;
	action?: ReactNode;
	count?: number;
	fold?: boolean;
	/** 项目分组：标题行悬停时出该项目的卡片 */
	projectId?: string;
}): ReactNode {
	const [inner, setInner] = useState(defaultOpen);
	const open = openProp ?? inner;
	const toggle = () => {
		setInner(!open);
		onOpenChange?.(!open);
	};
	const caret = open ? "chevronDown" : "chevronRight";
	return (
		<div className={fold ? "" : "mb-2"}>
			<div
				className={`group/head flex items-center gap-1 rounded-lg pr-1 ${fold ? "transition-colors duration-150 hover:bg-[var(--sb-hover)]" : ""}`}
			>
				<button
					type="button"
					{...(projectId ? hoverCard("project", projectId) : {})}
					className={`flex min-w-0 flex-1 items-center gap-2 pr-1 pl-2.5 text-left font-semibold text-muted text-xs hover:text-fg ${fold ? "h-8" : "h-[30px]"}`}
					onClick={toggle}
					aria-expanded={open}
				>
					{icon}
					<span className="min-w-0 flex-1 truncate">{title}</span>
					<Icon
						name={caret}
						size={11}
						aria-hidden
						className={`shrink-0 text-ghost transition-opacity duration-150 ${open && !fold ? "opacity-0 group-focus-within/head:opacity-100 group-hover/head:opacity-100" : ""}`}
					/>
					{count !== undefined && <CountPill n={count} />}
				</button>
				{action}
			</div>
			{open && (
				<div className="flex flex-col pb-1">
					{typeof children === "function" ? children() : children}
				</div>
			)}
		</div>
	);
}
