/**
 * 一个版本的详情：合入多少次、改了哪些目录、谁做的，下面按类型列出每次合入（改得多的在前）；有发布说明时可以切过去看。
 * 一半以上的标题认不出类型时（仓库不写 `feat:` 这类前缀）改成按天列。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useSearchParams } from "react-router";
import type { Project } from "../../../api/client";
import {
	type RepoCommit,
	type RepoComparison,
	type RepoReleaseNotes,
	type RepoTag,
	useRepoCompare,
	useRepoReleaseNotes,
	useRetryRepoReleaseNotes,
} from "../../../api/repo-queries";
import { useNow } from "../../../components/layout/pane-parts";
import { Markdown } from "../../../components/markdown/Markdown";
import { Icon, type IconName } from "../../../components/ui/icons";
import {
	Button,
	EmptyState,
	IconButton,
	Menu,
} from "../../../components/ui/primitives";
import { LoadError, Skeleton } from "../../../components/ui/QueryState";
import { Segmented } from "../../../components/ui/Segmented";
import {
	dayKey,
	formatCount,
	formatRelative,
	formatShort,
} from "../../../lib/format";
import { COMMIT_KINDS, type CommitKind, kindGlyph } from "../../../lib/gitmoji";
import {
	CommitLead,
	commitTitle,
	useAuthorAvatars,
	useRoleFace,
} from "./CommitLead";
import { Delta } from "./CommitStat";
import { useDayTitle } from "./day-title";
import type { Version } from "./TagsPage";

const KIND_FIRST = 6;
/** 按天列时一次放出多少条 */
const DAY_STEP = 100;
const BARS_MAX = 31;
const PEOPLE_MAX = 5;
const DAY_MS = 86_400_000;

type AuthorAvatar = ReturnType<typeof useAuthorAvatars>;
type Group = CommitKind | "other";

export function VersionDetail({
	project,
	version: v,
	older,
	tags,
	merges,
	onBack,
}: {
	project: Project;
	version: Version;
	/** 同一组里更早的版本，可以换着比 */
	older: Version[];
	tags: readonly RepoTag[];
	merges: boolean;
	/** 窄屏：回到版本列表 */
	onBack?: () => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const [sp, setSp] = useSearchParams();
	const [tab, setTab] = useState<"changes" | "notes">("changes");
	const from = older.find((x) => x.key === sp.get("from"))?.key ?? v.previous;
	// 用提交而不是名字去比：标签可能与分支同名，名字里也可能有地址里不能写的字符
	const q = useRepoCompare(
		project.id,
		tags.find((x) => x.name === from)?.commit,
		v.commit,
	);
	const notes = useRepoReleaseNotes(project.id, v.tag?.name).data;
	const ref = v.tag ? `?ref=${encodeURIComponent(v.tag.name)}` : "";
	// 没写说明的版本不给这一面；没问到时留着，里面写原因
	const hasNotes = !!notes?.body || !!notes?.issue;
	return (
		<article
			data-testid="repo-version"
			className="@container flex flex-col gap-4 pb-7 sm:px-5 sm:pt-4"
		>
			<header className="flex flex-wrap items-center gap-x-2 gap-y-1">
				{onBack && (
					<IconButton icon="back" label={t("common.back")} onClick={onBack} />
				)}
				<h2
					title={v.key}
					className="min-w-0 truncate font-semibold text-3xl tracking-tight max-sm:text-2xl"
				>
					{v.name}
				</h2>
				<p className="self-end pb-1 text-muted text-xs tabular-nums max-sm:order-last max-sm:w-full">
					{v.tag
						? new Intl.DateTimeFormat(i18n.language, {
								dateStyle: "long",
							}).format(v.tag.ts)
						: from
							? t("projectRepo.tags.since", { tag: from })
							: t("projectRepo.tags.sinceStart")}
				</p>
				<span className="flex-1" />
				{older.length > 0 && from && (
					<Menu
						align="right"
						items={older.map((x) => ({
							key: x.key,
							label: x.name,
							icon: "tag" as const,
							checked: x.key === from,
							onSelect: () =>
								setSp(
									{
										v: v.key,
										...(x.key === v.previous ? {} : { from: x.key }),
									},
									{ replace: true },
								),
						}))}
						trigger={(props) => (
							<Button
								{...props}
								size="sm"
								icon="diff"
								aria-label={t("projectRepo.tags.compareWith", { tag: from })}
							>
								<span className="max-w-32 truncate font-mono">
									{older.find((x) => x.key === from)?.name ?? from}
								</span>
								<Icon
									name="chevronDown"
									size={12}
									aria-hidden
									className="shrink-0 text-faint"
								/>
							</Button>
						)}
					/>
				)}
				<HeadLink
					to={`/projects/${project.id}/commits${ref}`}
					icon="commit"
					label={t("projectRepo.tags.seeCommits")}
				/>
				<HeadLink
					to={`/projects/${project.id}/files${ref}`}
					icon="folderOpen"
					label={t("projectRepo.tags.seeFiles")}
				/>
			</header>
			<LoadError query={q} />
			{q.isPending && (
				<>
					<div className="grid @2xl:grid-cols-3 gap-3">
						{["a", "b", "c"].map((k) => (
							<Skeleton key={k} variant="block" height={122} />
						))}
					</div>
					<Skeleton variant="rows" count={6} />
				</>
			)}
			{q.data && (
				<Changes
					project={project}
					data={q.data}
					merges={merges}
					tabs={
						hasNotes ? (
							<Segmented
								label={v.name}
								value={tab}
								options={["changes", "notes"] as const}
								attr="data-tab"
								text={(x) => t(`projectRepo.tags.${x}`)}
								onChange={setTab}
							/>
						) : undefined
					}
					notes={
						hasNotes &&
						tab === "notes" &&
						v.tag && (
							<Notes projectId={project.id} tag={v.tag.name} notes={notes} />
						)
					}
				/>
			)}
		</article>
	);
}

function Notes({
	projectId,
	tag,
	notes,
}: {
	projectId: string;
	tag: string;
	notes: RepoReleaseNotes;
}): ReactNode {
	const { t } = useTranslation();
	const retry = useRetryRepoReleaseNotes(projectId, tag);
	const { body, url, issue } = notes;
	const why = issue && t(`projectRepo.pull.issue.${issue.reason}`);
	const again =
		issue?.reason === "not_connected" ? (
			<Link
				to="/settings/git"
				className="font-medium text-accent-ink text-sm hover:underline"
			>
				{t("projectRepo.tags.connect")}
			</Link>
		) : (
			<Button
				size="sm"
				icon="refresh"
				busy={retry.isPending}
				onClick={() => retry.mutate()}
			>
				{t("loadState.retry")}
			</Button>
		);
	if (!body)
		return (
			<div data-testid="repo-notes">
				<EmptyState icon="alert" title={t("projectRepo.tags.notesFailed")}>
					<div className="flex flex-col items-center gap-3">
						<p>{why}</p>
						{again}
					</div>
				</EmptyState>
			</div>
		);
	return (
		<div className="flex min-w-0 flex-col gap-3" data-testid="repo-notes">
			{issue && (
				<div className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-md bg-raised px-3 py-2 text-muted text-xs">
					<span className="min-w-0 flex-1">
						{t("projectRepo.tags.notesOwn", { why })}
					</span>
					{again}
				</div>
			)}
			<Markdown text={body} document />
			{url && (
				<a
					href={url}
					target="_blank"
					rel="noreferrer"
					className="inline-flex items-center gap-1 self-start text-accent-ink text-xs hover:underline"
				>
					{t("projectRepo.branches.openPull")}
					<Icon name="external" size={12} aria-hidden />
				</a>
			)}
		</div>
	);
}

function HeadLink({
	to,
	icon,
	label,
}: {
	to: string;
	icon: IconName;
	label: string;
}): ReactNode {
	return (
		<Link
			to={to}
			title={label}
			aria-label={label}
			className="inline-flex size-8 shrink-0 items-center justify-center rounded-md text-muted transition-colors duration-150 hover:bg-hover hover:text-fg pointer-coarse:size-10"
		>
			<Icon name={icon} size={16} aria-hidden />
		</Link>
	);
}

function Changes({
	project,
	data,
	merges,
	tabs,
	notes,
}: {
	project: Project;
	data: RepoComparison;
	merges: boolean;
	tabs?: ReactNode;
	/** 正在看发布说明时替换清单 */
	notes?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const [only, setOnly] = useState<Group>();
	const avatar = useAuthorAvatars(project.id, data.commits);
	const groups = useMemo(() => {
		const by = new Map<Group, RepoCommit[]>();
		for (const c of data.commits) {
			const k = commitTitle(c).kind ?? "other";
			const l = by.get(k);
			if (l) l.push(c);
			else by.set(k, [c]);
		}
		const size = (c: RepoCommit) =>
			(c.stat?.additions ?? 0) + (c.stat?.deletions ?? 0);
		return ([...COMMIT_KINDS, "other"] as const).flatMap((k) => {
			const list = by.get(k);
			return list ? [{ k, list: list.sort((a, b) => size(b) - size(a)) }] : [];
		});
	}, [data.commits]);
	const people = useMemo(() => peopleOf(data.commits), [data.commits]);
	const other = groups.find((g) => g.k === "other")?.list.length ?? 0;
	const typed = other * 2 < data.commits.length;
	if (data.commits.length === 0)
		return (
			<p className="py-10 text-center text-muted text-sm">
				{t("projectRepo.tags.same")}
			</p>
		);
	return (
		<>
			<div
				className={`grid gap-3 @md:grid-cols-2 ${people.length > 1 ? "@2xl:grid-cols-3" : ""}`}
			>
				<MergeCard data={data} merges={merges} />
				{data.files > 0 && <AreaCard data={data} />}
				{/* 只有一个人时，每行前面已经写着 */}
				{people.length > 1 && <PeopleCard people={people} avatar={avatar} />}
			</div>
			<div className="flex min-h-8 flex-wrap items-center gap-2">
				{tabs ?? (
					<h3 className="font-semibold text-sm">
						{t("projectRepo.tags.changes")}
					</h3>
				)}
				<span className="flex-1" />
				{!notes && typed && groups.length > 1 && (
					<div className="flex min-w-0 gap-0.5 max-sm:w-full max-sm:overflow-x-auto max-sm:[scrollbar-width:none] sm:flex-wrap">
						{groups.map(({ k, list }) => (
							<button
								key={k}
								type="button"
								aria-pressed={only === k}
								onClick={() => setOnly(only === k ? undefined : k)}
								className={`inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full px-2.5 text-xs transition-colors duration-150 pointer-coarse:h-9 ${only === k ? "bg-active text-fg" : "text-muted hover:bg-hover"}`}
							>
								{t(`projectRepo.kind.${k}`)}
								<small className="text-2xs text-faint tabular-nums">
									{list.length}
								</small>
							</button>
						))}
					</div>
				)}
			</div>
			{notes ||
				(typed ? (
					groups
						.filter((g) => !only || g.k === only)
						.map(({ k, list }) => (
							<KindList
								key={k}
								kind={k}
								commits={list}
								open={only === k}
								project={project}
								avatar={avatar}
							/>
						))
				) : (
					<DayList commits={data.commits} project={project} avatar={avatar} />
				))}
			{!notes && data.truncated && (
				<p className="text-center text-faint text-xs">
					{t("projectRepo.tags.truncated", { count: data.commits.length })}
				</p>
			)}
		</>
	);
}

const CARD = "flex min-w-0 flex-col rounded-lg bg-raised p-3.5";

/** 每天合入几次；前后不到六天时按时段分成 24 根，否则按天，最多最近 31 天。 */
function barsOf(
	commits: readonly RepoCommit[],
	label: (ts: number, hour: boolean) => string,
): { key: string; label: string; n: number }[] {
	const ts = commits.map((c) => c.committedAt);
	const lo = Math.min(...ts);
	const hi = Math.max(...ts);
	if (commits.length > 3 && hi - lo < 6 * DAY_MS) {
		const step = (hi - lo) / 24 || 1;
		const bars = Array.from({ length: 24 }, (_, i) => ({
			key: String(i),
			label: label(lo + i * step, true),
			n: 0,
		}));
		for (const x of ts) {
			const b = bars[Math.min(23, Math.floor((x - lo) / step))];
			if (b) b.n++;
		}
		return bars;
	}
	const count = new Map<string, number>();
	for (const x of ts) count.set(dayKey(x), (count.get(dayKey(x)) ?? 0) + 1);
	const bars: { key: string; label: string; n: number }[] = [];
	const end = new Date(hi);
	const at = new Date(lo);
	at.setHours(12, 0, 0, 0);
	end.setHours(12, 0, 0, 0);
	const first = new Date(end);
	first.setDate(first.getDate() - BARS_MAX + 1);
	if (at < first) at.setTime(first.getTime());
	for (; at <= end; at.setDate(at.getDate() + 1)) {
		const key = dayKey(at.getTime());
		bars.push({
			key,
			label: label(at.getTime(), false),
			n: count.get(key) ?? 0,
		});
	}
	return bars;
}

function MergeCard({
	data,
	merges,
}: {
	data: RepoComparison;
	merges: boolean;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const bars = useMemo(
		() =>
			barsOf(data.commits, (ts, hour) =>
				new Intl.DateTimeFormat(i18n.language, {
					month: "long",
					day: "numeric",
					...(hour ? { hour: "2-digit", minute: "2-digit" } : {}),
				}).format(ts),
			),
		[data.commits, i18n.language],
	);
	const max = Math.max(1, ...bars.map((b) => b.n));
	return (
		<div className={CARD}>
			<div className="flex items-baseline gap-1.5">
				<b className="font-semibold text-2xl leading-none tracking-tight tabular-nums">
					{formatCount(data.mainline)}
				</b>
				<span className="text-muted text-xs">
					{t(
						merges
							? "projectRepo.tags.mergesUnit"
							: "projectRepo.tags.commitsUnit",
						{
							count: data.mainline,
						},
					)}
				</span>
				{merges && (
					<span className="ml-auto text-faint text-xs tabular-nums">
						{t("projectRepo.tags.commits", {
							count: data.total,
							n: formatCount(data.total),
						})}
					</span>
				)}
			</div>
			{bars.length > 1 && (
				<div className="mt-auto flex h-[4.25rem] items-end gap-[3px] pt-3">
					{bars.map((b) => (
						<span
							key={b.key}
							title={`${b.label} ${t("projectRepo.commits.times", { count: b.n })}`}
							className="max-w-6 flex-1 rounded-[2.5px] bg-[color-mix(in_oklab,var(--brand)_60%,var(--panel))]"
							style={{ height: b.n ? `${Math.max(8, (b.n / max) * 100)}%` : 2 }}
						/>
					))}
				</div>
			)}
		</div>
	);
}

const HUES = [285, 205, 150, 60, 25, 340, 110, 235];

/** 目录的颜色按名字取，换一版看时同一个目录还是同一种；撞色时顺延。乘数挑的是让常见目录名错开的一个。 */
function areaColors(names: readonly string[]): Map<string, string> {
	const used = new Set<number>();
	const out = new Map<string, string>();
	for (const name of names) {
		let h = 7;
		for (const ch of name)
			h = (h * 2679 + (ch.codePointAt(0) ?? 0)) % 1_000_003;
		let i = h % HUES.length;
		while (used.has(i) && used.size < HUES.length) i = (i + 1) % HUES.length;
		used.add(i);
		out.set(
			name,
			name ? `oklch(0.66 0.13 ${HUES[i]})` : "oklch(0.66 0.014 230)",
		);
	}
	return out;
}

const AREAS_NAMED = 4;

function AreaCard({ data }: { data: RepoComparison }): ReactNode {
	const { t } = useTranslation();
	const areas = data.areas.filter((a) => a.lines > 0);
	const lines = data.additions + data.deletions;
	const colors = areaColors(areas.map((a) => a.name));
	const name = (a: string) => a || t("projectRepo.tags.rootFiles");
	const share = (n: number) => `${Math.max(1, Math.round((n / lines) * 100))}%`;
	return (
		<div className={CARD}>
			<div className="flex flex-wrap items-baseline gap-x-2">
				<span className="font-semibold text-ok text-xl leading-none tabular-nums">
					+{formatShort(data.additions)}
				</span>
				{data.deletions > 0 && (
					<span className="font-semibold text-err text-xl leading-none tabular-nums">
						−{formatShort(data.deletions)}
					</span>
				)}
				<span className="text-muted text-xs tabular-nums">
					{t("projectRepo.tags.files", {
						count: data.files,
						n: formatCount(data.files),
					})}
				</span>
			</div>
			{areas.length > 0 && (
				<>
					<div className="mt-3.5 flex h-2.5 gap-0.5 overflow-hidden rounded-[3px]">
						{areas.map((a) => (
							<span
								key={a.name}
								title={`${name(a.name)} ${share(a.lines)}`}
								className="min-w-[3px]"
								style={{ flex: a.lines, background: colors.get(a.name) }}
							/>
						))}
					</div>
					<ul className="mt-2.5 flex flex-wrap gap-x-3.5 gap-y-1 text-xs">
						{areas.slice(0, AREAS_NAMED).map((a) => (
							<li key={a.name} className="flex min-w-0 items-center gap-1.5">
								<span
									aria-hidden
									className="size-2 shrink-0 rounded-[2.5px]"
									style={{ background: colors.get(a.name) }}
								/>
								<span className="truncate text-muted">{name(a.name)}</span>
								<span className="text-faint tabular-nums">
									{share(a.lines)}
								</span>
							</li>
						))}
					</ul>
				</>
			)}
		</div>
	);
}

interface Person {
	key: string;
	commit: RepoCommit;
	count: number;
}

/** 各合入了几次，多的在前。 */
function peopleOf(commits: readonly RepoCommit[]): Person[] {
	const by = new Map<string, Person>();
	for (const c of commits) {
		const key = c.role
			? `role:${c.role.role}`
			: `author:${c.authorEmail.toLowerCase()}`;
		const p = by.get(key);
		if (p) p.count++;
		else by.set(key, { key, commit: c, count: 1 });
	}
	return [...by.values()].sort((a, b) => b.count - a.count);
}

function PeopleCard({
	people,
	avatar,
}: {
	people: Person[];
	avatar: AuthorAvatar;
}): ReactNode {
	const face = useRoleFace();
	const top = people[0]?.count ?? 1;
	return (
		<ul className={`${CARD} gap-1.5`}>
			{people.slice(0, PEOPLE_MAX).map(({ key, commit: c, count }) => (
				<li key={key} className="flex items-center gap-2 text-xs">
					{/* 这里只说谁：不要类型的图 */}
					<CommitLead
						commit={{ ...c, subject: "", title: undefined, stat: undefined }}
						size={18}
						authorAvatar={avatar}
					/>
					<span className="w-20 shrink-0 truncate">
						{c.role ? face(c.role).name : c.authorName}
					</span>
					<span aria-hidden className="min-w-0 flex-1">
						<span
							className="block h-1.5 rounded-full bg-[color-mix(in_oklab,var(--brand)_55%,var(--panel))]"
							style={{ width: `${(count / top) * 100}%` }}
						/>
					</span>
					<span className="w-7 shrink-0 text-right text-faint tabular-nums">
						{count}
					</span>
				</li>
			))}
		</ul>
	);
}

function CommitLine({
	commit: c,
	project,
	avatar,
	time,
}: {
	commit: RepoCommit;
	project: Project;
	avatar: AuthorAvatar;
	time: string;
}): ReactNode {
	const { title, scope } = commitTitle(c);
	return (
		<li className="relative -mx-2 flex min-h-9 items-center gap-2.5 rounded-md px-2 text-sm hover:bg-hover pointer-coarse:min-h-11">
			<CommitLead commit={c} size={22} authorAvatar={avatar} />
			<Link
				to={`/projects/${project.id}/commits/${c.sha}`}
				title={title}
				className="min-w-0 flex-1 truncate after:absolute after:inset-0"
			>
				{title}
			</Link>
			{scope && (
				<span className="hidden max-w-32 shrink-0 truncate text-faint text-xs sm:inline">
					{scope}
				</span>
			)}
			<span className="flex shrink-0 justify-end sm:w-24">
				{c.stat && (
					<Delta additions={c.stat.additions} deletions={c.stat.deletions} />
				)}
			</span>
			<time className="hidden w-18 shrink-0 text-right text-faint text-xs tabular-nums sm:block">
				{time}
			</time>
		</li>
	);
}

function KindList({
	kind,
	commits,
	open,
	project,
	avatar,
}: {
	kind: Group;
	commits: RepoCommit[];
	/** 只看这一种时一次列全 */
	open: boolean;
	project: Project;
	avatar: AuthorAvatar;
}): ReactNode {
	const { t } = useTranslation();
	const now = useNow();
	const [all, setAll] = useState(false);
	const list = open || all ? commits : commits.slice(0, KIND_FIRST);
	return (
		<section data-testid="repo-version-kind" data-kind={kind}>
			<h3 className="mb-1 flex items-center gap-1.5 font-semibold text-sm">
				{kind !== "other" && <span aria-hidden>{kindGlyph(kind)}</span>}
				{t(`projectRepo.kind.${kind}`)}
				<small className="font-normal text-faint text-xs tabular-nums">
					{commits.length}
				</small>
			</h3>
			<ul>
				{list.map((c) => (
					<CommitLine
						key={c.sha}
						commit={c}
						project={project}
						avatar={avatar}
						time={formatRelative(c.committedAt, now)}
					/>
				))}
			</ul>
			{list.length < commits.length && (
				<MoreButton onClick={() => setAll(true)}>
					{t("projectRepo.tags.more", { count: commits.length - list.length })}
				</MoreButton>
			)}
		</section>
	);
}

function MoreButton({
	onClick,
	children,
}: {
	onClick: () => void;
	children: ReactNode;
}): ReactNode {
	return (
		<button
			type="button"
			onClick={onClick}
			className="inline-flex h-8 items-center font-medium text-accent-ink text-xs hover:underline pointer-coarse:h-11"
		>
			{children}
		</button>
	);
}

function DayList({
	commits,
	project,
	avatar,
}: {
	commits: RepoCommit[];
	project: Project;
	avatar: AuthorAvatar;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const day = useDayTitle();
	const [max, setMax] = useState(DAY_STEP);
	const days = new Map<string, RepoCommit[]>();
	for (const c of commits.slice(0, max)) {
		const key = dayKey(c.committedAt);
		const list = days.get(key);
		if (list) list.push(c);
		else days.set(key, [c]);
	}
	const time = new Intl.DateTimeFormat(i18n.language, {
		hour: "2-digit",
		minute: "2-digit",
	});
	return (
		<>
			{[...days].map(([key, list]) => (
				<section key={key}>
					<h3 className="mb-1 flex items-baseline gap-1.5 font-semibold text-sm">
						{day(key).date}
						<small className="font-normal text-faint text-xs">
							{day(key).weekday}
						</small>
					</h3>
					<ul>
						{list.map((c) => (
							<CommitLine
								key={c.sha}
								commit={c}
								project={project}
								avatar={avatar}
								time={time.format(c.committedAt)}
							/>
						))}
					</ul>
				</section>
			))}
			{commits.length > max && (
				<MoreButton onClick={() => setMax(max + DAY_STEP)}>
					{t("projectRepo.tags.more", { count: commits.length - max })}
				</MoreButton>
			)}
		</>
	);
}
