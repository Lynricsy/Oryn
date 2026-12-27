/** 一次清理的过程与结果：逐个删的进度；删完没删成的排前面、写原因，删掉的带最后的提交号，能恢复。 */
import { type ReactNode, useEffect, useRef } from "react";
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
import { formatDateTime } from "../../../../lib/format";
import { showToast } from "../../../../state/toasts";
import { CopyIconButton } from "../../home/HeaderActions";
import { Bar, BranchLine, type Faces, PullRef } from "./CleanRow";
import { useKeptText } from "./Kept";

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
	return (
		<span className="relative z-10 inline-flex shrink-0 items-center justify-end sm:w-20">
			{item.restored ? (
				<span className="clean-pop inline-flex">
					<Badge tone="ok" icon="check">
						{t("projectRepo.clean.restored")}
					</Badge>
				</span>
			) : (
				item.restoreIssue !== "missing" && (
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

/** 没删成的，写原因。 */
function LeftRows({
	projectId,
	items,
	faces,
}: {
	projectId: string;
	items: readonly RepoCleanupItem[];
	faces: Faces;
}): ReactNode {
	const { t } = useTranslation();
	const kept = useKeptText("");
	const why = (x: RepoCleanupItem): string =>
		x.outcome === "kept" && x.keptReason
			? kept(x.keptReason)
			: t(`projectRepo.clean.outcome.${x.outcome ?? "interrupted"}`);
	return (
		<ul>
			{items.map((x) => (
				<BranchLine
					key={x.id}
					branch={x.branch}
					faces={faces}
					who
					to={x.outcome === "gone" ? undefined : commitsOf(projectId, x)}
					end={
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
					}
				/>
			))}
		</ul>
	);
}

const HEAD = "px-2.5 pt-2 pb-1 font-medium text-muted text-xs";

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
	const { t } = useTranslation();
	const nav = useNavigate();
	const [items = [], ...older] = runs;
	const done = items.filter((x) => x.outcome === "done");
	const left = items.filter((x) => x.outcome !== "done");
	const again = left.filter((x) => x.outcome && AGAIN.has(x.outcome));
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
		count: items[0] && formatDateTime(items[0].at),
		children: (
			<div className="clean-in">
				{left.length > 0 && (
					<section
						aria-label={t("projectRepo.clean.result.left")}
						className="p-1.5"
					>
						<h3 className={HEAD}>{t("projectRepo.clean.result.left")}</h3>
						<LeftRows projectId={projectId} items={left} faces={faces} />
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
						<div className="flex min-h-8 items-center justify-between gap-3 pr-2.5">
							<h3 className={`${HEAD} tabular-nums`}>
								{formatDateTime(run[0]?.at ?? 0)}
							</h3>
							{run.some((x) => x.outcome !== "done") && (
								<Button
									size="sm"
									variant="ghost"
									icon="refresh"
									pending={
										retry.isPending && retry.variables?.retry === run[0]?.run
									}
									onClick={() => retry.mutate({ retry: run[0]?.run })}
								>
									{t("projectRepo.clean.retryN", {
										count: run.filter((x) => x.outcome !== "done").length,
									})}
								</Button>
							)}
						</div>
						<LeftRows
							projectId={projectId}
							items={run.filter((x) => x.outcome !== "done")}
							faces={faces}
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
				{again.length > 0 && items[0] && (
					<Button
						size="sm"
						icon="refresh"
						data-testid="clean-retry"
						pending={retry.isPending && retry.variables?.retry === items[0].run}
						onClick={() => retry.mutate({ retry: items[0]?.run })}
					>
						{t("projectRepo.clean.retryN", { count: again.length })}
					</Button>
				)}
				{left.some((x) => x.outcome === "denied") && (
					<Button size="sm" icon="link" onClick={() => nav("/settings/git")}>
						{t("projectRepo.clean.switchAccount")}
					</Button>
				)}
				<Button size="sm" variant="primary" onClick={onDone}>
					{t("projectRepo.clean.finish")}
				</Button>
			</Bar>
		),
	});
}
