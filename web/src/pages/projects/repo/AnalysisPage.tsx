/**
 * 分析子页（`/projects/<id>/analysis`）：这个项目的代码在怎么变。最上面是格子图，下面分几组，一次看一组。看哪一组、哪一块、多长时间、
 * 选中哪一格都在地址里（`?g=`、`?at=`、`?r=`、`?row=`、`?day=`），刷新、分享和返回都停在原处。没有内容的块不出现，只剩一组时不给切换。
 */
import { Fragment, type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router";
import type { Project } from "../../../api/client";
import { useRepoAnalysis } from "../../../api/repo-queries";
import { Card } from "../../../components/ui/data";
import { EmptyState } from "../../../components/ui/primitives";
import { LoadError, Skeleton } from "../../../components/ui/QueryState";
import { Segmented } from "../../../components/ui/Segmented";
import { formatCount } from "../../../lib/format";
import { useBreakpoint } from "../../../lib/viewport";
import { ProjectGate, ProjectShell } from "../ProjectShell";
import { CodeTree } from "./analysis/CodeTree";
import {
	type Analysis,
	AnalysisContext,
	type Detail,
} from "./analysis/context";
import { DetailDialog } from "./analysis/DetailDialog";
import { FlowGroup, PULLS_MIN } from "./analysis/flow";
import { GrowthChart } from "./analysis/GrowthChart";
import { HeatMap, type Picked } from "./analysis/HeatMap";
import {
	buildModel,
	childOf,
	columns,
	defaultRange,
	dirChurn,
	fileChurn,
	foldsLoose,
	growth,
	heat as heatOf,
	inside,
	LOOSE,
	type Merge,
	type Model,
	pairs,
	peopleByArea,
	quietDirs,
	RANGES,
	type RepoAnalysis,
	startAt,
} from "./analysis/model";
import { PickedMerges } from "./analysis/PickedMerges";
import {
	CoChanges,
	FIX_MIN,
	HotFiles,
	QuietDirs,
	RepeatFixes,
} from "./analysis/risk";
import { showTip, TipLayer } from "./analysis/tip";
import { MergeHours, PeopleByArea } from "./analysis/who";
import { AREA_COLORS, areaColors, NO_AREA } from "./area-colors";
import { useAuthorAvatars } from "./CommitLead";
import { RepoGate } from "./RepoGate";
import { RepoNav } from "./RepoNav";

const GROUPS = ["how", "risk", "who", "flow"] as const;
type Group = (typeof GROUPS)[number];

/** 一行里的一块与它占的份数（一行共 12 份） */
type Slot = [ReactNode, number];

function Rows({ rows }: { rows: Slot[][] }): ReactNode {
	return rows.map((row, i) => (
		<div
			// biome-ignore lint/suspicious/noArrayIndexKey: 行的位置固定，不会重排
			key={i}
			className="grid grid-cols-1 gap-3 min-[1100px]:grid-cols-12"
		>
			{row.map(([node, span], j) => (
				<div
					// biome-ignore lint/suspicious/noArrayIndexKey: 同上
					key={j}
					className="flex min-w-0 min-[1100px]:[grid-column:span_var(--span)]"
					style={{ ["--span" as string]: row.length === 1 ? 12 : span }}
				>
					{node}
				</div>
			))}
		</div>
	));
}

/** 算好的数据 → 页面。`model` 换了（仓库有新提交）时各块跟着重算。 */
function Loaded({
	project,
	model,
}: {
	project: Project;
	model: Model;
}): ReactNode {
	const { t } = useTranslation();
	const phone = useBreakpoint() === "compact";
	const [sp, setSp] = useSearchParams();
	const [detail, setDetail] = useState<Detail | null>(null);
	const put = (patch: Record<string, string | null>) => {
		showTip(null);
		setSp(
			(old) => {
				const next = new URLSearchParams(old);
				for (const [k, v] of Object.entries(patch))
					if (v === null) next.delete(k);
					else next.set(k, v);
				return next;
			},
			{ replace: true },
		);
	};

	const start = useMemo(() => startAt(model), [model]);
	const normal = useMemo(() => defaultRange(model), [model]);
	// 分享出去的地址可能过时：目录改了名、那天滚出了范围。失效的那一项当作没写
	const asked = sp.get("at");
	const at = useMemo(
		() =>
			asked !== null &&
			(asked === "" || model.files.some((f) => f.path.startsWith(`${asked}/`)))
				? asked
				: start,
		[asked, model, start],
	);
	const range = RANGES.find((r) => r === sp.get("r")) ?? normal;
	const fold = useMemo(() => foldsLoose(model, at), [model, at]);
	const cols = useMemo(() => columns(model, range), [model, range]);
	const since = cols[0]?.start ?? 0;
	const heat = useMemo(
		() => heatOf(model, cols, at, fold),
		[model, cols, at, fold],
	);
	const row = sp.get("row");
	const day = sp.get("day");
	const lost =
		(row !== null && !heat.rows.some((r) => r.name === row)) ||
		(day !== null && !cols.some((c) => c.key === day));
	const picked: Picked = lost ? { row: null, day: null } : { row, day };
	const recent = useMemo(
		() =>
			[...new Set([...heat.all.values()].flatMap((c) => c.merges))].sort(
				(a, b) => b.ts - a.ts,
			),
		[heat],
	);
	const avatar = useAuthorAvatars(
		project.id,
		useMemo(() => recent.map((m) => m.commit), [recent]),
	);
	// 这一层每块一种颜色：代码多的在前；颜色不够分时，先给增长图和格子图里看得到的
	const colors = useMemo(() => {
		const lines = new Map<string, number>();
		for (const f of model.files) {
			if (f.generated || !inside(f.path, at)) continue;
			const name = childOf(f.path, at, fold);
			if (name !== LOOSE)
				lines.set(name, (lines.get(name) ?? 0) + Math.max(0, f.lines));
		}
		const names = [...lines].sort((a, b) => b[1] - a[1]).map(([n]) => n);
		return areaColors(
			names.length <= AREA_COLORS
				? names
				: [
						...new Set([
							...names.slice(0, 8),
							...heat.rows.map((r) => r.name).filter((n) => n !== LOOSE),
							...names,
						]),
					],
		);
	}, [model, at, fold, heat]);

	// 每一块自己判断有没有值得看的内容，没有就不出现
	const churn = useMemo(() => fileChurn(model, since, at), [model, since, at]);
	const hot = useMemo(() => churn.filter((c) => c.merges.length >= 3), [churn]);
	const fixing = useMemo(
		() => dirChurn(churn, at).filter((c) => c.fixes >= FIX_MIN).length >= 3,
		[churn, at],
	);
	const together = useMemo(
		() => pairs(model, since, churn),
		[model, since, churn],
	);
	const quiet = useMemo(() => quietDirs(model, at), [model, at]);
	const people = useMemo(
		() => peopleByArea(model, recent, at, fold),
		[model, recent, at, fold],
	);
	const files = useMemo(
		() =>
			model.files.filter(
				(f) => f.lines > 0 && !f.generated && inside(f.path, at),
			).length,
		[model, at],
	);
	const grew = useMemo(() => {
		const g = growth(model, at, "dir", fold);
		const total = (i: number) =>
			g.layers.reduce((s, l) => s + (l.values[i] ?? 0), 0);
		const n = g.times.length;
		return total(Math.floor(n / 20)) < total(n - 1) * 0.9;
	}, [model, at, fold]);
	/** 刚建好、只有几天的仓库：格子图和合入并排 */
	const few = useMemo(() => columns(model, "w3").length <= 10, [model]);

	const list = (
		<PickedMerges
			key={`${picked.row}|${picked.day}|${at}|${range}`}
			heat={heat}
			range={range}
			picked={picked}
			onClear={() => put({ row: null, day: null })}
		/>
	);
	const all: Record<Group, (Slot | false)[][]> = {
		how: [
			[
				!few && [list, 5],
				!few &&
					recent.length >= 10 &&
					grew && [<GrowthChart key="growth" />, 7],
			],
			[files >= 8 && [<CodeTree key="tree" />, 12]],
		],
		risk: [
			[
				hot.length >= 12 && [<HotFiles key="hot" files={hot} />, 7],
				fixing && [<RepeatFixes key="fix" files={churn} />, 5],
			],
			[
				together.length >= 2 && [<CoChanges key="pair" items={together} />, 6],
				quiet.length >= 1 && [<QuietDirs key="quiet" items={quiet} />, 6],
			],
		],
		who: [
			[
				people.length >= 2 &&
					recent.length >= 12 && [
						<PeopleByArea key="people" people={people} heat={heat} />,
						7,
					],
				recent.length >= 40 && [<MergeHours key="hours" merges={recent} />, 5],
			],
		],
		flow: [],
	};
	// 仓库在 GitHub 上，而且最近有够多的 PR 合入或配了 Actions，才看得出顺不顺
	const pullOf = useMemo(() => {
		const out = new Map<number, Merge>();
		for (const m of model.merges) {
			const n = m.commit.pull ?? m.title.pull;
			if (n && !out.has(n)) out.set(n, m);
		}
		return out;
	}, [model]);
	const delivers =
		/\bgithub\.com[/:]/i.test(project.repoUrl ?? "") &&
		(recent.filter((m) => m.commit.pull ?? m.title.pull).length >= PULLS_MIN ||
			(!at &&
				model.files.some(
					(f) => f.lines >= 0 && f.path.startsWith(".github/workflows/"),
				)));
	const groups = GROUPS.map((id) => ({
		id,
		rows: all[id]
			.map((row) => row.filter((s) => s !== false))
			.filter((row) => row.length > 0),
	})).filter(
		(g) => g.id === "how" || g.rows.length > 0 || (g.id === "flow" && delivers),
	);
	const group = groups.find((g) => g.id === sp.get("g")) ?? groups[0];

	const ctx: Analysis = {
		project,
		model,
		at,
		fold,
		cols,
		since,
		span: t(`projectRepo.analysis.span.${range}`),
		phone,
		colorOf: (path) =>
			colors.get((at ? path.slice(at.length + 1) : path).split("/")[0] ?? "") ??
			NO_AREA,
		avatar,
		go: (to) => put({ at: to === start ? null : to, row: null, day: null }),
		open: (d) => {
			showTip(null);
			setDetail(d);
		},
	};
	const grid = (
		<HeatMap
			heat={heat}
			range={range}
			few={few}
			picked={picked}
			onPick={(p) => {
				const same = p.row === picked.row && p.day === picked.day;
				put({
					row: same ? null : p.row,
					day: same ? null : p.day,
				});
			}}
		/>
	);
	const crumbs = at.split("/").filter(Boolean);
	return (
		<AnalysisContext value={ctx}>
			<div className="flex flex-wrap items-center gap-x-3 gap-y-2">
				<nav
					aria-label={t("projectRepo.analysis.scope")}
					className="-ml-1 flex min-w-0 items-center overflow-x-auto text-sm max-sm:flex-1"
				>
					{[
						{ name: project.name, path: "" },
						...crumbs.map((name, i) => ({
							name,
							path: crumbs.slice(0, i + 1).join("/"),
						})),
					].map((c, i, list) => (
						<Fragment key={c.path}>
							{i > 0 && (
								<span aria-hidden className="text-ghost">
									/
								</span>
							)}
							<button
								type="button"
								aria-current={i === list.length - 1 || undefined}
								onClick={() => ctx.go(c.path)}
								className="whitespace-nowrap rounded-md px-1 py-1 text-muted hover:bg-hover aria-[current]:font-semibold aria-[current]:text-fg"
							>
								{c.name}
							</button>
						</Fragment>
					))}
				</nav>
				{groups.length > 1 && group && (
					<div className="flex min-w-0 max-sm:order-last max-sm:w-full max-sm:[&>*]:flex-1 max-sm:[&_button]:flex-1 max-sm:[&_button]:justify-center">
						<Segmented
							label={t("projectRepo.analysis.groups")}
							value={group.id}
							options={groups.map((g) => g.id)}
							attr="data-group"
							text={(v) => t(`projectRepo.analysis.group.${v}`)}
							onChange={(v) => put({ g: v === groups[0]?.id ? null : v })}
						/>
					</div>
				)}
				<span className="flex-1 max-sm:hidden" />
				<Segmented
					label={t("projectRepo.analysis.rangeLabel")}
					value={range}
					options={RANGES}
					attr="data-range"
					text={(v) => t(`projectRepo.analysis.range.${v}`)}
					onChange={(v) =>
						put({ r: v === normal ? null : v, row: null, day: null })
					}
				/>
			</div>
			{group?.id === "how" &&
				(few ? (
					<Rows
						rows={[
							[
								[grid, 5],
								[list, 7],
							],
						]}
					/>
				) : (
					grid
				))}
			{group?.id === "flow" ? (
				<FlowGroup pullOf={pullOf} />
			) : (
				group && <Rows key={group.id} rows={group.rows} />
			)}
			{detail && (
				<DetailDialog detail={detail} onClose={() => setDetail(null)} />
			)}
			<TipLayer />
		</AnalysisContext>
	);
}

/** 第一次打开：把每次合入都算一遍，写着算到第几次。 */
function Computing({ data }: { data: RepoAnalysis }): ReactNode {
	const { t } = useTranslation();
	return (
		<div data-testid="analysis-computing" className="flex flex-col gap-3">
			<div className="flex items-center gap-3 text-muted text-sm">
				<span role="status">{t("projectRepo.analysis.computing")}</span>
				<span
					aria-hidden
					className="h-1.5 w-40 overflow-hidden rounded-full bg-inset"
				>
					<span
						className="block h-full rounded-full bg-accent transition-[width] duration-300"
						style={{ width: `${(data.done / Math.max(1, data.total)) * 100}%` }}
					/>
				</span>
				<span className="text-faint text-xs tabular-nums">
					{formatCount(data.done)} / {formatCount(data.total)}
				</span>
			</div>
			<Skeleton variant="block" height={320} />
		</div>
	);
}

function Body({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const q = useRepoAnalysis(project.id);
	const data = q.data;
	const model = useMemo(
		() => data && !data.pending && buildModel(data, Date.now()),
		[data],
	);
	return (
		<div data-testid="repo-analysis" className="flex flex-col gap-3 pb-6">
			<RepoNav projectId={project.id} />
			<LoadError query={q} />
			{model && !model.merges.some((m) => m.hits.length) ? (
				<Card>
					<EmptyState icon="chart" title={t("projectRepo.analysis.empty")} />
				</Card>
			) : model ? (
				<Loaded project={project} model={model} />
			) : data && !q.isError ? (
				<Computing data={data} />
			) : (
				q.isPending && <Skeleton variant="block" height={360} />
			)}
		</div>
	);
}

export function AnalysisPage(): ReactNode {
	const { t } = useTranslation();
	return (
		<ProjectGate>
			{(p) => (
				<ProjectShell
					project={p}
					wide
					crumbs={[{ label: t("projectRepo.nav.analysis") }]}
				>
					<RepoGate project={p}>{() => <Body project={p} />}</RepoGate>
				</ProjectShell>
			)}
		</ProjectGate>
	);
}
