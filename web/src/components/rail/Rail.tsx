/**
 * Bot 对话和群聊共用的右侧栏骨架：台面页头（`RailHead`）、分页、点开的一层（`RailHost`、`RailLayer`）。
 * 内容由 `assistant/BotRail` 与 `room/RoomRail` 给。
 */
import {
	type ReactNode,
	useCallback,
	useEffect,
	useRef,
	useState,
} from "react";
import { ChromeTail } from "../layout/WindowControls";
import { Icon, type IconName } from "../ui/icons";
import { RailHead } from "./RailHead";
import { RailHost } from "./RailLayer";
import { RailCollapse } from "./RailToggle";
import { useSwap } from "./rail-motion";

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
	/** 顶上左、右两侧的按钮；收起按钮由 `onClose` 给，不放在 `actions` 里 */
	lead?: ReactNode;
	actions: ReactNode;
	/** 能收起时给 */
	onClose?: (() => void) | undefined;
	/** 右上角可能有窗口按钮，要让位 */
	chrome?: boolean;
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
	onClose,
	chrome = true,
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
	const swap = useSwap(tab);
	useEffect(() => {
		prev.current = at;
	}, [at]);
	const open = Boolean(layer);

	return (
		<RailHost
			label={label}
			testId={testId}
			compact={compact}
			layer={layer}
			onLayerClose={onLayerClose}
			onExit={onExit}
			onClose={onClose}
		>
			{/* 这一行自己不接指针，拖动落在下面的页头上 */}
			<div className="rail-top" data-window-drag="">
				{lead}
				<span className="flex-1" />
				{actions}
				{onClose && <RailCollapse onClose={onClose} />}
				{chrome && <ChromeTail />}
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
						data-swap={swap ? "" : undefined}
						style={{
							["--from" as string]: `${at >= prev.current ? 14 : -14}px`,
						}}
					>
						{children}
					</div>
				</div>
			</div>
		</RailHost>
	);
}
