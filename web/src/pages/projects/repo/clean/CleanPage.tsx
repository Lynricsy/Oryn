/**
 * 清理分支（`/projects/<id>/branches?clean=1`）：在分支页原来的位置展开。名单里逐个去掉不想删的 → 再确认一次 → 逐个删 →
 * 结果，删掉的每一个都能用原来的提交号恢复。正在删时关掉页面不影响，再打开接着看进度。
 * 没有线程记录的单独一组，默认不勾，有自己的全选；删它们要在请求里逐个写明。
 * `&branch=<名字>` 从别处跳来：直接定位到它、只勾它（没有线程记录的只定位、不勾）；还不能清理时写明为什么。
 */
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import {
	type RepoBranch,
	type RepoCleanupBranch,
	type RepoCleanupItem,
	useRepoCleanup,
	useRepoCleanupLog,
	useStartRepoCleanup,
} from "../../../../api/repo-queries";
import { useNow } from "../../../../components/layout/pane-parts";
import { InfoTip } from "../../../../components/ui/InfoTip";
import { Icon } from "../../../../components/ui/icons";
import {
	Button,
	Checkbox,
	describeError,
	EmptyState,
	IconButton,
} from "../../../../components/ui/primitives";
import { LoadError, Skeleton } from "../../../../components/ui/QueryState";
import { formatDateTime, formatRelative } from "../../../../lib/format";
import { showToast } from "../../../../state/toasts";
import { branchCommit, commitTitle } from "../CommitLead";
import { RepoFind } from "../RepoFind";
import { type Asked, CleanConfirm } from "./CleanConfirm";
import { Bar, BranchLine, PullRef, useFaces } from "./CleanRow";
import { Progress, Results } from "./CleanRun";
import { Kept, type KeptGroup, useKeptText } from "./Kept";

/** 没有线程记录的不超过这么多个时直接摊开；再多会把下面的顶出一屏。 */
const SPREAD_MAX = 5;

/** 勾选按组、分支和提交分开记：换了组或有了新提交的，原来那次勾不算数。 */
const tickKey = (b: RepoCleanupBranch, loose: boolean): string =>
	`${loose ? "loose" : "main"} ${b.branch.commit.sha} ${b.branch.name}`;

const titleOf = (b: RepoBranch): string => commitTitle(branchCommit(b)).title;

function Frame({
	title,
	count,
	tools,
	bar,
	onClose,
	children,
}: {
	title: string;
	count?: ReactNode;
	tools?: ReactNode;
	bar?: ReactNode;
	onClose: () => void;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<section
			data-testid="clean-branches"
			aria-label={title}
			className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border border-border bg-panel max-sm:-mx-3 max-sm:rounded-none max-sm:border-x-0 max-sm:border-b-0"
		>
			<header className="flex min-h-12 shrink-0 flex-wrap items-center gap-2 border-border border-b py-2 pr-3 pl-2">
				<IconButton
					icon="back"
					label={t("projectRepo.clean.back")}
					onClick={onClose}
				/>
				<h2 className="min-w-0 truncate font-semibold text-base">{title}</h2>
				{count && (
					<span className="shrink-0 text-faint text-xs tabular-nums">
						{count}
					</span>
				)}
				{tools && (
					<div className="flex items-center gap-2 max-sm:contents sm:ml-auto">
						{tools}
					</div>
				)}
			</header>
			<div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
				{children}
			</div>
			{bar}
		</section>
	);
}

/** 从别处跳来、但不在名单里的那个分支：为什么还不能清理。 */
function FocusNote({
	name,
	kept,
	base,
	truncated,
}: {
	name: string;
	kept: readonly KeptGroup[];
	base: string;
	truncated: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const text = useKeptText(base);
	const why = kept.find((k) => k.branches.some((b) => b.name === name));
	return (
		<p
			role="status"
			className="mx-3 mt-3 flex items-start gap-2 rounded-md bg-inset px-3 py-2.5 text-sm [overflow-wrap:anywhere]"
		>
			<Icon
				name="info"
				size={15}
				aria-hidden
				className="mt-0.5 shrink-0 text-muted"
			/>
			{why
				? t("projectRepo.clean.focus.kept", { name, reason: text(why.reason) })
				: t(
						truncated
							? "projectRepo.clean.truncated"
							: "projectRepo.clean.focus.missing",
						{ name },
					)}
		</p>
	);
}

export function CleanPage({
	projectId,
	focus,
	onClose,
}: {
	projectId: string;
	focus?: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const nav = useNavigate();
	const now = useNow();
	const q = useRepoCleanup(projectId, true);
	const log = useRepoCleanupLog(projectId);
	const start = useStartRepoCleanup(projectId);
	/** 主人动过的勾；没动过的按缺省（恢复过的不勾，从别处跳来的只勾那一个） */
	const [ticks, setTicks] = useState<ReadonlyMap<string, boolean>>(new Map());
	const [find, setFind] = useState("");
	/** 点「删除」那一刻勾着的：确认框开着时名单再变，也只删看过的这些 */
	const [asked, setAsked] = useState<readonly Asked[]>([]);
	const [asking, setAsking] = useState(false);
	const [viewing, setViewing] = useState(false);
	/** 主人点过「没有线程记录」的展开或收起 */
	const [open, setOpen] = useState<boolean>();
	/** 主人点了「重试」，正在重新查 */
	const [checking, setChecking] = useState(false);
	const recheck = async () => {
		setChecking(true);
		const { error } = await q.refetch();
		setChecking(false);
		if (error) showToast({ text: describeError(error, t), tone: "err" });
	};
	const target = useRef<HTMLLIElement>(null);

	const data = q.data;
	const can = data?.branches ?? [];
	const loose = data?.noThread ?? [];
	const picks = (b: RepoCleanupBranch): boolean =>
		ticks.get(tickKey(b, false)) ??
		(focus === undefined ? !b.restored : b.branch.name === focus);
	const looseOn = (b: RepoCleanupBranch): boolean =>
		ticks.get(tickKey(b, true)) ?? false;
	const picked = can.filter(picks);
	const loosePicked = loose.filter(looseOn);
	const term = find.trim().toLowerCase();
	const found = ({ branch: b }: RepoCleanupBranch) =>
		`${b.name} ${titleOf(b)} #${b.pull?.number} ${b.commit.authorName}`
			.toLowerCase()
			.includes(term);
	const shown = can.filter(found);
	const looseShown = loose.filter(found);
	const looseLocated = loose.some((b) => b.branch.name === focus);
	const folds = term === "" && can.length > 0 && loose.length > SPREAD_MAX;
	const spread = !folds || (open ?? looseLocated);
	const hidden =
		picked.filter((b) => !shown.includes(b)).length +
		loosePicked.filter((b) => !spread || !looseShown.includes(b)).length;

	const runs = useMemo(() => {
		const by = new Map<string, RepoCleanupItem[]>();
		for (const it of log.data?.items ?? [])
			by.set(it.run, [...(by.get(it.run) ?? []), it]);
		return [...by.values()].reverse();
	}, [log.data]);
	const running = log.data?.running === true && runs.length > 0;
	const faces = useFaces(projectId, [
		...can.map((b) => b.branch),
		...loose.map((b) => b.branch),
		...(running || viewing ? runs.flat().map((x) => x.branch) : []),
	]);

	const located = looseLocated || can.some((b) => b.branch.name === focus);
	useEffect(() => {
		if (located) target.current?.scrollIntoView?.({ block: "center" });
	}, [located]);
	// 开着页面时删完的，接着给结果
	useEffect(() => {
		if (running) setViewing(true);
	}, [running]);

	// 重试的可能是更早的一次
	const [newest] = runs;
	const latest =
		(running && runs.find((run) => run.some((x) => !x.outcome))) || newest;
	if (running && latest)
		return (
			<Frame title={t("projectRepo.clean.deleting")} onClose={onClose}>
				<Progress key="run" items={latest} faces={faces} />
			</Frame>
		);
	if (viewing && latest)
		return (
			<Results
				projectId={projectId}
				runs={runs}
				faces={faces}
				retry={start}
				onDone={onClose}
				frame={(p) => <Frame {...p} onClose={() => setViewing(false)} />}
			/>
		);

	const title = t("projectRepo.clean.title");
	const history = latest && (
		<Button
			size="sm"
			variant="ghost"
			icon="history"
			data-testid="clean-history"
			onClick={() => setViewing(true)}
		>
			{t("projectRepo.clean.history")}
		</Button>
	);
	if (!data)
		return (
			<Frame title={title} onClose={onClose}>
				{q.error ? (
					<div className="p-4">
						<LoadError query={q} />
					</div>
				) : (
					<div className="p-3">
						<Skeleton variant="rows" count={8} />
					</div>
				)}
			</Frame>
		);
	if (data.issue || !data.supported) {
		const connect = data.issue?.reason === "not_connected";
		return (
			<Frame title={title} tools={history} onClose={onClose}>
				<EmptyState
					icon={data.issue ? "alert" : "branch"}
					title={t(
						!data.issue
							? "projectRepo.clean.unsupported"
							: connect
								? "projectRepo.clean.connectTitle"
								: "projectRepo.clean.issueTitle",
					)}
				>
					{data.issue && (
						<>
							<p>
								{connect
									? t("projectRepo.clean.connectBody")
									: t("projectRepo.clean.issueBody", {
											reason: t(`projectRepo.pull.issue.${data.issue.reason}`),
										})}
							</p>
							<Button
								variant="primary"
								size="sm"
								icon={connect ? "link" : "refresh"}
								className="mt-2"
								pending={!connect && q.isFetching}
								onClick={() =>
									connect ? nav("/settings/git") : void q.refetch()
								}
							>
								{t(
									connect
										? "projectRepo.clean.connect"
										: "projectRepo.clean.retry",
								)}
							</Button>
						</>
					)}
				</EmptyState>
			</Frame>
		);
	}

	const note = focus !== undefined && !located && (
		<FocusNote
			name={focus}
			kept={data.kept}
			base={data.base}
			truncated={data.truncated}
		/>
	);
	// 没查出来有没有线程在用的：能重试，也不能说成「没有可以清理的」。归档线程说不清的（archived）、旧记录不全的
	// （incomplete）再查也一样，不算
	const unsure = data.kept.some((k) => k.reason === "unsure");
	if (can.length + loose.length === 0)
		return (
			<Frame title={title} tools={history} onClose={onClose}>
				{note}
				<EmptyState
					icon={unsure ? "alert" : "check"}
					title={t(
						unsure ? "projectRepo.clean.unknown" : "projectRepo.clean.none",
					)}
				>
					{data.truncated && <p>{t("projectRepo.clean.truncated")}</p>}
					{unsure && (
						<Button
							variant="primary"
							size="sm"
							icon="refresh"
							className="mt-2"
							pending={checking}
							onClick={() => void recheck()}
						>
							{t("projectRepo.clean.retry")}
						</Button>
					)}
				</EmptyState>
				<Kept groups={data.kept} base={data.base} />
			</Frame>
		);

	const looseTitle = (
		<>
			{t("projectRepo.clean.noThread.title")}
			<span className="font-normal text-faint text-xs tabular-nums">
				{looseShown.length}
			</span>
		</>
	);
	const locked = !data.canDelete;
	const total = picked.length + loosePicked.length;
	const tick = (group: readonly RepoCleanupBranch[], on: boolean) =>
		setTicks(
			(m) =>
				new Map([
					...m,
					...group.map((b) => [tickKey(b, loose.includes(b)), on] as const),
				]),
		);
	const isOn = (b: RepoCleanupBranch) =>
		loose.includes(b) ? looseOn(b) : picks(b);
	/** 一组自己的全选，不管别的组 */
	const all = (group: readonly RepoCleanupBranch[]) => {
		const every = group.every(isOn);
		return (
			// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox 组件（内含原生 input）
			<label className="flex h-9 cursor-pointer items-center gap-3 rounded-md px-2.5 text-muted text-xs transition-colors duration-150 hover:bg-hover active:bg-active pointer-coarse:h-11">
				<Checkbox
					checked={every}
					indeterminate={!every && group.some(isOn)}
					onChange={() => tick(group, !every)}
				/>
				{term
					? t("projectRepo.clean.found", { count: group.length })
					: t("projectRepo.clean.all")}
			</label>
		);
	};
	/** 没有线程记录的写最后提交是谁、多久以前：能拿来判断的只有这些 */
	const row = (c: RepoCleanupBranch, last = false) => {
		const { branch: b } = c;
		const on = isOn(c);
		const at = last ? b.commit.ts : (c.mergedAt ?? b.commit.ts);
		return (
			<BranchLine
				key={b.name}
				ref={b.name === focus ? target : undefined}
				branch={b}
				faces={faces}
				who
				by={
					last
						? `${b.commit.authorName} · ${formatRelative(at, now)}`
						: undefined
				}
				label={!locked}
				dim={!locked && !on && !last}
				mark={b.name === focus}
				lead={
					!locked && (
						<Checkbox
							aria-label={b.name}
							checked={on}
							onChange={() => tick([c], !on)}
						/>
					)
				}
				end={
					<>
						<PullRef branch={b} />
						<time
							title={
								last || c.mergedAt
									? t(
											last
												? "projectRepo.clean.noThread.lastAt"
												: "projectRepo.clean.mergedAt",
											{ time: formatDateTime(at) },
										)
									: undefined
							}
							className={`hidden w-18 shrink-0 text-right text-faint text-xs tabular-nums ${last ? "lg:block" : "sm:block"}`}
						>
							{formatRelative(at, now)}
						</time>
					</>
				}
			/>
		);
	};
	return (
		<Frame
			title={title}
			count={
				<span
					title={data.truncated ? t("projectRepo.clean.truncated") : undefined}
				>
					{t("projectRepo.clean.merged", {
						count: can.length + loose.length,
					})}
					{data.truncated && "*"}
				</span>
			}
			tools={
				<>
					{history}
					<RepoFind
						label={t("projectRepo.clean.find")}
						value={find}
						onChange={setFind}
					/>
				</>
			}
			bar={
				locked ? (
					<Bar>
						<Icon
							name="lock"
							size={15}
							aria-hidden
							className="shrink-0 text-warn"
						/>
						<span className="min-w-0 flex-1 basis-48 text-sm">
							{t("projectRepo.clean.readonly", { login: data.login })}
						</span>
						<Button
							size="sm"
							variant="primary"
							className="ml-auto"
							onClick={() => nav("/settings/git")}
						>
							{t("projectRepo.clean.switchAccount")}
						</Button>
					</Bar>
				) : (
					<Bar>
						<p className="w-full text-muted text-xs">
							{t("projectRepo.clean.effect")}
							{hidden > 0 && t("projectRepo.clean.hidden", { count: hidden })}
						</p>
						<button
							type="button"
							disabled={total === 0}
							data-testid="clean-delete"
							onClick={() => {
								start.reset();
								setAsked([
									...picked.map(({ branch }) => ({ branch })),
									...loosePicked.map(({ branch }) => ({
										branch,
										noThread: true,
									})),
								]);
								setAsking(true);
							}}
							className="flex min-h-11 w-full items-center gap-2.5 rounded-lg bg-raised px-3 text-left font-medium text-err transition-colors duration-150 enabled:hover:bg-err/8 enabled:active:bg-err/12 disabled:opacity-50"
						>
							<Icon name="trash" size={16} aria-hidden className="shrink-0" />
							<span className="min-w-0 flex-1">
								{total > 0
									? t("projectRepo.clean.deleteN", { count: total })
									: t("projectRepo.clean.delete")}
							</span>
						</button>
					</Bar>
				)
			}
			onClose={onClose}
		>
			{note}
			{shown.length > 0 && (
				<ul className="px-1.5 pb-1.5">
					{!locked && shown.length > 1 && (
						<li className="sticky top-0 z-20 -mx-1.5 bg-panel px-1.5">
							{all(shown)}
						</li>
					)}
					{shown.map((c) => row(c))}
				</ul>
			)}
			{looseShown.length > 0 && (
				<section
					data-testid="clean-loose"
					aria-label={t("projectRepo.clean.noThread.title")}
					className={shown.length > 0 ? "border-border border-t" : ""}
				>
					<div className="sticky top-0 z-20 flex min-h-11 items-center gap-1 bg-panel px-2.5 pointer-coarse:min-h-12">
						{folds ? (
							<button
								type="button"
								aria-expanded={spread}
								onClick={() => setOpen(!spread)}
								className="flex min-h-8 items-center gap-1.5 rounded-md px-1.5 font-medium text-sm transition-colors duration-150 hover:bg-hover active:bg-active pointer-coarse:min-h-11"
							>
								<Icon
									name="chevronRight"
									size={12}
									aria-hidden
									className={`shrink-0 transition-transform duration-150 ${spread ? "rotate-90" : ""}`}
								/>
								{looseTitle}
							</button>
						) : (
							<h3 className="flex items-center gap-1.5 px-1.5 font-medium text-sm">
								{looseTitle}
							</h3>
						)}
						<InfoTip label={t("projectRepo.clean.noThread.tipLabel")}>
							{t("projectRepo.clean.noThread.tip")}
						</InfoTip>
					</div>
					{spread && (
						<ul className={`px-1.5 pb-1.5 ${term ? "" : "clean-in"}`}>
							{!locked && looseShown.length > 1 && <li>{all(looseShown)}</li>}
							{looseShown.map((c) => row(c, true))}
						</ul>
					)}
				</section>
			)}
			{shown.length + looseShown.length === 0 ? (
				<p className="py-10 text-center text-muted text-sm">
					{t("projectRepo.clean.noMatch")}
				</p>
			) : (
				!term && (
					<Kept
						groups={data.kept}
						base={data.base}
						retry={{ pending: checking, onRetry: () => void recheck() }}
					/>
				)
			)}
			<CleanConfirm
				open={asking}
				asked={asked}
				base={data.base}
				faces={faces}
				pending={start.isPending}
				error={start.error}
				onClose={() => setAsking(false)}
				onConfirm={() =>
					start.mutate(
						{
							branches: asked.map(({ branch: b, noThread }) => ({
								name: b.name,
								sha: b.commit.sha,
								...(noThread && { noThread }),
							})),
						},
						{
							onSuccess: () => {
								setAsking(false);
								setTicks(new Map());
								setViewing(true);
							},
						},
					)
				}
			/>
		</Frame>
	);
}
