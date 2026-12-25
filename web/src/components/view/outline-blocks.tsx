/**
 * 声明式视图里的结构块：`tree`（可折叠的层级树）与 `checklist`（只读的进度清单）。
 * 文字一律按纯文本显示；两者都不回传操作，折叠状态只在本地。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type ChecklistBlock,
	type ChecklistState,
	TREE_MAX_LEVELS,
	type TreeBlock,
	type TreeNode,
} from "../../lib/view/spec";
import { Icon } from "../ui/icons";
import { TonePill, WithNote } from "./blocks";
import { useFirstItems } from "./more";

/** 写在块底部的说明。 */
function LimitNote({ children }: { children: ReactNode }): ReactNode {
	return (
		<p className="m-0 flex items-start gap-1.5 px-3.5 py-1.5 text-muted text-xs leading-[1.125rem]">
			<Icon name="info" size={13} className="mt-[2.5px] shrink-0 text-faint" />
			<span className="min-w-0 break-words">{children}</span>
		</p>
	);
}

const TREE_ROW =
	"flex w-full min-w-0 items-start gap-1.5 rounded-sm px-1.5 py-1 text-left";

/** 一个节点：有子节点时整行是展开 / 收起按钮，没有时是普通一行（箭头位留空，图标与文字仍对齐）。 */
function TreeRow({
	node,
	level,
	openLevels,
}: {
	node: TreeNode;
	level: number;
	openLevels: number;
}): ReactNode {
	const [open, setOpen] = useState(level < openLevels);
	const parent = node.children.length > 0;
	const content = (
		<>
			<span
				aria-hidden
				className="grid h-5 w-3 shrink-0 place-items-center text-faint"
			>
				{parent && (
					<Icon
						name="chevronRight"
						size={11}
						className={`transition-transform duration-150 motion-reduce:transition-none ${open ? "rotate-90" : ""}`}
					/>
				)}
			</span>
			{node.icon && (
				<span
					aria-hidden
					className="grid h-5 shrink-0 place-items-center text-muted"
				>
					<Icon name={node.icon} size={14} />
				</span>
			)}
			{/* 窄处放不下时尾部文字换到标题下一行，不把标题挤成窄条 */}
			<span className="flex min-w-16 flex-1 flex-wrap items-start gap-x-2">
				<span className="min-w-0 flex-[1_1_6rem] text-fg text-sm leading-5 [overflow-wrap:anywhere]">
					{node.title}
				</span>
				{node.meta && (
					<span className="flex min-w-0 max-w-full pt-px">
						{node.tone ? (
							<TonePill tone={node.tone} title={node.meta}>
								{node.meta}
							</TonePill>
						) : (
							<span
								title={node.meta}
								className="min-w-0 truncate text-faint text-xs tabular-nums leading-[1.125rem]"
							>
								{node.meta}
							</span>
						)}
					</span>
				)}
			</span>
		</>
	);
	return (
		<li className="min-w-0">
			{parent ? (
				<button
					type="button"
					aria-expanded={open}
					onClick={() => setOpen((v) => !v)}
					className={`${TREE_ROW} cursor-pointer transition-colors duration-150 hover:bg-hover focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:-outline-offset-2 motion-reduce:transition-none`}
				>
					{content}
				</button>
			) : (
				<div className={TREE_ROW}>{content}</div>
			)}
			{parent && open && (
				// 竖线对准父行箭头的中线
				<ul className="m-0 ml-[11.5px] list-none border-border border-l p-0 pl-1">
					<TreeRows
						nodes={node.children}
						level={level + 1}
						openLevels={openLevels}
					/>
				</ul>
			)}
		</li>
	);
}

function TreeRows({
	nodes,
	level,
	openLevels,
}: {
	nodes: readonly TreeNode[];
	level: number;
	openLevels: number;
}): ReactNode {
	return nodes.map((node, i) => (
		<TreeRow
			// biome-ignore lint/suspicious/noArrayIndexKey: 节点可能重名，顺序即身份
			key={i}
			node={node}
			level={level}
			openLevels={openLevels}
		/>
	));
}

/** 按显示顺序取前 `budget.left` 个节点，保持层级。 */
function firstNodes(
	nodes: readonly TreeNode[],
	budget: { left: number },
): TreeNode[] {
	const out: TreeNode[] = [];
	for (const node of nodes) {
		if (budget.left <= 0) break;
		budget.left--;
		out.push({ ...node, children: firstNodes(node.children, budget) });
	}
	return out;
}

export function TreeView({ block }: { block: TreeBlock }): ReactNode {
	const { t } = useTranslation();
	const { limit, note } = useFirstItems(block.total, "items");
	const nodes = useMemo(
		() =>
			limit < block.total
				? firstNodes(block.nodes, { left: limit })
				: block.nodes,
		[block, limit],
	);
	const tree = (
		<div className="view-tray min-w-0 py-1.5">
			{/*
			 * 标题与尾部文字有最小宽度，窄栏里层级深到放不下时在树里横向滚动，不撑破外面的版面。
			 * 展开层数只在挂载时读取，流式中 collapsedDepth 晚于 nodes 到达：变了就重新挂载。
			 */}
			<ul
				key={block.collapsedDepth}
				className="m-0 list-none overflow-x-auto px-1.5 py-0"
			>
				<TreeRows nodes={nodes} level={0} openLevels={block.collapsedDepth} />
			</ul>
			{block.flattened && (
				<LimitNote>
					{t("view.block.tree.flattened", { max: TREE_MAX_LEVELS })}
				</LimitNote>
			)}
		</div>
	);
	return <WithNote note={note}>{tree}</WithNote>;
}

/** 条目的状态标记：带勾实心圆、半填的圈、空心圈。画成圆而不是方框，不像能点的复选框。 */
function StateMark({ state }: { state: ChecklistState }): ReactNode {
	if (state === "done")
		return (
			<span className="grid size-4 place-items-center rounded-full bg-ok text-[var(--view-under)]">
				<Icon name="check" size={10} weight="bold" />
			</span>
		);
	if (state === "doing")
		return (
			<span className="grid size-4 place-items-center rounded-full inset-ring-[1.5px] inset-ring-accent">
				<span className="size-2 rounded-full bg-accent" />
			</span>
		);
	return (
		<span className="size-4 rounded-full inset-ring-[1.5px] inset-ring-faint" />
	);
}

const CHECKLIST_TITLE: Record<ChecklistState, string> = {
	done: "text-muted",
	doing: "font-semibold text-fg",
	todo: "text-fg",
};

export function ChecklistView({ block }: { block: ChecklistBlock }): ReactNode {
	const { t } = useTranslation();
	const { limit, note } = useFirstItems(block.items.length, "items");
	const list = (
		<div className="view-tray view-rows min-w-0">
			<p className="m-0 px-3.5 py-2 text-faint text-xs tabular-nums leading-[1.125rem]">
				{t("view.block.checklist.progress", {
					done: block.items.filter((it) => it.state === "done").length,
					total: block.items.length,
				})}
			</p>
			<ul className="m-0 flex list-none flex-col px-0 py-1">
				{block.items.slice(0, limit).map((it, i) => (
					<li
						// biome-ignore lint/suspicious/noArrayIndexKey: 条目可能重名，顺序即身份
						key={i}
						className="flex min-w-0 items-start gap-2.5 px-3.5 py-1.5"
					>
						<span aria-hidden className="grid h-5 shrink-0 place-items-center">
							<StateMark state={it.state} />
						</span>
						<div className="min-w-0 flex-1">
							<div
								className={`text-sm leading-5 [overflow-wrap:anywhere] ${CHECKLIST_TITLE[it.state]}`}
							>
								{it.title}
								{it.state === "doing" && (
									<span
										aria-hidden
										className="ml-2 inline-block rounded-full bg-accent-soft px-1.5 align-[1px] font-medium text-[0.65625rem] text-accent-ink leading-4"
									>
										{t("view.block.checklist.doing")}
									</span>
								)}
								<span className="sr-only">
									{` · ${t(`view.block.checklist.${it.state}`)}`}
								</span>
							</div>
							{it.description && (
								<p className="m-0 text-muted text-xs leading-[1.125rem] [overflow-wrap:anywhere]">
									{it.description}
								</p>
							)}
						</div>
					</li>
				))}
			</ul>
		</div>
	);
	return <WithNote note={note}>{list}</WithNote>;
}
