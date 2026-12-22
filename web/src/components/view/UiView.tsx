/**
 * 声明式视图（`render_ui`，docs/plan-m33.md 的 C2 / C10）：直出在转录里，不套工具卡外壳。
 * 容器（card / columns / tabs）与块分发在这里，叶子块各自一个组件；块之间共享的作答状态走 `ViewContext`。
 * 外壳分三段：页头（图标章 + 标题 + 说明）、正文、卡底（顶层末尾连续的 sources / actions 收进去，主操作位置固定）。
 */
import {
	type CSSProperties,
	type KeyboardEvent,
	type ReactNode,
	useId,
	useMemo,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { ViewAnswer } from "../../lib/view/answer";
import type {
	CardBlock,
	ColumnsBlock,
	TabsBlock,
	UiViewSpec,
	ViewBlock,
} from "../../lib/view/spec";
import { Icon } from "../ui/icons";
import { ActionsView } from "./ActionsView";
import {
	AlertView,
	BadgesView,
	DividerView,
	HeadingView,
	ImageView,
	KeyValueView,
	ListView,
	ProgressView,
	RangeView,
	SourcesView,
	StatsView,
	TableView,
	TextView,
	TimelineView,
} from "./blocks";
import { ChartView } from "./ChartView";
import { CodeView, DiffView, JsonView, UnknownView } from "./code-blocks";
import { useView, ViewContext, type ViewContextValue } from "./context";
import { FormView } from "./FormView";
import { ChecklistView, TreeView } from "./outline-blocks";
import { SvgView } from "./SvgView";
import { VIEW_DESC, VIEW_HEAD, VIEW_SURFACE, VIEW_TITLE } from "./shell";

export interface UiViewProps {
	spec: UiViewSpec;
	toolCallId: string;
	/** 已作答（含在途提交）的块：块路径 → 作答。已作答的块一律锁定并显示作答内容。 */
	answers: ReadonlyMap<string, ViewAnswer>;
	/** 控件可用；false 时全部禁用（参数流式中 / 尚未开始执行且没有挂起的 await / 只读页 / callId 不可作答）。 */
	interactive: boolean;
	/** 参数仍在流式：chart 与 svg 只显示骨架。 */
	streaming?: boolean;
	/** 提交一个块。text 是作答正文（表单用 formatFormAnswer，按钮用其 prompt）。reject 时该块解锁并显示错误。只读页不给。 */
	onAnswer?: (answer: ViewAnswer, text: string) => Promise<void>;
	/** 把一段文字填进输入框（compose 按钮用）；只读页不给。 */
	onCompose?: (text: string) => void;
}

/** 嵌套的 card 是托盘：第一层内凹，第二层回到瓷面（交替见 index.css 的 `.view-tray`）。 */
function CardView({ block }: { block: CardBlock }): ReactNode {
	return (
		<section className="view-tray flex min-w-0 flex-col gap-2.5 px-3.5 py-3">
			{(block.title || block.description) && (
				<header className={VIEW_HEAD}>
					{block.title && (
						<h4 className="m-0 font-semibold text-[0.78125rem] text-fg leading-[1.125rem]">
							{block.title}
						</h4>
					)}
					{block.description && (
						<p className={VIEW_DESC}>{block.description}</p>
					)}
				</header>
			)}
			<BlockList blocks={block.blocks} />
		</section>
	);
}

/** 分栏：容器够宽才按 weights 并排，窄了上下堆叠（按自身宽度判断，嵌套在窄栏里同样堆叠）。 */
function ColumnsView({ block }: { block: ColumnsBlock }): ReactNode {
	const weights = block.weights ?? block.columns.map(() => 1);
	const style = {
		"--view-cols": weights.map((w) => `minmax(0,${w}fr)`).join(" "),
	} as CSSProperties;
	return (
		<div className="@container min-w-0">
			<div
				style={style}
				className={`grid grid-cols-1 gap-3.5 ${block.columns.length > 2 ? "@xl:grid-cols-[var(--view-cols)]" : "@lg:grid-cols-[var(--view-cols)]"}`}
			>
				{block.columns.map((c, i) => (
					// biome-ignore lint/suspicious/noArrayIndexKey: 栏的下标即块路径的一段
					<div key={i} className="flex min-w-0 flex-col gap-3">
						<BlockList blocks={c.blocks} />
					</div>
				))}
			</div>
		</div>
	);
}

/**
 * 标签页：各页都保持挂载（表单草稿、图表不因切换丢失），只显示当前页。←/→、Home/End 切换。
 * 外观是托盘里的分段选择器：选中的一格浮起成瓷面。
 */
function TabsView({ block }: { block: TabsBlock }): ReactNode {
	const base = useId();
	const [active, setActive] = useState(0);
	const current = Math.min(active, block.tabs.length - 1);
	const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
		const n = block.tabs.length;
		const next =
			e.key === "ArrowRight"
				? (current + 1) % n
				: e.key === "ArrowLeft"
					? (current - 1 + n) % n
					: e.key === "Home"
						? 0
						: e.key === "End"
							? n - 1
							: null;
		if (next === null) return;
		e.preventDefault();
		setActive(next);
		document.getElementById(`${base}-tab${next}`)?.focus();
	};
	return (
		<div className="flex min-w-0 flex-col gap-3">
			<div
				role="tablist"
				className="view-tray flex max-w-full flex-wrap gap-0.5 self-start rounded-[10px] p-[3px]"
				onKeyDown={onKeyDown}
			>
				{block.tabs.map((tab, i) => (
					<button
						// biome-ignore lint/suspicious/noArrayIndexKey: 页的下标即块路径的一段
						key={i}
						type="button"
						role="tab"
						id={`${base}-tab${i}`}
						aria-selected={i === current}
						aria-controls={`${base}-panel${i}`}
						tabIndex={i === current ? 0 : -1}
						onClick={() => setActive(i)}
						className={`inline-flex h-7 max-w-full shrink-0 items-center rounded-[7px] px-3 text-xs transition-[background-color,color,box-shadow] duration-150 focus-visible:outline-2 focus-visible:outline-[var(--ring)] ${i === current ? "view-btn font-medium text-fg" : "text-muted hover:text-fg"}`}
					>
						<span className="min-w-0 truncate">{tab.label}</span>
					</button>
				))}
			</div>
			{block.tabs.map((tab, i) => (
				<div
					// biome-ignore lint/suspicious/noArrayIndexKey: 页的下标即块路径的一段
					key={i}
					role="tabpanel"
					id={`${base}-panel${i}`}
					aria-labelledby={`${base}-tab${i}`}
					hidden={i !== current}
					className="flex min-w-0 flex-col gap-3"
				>
					<BlockList blocks={tab.blocks} />
				</div>
			))}
		</div>
	);
}

function Block({ block }: { block: ViewBlock }): ReactNode {
	const { streaming } = useView();
	switch (block.type) {
		case "heading":
			return <HeadingView block={block} />;
		case "text":
			return <TextView block={block} streaming={streaming} />;
		case "badges":
			return <BadgesView block={block} />;
		case "alert":
			return <AlertView block={block} />;
		case "divider":
			return <DividerView />;
		case "stats":
			return <StatsView block={block} />;
		case "keyValue":
			return <KeyValueView block={block} />;
		case "table":
			return <TableView block={block} />;
		case "list":
			return <ListView block={block} />;
		case "progress":
			return <ProgressView block={block} />;
		case "image":
			return <ImageView block={block} />;
		case "chart":
			return <ChartView block={block} streaming={streaming} />;
		case "svg":
			return <SvgView block={block} streaming={streaming} />;
		case "code":
			return <CodeView block={block} streaming={streaming} />;
		case "diff":
			return <DiffView block={block} />;
		case "json":
			return <JsonView block={block} />;
		case "tree":
			return <TreeView block={block} />;
		case "checklist":
			return <ChecklistView block={block} />;
		case "unknown":
			return <UnknownView block={block} />;
		case "form":
			return <FormView block={block} />;
		case "actions":
			return <ActionsView block={block} />;
		case "timeline":
			return <TimelineView block={block} />;
		case "range":
			return <RangeView block={block} />;
		case "sources":
			return <SourcesView block={block} />;
		case "card":
			return <CardView block={block} />;
		case "columns":
			return <ColumnsView block={block} />;
		case "tabs":
			return <TabsView block={block} />;
	}
}

function BlockList({ blocks }: { blocks: readonly ViewBlock[] }): ReactNode {
	return blocks.map((b) => <Block key={b.path} block={b} />);
}

/** 顶层末尾连续的 sources / actions：收进卡底。中间夹着的照常留在正文。 */
function splitFoot(blocks: readonly ViewBlock[]): {
	body: readonly ViewBlock[];
	sources: readonly ViewBlock[];
	actions: readonly ViewBlock[];
} {
	let start = blocks.length;
	while (
		start > 0 &&
		(blocks[start - 1]?.type === "sources" ||
			blocks[start - 1]?.type === "actions")
	)
		start--;
	// 只剩卡底、没有正文时不拆：整张卡就是一组按钮，没有可分开的正文
	if (start === 0) return { body: blocks, sources: [], actions: [] };
	const tail = blocks.slice(start);
	return {
		body: blocks.slice(0, start),
		sources: tail.filter((b) => b.type === "sources"),
		actions: tail.filter((b) => b.type === "actions"),
	};
}

export function UiView({
	spec,
	toolCallId,
	answers,
	interactive,
	streaming = false,
	onAnswer,
	onCompose,
}: UiViewProps): ReactNode {
	const { t } = useTranslation();
	const { body, sources, actions } = useMemo(
		() => splitFoot(spec.blocks),
		[spec.blocks],
	);
	const hasFoot = sources.length > 0 || actions.length > 0;
	const ctx = useMemo<ViewContextValue>(
		() => ({
			toolCallId,
			answers,
			interactive: interactive && !!onAnswer,
			streaming,
			onAnswer,
			onCompose,
		}),
		[toolCallId, answers, interactive, streaming, onAnswer, onCompose],
	);
	return (
		<ViewContext.Provider value={ctx}>
			<section
				aria-label={spec.title ?? t("toolRender.renderUi.title")}
				data-view-width={spec.width}
				className={`${VIEW_SURFACE} ${spec.width === "wide" ? "" : "max-w-[40rem]"}`}
			>
				{(spec.title || spec.description) && (
					<header className="flex items-start gap-2.5 px-4.5 pt-4">
						{spec.icon && spec.title && (
							<span
								aria-hidden
								className="view-seal grid size-[1.875rem] shrink-0 place-items-center rounded-[9px] text-muted"
							>
								<Icon name={spec.icon} size={16} />
							</span>
						)}
						<div
							className={`${VIEW_HEAD} ${spec.icon && spec.title ? "min-h-[1.875rem] justify-center" : ""}`}
						>
							{spec.title && <h3 className={VIEW_TITLE}>{spec.title}</h3>}
							{spec.description && (
								<p className={VIEW_DESC}>{spec.description}</p>
							)}
						</div>
					</header>
				)}
				<div
					className={`flex min-w-0 flex-col gap-3.5 px-4.5 ${spec.title || spec.description ? "pt-3.5" : "pt-4"} ${hasFoot ? "pb-4" : "pb-4.5"}`}
				>
					<BlockList blocks={body} />
				</div>
				{hasFoot && (
					<footer
						data-testid="view-foot"
						className="view-foot flex min-w-0 flex-wrap items-center gap-x-4 gap-y-2.5 py-2.5 pr-3.5 pl-4.5"
					>
						{sources.length > 0 && (
							<div className="flex min-w-0 flex-[1_1_12rem] flex-col gap-1">
								<BlockList blocks={sources} />
							</div>
						)}
						{actions.length > 0 && (
							<div className="ml-auto flex min-w-0 max-w-full flex-col items-end gap-1.5">
								<BlockList blocks={actions} />
							</div>
						)}
					</footer>
				)}
			</section>
		</ViewContext.Provider>
	);
}
