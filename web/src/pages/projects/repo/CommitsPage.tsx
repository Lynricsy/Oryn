/**
 * 提交子页（M24 阶段 ②，`/projects/<id>/commits[/<sha>]`）。查询参数都进地址，切分区回来与刷新都保持：
 * `?ref=` 选分支或标签（缺省 = 基线），`?path=` 只看某个文件或目录的提交，`?view=all` 列出全部提交（带分叉图；
 * 缺省是主线，一次合入算一条），`?who=` 只看某个 role 或作者。
 * 宽屏（expanded）左列表右详情，两栏各自内部滚动、页面不整页滚，没选提交时右侧是最新一条；其它宽度没有 `<sha>` 时
 * 只有列表（整页滚动），有时只有详情（带返回钮）。
 */
import {
	type ReactNode,
	type RefObject,
	useDeferredValue,
	useEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import type { Project } from "../../../api/client";
import {
	useRepoActivity,
	useRepoCommits,
	useRepoCounts,
} from "../../../api/repo-queries";
import { Avatar } from "../../../components/ui/data";
import { FileTypeIcon } from "../../../components/ui/FileTypeIcon";
import { IdentityAvatar } from "../../../components/ui/IdentityAvatar";
import { Icon } from "../../../components/ui/icons";
import { Button, IconButton } from "../../../components/ui/primitives";
import { Skeleton } from "../../../components/ui/QueryState";
import { Segmented } from "../../../components/ui/Segmented";
import { baseName } from "../../../lib/file-source";
import { formatCount } from "../../../lib/format";
import { useDebounced } from "../../../lib/use-debounced";
import { useBreakpoint } from "../../../lib/viewport";
import { ProjectGate, ProjectShell } from "../ProjectShell";
import { CommitDays } from "./CommitDays";
import { CommitDetail } from "./CommitDetail";
import { useAuthorAvatars, useRoleFace } from "./CommitLead";
import { CommitList } from "./CommitList";
import { repoFileHref } from "./paths";
import { RefPicker } from "./RefPicker";
import { RepoFind } from "./RepoFind";
import { RepoGate } from "./RepoGate";
import { RepoNav } from "./RepoNav";

export function CommitsPage(): ReactNode {
	return <ProjectGate>{(p) => <Commits project={p} />}</ProjectGate>;
}

/** 列表最上面那天：滚动时更新，柱图跟着高亮。 */
function useTopDay(
	list: RefObject<HTMLDivElement | null>,
	key: unknown,
): string | undefined {
	const [day, setDay] = useState<string>();
	// biome-ignore lint/correctness/useExhaustiveDependencies: key 变化（换了列表、加载了新的一页）时重新量一次
	useEffect(() => {
		const el = list.current;
		const box = el?.closest<HTMLElement>(".overflow-y-auto");
		if (!el || !box) return;
		const read = () => {
			const top = box.getBoundingClientRect().top + 48;
			let at: string | undefined;
			for (const h of el.querySelectorAll<HTMLElement>("[data-day]")) {
				if (at !== undefined && h.getBoundingClientRect().top > top) break;
				at = h.dataset.day;
			}
			setDay(at);
		};
		read();
		box.addEventListener("scroll", read, { passive: true });
		return () => box.removeEventListener("scroll", read);
	}, [list, key]);
	return day;
}

function CommitsBody({
	project,
	refName,
	isBase,
	split,
	bar,
}: {
	project: Project;
	refName: string;
	/** 看的就是基线分支：只有它有总数 */
	isBase: boolean;
	split: boolean;
	/** 窄屏看一个提交时，页头里留给改动抬头的位置 */
	bar: HTMLElement | null;
}): ReactNode {
	const { t } = useTranslation();
	const { sha } = useParams();
	const [sp, setSp] = useSearchParams();
	const navigate = useNavigate();
	const face = useRoleFace();
	const list = useRef<HTMLDivElement>(null);
	const [find, setFind] = useState("");
	const q = useDebounced(useDeferredValue(find), 250).trim();
	const path = sp.get("path") ?? "";
	const who = sp.get("who") ?? "";
	const counts = useRepoCounts(project.id).data;
	// 没有合并的仓库主线就是全部，不分两种看法
	const merges = !!counts && counts.commits > counts.mainline;
	const all = sp.get("view") === "all" || path !== "";
	const base = `/projects/${project.id}/commits`;
	const search = sp.toString() ? `?${sp}` : "";
	const href = (s: string) => `${base}/${s}${search}`;

	// 点柱子跳到还没加载到的一天：从那天开始列。换了条件就作废
	const scope = JSON.stringify([refName, path, who, all, q]);
	const [jump, setJump] = useState<{ scope: string; from: string }>();
	const from = jump?.scope === scope ? jump.from : undefined;
	const commits = useRepoCommits(project.id, {
		ref: refName,
		path,
		who,
		q,
		firstParent: !all,
		stats: true,
		from,
	});
	const activity = useRepoActivity(project.id, {
		ref: refName,
		who,
		enabled: path === "",
	}).data;
	const first = commits.data?.pages[0]?.commits[0]?.sha;
	const topDay = useTopDay(
		list,
		`${scope}${from}${commits.data?.pages.length ?? 0}`,
	);
	const people = activity?.people ?? [];
	const authorAvatar = useAuthorAvatars(
		project.id,
		people.flatMap((p) =>
			p.role
				? []
				: (commits.data?.pages
						.flatMap((x) => x.commits)
						.filter((c) => c.authorEmail === p.email)
						.slice(0, 1) ?? []),
		),
	);

	const param = (key: "view" | "who", value: string) =>
		setSp(
			(p) => {
				if (value) p.set(key, value);
				else p.delete(key);
				return p;
			},
			{ replace: true },
		);
	const goDay = (date: string) => {
		const head = list.current?.querySelector<HTMLElement>(
			`[data-day="${date}"]`,
		);
		const box = head?.closest<HTMLElement>(".overflow-y-auto");
		if (head && box) {
			const stick = split ? 0 : 56;
			box.scrollTop +=
				head.getBoundingClientRect().top -
				box.getBoundingClientRect().top -
				stick;
			return;
		}
		if (!activity) return;
		// 柱图数的是主线：在别的看法里点，回到主线再跳
		if (all) param("view", "");
		setFind("");
		const skip = activity.days
			.filter((d) => d.date > date)
			.reduce((n, d) => n + d.count, 0);
		setJump({
			scope: JSON.stringify([refName, path, who, false, ""]),
			from: `${activity.commit}:${skip}`,
		});
		if (box) box.scrollTop = 0;
	};

	// 宽屏：↑ ↓（或 j k）换上一条、下一条；焦点在输入框、菜单或详情里时不管
	const step = (by: number) => {
		const rows = [
			...(list.current?.querySelectorAll<HTMLElement>("[data-sha]") ?? []),
		];
		const at = rows.findIndex((r) => r.dataset.sha === (sha ?? first));
		const next = rows[at + by];
		if (!next?.dataset.sha) return false;
		navigate(href(next.dataset.sha), { replace: true });
		next.scrollIntoView({ block: "nearest" });
		return true;
	};
	const stepRef = useRef(step);
	stepRef.current = step;
	useEffect(() => {
		if (!split) return;
		const onKey = (e: KeyboardEvent) => {
			if (e.metaKey || e.ctrlKey || e.altKey || e.defaultPrevented) return;
			const at = e.target;
			if (
				at instanceof Element &&
				at !== document.body &&
				(!list.current?.contains(at) || at.closest("button"))
			)
				return;
			const by =
				e.key === "ArrowDown" || e.key === "j"
					? 1
					: e.key === "ArrowUp" || e.key === "k"
						? -1
						: 0;
			if (by && stepRef.current(by)) e.preventDefault();
		};
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	}, [split]);

	const pick = sha ?? (split ? first : undefined);
	const detail = pick && (
		<CommitDetail
			key={pick}
			projectId={project.id}
			sha={pick}
			parentHref={href}
			side={split}
			bar={split ? undefined : bar}
		/>
	);
	if (detail && !split) return detail;

	const views = merges && path === "";
	// 只有一两天有提交的仓库画不成图
	const chart = !!activity && activity.days.length > 2;
	const total = (n: number | undefined) =>
		isBase &&
		n !== undefined && (
			<span className="ml-1 font-normal text-faint tabular-nums">
				{formatCount(n)}
			</span>
		);
	const head = (
		<div
			className={`flex shrink-0 flex-col gap-2.5 border-border border-b pb-2.5 ${split ? "p-3" : ""}`}
		>
			{chart && (
				<CommitDays
					days={activity.days}
					at={topDay}
					merges={merges}
					analysis={`/projects/${project.id}/analysis`}
					onPick={goDay}
				/>
			)}
			{(views || people.length > 1) && (
				<div className="flex min-w-0 items-center gap-2">
					{views && (
						<Segmented
							label={t("projectRepo.commits.viewLabel")}
							value={all ? "all" : "main"}
							options={["main", "all"] as const}
							attr="data-view"
							text={(v) => (
								<span title={t(`projectRepo.commits.viewHint.${v}`)}>
									{t(`projectRepo.commits.view.${v}`)}
									{total(v === "main" ? counts?.mainline : counts?.commits)}
								</span>
							)}
							onChange={(v) => param("view", v === "all" ? "all" : "")}
						/>
					)}
					<span className="flex-1" />
					{people.length > 1 && (
						<fieldset
							aria-label={t("projectRepo.commits.who")}
							className="flex min-w-0 gap-0.5 overflow-hidden"
						>
							{people.slice(0, 6).map((p) => {
								const role = p.role && face(p.role);
								const name = role?.name ?? p.name;
								return (
									<button
										key={p.key}
										type="button"
										aria-pressed={who === p.key}
										aria-label={t("projectRepo.commits.onlyWho", { name })}
										title={name}
										onClick={() => param("who", who === p.key ? "" : p.key)}
										className="grid shrink-0 place-items-center rounded-md p-1 transition-colors duration-150 hover:bg-hover aria-pressed:bg-active aria-pressed:ring-[1.5px] aria-pressed:ring-[var(--brand)] aria-pressed:ring-inset"
									>
										{role ? (
											<IdentityAvatar
												identity={role.identity}
												of={role.of}
												glyph={role.glyph}
												size={22}
											/>
										) : (
											<Avatar
												name={p.name}
												src={authorAvatar(p.email, 22)}
												size={22}
												round
											/>
										)}
									</button>
								);
							})}
						</fieldset>
					)}
				</div>
			)}
			{path && (
				<div
					data-testid="repo-commits-path"
					className="flex h-8 items-center gap-2 rounded-md bg-accent/10 pr-1 pl-2.5 text-accent-ink text-xs"
				>
					<FileTypeIcon name={baseName(path)} size={14} />
					<Link
						to={repoFileHref(project.id, path, refName)}
						title={path}
						className="min-w-0 flex-1 truncate font-mono hover:underline"
					>
						{path}
					</Link>
					<IconButton
						icon="close"
						box="xs"
						label={t("projectRepo.commits.clearPath")}
						onClick={() =>
							navigate(`${base}?ref=${encodeURIComponent(refName)}`)
						}
					/>
				</div>
			)}
			{from && (
				<Button size="sm" onClick={() => setJump(undefined)}>
					<Icon name="chevronUp" size={13} aria-hidden />
					{t("projectRepo.commits.toLatest")}
				</Button>
			)}
		</div>
	);
	const showHead = chart || views || people.length > 1 || path !== "" || !!from;
	const rows = (
		<div ref={list}>
			<CommitList
				projectId={project.id}
				query={commits}
				href={href}
				selected={pick || undefined}
				graph={all && merges && path === "" && q === "" && who === ""}
				days={!all && q === "" ? activity?.days : undefined}
				empty={t(
					q || who ? "projectRepo.commits.noMatch" : "projectRepo.commits.none",
				)}
			/>
		</div>
	);
	return (
		<div
			data-testid="repo-commits"
			className={`flex flex-col gap-3 ${split ? "min-h-0 flex-1" : ""}`}
		>
			<div className="flex flex-wrap items-center gap-2">
				<RepoNav projectId={project.id} />
				<RefPicker
					projectId={project.id}
					value={refName}
					onChange={(ref) =>
						navigate(
							`${base}?${new URLSearchParams({ ref, ...(path ? { path } : {}) })}`,
						)
					}
				/>
				<RepoFind
					label={t("projectRepo.commits.find")}
					value={find}
					onChange={setFind}
				/>
			</div>
			{split ? (
				<div className="grid min-h-0 flex-1 grid-cols-[minmax(20rem,min(26rem,40%))_minmax(0,1fr)] grid-rows-[minmax(0,1fr)] gap-3">
					<section
						aria-label={t("projectRepo.nav.commits")}
						className="flex min-h-0 flex-col overflow-hidden rounded-lg border border-border bg-panel"
					>
						{showHead && head}
						<div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-1.5 pb-2">
							{rows}
						</div>
					</section>
					<div className="min-h-0 min-w-0">
						{detail ||
							(commits.isPending && <Skeleton variant="block" height={120} />)}
					</div>
				</div>
			) : (
				<>
					{showHead && head}
					<div className="-mx-2">{rows}</div>
				</>
			)}
		</div>
	);
}

function Commits({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const { sha } = useParams();
	const [sp] = useSearchParams();
	const split = useBreakpoint() === "expanded";
	const [bar, setBar] = useState<HTMLElement | null>(null);
	const search = sp.toString() ? `?${sp}` : "";
	return (
		<ProjectShell
			project={project}
			wide
			// 宽屏左右分栏时两栏各自滚动，窄屏的提交详情自己滚；窄屏的列表照常整页滚
			fill={split || !!sha}
			actions={
				!split &&
				sha && <div ref={setBar} className="flex shrink-0 items-center" />
			}
			crumbs={
				sha
					? [
							{
								label: t("projectRepo.nav.commits"),
								to: `/projects/${project.id}/commits${search}`,
							},
							{ label: sha.slice(0, 7) },
						]
					: [{ label: t("projectRepo.nav.commits") }]
			}
		>
			<RepoGate project={project}>
				{(status) => {
					const refName = sp.get("ref") || status.baseBranch || "";
					return (
						<CommitsBody
							project={project}
							refName={refName}
							isBase={refName === status.baseBranch}
							split={split}
							bar={bar}
						/>
					);
				}}
			</RepoGate>
		</ProjectShell>
	);
}
