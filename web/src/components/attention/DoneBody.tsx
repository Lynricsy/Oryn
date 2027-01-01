/** 做完的一条点开以后：完整结论、检查的人怎么说、PR、改过的文件，和回一句。全部一层到底，不再套折叠。 */
import type { TFunction } from "i18next";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Schemas, Thread } from "../../api/client";
import { useThreadChecks } from "../../api/review-queries";
import {
	type ThreadResultDetail,
	useThreadResult,
} from "../../api/thread-result-queries";
import { workThreadPath } from "../../lib/bots";
import { leftOpen } from "../../lib/done-work";
import { useWorkerSubscription } from "../assistant/WorkerAsk";
import { Bar, WorkerAppend } from "../assistant/worker-parts";
import { prIcon, prStateText } from "../github/PrChip";
import { Markdown } from "../markdown/Markdown";
import { MoodFace, useFaceOf } from "../review/who";
import { Badge } from "../ui/data";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon } from "../ui/icons";
import { Button, buttonClass } from "../ui/primitives";
import { LoadError } from "../ui/QueryState";

/** 改过的文件先列几个。 */
const FILES = 10;
/** 结论下面的几块：同一种底，同样的间距。 */
const BLOCK = "min-w-0 rounded-md bg-fg/[0.045] px-3 py-2.5";
const BARS = ["94%", "88%", "46%"];

/** 「9 个文件」，列不全时写「至少」。 */
export const filesText = (
	c: Schemas["ThreadResultChanges"],
	t: TFunction,
): string =>
	t(c.atLeast ? "inbox.done.filesAtLeast" : "inbox.done.files", {
		count: c.files,
	});

/** 增减行数；是零的那半不写。 */
export function Lines({ add, del }: { add: number; del: number }): ReactNode {
	return (
		<span className="inline-flex shrink-0 gap-1 tabular-nums">
			{(add > 0 || del === 0) && <span className="text-ok">+{add}</span>}
			{del > 0 && <span className="text-err">−{del}</span>}
		</span>
	);
}

/** 换人查的结果：过了写一句，没谈拢的逐条列出来。 */
function Checked({ thread }: { thread: Thread }): ReactNode {
	const { t } = useTranslation();
	const review = thread.review;
	const open = leftOpen(thread);
	const checks = useThreadChecks(thread.id, open > 0);
	const faceOf = useFaceOf();
	if (!review || (review.state !== "passed" && open === 0)) return null;
	const face = faceOf({
		role: review.role,
		alias: review.roleAlias,
		model: review.model,
	});
	return (
		<div
			data-done-review={review.state}
			className={`flex min-w-0 gap-2 ${BLOCK} ${open > 0 ? "bg-warn/10!" : ""}`}
		>
			<span className="-my-1 -ml-1 shrink-0">
				<MoodFace face={face} size={22} mood={open > 0 ? "alert" : "ok"} />
			</span>
			<div className="min-w-0 flex-1 text-[13px] leading-5">
				<p className={`m-0 ${open > 0 ? "text-warn-ink" : "text-muted"}`}>
					{open > 0
						? t("inbox.done.openBy", { name: face.name, count: open })
						: t("crosscheck.passed", { name: face.name })}
				</p>
				{open > 0 && (
					<ul className="m-0 mt-1 flex list-none flex-col gap-1 p-0">
						{(checks?.[0]?.verdict?.items ?? []).map((it) => (
							<li
								key={`${it.path}:${it.line}:${it.title}`}
								className="flex min-w-0 flex-wrap items-baseline gap-x-2"
							>
								<span>{it.title}</span>
								{it.path && (
									<span className="min-w-0 truncate font-mono text-2xs text-faint">
										{it.path.slice(it.path.lastIndexOf("/") + 1)}
										{it.line ? `:${it.line}` : ""}
									</span>
								)}
							</li>
						))}
					</ul>
				)}
			</div>
		</div>
	);
}

function PullLine({ pull }: { pull: Schemas["ThreadPull"] }): ReactNode {
	const { t } = useTranslation();
	const open = pull.state === "open";
	return (
		<a
			href={pull.url}
			target="_blank"
			rel="noreferrer"
			data-done-pull={pull.number}
			className={`flex items-center gap-2 text-[13px] transition-colors duration-150 pointer-coarse:min-h-11 hover:bg-fg/[0.08] ${BLOCK}`}
		>
			<Icon
				name={prIcon(pull)}
				size={16}
				aria-hidden
				className={`shrink-0 ${pull.state === "merged" ? "text-accent-ink" : open ? "text-ok" : "text-faint"}`}
			/>
			<span className="min-w-0 truncate">{pull.title}</span>
			<span className="shrink-0 text-faint tabular-nums">#{pull.number}</span>
			<span className="ml-auto flex shrink-0 items-center gap-1.5">
				{open && pull.checks && (
					<Badge
						tone={
							pull.checks === "failure"
								? "err"
								: pull.checks === "success"
									? "ok"
									: "neutral"
						}
					>
						{t(`thread.pr.checks.${pull.checks}`)}
					</Badge>
				)}
				{!(open && pull.checks) && <Badge>{prStateText(pull, t)}</Badge>}
			</span>
		</a>
	);
}

function Files({
	thread,
	detail,
}: {
	thread: Thread;
	detail: ThreadResultDetail;
}): ReactNode {
	const { t } = useTranslation();
	const [all, setAll] = useState(false);
	const files = detail.files ?? [];
	if (files.length === 0) return null;
	// 只差一个时直接列出来，不为它多点一下
	const shown =
		all || files.length <= FILES + 1 ? files : files.slice(0, FILES);
	const unlisted = (detail.changes?.files ?? 0) - files.length;
	return (
		<div data-done-files="" className={BLOCK}>
			{detail.changes && (
				<p className="m-0 mb-1 flex items-center gap-2 font-medium text-muted text-xs tabular-nums">
					{filesText(detail.changes, t)}
					<Lines
						add={detail.changes.additions}
						del={detail.changes.deletions}
					/>
				</p>
			)}
			<ul className="-mx-2 m-0 list-none p-0">
				{shown.map((f) => {
					const at = f.path.lastIndexOf("/") + 1;
					return (
						<li key={`${f.mount ?? ""}:${f.path}`}>
							<Link
								to={workThreadPath(thread)}
								title={f.mount ? `${f.mount}/${f.path}` : f.path}
								className="flex min-h-7 min-w-0 items-center gap-2 rounded-sm px-2 text-[13px] transition-colors duration-150 pointer-coarse:min-h-9 hover:bg-fg/[0.08]"
							>
								<FileTypeIcon name={f.path} size={16} />
								<span className="flex min-w-0 flex-1">
									<span className="min-w-0 truncate text-faint">
										{f.mount && `${f.mount} · `}
										{f.path.slice(0, at)}
									</span>
									<span
										className={`max-w-full shrink-0 truncate ${f.status === "deleted" ? "text-muted line-through" : "text-fg"}`}
									>
										{f.path.slice(at)}
									</span>
								</span>
								{!f.binary && (
									<span className="text-xs">
										<Lines add={f.additions ?? 0} del={f.deletions ?? 0} />
									</span>
								)}
							</Link>
						</li>
					);
				})}
			</ul>
			{shown.length < files.length ? (
				<button
					type="button"
					onClick={() => setAll(true)}
					className="tap mt-0.5 min-h-8 font-medium text-accent-ink text-xs pointer-coarse:min-h-11"
				>
					{t("inbox.done.moreFiles", { count: files.length - shown.length })}
				</button>
			) : (
				unlisted > 0 && (
					<p className="m-0 mt-1 text-faint text-xs">
						{t("inbox.done.unlisted", { count: unlisted })}
					</p>
				)
			)}
		</div>
	);
}

export function DoneBody({
	thread,
	preview,
	onSeen,
	onArchive,
	onReplied,
}: {
	thread: Thread;
	/** 没有记录时写完成通知的正文 */
	preview: string | undefined;
	onSeen: () => void;
	onArchive: () => void;
	onReplied: () => void;
}): ReactNode {
	const { t } = useTranslation();
	useWorkerSubscription(thread.id);
	const query = useThreadResult(thread.id);
	const detail = query.data;
	const replies = detail?.replies.filter((r) => r.text.trim()) ?? [];
	return (
		<div className="done-open flex min-w-0 flex-col gap-4">
			{detail !== undefined ? (
				replies.length > 0 ? (
					<div
						data-done-reply=""
						className="flex min-w-0 flex-col gap-3 text-fg [&_.md]:text-sm! [&_.md]:leading-relaxed!"
					>
						{replies.map((r) => (
							<Markdown key={r.entryId} text={r.text} />
						))}
					</div>
				) : !detail && preview ? (
					<p className="m-0 whitespace-pre-wrap text-fg text-sm leading-relaxed">
						{preview}
					</p>
				) : (
					<p className="m-0 text-muted text-sm">
						{t(
							detail?.outcome === "stopped"
								? "inbox.done.silent"
								: "inbox.done.noResult",
						)}
					</p>
				)
			) : query.error ? (
				<LoadError query={query} />
			) : (
				<div aria-hidden className="flex flex-col gap-3 py-1">
					{BARS.map((w) => (
						<Bar key={w} w={w} />
					))}
				</div>
			)}
			<div className="flex min-w-0 flex-col gap-2 empty:hidden">
				<Checked thread={thread} />
				{thread.pulls?.map((p) => (
					<PullLine key={`${p.repo}#${p.number}`} pull={p} />
				))}
				{detail && <Files thread={thread} detail={detail} />}
			</div>
			<WorkerAppend
				inline
				threadId={thread.id}
				placeholder={t("inbox.done.goOn")}
				onSent={onReplied}
			/>
			<div className="flex flex-wrap items-center gap-2">
				<Link
					to={workThreadPath(thread)}
					className={`${buttonClass("secondary")} pointer-coarse:h-11`}
				>
					{t("inbox.done.openThread")}
				</Link>
				<Button
					icon="archive"
					className="pointer-coarse:h-11 sm:mr-auto"
					onClick={onArchive}
				>
					{t("thread.archive")}
				</Button>
				<Button
					variant="primary"
					icon="check"
					data-done-seen=""
					// 手机上占满剩下的宽度；字大到换行时自成一行
					className="flex-1 pointer-coarse:h-11 sm:flex-none"
					onClick={onSeen}
				>
					{t("inbox.done.seen")}
				</Button>
			</div>
		</div>
	);
}
