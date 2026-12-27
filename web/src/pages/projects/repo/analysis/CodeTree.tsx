/** 现在的构成：面积是行数，颜色越深最近改得越多；点目录进去，点文件打开。 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import {
	formatCount,
	formatRelative,
	formatShort,
} from "../../../../lib/format";
import { repoFileHref } from "../paths";
import { useAnalysis } from "./context";
import {
	type Box,
	codeTree,
	heatOf,
	levelOf,
	quantile,
	squarify,
	type TreeNode,
} from "./model";
import { Block, baseName, useWidth } from "./parts";
import { showTip, Tip, tipProps } from "./tip";

const GAP = 3;
const HEAD = 20;
const LEVELS = [
	"bg-[color-mix(in_oklab,var(--text)_6%,var(--panel))]",
	"bg-[color-mix(in_oklab,var(--brand)_16%,var(--panel))]",
	"bg-[color-mix(in_oklab,var(--brand)_34%,var(--panel))]",
	"bg-[color-mix(in_oklab,var(--brand)_60%,var(--panel))] [[data-theme=dark]_&]:bg-[color-mix(in_oklab,var(--brand)_48%,var(--panel))]",
	"bg-accent text-accent-fg [[data-theme=dark]_&]:bg-[color-mix(in_oklab,var(--brand)_78%,var(--panel))]",
] as const;

interface Placed {
	node: TreeNode;
	box: Box;
}

/** 目录里再分格子，直到放不下字；最多分到第四层。 */
function layout(root: TreeNode, width: number, height: number) {
	const leaves: Placed[] = [];
	const groups: (Placed & { depth: number })[] = [];
	const place = (node: TreeNode, area: Box, depth: number) => {
		const min = node.lines * (depth ? 0.0015 : 0.004);
		const kids = [...node.kids.values()].filter((k) => !depth || k.lines > min);
		const cells = squarify(
			kids.map((k) => ({ value: Math.max(k.lines, min), item: k })),
			area,
		);
		for (const { item, ...box } of cells) {
			if (box.w < 8 || box.h < 8) continue;
			// 只套了一层目录的直接写到底
			let inner = item;
			for (;;) {
				const [only] = inner.kids.values();
				if (inner.kids.size !== 1 || !only?.dir) break;
				inner = only;
			}
			const room =
				box.w > (depth ? 150 : 84) &&
				box.h > (depth ? 120 : 70) &&
				(box.w * box.h) / inner.kids.size > (depth ? 700 : 260);
			if (inner.kids.size > 1 && depth < 3 && room) {
				groups.push({ node: inner, box, depth });
				place(
					inner,
					{
						x: box.x + 4,
						y: box.y + HEAD,
						w: box.w - GAP - 5,
						h: box.h - GAP - HEAD - 1,
					},
					depth + 1,
				);
			} else leaves.push({ node: item, box });
		}
	};
	if (width > 0) place(root, { x: 0, y: 0, w: width, h: height }, 0);
	return { leaves, groups };
}

export function CodeTree(): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const { model, at, since, span, phone, project, go } = useAnalysis();
	const [ref, width] = useWidth<HTMLDivElement>();
	const height = phone ? 380 : 440;
	const root = useMemo(() => codeTree(model, at, since), [model, at, since]);
	const { leaves, groups } = useMemo(
		() => layout(root, width, height),
		[root, width, height],
	);
	const heats = leaves
		.map((l) => heatOf(l.node))
		.filter((v) => v > 0)
		.sort((a, b) => a - b);
	const cuts: [number, number, number] = [
		quantile(heats, 0.35),
		quantile(heats, 0.65),
		quantile(heats, 0.88),
	];
	const hits = (n: TreeNode) =>
		n.hits
			? t("projectRepo.analysis.tree.hits", {
					count: n.hits,
					n: formatCount(n.hits),
					span,
				})
			: n.last
				? t("projectRepo.analysis.tree.last", {
						ago: formatRelative(n.last, model.now),
					})
				: "";
	const lines = (n: TreeNode) =>
		t("projectRepo.analysis.lines", {
			count: n.lines,
			n: formatCount(n.lines),
		});
	const tip = (n: TreeNode) => () => (
		<Tip title={n.path}>
			<p>
				{lines(n)}
				{n.dir &&
					`，${t("projectRepo.analysis.files", { count: n.files, n: formatCount(n.files) })}`}
			</p>
			<p>{hits(n)}</p>
		</Tip>
	);
	const click = (n: TreeNode) => {
		showTip(null);
		if (n.dir) go(n.path);
		else navigate(repoFileHref(project.id, n.path));
	};
	const place = ({ x, y, w, h }: Box) => ({
		left: x,
		top: y,
		width: w - GAP,
		height: h - GAP,
	});
	return (
		<Block
			testId="analysis-tree"
			title={t("projectRepo.analysis.tree.title")}
			how={t("projectRepo.analysis.tree.how", { span })}
			actions={
				<span
					className="flex gap-0.5"
					title={t("projectRepo.analysis.scale")}
					aria-hidden
				>
					{LEVELS.map((c) => (
						<span key={c} className={`size-3 rounded-[3px] ${c}`} />
					))}
				</span>
			}
		>
			<div ref={ref} className="relative" style={{ height }}>
				{groups.map(({ node, box, depth }) => (
					<button
						key={node.path}
						type="button"
						onClick={() => click(node)}
						style={place(box)}
						className="absolute flex items-start gap-1.5 overflow-hidden rounded-md bg-[color-mix(in_oklab,var(--text)_5%,transparent)] px-1.5 py-0.5 text-left font-semibold text-xs leading-tight hover:bg-[color-mix(in_oklab,var(--text)_10%,transparent)]"
						{...tipProps(tip(node))}
					>
						<span className="truncate">
							{depth
								? baseName(node.path)
								: at
									? node.path.slice(at.length + 1)
									: node.path}
						</span>
						<small className="font-normal text-2xs text-faint">
							{formatShort(node.lines)}
						</small>
					</button>
				))}
				{leaves.map(({ node, box }) => {
					const named = box.w > 50 && box.h > 22;
					return (
						<button
							key={node.path}
							type="button"
							tabIndex={named ? 0 : -1}
							data-level={levelOf(heatOf(node), cuts)}
							aria-label={`${node.path}，${lines(node)}，${hits(node)}`}
							onClick={() => click(node)}
							style={place(box)}
							className={`absolute flex flex-col overflow-hidden rounded-xs px-1.5 py-1 text-left text-2xs leading-tight hover:shadow-[inset_0_0_0_1.5px_var(--text)] ${LEVELS[levelOf(heatOf(node), cuts)]}`}
							{...tipProps(tip(node))}
						>
							{named && (
								<span className="w-full truncate">{baseName(node.path)}</span>
							)}
							{named && box.h > 40 && (
								<small className="text-2xs opacity-70">
									{formatShort(node.lines)}
								</small>
							)}
						</button>
					);
				})}
			</div>
		</Block>
	);
}
