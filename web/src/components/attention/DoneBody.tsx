/** 做完的一条点开以后：完整结论、检查的人怎么说、PR、改过的文件，和回一句。全部一层到底，不再套折叠。 */
import type { TFunction } from "i18next";
import {
	lazy,
	type ReactNode,
	Suspense,
	useEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Schemas, Thread } from "../../api/client";
import { useThreadChecks } from "../../api/review-queries";
import {
	type ThreadResult,
	type ThreadResultDetail,
	useThreadResult,
} from "../../api/thread-result-queries";
import { workThreadPath } from "../../lib/bots";
import { canArchive, type HeldWhy, leftOpen } from "../../lib/done-work";
import { useWorkerSubscription } from "../assistant/WorkerAsk";
import { Bar, WorkerAppend } from "../assistant/worker-parts";
import { Preview } from "../changes/TurnChangesCard";
import { loadRangeDiff } from "../changes/turn-snapshot";
import { prIcon, prStateText } from "../github/PrChip";
import { MoodFace, useFaceOf } from "../review/who";
import { Badge } from "../ui/data";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon } from "../ui/icons";
import { Button, buttonClass } from "../ui/primitives";
import { LoadError } from "../ui/QueryState";

/** 和对话共用的正文部件很大，点开时才取。 */
const DoneReply = lazy(() =>
	import("./DoneReply").then((m) => ({ default: m.DoneReply })),
);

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
						{/* 新的在前；没查成的那次没有意见，往前找最近有结论的 */}
						{(checks?.find((c) => c.verdict)?.verdict?.items ?? []).map(
							(it) => (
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
							),
						)}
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

/** 先列几个；只差一个时直接列出来，不为它多点一下。 */
const firstShown = (n: number) => (n <= FILES + 1 ? n : FILES);

const ROW = "min-h-7 pointer-coarse:min-h-9";
const MORE = "mt-0.5 min-h-8 pointer-coarse:min-h-11";

function FilesHead({
	changes,
}: {
	changes: Schemas["ThreadResultChanges"];
}): ReactNode {
	const { t } = useTranslation();
	return (
		<p className="m-0 mb-1 flex items-center gap-2 font-medium text-muted text-xs tabular-nums">
			{filesText(changes, t)}
			<Lines add={changes.additions} del={changes.deletions} />
		</p>
	);
}

/** 文件清单取回之前先占好同样高的地方，取到了下面的行不再往下挪。 */
function FilesGhost({
	changes,
}: {
	changes: Schemas["ThreadResultChanges"];
}): ReactNode {
	const n = firstShown(changes.files);
	return (
		<div aria-hidden className={BLOCK}>
			<FilesHead changes={changes} />
			{Array.from({ length: n }, (_, i) => (
				<div
					// biome-ignore lint/suspicious/noArrayIndexKey: 占位行没有身份
					key={i}
					className={`flex items-center ${ROW}`}
				>
					<Bar w={`${52 - ((i * 17) % 23)}%`} />
				</div>
			))}
			{n < changes.files && <div className={MORE} />}
		</div>
	);
}

/** 一个文件；环境里还留着这次活动首尾的样子时，点一下就地看改动。 */
function FileLine({
	thread,
	file: f,
	range,
}: {
	thread: Thread;
	file: Schemas["ThreadResultFile"];
	range: ThreadResultDetail["range"];
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const at = f.path.lastIndexOf("/") + 1;
	const orbId = thread.orbId;
	const body = (
		<>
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
		</>
	);
	const look = `flex w-full min-w-0 items-center gap-2 rounded-sm px-2 text-left text-[13px] ${ROW}`;
	const title = f.mount ? `${f.mount}/${f.path}` : f.path;
	if (!range || !orbId)
		return (
			<li title={title} className={look}>
				{body}
			</li>
		);
	return (
		<li>
			<button
				type="button"
				data-done-file={f.path}
				title={title}
				aria-expanded={open}
				onClick={() => setOpen(!open)}
				className={`${look} transition-colors duration-150 hover:bg-fg/[0.08] ${open ? "bg-fg/[0.06]" : ""}`}
			>
				{body}
			</button>
			{open && (
				<Preview
					threadId={thread.id}
					turn={`${range.from}..${range.to}`}
					file={{
						key: title,
						path: f.path,
						known: true,
						change: {
							path: f.path,
							status: f.status,
							...(f.oldPath ? { oldPath: f.oldPath } : {}),
							...(f.additions === undefined ? {} : { additions: f.additions }),
							...(f.deletions === undefined ? {} : { deletions: f.deletions }),
							binary: f.binary,
							staged: "none",
						},
						repo: {
							...(f.mount ? { mount: f.mount } : {}),
							label: f.mount ?? "",
							files: [],
							truncated: false,
						},
					}}
					snapshot={{
						load: (repo, file, signal) =>
							loadRangeDiff(
								range,
								{
									orbId,
									threadId: thread.id,
									...(repo.mount
										? { mount: repo.mount }
										: thread.cwd
											? { root: thread.cwd }
											: {}),
								},
								file,
								signal,
								t,
							),
					}}
				/>
			)}
		</li>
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
	const shown = all ? files : files.slice(0, firstShown(files.length));
	const unlisted = (detail.changes?.files ?? 0) - files.length;
	return (
		<div data-done-files="" className={BLOCK}>
			{detail.changes && <FilesHead changes={detail.changes} />}
			<ul className="-mx-2 m-0 list-none p-0">
				{shown.map((f) => (
					<FileLine
						key={`${f.mount ?? ""}:${f.path}`}
						thread={thread}
						file={f}
						range={detail.range}
					/>
				))}
			</ul>
			{shown.length < files.length ? (
				<button
					type="button"
					onClick={() => setAll(true)}
					className={`tap font-medium text-accent-ink text-xs ${MORE}`}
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
	result,
	preview,
	held,
	onSeen,
	onClose,
	onArchive,
	onSending,
	onReplied,
}: {
	thread: Thread;
	/** 列表里已有的摘要：全文取回之前先写上结论开头、给文件留好地方 */
	result: ThreadResult | undefined;
	/** 没有记录时写完成通知的正文 */
	preview: string | undefined;
	/** 已经不算做完没看的了，因为正开着才留着 */
	held: HeldWhy | undefined;
	onSeen: () => void;
	onClose: () => void;
	onArchive: () => void;
	onSending: (on: boolean) => void;
	onReplied: () => void;
}): ReactNode {
	const { t } = useTranslation();
	useWorkerSubscription(thread.id);
	const query = useThreadResult(thread.id);
	// 正读着时又开始跑、出错，记录会作废：留着已经取到的，不让字从眼前消失
	// 记下那时最后一次交代的时间，用来认是不是同一轮
	const kept = useRef<{
		detail: ThreadResultDetail;
		asked: number | undefined;
	} | null>(null);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在取到的那一刻记；交代了新的以后不能把新时间贴到旧结论上
	useEffect(() => {
		if (query.data)
			kept.current = { detail: query.data, asked: thread.lastPromptAt };
	}, [query.data]);
	const last = kept.current;
	const detail =
		query.data ??
		(last && (held || last.asked === thread.lastPromptAt)
			? last.detail
			: query.data);
	// 没有这次的记录才看完成通知；有记录时通知里可能是上一轮的话
	const said = result ? result.excerpt : preview;
	const waiting = result?.excerpt ? (
		<p className="m-0 text-sm leading-relaxed">{result.excerpt}</p>
	) : (
		<div aria-hidden className="flex flex-col gap-3 py-1">
			{BARS.map((w) => (
				<Bar key={w} w={w} />
			))}
		</div>
	);
	const replies = detail?.replies.filter((r) => r.text.trim()) ?? [];
	return (
		<div className="done-open flex min-w-0 flex-col gap-4">
			{detail !== undefined ? (
				replies.length > 0 ? (
					<div
						data-done-reply=""
						className="flex min-w-0 flex-col gap-3 text-fg [&_.md]:text-sm! [&_.md]:leading-relaxed!"
					>
						<Suspense fallback={waiting}>
							<DoneReply
								threadId={thread.id}
								path={workThreadPath(thread)}
								replies={replies}
								waiting={waiting}
							/>
						</Suspense>
					</div>
				) : !detail && said ? (
					<p className="m-0 whitespace-pre-wrap text-fg text-sm leading-relaxed">
						{said}
					</p>
				) : detail?.outcome === "stopped" ? (
					<p className="m-0 text-muted text-sm">{t("inbox.done.silent")}</p>
				) : null
			) : query.error ? (
				<LoadError query={query} />
			) : (
				<div aria-busy className="text-fg">
					{waiting}
				</div>
			)}
			<div className="flex min-w-0 flex-col gap-2 empty:hidden">
				<Checked thread={thread} />
				{thread.pulls?.map((p) => (
					<PullLine key={`${p.repo}#${p.number}`} pull={p} />
				))}
				{detail ? (
					<Files thread={thread} detail={detail} />
				) : (
					detail === undefined &&
					!query.error &&
					result?.changes &&
					result.changes.files > 0 && <FilesGhost changes={result.changes} />
				)}
			</div>
			<WorkerAppend
				inline
				threadId={thread.id}
				placeholder={t("inbox.done.goOn")}
				onSending={onSending}
				onSent={onReplied}
			/>
			<div className="flex flex-wrap items-center gap-2">
				<Link
					to={workThreadPath(thread)}
					className={`${buttonClass("secondary")} pointer-coarse:h-11`}
				>
					{t("inbox.done.openThread")}
				</Link>
				{canArchive(held) && (
					<Button
						icon="archive"
						className="pointer-coarse:h-11"
						onClick={onArchive}
					>
						{t("thread.archive")}
					</Button>
				)}
				<Button
					variant="primary"
					icon={held ? "chevronUp" : "check"}
					data-done-seen=""
					// 手机上占满剩下的宽度；字大到换行时自成一行
					className="flex-1 pointer-coarse:h-11 sm:ml-auto sm:flex-none"
					onClick={held ? onClose : onSeen}
				>
					{t(held ? "inbox.done.close" : "inbox.done.seen")}
				</Button>
			</div>
		</div>
	);
}
