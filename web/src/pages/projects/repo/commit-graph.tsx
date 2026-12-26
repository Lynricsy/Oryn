/** 「全部提交」左侧的分叉图：从新到旧逐行排道，每个提交占一条，第一个父提交接着用这条道，合进来的父提交另开一条。 */
import type { ReactNode } from "react";

interface GraphNode {
	sha: string;
	parents: readonly string[];
}

interface GraphRow {
	/** 提交所在的道 */
	lane: number;
	/** 从上一行进来的线：[上边的道, 这一行中间的道] */
	top: readonly (readonly [number, number])[];
	/** 走到下一行的线：[中间的道, 下边的道] */
	bottom: readonly (readonly [number, number])[];
}

export interface CommitGraph {
	rows: readonly GraphRow[];
	/** 最多同时有几条道 */
	lanes: number;
}

/** 还没加载到的父提交也占着道，线一直画到列表底部。 */
export function layoutGraph(commits: readonly GraphNode[]): CommitGraph {
	let lanes: (string | null)[] = [];
	let max = 1;
	const rows = commits.map(({ sha, parents }): GraphRow => {
		const free = (from: (string | null)[]) => {
			const i = from.indexOf(null);
			return i < 0 ? from.length : i;
		};
		const at = lanes.indexOf(sha);
		const lane = at < 0 ? free(lanes) : at;
		const next = lanes.map((x) => (x === sha ? null : x));
		const bottom: [number, number][] = [];
		parents.forEach((p, k) => {
			let to = next.indexOf(p);
			if (to < 0) {
				if (k === 0) to = lane;
				else {
					// 第一个父提交的道已经占下，合进来的不会抢到它
					to = free(next);
				}
				next[to] = p;
			}
			bottom.push([lane, to]);
		});
		const top: [number, number][] = [];
		lanes.forEach((x, i) => {
			if (x === sha) top.push([i, lane]);
			else if (x !== null) {
				top.push([i, i]);
				bottom.push([i, i]);
			}
		});
		while (next.length && next.at(-1) == null) next.pop();
		max = Math.max(max, lanes.length, next.length, lane + 1);
		lanes = next;
		return { lane, top, bottom };
	});
	return { rows, lanes: max };
}

const GAP = 9;
/** 道再多也只画这么宽，其余并在最后一条上 */
const LANES_MAX = 8;
const x = (lane: number) => Math.min(lane, LANES_MAX - 1) * GAP + 6;
const color = (lane: number) =>
	lane === 0
		? "var(--text)"
		: `oklch(0.62 0.12 ${(205 + Math.min(lane, LANES_MAX - 1) * 67) % 360})`;

export const graphWidth = (g: CommitGraph) =>
	Math.min(g.lanes, LANES_MAX) * GAP + 6;

export function GraphCell({
	graph,
	row,
	height,
	pass = false,
}: {
	graph: CommitGraph;
	row: number;
	height: number;
	/** 只让线直着穿过去（日期行） */
	pass?: boolean;
}): ReactNode {
	const r = graph.rows[row];
	const w = graphWidth(graph);
	if (!r) return <span style={{ width: w }} />;
	const mid = height / 2;
	const curve = (a: number, y0: number, b: number, y1: number) => {
		const m = (y0 + y1) / 2;
		return `M${x(a)} ${y0}C${x(a)} ${m} ${x(b)} ${m} ${x(b)} ${y1}`;
	};
	const lines = pass
		? r.top.map(([a]) => ({ lane: a, d: `M${x(a)} 0V${height}` }))
		: [
				...r.top.map(([a, b]) => ({
					lane: a === r.lane ? b : a,
					d: curve(a, 0, b, mid),
				})),
				...r.bottom.map(([a, b]) => ({ lane: b, d: curve(a, mid, b, height) })),
			];
	return (
		<svg
			aria-hidden="true"
			width={w}
			height={height}
			viewBox={`0 0 ${w} ${height}`}
			className="block shrink-0 overflow-visible"
		>
			{lines.map((l) => (
				<path
					key={l.d}
					d={l.d}
					fill="none"
					stroke={color(l.lane)}
					strokeWidth={1.6}
				/>
			))}
			{!pass && <circle cx={x(r.lane)} cy={mid} r={4} fill={color(r.lane)} />}
		</svg>
	);
}
