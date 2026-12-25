/**
 * 没推送的代码的留存（`GET threads/{id}/kept-code`）：每轮结束后 Oryn 存一份没推送的提交和没提交的改动，环境没了也能放回新环境。
 * - `KeptCodeRow`：信息面板里的一行，还没存好时说明原因；
 * - `KeptCodeNote`：环境丢失横幅里说明代码存到了哪一轮；
 * - `KeptCodeBanner`：换到新环境之后，说明放回了什么，没放回的在这里处理；
 * - `KeptCodeDialog`：逐个仓库看来自哪一轮、哪些文件，选择怎么放回，或删除。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type Schemas, unwrap } from "../../api/client";
import { confirmAction } from "../../lib/confirm";
import {
	dismissBanner,
	loadDismissed,
	onDismissedChange,
} from "../../lib/env-banner";
import { formatBytes, formatDateTime } from "../../lib/format";
import { useThread } from "../../state/stores";
import { Icon } from "../ui/icons";
import {
	Button,
	Dialog,
	ErrorText,
	IconButton,
	Spinner,
} from "../ui/primitives";
import { DiffView } from "../view/code-blocks";
import { InfoRow, InfoTag, InfoTags, useExpandedKey } from "./info-parts";
import { useOrbOf } from "./ThreadHeader";

type KeptRepo = Schemas["KeptCodeRepo"];
type RestoreResult = Schemas["KeptRestoreResult"];

const key = (threadId: string) => ["threads", threadId, "kept-code"] as const;

/** 存好、没存好都会推送一次 orb；回合开始与结束时也重取（「正在保存」不推送）。 */
function useKeptCode(threadId: string) {
	const qc = useQueryClient();
	const orb = useOrbOf(threadId);
	const state = useThread(threadId, (s) => s.thread?.state);
	const seen = useRef({ orb, state });
	useEffect(() => {
		if (seen.current.orb === orb && seen.current.state === state) return;
		seen.current = { orb, state };
		void qc.invalidateQueries({ queryKey: key(threadId), exact: true });
	}, [orb, state, qc, threadId]);
	return useQuery({
		queryKey: key(threadId),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/threads/{id}/kept-code", {
					params: { path: { id: threadId } },
				}),
			),
		staleTime: 60_000,
		// 没有变化的一轮存完不推送：正在保存时稍后再看一次
		refetchInterval: (q) => (q.state.data?.pending === "saving" ? 3000 : false),
	});
}

const sum = (repos: readonly KeptRepo[], of: (r: KeptRepo) => number) =>
	repos.reduce((n, r) => n + of(r), 0);
const commitsOf = (repos: readonly KeptRepo[]) =>
	sum(repos, (r) => r.repo.commitCount);
const filesOf = (repos: readonly KeptRepo[]) =>
	sum(repos, (r) => r.repo.changeCount);

/** 有内容可放回的（工作目录不是 git 仓库时只有一条说明，没有内容）。 */
const hasContent = (r: KeptRepo) => r.repo.problem === undefined;
const waiting = (r: KeptRepo) =>
	!r.current && hasContent(r) && r.result?.state !== "restored";

function useCounts() {
	const { t } = useTranslation();
	return (repos: readonly KeptRepo[]) =>
		[
			[commitsOf(repos), "keptCode.commits"] as const,
			[filesOf(repos), "keptCode.files"] as const,
		]
			.filter(([n]) => n > 0)
			.map(([count, k]) => t(k, { count }))
			.join(t("keptCode.separator")) || t("keptCode.refsOnly");
}

export function KeptCodeRow({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const counts = useCounts();
	const { expanded, onToggle } = useExpandedKey("keptCode:expanded");
	const [open, setOpen] = useState(false);
	const data = useKeptCode(threadId).data;
	if (!data || (data.repos.length === 0 && !data.pending)) return null;
	const { pending } = data;
	const failed = pending !== undefined && pending !== "saving";
	const left = data.repos.some((r) => waiting(r) && !r.gone);
	const own = data.repos.filter((r) => r.current && hasContent(r));
	return (
		<InfoRow
			icon="commit"
			title={t("keptCode.row")}
			testId="kept-code-row"
			expanded={expanded}
			onToggle={onToggle}
			status={
				<InfoTags
					meta={
						pending === "saving"
							? t("keptCode.saving")
							: failed || own.length === 0
								? undefined
								: counts(own)
					}
					tags={
						failed || left
							? [
									{
										key: "state",
										node: (
											<InfoTag tone="warn">
												{t(failed ? "keptCode.unsaved" : "keptCode.left")}
											</InfoTag>
										),
									},
								]
							: []
					}
				/>
			}
		>
			<div className="flex flex-col items-start gap-2 px-3.5 pb-3 text-muted text-xs">
				{failed && (
					<p className="m-0 text-warn">{t(`keptCode.why.${pending}`)}</p>
				)}
				<p className="m-0">
					{t(data.enabled ? "keptCode.hint" : "keptCode.offHint")}
				</p>
				{data.repos.length > 0 && (
					<Button size="sm" onClick={() => setOpen(true)}>
						{t("keptCode.view")}
					</Button>
				)}
			</div>
			{open && (
				<KeptCodeDialog threadId={threadId} onClose={() => setOpen(false)} />
			)}
		</InfoRow>
	);
}

/** 环境丢失时哪些还在、哪些没了；存过代码的写明存到哪一轮。 */
export function KeptCodeNote({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const counts = useCounts();
	const data = useKeptCode(threadId).data;
	const saved = data?.repos.filter((r) => r.current && hasContent(r)) ?? [];
	if (!data || saved.length === 0)
		return <div className="mt-1">{t("envBanner.lostHint")}</div>;
	const turn = saved.find((r) => r.turn?.text)?.turn?.text;
	return (
		<>
			<div className="mt-1">{t("keptCode.lostHint")}</div>
			<div className="mt-1" data-testid="kept-code-note">
				{turn
					? t("keptCode.lostKeptTurn", { what: counts(saved), turn })
					: t("keptCode.lostKept", { what: counts(saved) })}
				{saved.some((r) => r.missing) && <> {t("keptCode.lostMissing")}</>}
				{data.pending && data.pending !== "saving" && (
					<> {t("keptCode.lostUnsaved")}</>
				)}
			</div>
		</>
	);
}

/** 结果变了（重试过、又换了环境）会再提示。 */
const bannerKey = (repos: readonly KeptRepo[]) =>
	`kept_code:${repos.map((r) => `${r.id}=${r.savedAt}:${r.result?.state ?? ""}`).join("|")}`;

export function KeptCodeBanner({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const counts = useCounts();
	const data = useKeptCode(threadId).data;
	const [open, setOpen] = useState(false);
	const [dismissed, setDismissed] = useState(() => loadDismissed(threadId));
	useEffect(
		() =>
			onDismissedChange((id, next) => {
				if (id === threadId) setDismissed(next);
			}),
		[threadId],
	);
	const dialog = open && (
		<KeptCodeDialog threadId={threadId} onClose={() => setOpen(false)} />
	);
	// 正在换环境（旧环境的结果还没定）时线程仍在旧环境上，这些都算现在的，不会出现在这里
	const old =
		data?.repos.filter((r) => !r.current && !r.gone && hasContent(r)) ?? [];
	if (old.length === 0 || dismissed.has(bannerKey(old))) return dialog;
	const left = old.filter(waiting);
	const back = old.filter((r) => !waiting(r));
	const turn = (back[0] ?? old[0])?.turn?.text;
	const warn = left.length > 0;
	return (
		<>
			<div
				role="status"
				data-testid="kept-code-banner"
				className={`flex gap-2.5 px-3.5 py-2.5 text-sm first:rounded-t-[calc(var(--r-xl)-1px)] ${warn ? "bg-warn/8" : "bg-accent/6"}`}
			>
				<Icon
					name={warn ? "alert" : "commit"}
					size={16}
					aria-hidden
					className={`mt-0.5 shrink-0 ${warn ? "text-warn" : "text-accent"}`}
				/>
				<div className="min-w-0 flex-1">
					<div className="font-medium">
						{t(warn ? "keptCode.leftTitle" : "keptCode.backTitle")}
					</div>
					<div className="mt-0.5 break-words text-muted text-xs">
						{back.length > 0 && (
							<p className="m-0">
								{turn
									? t("keptCode.backTurn", { what: counts(back), turn })
									: t("keptCode.back", { what: counts(back) })}
							</p>
						)}
						{left.map((r) => (
							<p key={r.id} className="m-0">
								<code className="font-mono">~/{r.repo.path}</code>
								{t("keptCode.colon")}
								<LeftReason repo={r} result={r.result} />
							</p>
						))}
					</div>
					<div className="mt-2 flex flex-wrap items-center gap-1.5">
						<Button size="sm" onClick={() => setOpen(true)}>
							{t(warn ? "keptCode.handle" : "keptCode.view")}
						</Button>
					</div>
				</div>
				<IconButton
					icon="close"
					size={14}
					box="sm"
					className="-mt-1 -mr-1.5"
					label={t("common.dismiss")}
					onClick={() => dismissBanner(threadId, bannerKey(old))}
				/>
			</div>
			{dialog}
		</>
	);
}

const FAIL_CODES = [
	"keep_base_missing",
	"keep_files_changed",
	"keep_path_blocked",
	"kept_content_missing",
	"orb_unavailable",
	"orbd_outdated",
] as const;

/** 为什么没放回，一句话。 */
function LeftReason({
	repo,
	result,
}: {
	repo: KeptRepo;
	result: RestoreResult | undefined;
}): ReactNode {
	const { t } = useTranslation();
	if (repo.missing) return t("keptCode.fail.kept_content_missing");
	if (!result) return t("keptCode.notYet");
	if (result.state === "ready") return t("keptCode.ready");
	if (result.state === "choose")
		return t(`keptCode.reason.${result.reason ?? "diverged"}`);
	const code = FAIL_CODES.find((c) => c === result.code) ?? "failed";
	return t(`keptCode.fail.${code}`);
}

export function KeptCodeDialog({
	threadId,
	onClose,
}: {
	threadId: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const query = useKeptCode(threadId);
	const repos = query.data?.repos;
	return (
		<Dialog
			open
			wide
			unsaved={false}
			onClose={onClose}
			title={t("keptCode.row")}
		>
			<div className="flex min-w-0 flex-col gap-3" data-testid="kept-code">
				<p className="m-0 text-muted text-sm">
					{t(
						query.data?.enabled === false
							? "keptCode.offHint"
							: "keptCode.hint",
					)}
				</p>
				<ErrorText error={query.error} />
				{query.isPending && <Spinner />}
				{repos?.length === 0 && (
					<p className="m-0 text-faint text-sm">{t("keptCode.empty")}</p>
				)}
				{repos?.map((r) => (
					<RepoItem key={r.id} threadId={threadId} item={r} />
				))}
			</div>
		</Dialog>
	);
}

function RepoItem({ threadId, item }: { threadId: string; item: KeptRepo }) {
	const { t } = useTranslation();
	const counts = useCounts();
	const qc = useQueryClient();
	const { repo } = item;
	const refresh = () =>
		qc.invalidateQueries({ queryKey: key(threadId), exact: true });
	const send = (mode: Schemas["KeptRestoreMode"]) =>
		unwrap(
			api.POST("/api/v1/threads/{id}/kept-code/{keptId}/restore", {
				params: { path: { id: threadId, keptId: item.id } },
				body: { mode },
			}),
		);
	const compare = useMutation({
		mutationFn: () => send("compare"),
		onMutate: (): void => restore.reset(),
	});
	const restore = useMutation({
		mutationFn: send,
		onMutate: (): void => compare.reset(),
		onSettled: refresh,
	});
	const remove = useMutation({
		mutationFn: () =>
			unwrap(
				api.DELETE("/api/v1/threads/{id}/kept-code/{keptId}", {
					params: { path: { id: threadId, keptId: item.id } },
				}),
			),
		onSuccess: refresh,
	});
	const result = compare.data ?? restore.data ?? item.result;
	const back = result?.state === "restored";
	const ready = result?.state === "ready";
	const busy = restore.isPending || compare.isPending || remove.isPending;
	const stuck =
		item.missing ||
		(result?.code === "keep_base_missing" && !restore.isPending);
	return (
		<section
			data-testid="kept-code-repo"
			className="flex min-w-0 flex-col gap-2 rounded-md border border-border p-3"
		>
			<header className="min-w-0">
				<div className="font-mono text-sm [overflow-wrap:anywhere]">
					~/{repo.path}
				</div>
				<div className="text-muted text-xs">
					{t(
						item.gone
							? "keptCode.fromGone"
							: item.current
								? "keptCode.fromCurrent"
								: "keptCode.fromOld",
					)}
					{" · "}
					{t("keptCode.savedAt", { time: formatDateTime(item.savedAt) })}
					{hasContent(item) && <> · {formatBytes(item.bytes)}</>}
				</div>
				{item.turn?.text && (
					<div className="text-muted text-xs [overflow-wrap:anywhere]">
						{t("keptCode.turn", { turn: item.turn.text })}
					</div>
				)}
			</header>
			{repo.problem === "not_git" ? (
				<p className="m-0 text-muted text-sm">{t("keptCode.notGit")}</p>
			) : (
				<>
					<p className="m-0 text-sm">{counts([item])}</p>
					{repo.operation && (
						<p className="m-0 text-muted text-xs">
							{t("keptCode.operation", { op: repo.operation })}
						</p>
					)}
					{!item.current && (
						<p
							data-testid="kept-code-state"
							className={`m-0 text-sm ${back || ready ? "text-ok" : "text-warn"}`}
						>
							{back ? (
								result.branch ? (
									t("keptCode.backOn", { branch: result.branch })
								) : (
									t("keptCode.backTitle")
								)
							) : (
								<LeftReason repo={item} result={result} />
							)}
							{back && result.created && result.created.length > 0 && (
								<>
									{" "}
									{t("keptCode.created", { names: result.created.join(", ") })}
								</>
							)}
						</p>
					)}
					{!back && result?.detail && (
						<details className="text-faint text-xs">
							<summary className="cursor-pointer select-none hover:text-muted">
								{t("actionError.detail")}
							</summary>
							<code className="mt-0.5 block break-all font-mono">
								{result.detail}
							</code>
						</details>
					)}
					{item.current || !result?.changes ? (
						<>
							<Commits title="keptCode.commitList" list={repo.commits} />
							<Files list={repo.changes} total={repo.changeCount} />
						</>
					) : (
						<>
							{!back && (
								<Commits title="keptCode.theirs" list={result.theirs ?? []} />
							)}
							<Files
								list={result.changes}
								total={result.changeCount ?? result.changes.length}
							/>
						</>
					)}
					{!back && result?.patch && (
						<DiffView block={{ type: "diff", path: "", patch: result.patch }} />
					)}
				</>
			)}
			<Skipped item={item} />
			<ErrorText error={compare.error ?? restore.error ?? remove.error} />
			<div className="flex flex-wrap items-center gap-1.5">
				{waiting(item) &&
					!back &&
					!stuck &&
					(result?.state === "choose" || ready ? (
						<>
							{ready && (
								<Button
									size="sm"
									variant="primary"
									disabled={busy}
									onClick={() => restore.mutate("auto")}
								>
									{t("keptCode.putBack")}
								</Button>
							)}
							{result.inPlace && (
								<Button
									size="sm"
									variant="primary"
									title={t("keptCode.inPlaceHint")}
									disabled={busy}
									onClick={() => restore.mutate("in_place")}
								>
									{t("keptCode.inPlace")}
								</Button>
							)}
							<Button
								size="sm"
								variant={result.inPlace || ready ? undefined : "primary"}
								title={t("keptCode.branchHint")}
								disabled={busy}
								onClick={() => restore.mutate("branch")}
							>
								{t("keptCode.branch")}
							</Button>
							{!result.patch && (
								<Button
									size="sm"
									disabled={busy}
									onClick={() => compare.mutate()}
								>
									{t("keptCode.compare")}
								</Button>
							)}
						</>
					) : (
						<Button
							size="sm"
							variant="primary"
							disabled={busy}
							onClick={() => restore.mutate("auto")}
						>
							{t(result ? "keptCode.retry" : "keptCode.putBack")}
						</Button>
					))}
				{(restore.isPending || compare.isPending) && <Spinner size={12} />}
				<Button
					size="sm"
					variant="danger"
					disabled={busy}
					onClick={async () => {
						if (
							await confirmAction({
								title: t("keptCode.deleteConfirm"),
								body: t(
									item.current
										? "keptCode.deleteBodyCurrent"
										: back
											? "keptCode.deleteBodyBack"
											: "keptCode.deleteBody",
								),
								action: t("common.delete"),
								danger: true,
							})
						)
							remove.mutate();
					}}
				>
					{t("common.delete")}
				</Button>
			</div>
		</section>
	);
}

function Commits({
	title,
	list,
}: {
	title: "keptCode.commitList" | "keptCode.theirs";
	list: readonly Schemas["KeptCommit"][];
}) {
	const { t } = useTranslation();
	if (list.length === 0) return null;
	return (
		<details className="text-xs">
			<summary className="cursor-pointer select-none text-muted hover:text-fg">
				{t(title, { count: list.length })}
			</summary>
			<ul className="m-0 mt-1 list-none p-0">
				{list.map((c) => (
					<li key={c.sha} className="[overflow-wrap:anywhere]">
						<code className="font-mono text-faint">{c.sha.slice(0, 8)}</code>{" "}
						{c.subject}
					</li>
				))}
			</ul>
		</details>
	);
}

function Files({
	list,
	total,
}: {
	list: readonly Schemas["KeptChange"][];
	total: number;
}) {
	const { t } = useTranslation();
	if (list.length === 0) return null;
	return (
		<details className="text-xs" open={list.length <= 10}>
			<summary className="cursor-pointer select-none text-muted hover:text-fg">
				{t("keptCode.files", { count: total })}
			</summary>
			<ul className="m-0 mt-1 max-h-48 list-none overflow-auto p-0">
				{list.map((f) => (
					<li key={f.path} className="[overflow-wrap:anywhere]">
						<span className="text-faint">
							{t(`keptCode.status.${f.status}`)}
						</span>{" "}
						<code className="font-mono">{f.path}</code>
						{f.both && <span className="text-warn"> {t("keptCode.both")}</span>}
					</li>
				))}
				{total > list.length && (
					<li className="text-faint">
						{t("keptCode.more", { count: total - list.length })}
					</li>
				)}
			</ul>
		</details>
	);
}

/** 没有存的文件与原因。 */
function Skipped({ item }: { item: KeptRepo }) {
	const { t } = useTranslation();
	const { skipped, skippedCount } = item.repo;
	if (skippedCount === 0) return null;
	return (
		<details className="text-xs">
			<summary className="cursor-pointer select-none text-muted hover:text-fg">
				{t("keptCode.skipped", { count: skippedCount })}
			</summary>
			<ul className="m-0 mt-1 max-h-48 list-none overflow-auto p-0">
				{skipped.map((f) => (
					<li key={f.path} className="[overflow-wrap:anywhere]">
						<code className="font-mono">{f.path}</code>{" "}
						<span className="text-faint">{t(`keptCode.skip.${f.reason}`)}</span>
					</li>
				))}
				{skippedCount > skipped.length && (
					<li className="text-faint">
						{t("keptCode.more", { count: skippedCount - skipped.length })}
					</li>
				)}
			</ul>
		</details>
	);
}
