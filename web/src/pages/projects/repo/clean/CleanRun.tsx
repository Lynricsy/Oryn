/** 一次清理的过程与结果：逐个删的进度；删完没删成的排前面、写原因，删掉的带最后的提交号，能恢复。 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import {
	type RepoCleanupItem,
	useRestoreRepoBranch,
	type useStartRepoCleanup,
} from "../../../../api/repo-queries";
import { Badge } from "../../../../components/ui/data";
import { Icon } from "../../../../components/ui/icons";
import {
	Button,
	describeError,
	Spinner,
} from "../../../../components/ui/primitives";
import { copyToClipboard } from "../../../../lib/clipboard";
import { dayKey, formatClock, formatDateTime } from "../../../../lib/format";
import { showToast } from "../../../../state/toasts";
import { CopyIconButton } from "../../home/HeaderActions";
import { useDayTitle } from "../day-title";
import { Bar, BranchLine, type Faces, PullRef } from "./CleanRow";
import { Caret, useKeptText } from "./Kept";

type Outcome = NonNullable<RepoCleanupItem["outcome"]>;

/** 没问到 GitHub、被中断的：再删一遍可能就成了 */
const AGAIN: ReadonlySet<Outcome> = new Set([
	"offline",
	"limited",
	"interrupted",
]);

export function Progress({
	items,
	faces,
}: {
	items: readonly RepoCleanupItem[];
	faces: Faces;
}): ReactNode {
	const { t } = useTranslation();
	const now = useRef<HTMLLIElement>(null);
	const done = items.filter((x) => x.outcome).length;
	const cur = items.findIndex((x) => !x.outcome);
	useEffect(() => {
		if (cur >= 0)
			now.current?.scrollIntoView?.({ block: "center", behavior: "smooth" });
	}, [cur]);
	return (
		<div className="flex min-h-full flex-col">
			<ul className="clean-in flex-1 p-1.5">
				{items.map((x, i) => (
					<BranchLine
						key={x.id}
						ref={i === cur ? now : undefined}
						branch={x.branch}
						faces={faces}
						who
						mark={i === cur}
						dim={i > cur && !x.outcome}
						end={
							<span className="grid w-6 shrink-0 place-items-center">
								{x.outcome === "done" ? (
									<Icon
										name="check"
										size={15}
										className="clean-pop text-ok"
										aria-label={t("projectRepo.clean.outcome.done")}
									/>
								) : x.outcome ? (
									<Icon
										name="alert"
										size={15}
										className="clean-pop text-warn"
										aria-label={t(`projectRepo.clean.outcome.${x.outcome}`)}
									/>
								) : (
									i === cur && <Spinner size={14} />
								)}
							</span>
						}
					/>
				))}
			</ul>
			<div className="sticky bottom-0 bg-panel">
				<Bar>
					<span
						role="progressbar"
						aria-label={t("projectRepo.clean.progress")}
						aria-valuemin={0}
						aria-valuemax={items.length}
						aria-valuenow={done}
						className="h-1.5 min-w-0 flex-1 overflow-hidden rounded-full bg-inset"
					>
						<span
							className="block h-full origin-left rounded-full bg-accent transition-transform duration-500 ease-out"
							style={{ transform: `scaleX(${done / items.length})` }}
						/>
					</span>
					<span className="text-muted text-sm tabular-nums">
						{done} / {items.length}
					</span>
				</Bar>
			</div>
		</div>
	);
}

/** 恢复过也没用的：同名的分支还在（没了之后服务端会去掉这个原因），或提交找不到了。只写原因，不给重试。 */
const NO_RETRY: ReadonlySet<string> = new Set(["exists", "missing"]);

/** 恢复、已恢复，或没恢复成（能再试）。宽屏定宽，各行的提交号对齐。 */
function Restore({
	projectId,
	item,
}: {
	projectId: string;
	item: RepoCleanupItem;
}): ReactNode {
	const { t } = useTranslation();
	const restore = useRestoreRepoBranch(projectId);
	const again = item.restoreIssue !== undefined;
	const stuck = NO_RETRY.has(item.restoreIssue ?? "");
	return (
		<span
			className={`relative z-10 inline-flex shrink-0 items-center justify-end sm:w-20 ${stuck ? "max-sm:hidden" : ""}`}
		>
			{item.restored ? (
				<span className="clean-pop inline-flex">
					<Badge tone="ok" icon="check">
						{t("projectRepo.clean.restored")}
					</Badge>
				</span>
			) : (
				!stuck && (
					<Button
						size="sm"
						variant="ghost"
						icon={again ? "refresh" : "undo"}
						pending={restore.isPending}
						className="pointer-coarse:min-h-10"
						title={t("projectRepo.clean.restoreHint", {
							name: item.branch.name,
						})}
						onClick={() =>
							restore.mutate(item.id, {
								onError: (e) =>
									showToast({ text: describeError(e, t), tone: "err" }),
							})
						}
					>
						{t(`projectRepo.clean.${again ? "retry" : "restore"}`)}
					</Button>
				)
			)}
		</span>
	);
}

function DoneRows({
	projectId,
	items,
	faces,
}: {
	projectId: string;
	items: readonly RepoCleanupItem[];
	faces: Faces;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<ul>
			{items.map((x) => (
				<BranchLine
					key={x.id}
					branch={x.branch}
					faces={faces}
					who
					sha
					note={
						x.restoreIssue && (
							<span title={x.restoreDetail}>
								{t(`projectRepo.clean.restoreIssue.${x.restoreIssue}`)}
							</span>
						)
					}
					to={x.restored ? commitsOf(projectId, x) : undefined}
					end={
						<>
							<span className="hidden sm:inline-flex">
								<PullRef branch={x.branch} />
							</span>
							<span className="relative z-10 hidden shrink-0 items-center gap-0.5 font-mono text-muted text-xs sm:inline-flex">
								<span title={x.branch.commit.sha}>
									{x.branch.commit.shortSha}
								</span>
								<CopyIconButton
									icon="copy"
									label={t("projectRepo.clean.sha")}
									text={x.branch.commit.sha}
									failText={t("projectRepo.clean.copyFailed")}
								/>
							</span>
							<Restore projectId={projectId} item={x} />
						</>
					}
				/>
			))}
		</ul>
	);
}

const commitsOf = (projectId: string, x: RepoCleanupItem): string =>
	`/projects/${projectId}/commits?ref=${encodeURIComponent(x.branch.name)}`;

interface LeftGroup {
	key: string;
	text: string;
	items: RepoCleanupItem[];
	/** 组标题右边的按钮 */
	act?: "retry" | "account";
	/** 组里原因不止一种，各行自己写 */
	mixed?: boolean;
}

/** 同样的原因到这么多个才归成一组；能重试、能换账号的总是一组，按钮有地方放。 */
const GROUP_MIN = 3;

function groupLeft(
	items: readonly RepoCleanupItem[],
	why: (x: RepoCleanupItem) => string,
	mixedText: string,
): { groups: LeftGroup[]; rest: RepoCleanupItem[] } {
	const by = new Map<string, LeftGroup>();
	for (const x of items) {
		const o = x.outcome ?? "interrupted";
		const act = AGAIN.has(o) ? "retry" : o === "denied" ? "account" : undefined;
		const text = why(x);
		// 规则的原话各不相同时分开，悬停才说得准
		const key = act ?? `${text}\n${x.detail ?? ""}`;
		const g = by.get(key);
		if (!g) by.set(key, { key, text, items: [x], act });
		else {
			g.items.push(x);
			if (g.text !== text) g.mixed = true;
		}
	}
	const all = [...by.values()];
	const big = (g: LeftGroup) => !!g.act || g.items.length >= GROUP_MIN;
	return {
		groups: all
			.filter(big)
			.map((g) => (g.mixed ? { ...g, text: mixedText } : g))
			.sort((a, b) => Number(!!b.act) - Number(!!a.act)),
		rest: all.filter((g) => !big(g)).flatMap((g) => g.items),
	};
}

const HEAD = "px-2.5 pt-2 pb-1 font-medium text-muted text-xs";

/** 没删成的，按原因归组；零散的写在行尾。 */
function Left({
	projectId,
	items,
	faces,
	retry,
}: {
	projectId: string;
	items: readonly RepoCleanupItem[];
	faces: Faces;
	retry: ReturnType<typeof useStartRepoCleanup>;
}): ReactNode {
	const { t } = useTranslation();
	const nav = useNavigate();
	const kept = useKeptText("");
	const [shut, setShut] = useState<ReadonlySet<string>>(new Set());
	const why = (x: RepoCleanupItem): string =>
		x.outcome === "kept" && x.keptReason
			? kept(x.keptReason)
			: t(`projectRepo.clean.outcome.${x.outcome ?? "interrupted"}`);
	const { groups, rest } = groupLeft(
		items,
		why,
		t("projectRepo.clean.result.again"),
	);
	const run = items[0]?.run;
	const list = (of: readonly RepoCleanupItem[], label: boolean) => (
		<ul>
			{of.map((x) => (
				<BranchLine
					key={x.id}
					branch={x.branch}
					faces={faces}
					who
					to={x.outcome === "gone" ? undefined : commitsOf(projectId, x)}
					end={
						label ? (
							<span className="inline-flex shrink-0 justify-end sm:w-48">
								<Badge
									tone={
										x.outcome === "moved" ||
										x.outcome === "gone" ||
										x.outcome === "kept"
											? "neutral"
											: "warn"
									}
									title={x.detail}
								>
									{why(x)}
								</Badge>
							</span>
						) : (
							<span className="hidden sm:inline-flex">
								<PullRef branch={x.branch} />
							</span>
						)
					}
				/>
			))}
		</ul>
	);
	return (
		<>
			{groups.map((g) => {
				const open = !shut.has(g.key);
				return (
					<section key={g.key} data-testid="clean-group" aria-label={g.text}>
						<div className="flex min-h-10 items-center gap-2 pr-2.5 pl-1 pointer-coarse:min-h-12">
							<button
								type="button"
								aria-expanded={open}
								title={g.mixed ? undefined : g.items[0]?.detail}
								onClick={() =>
									setShut((v) => {
										const next = new Set(v);
										if (!next.delete(g.key)) next.add(g.key);
										return next;
									})
								}
								className="flex min-h-8 min-w-0 items-center gap-1.5 rounded-md px-1.5 text-left font-medium text-sm transition-colors duration-150 hover:bg-hover active:bg-active pointer-coarse:min-h-11"
							>
								<Caret open={open} />
								<span className="min-w-0">{g.text}</span>
								<span className="shrink-0 font-normal text-faint text-xs tabular-nums">
									{g.items.length}
								</span>
							</button>
							<span className="flex-1" />
							{g.act === "retry" && (
								<Button
									size="sm"
									icon="refresh"
									data-testid="clean-retry"
									className="shrink-0"
									pending={retry.isPending && retry.variables?.retry === run}
									onClick={() => retry.mutate({ retry: run })}
								>
									{t("projectRepo.clean.retry")}
								</Button>
							)}
							{g.act === "account" && (
								<Button
									size="sm"
									icon="link"
									className="shrink-0"
									onClick={() => nav("/settings/git")}
								>
									{t("projectRepo.clean.switchAccount")}
								</Button>
							)}
						</div>
						{open && list(g.items, g.mixed === true)}
					</section>
				);
			})}
			{rest.length > 0 && (
				<>
					<h3 className={HEAD}>
						{t(
							groups.length > 0
								? "projectRepo.clean.result.rest"
								: "projectRepo.clean.result.left",
						)}
					</h3>
					{list(rest, true)}
				</>
			)}
		</>
	);
}

export function Results({
	projectId,
	runs,
	faces,
	retry,
	onDone,
	frame,
}: {
	projectId: string;
	/** 新的在前；只有最近一次写没删成的 */
	runs: readonly (readonly RepoCleanupItem[])[];
	faces: Faces;
	retry: ReturnType<typeof useStartRepoCleanup>;
	onDone: () => void;
	frame: (p: {
		title: string;
		count?: ReactNode;
		bar: ReactNode;
		children: ReactNode;
	}) => ReactNode;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const day = useDayTitle();
	const lang = i18n.language;
	const when = (at: number) => (
		<time title={formatDateTime(at)}>
			{day(dayKey(at)).short} {formatClock(at, lang)}
		</time>
	);
	const [items = [], ...older] = runs;
	const done = items.filter((x) => x.outcome === "done");
	const left = items.filter((x) => x.outcome !== "done");
	const back = done.filter((x) => x.restored).length;
	// 更早的几次只列删掉的，和没问清楚、还能再试的
	const past = older
		.map((run) =>
			run.filter(
				(x) => x.outcome === "done" || (x.outcome && AGAIN.has(x.outcome)),
			),
		)
		.filter((run) => run.length > 0);
	const title =
		done.length === 0
			? t("projectRepo.clean.result.none", { count: left.length })
			: left.length > 0
				? t("projectRepo.clean.result.partial", {
						done: done.length,
						left: left.length,
					})
				: back > 0
					? t("projectRepo.clean.result.restored", { done: done.length, back })
					: t("projectRepo.clean.result.done", { count: done.length });
	return frame({
		title,
		count: items[0] && when(items[0].at),
		children: (
			<div className="clean-in">
				{left.length > 0 && (
					<section
						aria-label={t("projectRepo.clean.result.left")}
						className="p-1.5"
					>
						<Left
							projectId={projectId}
							items={left}
							faces={faces}
							retry={retry}
						/>
					</section>
				)}
				{done.length > 0 && (
					<section
						aria-label={t("projectRepo.clean.result.deleted")}
						className={`p-1.5 ${left.length > 0 ? "border-border border-t" : ""}`}
					>
						{left.length > 0 && (
							<h3 className={HEAD}>{t("projectRepo.clean.result.deleted")}</h3>
						)}
						<DoneRows projectId={projectId} items={done} faces={faces} />
					</section>
				)}
				{past.map((run) => (
					<section key={run[0]?.run} className="border-border border-t p-1.5">
						<h3 className={`${HEAD} tabular-nums`}>{when(run[0]?.at ?? 0)}</h3>
						<Left
							projectId={projectId}
							items={run.filter((x) => x.outcome !== "done")}
							faces={faces}
							retry={retry}
						/>
						<DoneRows
							projectId={projectId}
							items={run.filter((x) => x.outcome === "done")}
							faces={faces}
						/>
					</section>
				))}
			</div>
		),
		bar: (
			<Bar>
				{done.length > 0 && (
					<Button
						size="sm"
						variant="ghost"
						icon="copy"
						title={t("projectRepo.clean.copyListHint")}
						onClick={async () => {
							const ok = await copyToClipboard(
								done
									.map((x) => `${x.branch.name} ${x.branch.commit.sha}`)
									.join("\n"),
							);
							showToast(
								ok
									? { text: t("projectRepo.clean.copied") }
									: { text: t("projectRepo.clean.copyFailed"), tone: "err" },
							);
						}}
					>
						{t("projectRepo.clean.copyList")}
					</Button>
				)}
				{retry.isError && (
					<p
						role="alert"
						className="min-w-0 text-err text-sm max-sm:order-first max-sm:basis-full"
					>
						{describeError(retry.error, t)}
					</p>
				)}
				<span className="flex-1" />
				<Button size="sm" variant="primary" onClick={onDone}>
					{t("projectRepo.clean.finish")}
				</Button>
			</Bar>
		),
	});
}
