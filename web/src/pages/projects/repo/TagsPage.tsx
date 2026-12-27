/**
 * 标签子页（M24 阶段 ②，`/projects/<id>/tags`）：左边是版本历史，右边是选中那一版比上一版多了什么（宽屏）；其它宽度先列表、
 * 点开才是详情。标签按名字分成正式版、预发布、带前缀的各自一组（`desktop-v1`）和没有版本号的；`?g=` 选组，`?v=` 选版本，
 * `?v=HEAD` 是最近一版之后还没发布的，`?from=` 换一版来比。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate, useSearchParams } from "react-router";
import type { Project } from "../../../api/client";
import {
	type RepoTag,
	type RepoTagList,
	useRepoTags,
} from "../../../api/repo-queries";
import { LoadError, Skeleton } from "../../../components/ui/QueryState";
import { Segmented } from "../../../components/ui/Segmented";
import { dayKey, formatCount } from "../../../lib/format";
import { useBreakpoint } from "../../../lib/viewport";
import { ProjectGate, ProjectShell } from "../ProjectShell";
import { useDayTitle } from "./day-title";
import { RepoGate } from "./RepoGate";
import { RepoNav } from "./RepoNav";
import { VersionDetail } from "./VersionDetail";

const UNRELEASED = "HEAD";

/** 列表里的一版；`tag` 缺省 = 还没发布的。 */
export interface Version {
	key: string;
	name: string;
	/** 到哪个提交为止 */
	commit: string;
	tag?: RepoTag;
	previous?: string;
	count?: RepoTag["count"];
}

function groupOf(t: RepoTag): string {
	if (!t.version) return "other";
	if (t.prefix) return `p:${t.prefix}`;
	return t.prerelease ? "pre" : "stable";
}

/** 各组的 id：正式版、预发布、带前缀的（最近发过的在前）、没有版本号的。 */
function groupsOf(tags: readonly RepoTag[]): string[] {
	const seen = [...new Set(tags.map(groupOf))];
	const order = (g: string) =>
		["stable", "pre"].indexOf(g) + 1 || (g === "other" ? 9 : 5);
	return seen.sort((a, b) => order(a) - order(b));
}

function versionsOf(
	data: RepoTagList,
	group: string,
	unreleased: string,
): Version[] {
	const latest = data.tags.find((x) => x.name === data.latest);
	const out = data.tags
		.filter((x) => groupOf(x) === group)
		.map(
			(x): Version => ({
				key: x.name,
				name:
					x.prefix && x.name.startsWith(x.prefix)
						? x.name.slice(x.prefix.length).replace(/^[-_/@.]+/, "")
						: x.name,
				commit: x.commit,
				tag: x,
				previous: x.previous,
				count: x.count,
			}),
		);
	const here = latest ? groupOf(latest) === group : true;
	if (here && data.unreleased?.commits !== 0)
		out.unshift({
			key: UNRELEASED,
			name: unreleased,
			commit: data.baseCommit,
			previous: data.latest,
			count: data.unreleased,
		});
	return out;
}

/** 横条按次数等比；最大的一版超过第二名两倍时封顶，免得把别的都压扁（实际次数写在旁边）。 */
export function barMax(counts: readonly number[]): number {
	const [first = 1, second = 0] = counts.toSorted((a, b) => b - a);
	return Math.max(1, second && first > 2 * second ? second * 1.25 : first);
}

function VersionList({
	versions,
	merges,
	selected,
	onSelect,
	none,
}: {
	versions: Version[];
	/** 有合并提交：数「合入」而不是「提交」 */
	merges: boolean;
	selected?: string;
	onSelect: (key: string) => void;
	none: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const day = useDayTitle();
	const amount = (n: number) =>
		t(merges ? "projectRepo.tags.merges" : "projectRepo.tags.commits", {
			count: n,
			n: formatCount(n),
		});
	const max = barMax(versions.map((v) => v.count?.mainline ?? 0));
	return (
		<nav aria-label={t("projectRepo.nav.tags")} data-testid="repo-versions">
			{/* 各行共用同一组列宽：日期对齐，横条的总长也相同 */}
			<ul className="grid grid-cols-[1.875rem_minmax(0,1fr)_auto]">
				{versions.map((v, i) => {
					const n = v.count?.mainline;
					return (
						<li
							key={v.key}
							className="relative col-span-3 grid grid-cols-subgrid"
						>
							{i < versions.length - 1 && (
								<span
									aria-hidden
									className="absolute top-5 -bottom-5 left-[17px] w-0.5 bg-border"
								/>
							)}
							<button
								type="button"
								data-version={v.key}
								aria-current={v.key === selected || undefined}
								onClick={() => onSelect(v.key)}
								className={`relative col-span-3 grid grid-cols-subgrid items-baseline gap-y-1.5 rounded-md py-2 pr-2.5 pl-2 text-left transition-colors duration-150 max-sm:py-3 ${v.key === selected ? "bg-active" : "hover:bg-hover"}`}
							>
								<span
									aria-hidden
									className={`relative z-10 ml-[5px] size-2.5 self-center rounded-full ring-3 ring-[var(--panel)] ${
										v.tag
											? v.key === selected
												? "bg-accent"
												: "bg-faint"
											: "border-2 border-accent bg-panel"
									}`}
								/>
								<b className="truncate font-semibold text-base" title={v.key}>
									{v.name}
								</b>
								<time className="text-right text-faint text-xs tabular-nums">
									{v.tag
										? day(dayKey(v.tag.ts)).date
										: t("projectRepo.tags.now")}
								</time>
								{n !== undefined && (
									<>
										<span
											title={amount(n)}
											className="col-start-2 self-center pr-4"
										>
											<span
												className="block h-1.5 min-w-1.5 rounded-full bg-[color-mix(in_oklab,var(--brand)_45%,var(--panel))]"
												style={{
													width: `${Math.min(100, (n / max) * 100)}%`,
												}}
											/>
										</span>
										<small className="text-right text-faint text-xs tabular-nums">
											{amount(n)}
										</small>
									</>
								)}
							</button>
						</li>
					);
				})}
			</ul>
			{none && (
				<p className="py-6 text-center text-muted text-sm">
					{t("projectRepo.refs.none")}
				</p>
			)}
		</nav>
	);
}

function Tags({
	project,
	split,
}: {
	project: Project;
	split: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const q = useRepoTags(project.id);
	const [sp] = useSearchParams();
	const navigate = useNavigate();
	const base = `/projects/${project.id}/tags`;
	const tags = q.data?.tags ?? [];
	const groups = groupsOf(tags);
	const want = sp.get("v");
	const wanted = tags.find((x) => x.name === want);
	const latest = tags.find((x) => x.name === q.data?.latest);
	const group =
		(wanted && groupOf(wanted)) ??
		groups.find((g) => g === sp.get("g")) ??
		(latest && groupOf(latest)) ??
		"stable";
	const versions = q.data
		? versionsOf(q.data, group, t("projectRepo.tags.unreleased"))
		: [];
	const at =
		versions.find((v) => v.key === want) ??
		(split ? (versions.find((v) => v.tag) ?? versions[0]) : undefined);
	const merges =
		(q.data?.unreleased?.commits ?? 0) > (q.data?.unreleased?.mainline ?? 0) ||
		tags.some((x) => x.count && x.count.commits > x.count.mainline);
	const name = (g: string) =>
		g.startsWith("p:")
			? t(`projectRepo.tags.prefix.${g.slice(2)}`, { defaultValue: g.slice(2) })
			: t(`projectRepo.tags.group.${g as "stable" | "pre" | "other"}`);
	const list = q.data && (
		<VersionList
			versions={versions}
			merges={merges}
			selected={at?.key}
			onSelect={(key) =>
				navigate(
					`${base}?${new URLSearchParams({ ...(key === UNRELEASED && sp.get("g") ? { g: group } : {}), v: key })}`,
				)
			}
			none={tags.length === 0}
		/>
	);
	const detail = at && q.data && (
		<VersionDetail
			key={at.key}
			project={project}
			version={at}
			older={versions.slice(versions.indexOf(at) + 1)}
			tags={tags}
			merges={merges}
			onBack={split ? undefined : () => navigate(`${base}?g=${group}`)}
		/>
	);
	return (
		<div
			data-testid="repo-tags"
			className={`flex flex-col gap-3 ${split ? "min-h-0 flex-1" : ""}`}
		>
			<div className="flex flex-wrap items-center gap-2">
				<RepoNav projectId={project.id} />
				{groups.length > 1 && (
					<Segmented
						label={t("projectRepo.nav.tags")}
						value={group}
						options={groups}
						attr="data-group"
						text={name}
						onChange={(g) => navigate(`${base}?g=${encodeURIComponent(g)}`)}
					/>
				)}
			</div>
			<LoadError query={q} />
			{q.isPending ? (
				<div
					className={
						split ? "grid grid-cols-[18rem_minmax(0,1fr)] gap-3" : undefined
					}
				>
					<Skeleton variant="rows" count={6} />
					{split && <Skeleton variant="block" height={220} />}
				</div>
			) : split ? (
				q.data && (
					<div className="grid min-h-0 flex-1 grid-cols-[18rem_minmax(0,1fr)] grid-rows-[minmax(0,1fr)] gap-3">
						<div className="overflow-y-auto rounded-lg border border-border bg-panel p-2">
							{list}
						</div>
						<div className="overflow-y-auto rounded-lg border border-border bg-panel">
							{detail}
						</div>
					</div>
				)
			) : (
				detail || <div className="-mx-2">{list}</div>
			)}
		</div>
	);
}

export function TagsPage(): ReactNode {
	const { t } = useTranslation();
	const split = useBreakpoint() === "expanded";
	return (
		<ProjectGate>
			{(p: Project) => (
				<ProjectShell
					project={p}
					wide
					fill={split}
					crumbs={[{ label: t("projectRepo.nav.tags") }]}
				>
					<RepoGate project={p}>
						{() => <Tags project={p} split={split} />}
					</RepoGate>
				</ProjectShell>
			)}
		</ProjectGate>
	);
}
