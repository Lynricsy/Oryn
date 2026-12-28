/**
 * Bot 对话和群聊共用的右侧栏骨架：台面页头（`RailHead`）、分页、点开的一层（`RailLayer`）。
 * 内容由 `assistant/BotRail` 与 `room/RoomRail` 给。点开一层时下面那页保持挂载，返回后滚动位置和焦点都在原处。
 */
import {
	createContext,
	type ReactNode,
	type RefObject,
	useCallback,
	useContext,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useBackGuard } from "../../lib/back-guard";
import { ChromeLead, ChromeTail } from "../layout/WindowControls";
import { Icon, type IconName } from "../ui/icons";
import { RailHead } from "./RailHead";
import "./rail.css";

/** 开着的那一层自己的返回（写到一半时它会先问）；Esc 与返回手势也走它。 */
const LayerBack = createContext<RefObject<(() => void) | null> | null>(null);

export interface RailTab<T extends string> {
	id: T;
	label: string;
	icon: IconName;
	/** 有没看过的新内容 */
	news?: boolean;
}

export interface RailProps<T extends string> {
	label: string;
	testId: string;
	/** 台面上有几个形象 */
	count: number;
	/** 手机：左上角是「返回对话」 */
	compact: boolean;
	stage: (still: boolean) => ReactNode;
	face: ReactNode;
	title: ReactNode;
	line: ReactNode;
	tabs: readonly RailTab<T>[];
	tab: T;
	onTab: (tab: T) => void;
	tabsLabel: string;
	expandLabel: string;
	/** 顶上左、右两侧的按钮 */
	lead?: ReactNode;
	actions: ReactNode;
	/** 点开的一层；`null` 时是分页 */
	layer: ReactNode;
	onLayerClose: () => void;
	/** 整页显示时给：返回手势先退出开着的那一层，再离开侧栏 */
	onExit?: (() => void) | undefined;
	children: ReactNode;
}

export function Rail<T extends string>({
	label,
	testId,
	count,
	compact,
	stage,
	face,
	title,
	line,
	tabs,
	tab,
	onTab,
	tabsLabel,
	expandLabel,
	lead,
	actions,
	layer,
	onLayerClose,
	onExit,
	children,
}: RailProps<T>): ReactNode {
	const scroller = useRef<HTMLDivElement>(null);
	const body = useRef<HTMLDivElement>(null);
	const [still, setStill] = useState(false);
	const onFolded = useCallback((v: boolean) => setStill(v), []);
	const at = Math.max(
		0,
		tabs.findIndex((x) => x.id === tab),
	);
	const prev = useRef(at);
	useEffect(() => {
		prev.current = at;
	}, [at]);
	// 点开一层时记住从哪里点的，返回后焦点回到那里
	const open = Boolean(layer);
	const layerBack = useRef<(() => void) | null>(null);
	const closeLayer = () => (layerBack.current ?? onLayerClose)();
	useBackGuard(onExit !== undefined, () => (open ? closeLayer() : onExit?.()));
	const from = useRef<HTMLElement | null>(null);
	const page = useRef<HTMLDivElement>(null);
	const wasOpen = useRef(false);
	const seen = useRef<Element | null>(null);
	useLayoutEffect(() => {
		if (open === wasOpen.current) return;
		wasOpen.current = open;
		if (open) from.current = seen.current as HTMLElement | null;
		else from.current?.focus({ preventScroll: true });
	}, [open]);

	return (
		<section
			className="rail"
			aria-label={label}
			data-testid={testId}
			data-compact={compact ? "" : undefined}
			onKeyDown={(e) => {
				if (e.key !== "Escape" || !open || e.defaultPrevented) return;
				// 从这里打开的弹窗挂在别处，事件仍会冒到这里；它自己处理
				if (!e.currentTarget.contains(e.target as Node)) return;
				if (e.nativeEvent.isComposing) return;
				e.stopPropagation();
				closeLayer();
			}}
		>
			<div
				ref={page}
				className="flex min-h-0 flex-1 flex-col"
				inert={open}
				onFocusCapture={(e) => {
					seen.current = e.target;
				}}
			>
				{/* 这一行自己不接指针，拖动落在下面的页头上 */}
				<div className="rail-top" data-window-drag="">
					{lead}
					<span className="flex-1" />
					{actions}
				</div>
				<div ref={scroller} className="rail-scroll" data-testid="rail-scroll">
					<RailHead
						scroller={scroller}
						body={body}
						count={count}
						compact={compact}
						tab={tab}
						stage={stage(still || open)}
						face={face}
						title={title}
						line={line}
						expandLabel={expandLabel}
						onFolded={onFolded}
						tabs={
							<div
								role="tablist"
								aria-label={tabsLabel}
								className="rail-tabs"
								onKeyDown={(e) => {
									const d =
										e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
									if (!d) return;
									e.preventDefault();
									const n = (at + d + tabs.length) % tabs.length;
									const next = tabs[n];
									if (next) onTab(next.id);
									e.currentTarget
										.querySelectorAll<HTMLElement>("[role=tab]")
										[n]?.focus();
								}}
							>
								<span
									aria-hidden
									className="rail-tabs-thumb"
									style={{
										width: `calc((100% - 6px) / ${tabs.length})`,
										transform: `translateX(${at * 100}%)`,
									}}
								/>
								{tabs.map((x, i) => (
									<button
										key={x.id}
										type="button"
										role="tab"
										aria-selected={i === at}
										aria-label={x.label}
										title={x.label}
										tabIndex={i === at ? 0 : -1}
										data-rail-tab={x.id}
										onClick={() => onTab(x.id)}
									>
										<Icon name={x.icon} size={18} aria-hidden />
										{i === at && <span>{x.label}</span>}
										{x.news && i !== at && <span className="rail-tabs-news" />}
									</button>
								))}
							</div>
						}
					/>
					<div
						ref={body}
						role="tabpanel"
						aria-label={tabs[at]?.label}
						className="rail-panes"
					>
						<div
							key={tab}
							className="rail-pane"
							style={{
								["--from" as string]: `${at >= prev.current ? 14 : -14}px`,
							}}
						>
							{children}
						</div>
					</div>
				</div>
			</div>
			<LayerBack.Provider value={layerBack}>{layer}</LayerBack.Provider>
		</section>
	);
}

/** 点开的一层：盖住整个侧栏，左上角返回。 */
export function RailLayer({
	back,
	onBack,
	heading,
	big = false,
	actions,
	bar,
	foot,
	children,
	testId,
}: {
	/** 返回到哪里；给了 `heading` 时只读给读屏 */
	back: string;
	onBack: () => void;
	/** 这一层自己的标题，放在返回箭头后面 */
	heading?: ReactNode;
	/** 铺满整页：左上角不放返回，由 `actions` 里的收回退出 */
	big?: boolean;
	actions?: ReactNode;
	/** 顶栏下面不跟着滚的一段 */
	bar?: ReactNode;
	foot?: ReactNode;
	children: ReactNode;
	testId: string;
}): ReactNode {
	const btn = useRef<HTMLButtonElement>(null);
	useEffect(() => btn.current?.focus({ preventScroll: true }), []);
	const slot = useContext(LayerBack);
	useLayoutEffect(() => {
		if (!slot) return;
		slot.current = onBack;
		return () => {
			slot.current = null;
		};
	}, [slot, onBack]);
	return (
		<div className="rail-layer" data-testid={testId}>
			<div
				className="rail-layer-top"
				data-window-drag=""
				data-big={big ? "" : undefined}
			>
				{big ? (
					<ChromeLead />
				) : (
					<button
						ref={btn}
						type="button"
						data-testid="rail-back"
						aria-label={heading ? back : undefined}
						title={heading ? back : undefined}
						onClick={onBack}
						className={`tap flex h-8 min-w-0 items-center gap-1 rounded-sm text-muted text-sm transition-colors duration-150 hover:bg-hover hover:text-fg ${heading ? "shrink-0 px-1.5" : "pr-2.5 pl-1.5"}`}
					>
						<Icon name="chevronLeft" size={16} aria-hidden />
						{!heading && <span className="truncate">{back}</span>}
					</button>
				)}
				{heading ?? <span className="flex-1" />}
				{actions}
				<ChromeTail />
			</div>
			{bar}
			<div className="rail-scroll">{children}</div>
			{foot}
		</div>
	);
}
