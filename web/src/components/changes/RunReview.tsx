/**
 * 本轮改动回看（T02 第一阶段）：右栏 Changes 标签里，某一轮工具记录下的逐文件、逐次改动。
 * 左边是这一轮改过的文件（按首次改动排序，带改动次数），右边是所选文件逐次改动的 diff（`PatchView`）。
 *
 * - 数据是点开时从已存转录算出的那一轮（`state/ui` 的 `runReview`），不读工作区：orb 停机也能看，
 *   之后 agent 再改同一文件，这一轮的记录也不变。顶部常驻说明只含已记录的编辑。
 * - 新建文件的 write 没有 diff：写明「新建文件，没有 diff 记录」，给「打开当前文件」。
 * - diff 选区 / 右键某行有「解释这里」「请改这里」（T03 精确引用，带路径、新旧行号与 @@ 头插入输入框，不发送）；
 *   行号来自 `toolPatchModel`，引用格式复用 `FileDiff` 的 `patchSelection` / `formatPatchQuote`，仓库名与仓库内路径按
 *   文件实际所在的仓库（`runQuoteTarget`：关联仓库用挂载名，选定目录写「目录 <root>」）。这里不做行评论。
 * - 部分操作被拒、其余已落地的编辑：照常显示已落地的 diff，另标「部分被拒」（悬停看被拒原因）。
 * - `headerExtra`：标题行右侧的插槽（`TurnReview` 的「完整对比」开关）；`compare` 给出时说明、计数与主体换成完整对比，
 *   `notice` 是主体上方的提示（完整对比不可用的原因）。回看不要求至少有一条工具改动（空回合显示空状态）。
 * - 宿主：右栏 Changes 标签，或没有右栏 Changes 的对话里的弹层（`RunReviewDialog`）；弹层自带关闭钮，不给 `onClose`，
 *   打不开文件时 `openFile` 传 null。
 */
import { type ReactNode, useCallback, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useContextTarget } from "../../lib/context-menu/registry";
import { anchorOf } from "../../lib/context-menu/selection";
import {
	newFileDiff,
	type RunChange,
	type RunFile,
	runFileAbsPath,
	runQuoteTarget,
	toolPatchModel,
} from "../../lib/run-changes";
import { insertIntoComposer } from "../../state/composer-drafts";
import { useIndex } from "../../state/stores";
import { type RunReviewSel, uiStore } from "../../state/ui";
import { useWidthAtLeast } from "../files/hooks";
import { Badge, Callout } from "../ui/data";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon } from "../ui/icons";
import {
	Button,
	EmptyState,
	IconButton,
	type MenuItem,
} from "../ui/primitives";
import {
	DIFF_SPLIT_MIN_WIDTH,
	DiffSplitToggle,
	useDiffSplit,
} from "./diff-view";
import {
	formatPatchQuote,
	PatchView,
	patchSelection,
	rowOf,
	type SelectedRows,
	selectedRows,
} from "./FileDiff";
import { readChangesRoot } from "./git";
import { reviewTitle } from "./review-title";

/** 宽度够时左右分栏，否则先列文件、点开再看改动。 */
const RUN_REVIEW_SPLIT_WIDTH = 560;

/** 有专门说明的操作；其余（`update` 等）不标。 */
const RUN_OPS = ["create", "delete", "move", "overwrite"] as const;
type RunOp = (typeof RUN_OPS)[number];

function opOf(c: RunChange): RunOp | null {
	if (c.from) return "move";
	return RUN_OPS.find((op) => op === c.op) ?? null;
}

export default function RunReview({
	threadId,
	review,
	onClose,
	headerExtra,
	notice,
	openFile,
	title,
	initialFile,
}: {
	threadId: string;
	review: RunReviewSel;
	/** 打开时先看哪个文件（路径同 `review.run.files`） */
	initialFile?: string;
	/** 不是某一轮时的标题；缺省「本轮改动」加时间，空串不写（外面已经写了） */
	title?: string;
	/** 关掉回看，回到相对基线的改动列表；不给时不显示返回钮（弹层自带关闭） */
	onClose?(): void;
	/** 标题行右侧的额外内容（「完整对比」开关） */
	headerExtra?: ReactNode;
	/** 主体上方的提示 */
	notice?: ReactNode;
	/** 「打开当前文件」（绝对路径）；缺省在右栏 Files 里打开，null = 没有能打开文件的地方，不显示该按钮 */
	openFile?: ((path: string) => void) | null;
}): ReactNode {
	const { t } = useTranslation();
	const { run, cwd } = review;
	const open =
		openFile === undefined
			? (path: string) => uiStore.getState().openFile(threadId, path)
			: openFile;
	const hostRef = useRef<HTMLDivElement>(null);
	const split = useWidthAtLeast(
		hostRef,
		RUN_REVIEW_SPLIT_WIDTH,
		RUN_REVIEW_SPLIT_WIDTH,
	);
	const [picked, setPicked] = useState<string | null>(initialFile ?? null);
	// 分栏时默认第一个文件；窄屏只有一个文件时也直接显示，不必先点列表
	const single = run.files.length === 1;
	const file =
		run.files.find((f) => f.path === picked) ??
		(split || single ? run.files[0] : undefined);

	const list = (
		<ul aria-label={t("runReview.files")} className="p-1.5 text-sm">
			{run.files.map((f) => {
				const op = f.changes.map(opOf).find(Boolean);
				const slash = f.path.lastIndexOf("/");
				return (
					<li key={f.path} data-run-file={f.path}>
						<button
							type="button"
							aria-current={file?.path === f.path}
							className={`flex h-8 pointer-coarse:h-10 w-full min-w-0 items-center gap-2 rounded-md px-2 text-left transition-colors duration-150 ${file?.path === f.path ? "bg-hover text-fg" : "hover:bg-hover/60"}`}
							onClick={() => setPicked(f.path)}
						>
							<FileTypeIcon name={f.path} size={14} />
							<span
								className="min-w-0 flex-1 truncate font-mono text-xs"
								title={f.path}
							>
								<span className="text-faint">{f.path.slice(0, slash + 1)}</span>
								<span className="font-medium text-fg">
									{f.path.slice(slash + 1)}
								</span>
							</span>
							{op && <Badge tone="neutral">{t(`runReview.op.${op}`)}</Badge>}
							<span className="shrink-0 text-2xs text-faint tabular-nums">
								{t("runReview.times", { count: f.changes.length })}
							</span>
						</button>
					</li>
				);
			})}
		</ul>
	);

	const detail = file ? (
		<FileChanges
			key={file.path}
			threadId={threadId}
			file={file}
			cwd={cwd}
			openFile={open}
			onBack={split || single ? undefined : () => setPicked(null)}
		/>
	) : (
		<div className="flex h-full items-center justify-center p-6">
			<EmptyState icon="diff" title={t("runReview.pick")} />
		</div>
	);

	return (
		<div
			ref={hostRef}
			className="flex h-full min-h-0 flex-col"
			data-run-review={review.key}
		>
			<div className="flex min-h-9 shrink-0 flex-wrap items-center gap-x-1.5 gap-y-1 border-border border-b px-2 py-1">
				<ReviewTitle review={review} title={title} onClose={onClose} />
				<span className="shrink-0 text-2xs text-muted tabular-nums">
					{t("runReview.summary", {
						files: run.files.length,
						count: run.edits,
					})}
				</span>
				<span className="flex-1" />
				{headerExtra}
			</div>
			<div className="flex shrink-0 items-center gap-1.5 border-border border-b px-3 py-1.5 text-2xs text-muted">
				<Icon name="info" size={12} className="shrink-0" aria-hidden />
				<span>{t("runReview.note")}</span>
			</div>
			{notice && <div className="shrink-0 px-3 py-2">{notice}</div>}
			{run.files.length === 0 ? (
				<div className="flex min-h-0 flex-1 items-center justify-center p-6">
					<EmptyState icon="checkCircle" title={t("runReview.empty")} />
				</div>
			) : split ? (
				<div className="flex min-h-0 flex-1">
					<div className="w-64 shrink-0 overflow-y-auto border-border border-r">
						{list}
					</div>
					<div className="min-w-0 flex-1">{detail}</div>
				</div>
			) : file ? (
				<div className="min-h-0 flex-1">{detail}</div>
			) : (
				<div className="min-h-0 flex-1 overflow-y-auto">{list}</div>
			)}
		</div>
	);
}

/** 回看的返回钮与标题。 */
export function ReviewTitle({
	review,
	title,
	compact,
	onClose,
}: {
	review: Pick<RunReviewSel, "startedAt">;
	title?: string;
	/** 放不下：时间放到悬停提示里 */
	compact?: boolean;
	onClose?(): void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			{onClose && (
				<IconButton icon="back" label={t("runReview.back")} onClick={onClose} />
			)}
			{title !== "" && (
				<span
					title={compact ? reviewTitle(review, t) : undefined}
					className="min-w-0 truncate px-1 font-medium text-sm"
				>
					{title ?? (compact ? t("runReview.title") : reviewTitle(review, t))}
				</span>
			)}
		</>
	);
}

/** 一个文件的逐次改动。 */
function FileChanges({
	threadId,
	file,
	cwd,
	openFile: open,
	onBack,
}: {
	threadId: string;
	file: RunFile;
	cwd: string | undefined;
	openFile: ((path: string) => void) | null;
	onBack?(): void;
}): ReactNode {
	const { t } = useTranslation();
	const openFile = open
		? () => open(runFileAbsPath(file.path, cwd))
		: undefined;
	const hostRef = useRef<HTMLDivElement>(null);
	const wide = useWidthAtLeast(
		hostRef,
		DIFF_SPLIT_MIN_WIDTH,
		DIFF_SPLIT_MIN_WIDTH,
	);
	const split = useDiffSplit() && wide;
	return (
		<div ref={hostRef} className="flex h-full min-h-0 flex-col">
			<div className="flex h-9 shrink-0 items-center gap-1.5 border-border border-b px-2">
				{onBack && (
					<IconButton
						icon="back"
						label={t("runReview.files")}
						onClick={onBack}
					/>
				)}
				<FileTypeIcon name={file.path} size={15} className="ml-1" />
				<span
					className="min-w-0 flex-1 truncate font-mono text-xs"
					title={file.path}
				>
					{file.path}
				</span>
				{wide && <DiffSplitToggle />}
				{openFile && (
					<Button
						size="sm"
						variant="ghost"
						icon="file"
						title={t("runReview.openFileHint")}
						onClick={openFile}
					>
						{t("runReview.openFile")}
					</Button>
				)}
			</div>
			<ol className="min-h-0 flex-1 space-y-3 overflow-y-auto p-2">
				{file.changes.map((c, i) => (
					<ChangeSection
						// biome-ignore lint/suspicious/noArrayIndexKey: 逐次改动只追加、不重排；同一调用可能两次改同一文件
						key={`${c.callId}:${i}`}
						threadId={threadId}
						path={file.path}
						cwd={cwd}
						change={c}
						n={i + 1}
						split={split}
						onOpenFile={openFile}
					/>
				))}
			</ol>
		</div>
	);
}

/** 一次改动：标题（第几次、工具、操作、首个改动行）+ diff 或没有 diff 的说明。 */
function ChangeSection({
	threadId,
	path,
	cwd,
	change,
	n,
	split,
	onOpenFile,
}: {
	threadId: string;
	path: string;
	cwd: string | undefined;
	change: RunChange;
	n: number;
	/** 并排显示 diff */
	split: boolean;
	onOpenFile?(): void;
}): ReactNode {
	const { t } = useTranslation();
	const op = opOf(change);
	const diff = useMemo(
		() => change.diff ?? (change.content ? newFileDiff(change.content) : null),
		[change.diff, change.content],
	);
	return (
		<li data-run-change={change.callId}>
			<div className="flex min-w-0 items-center gap-1.5 px-1 pb-1 text-2xs text-muted">
				<span className="font-medium text-fg">
					{t("runReview.nth", { n, tool: change.tool })}
				</span>
				{op && <Badge tone="neutral">{t(`runReview.op.${op}`)}</Badge>}
				{change.rejected && (
					<Badge tone="warn" title={change.rejected}>
						{t("runReview.partial")}
					</Badge>
				)}
				{change.from && (
					<span className="min-w-0 truncate font-mono" title={change.from}>
						{t("runReview.movedFrom", { from: change.from })}
					</span>
				)}
				{change.firstChangedLine !== null && (
					<span className="shrink-0 tabular-nums">
						{t("runReview.line", { line: change.firstChangedLine })}
					</span>
				)}
			</div>
			{diff ? (
				<ChangeDiff
					threadId={threadId}
					path={path}
					cwd={cwd}
					diff={diff}
					split={split}
				/>
			) : (
				<Callout
					tone="neutral"
					icon="info"
					actions={
						op !== "delete" && onOpenFile ? (
							<Button size="sm" onClick={onOpenFile}>
								{t("runReview.openFile")}
							</Button>
						) : undefined
					}
				>
					{t(
						`runReview.noDiff.${change.content === "" ? "empty" : (op ?? "other")}`,
					)}
				</Callout>
			)}
		</li>
	);
}

/** 一次改动的 diff：工具记录的带行号 diff 原样显示，选区 / 右键给精确引用。 */
function ChangeDiff({
	threadId,
	path,
	cwd,
	diff,
	split,
}: {
	threadId: string;
	path: string;
	cwd: string | undefined;
	diff: string;
	split: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const linked = useIndex((s) => s.threads[threadId]?.linkedRepos);
	const model = useMemo(() => toolPatchModel(diff), [diff]);
	const patch = useMemo(
		() => ({ path, kind: "text" as const, patch: diff, truncated: false }),
		[path, diff],
	);
	const rowActions = ({ from, to, side }: SelectedRows): MenuItem[] => {
		const sel = patchSelection(model.raw, model.lines, from, to, side);
		if (!sel) return [];
		const target = runQuoteTarget(path, {
			cwd,
			mounts: linked?.map((r) => r.mountName),
			root: readChangesRoot(threadId),
		});
		const quote = (prefix: string) => () =>
			insertIntoComposer(
				threadId,
				formatPatchQuote({ prefix, ...target, sel }),
			);
		return [
			{
				key: "explainHere",
				icon: "sparkle",
				label: t("review.explainHere"),
				onSelect: quote(t("review.quote.explainDiff")),
			},
			{
				key: "changeHere",
				icon: "edit",
				label: t("review.changeHere"),
				onSelect: quote(t("review.quote.changeDiff")),
			},
		];
	};
	const scrollRef = useRef<HTMLDivElement | null>(null);
	// 虚拟列表首次渲染就要拿到滚动容器：容器挂上之后再渲染 PatchView（FileDiff 里 diff 异步到达，天然如此）
	const [mounted, setMounted] = useState(false);
	const ctxRef = useContextTarget<HTMLDivElement>({
		selection: (sel, req) => {
			const rows = selectedRows(sel);
			return {
				threadId: req.askThreadId,
				text: sel.text,
				before: "",
				after: "",
				source: { kind: "diff", path },
				anchor: anchorOf(sel, req.x, req.y),
				actions: rows ? rowActions(rows) : [],
			};
		},
		items: (req) => {
			const row = rowOf(req.target);
			if (row === null) return null;
			const items = rowActions({ from: row, to: row });
			return items.length > 0 ? [{ key: "diffRow", items }] : null;
		},
	});
	// 合并的 ref 必须稳定（同 FileDiff）：虚拟列表的布局副作用会读滚动容器
	const scrollHost = useCallback(
		(el: HTMLDivElement | null) => {
			scrollRef.current = el;
			ctxRef(el);
			setMounted(el !== null);
		},
		[ctxRef],
	);
	return (
		<div
			ref={scrollHost}
			className="max-h-[28rem] overflow-auto rounded-md border border-border p-1"
		>
			{mounted && (
				<PatchView
					diff={patch}
					error={null}
					scrollRef={scrollRef}
					split={split}
					model={model}
				/>
			)}
		</div>
	);
}
