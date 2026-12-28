/**
 * 线程右侧面板的 Changes 标签：相对基线的文件列表与 diff、文件级暂存、按 commit 查看。
 * 刷新：打开、手动刷新、暂存操作之后、agent 活动（工具结束 / 回合结束 / 终端退出）后 1s 防抖；
 * 另有每 10s 一次的 `bg=1` 轮询，仅在文档可见且 orb 为 `ready` 时进行（不唤醒、不计用户交互）。
 * 每次刷新成功后都重拉已打开文件的 diff（后台刷新同样以 bg 发出）：增删行数不变时内容也可能已变。
 * 单个 commit 的 diff 不会变，后台刷新不重拉。commit 列表请求按序号校验，换目标后旧结果作废。
 * 已有请求在途时跳过后台刷新（慢 orb 上不堆积）；每个请求 30s 超时，面板卸载即取消，
 * 后台请求的取消 / 超时不报错。
 * 面板卸载即停止请求。不做 hunk 级暂存、提交与丢弃。
 * 审阅（T14 / T04）：私有评审草稿只存本机（`state/review-drafts`），按「线程 + 仓库（挂载 / 目录）+ 范围 + 基线 / 提交」隔离。
 * 文件行可标「已看」（记下当时的内容版本 `contentVersion`，每次 status 直接比对版本，变了或缺失即取消；拿不到版本的文件
 * 只在本次会话有效并在按钮上注明，按 patch 哈希校验：后台刷新只对元数据变了的、agent 活动与前台刷新对全部重拉 diff），
 * 顶部「已审 3/12」与「下一个未审」；diff 行可写评论，「交给 agent」先按各视图当前的 status（取重命名前路径）与 diff
 * 重新定位，再把线程各视图里待交付的评论汇总进输入框（不发送）。不调用 GitHub，也没有服务端接口。
 * 评论框与「全部评论」挂在最外层，与文件列表、当前范围和 orb 状态无关：文件离开列表时正在写的内容留着，
 * 已保存的评论仍能查看、复制、删除和交付。
 * 关联仓库（M53）：线程有就绪的关联仓库时第一行多一个仓库选择（主仓库 + 各挂载名），选择按线程记住；
 * 选中关联仓库时请求带 `mount=`，推送状态、「推送」按钮都换成该仓库的。
 */
import {
	type FormEvent,
	type ReactNode,
	useCallback,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { ApiError } from "../../api/client";
import { copyToClipboard } from "../../lib/clipboard";
import { useContextTarget } from "../../lib/context-menu/registry";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import { joinPath } from "../../lib/file-source";
import { host } from "../../lib/host";
import { isImeKeyEvent } from "../../lib/ime";
import { workAlertOf, workStateDetails } from "../../lib/work-state";
import {
	commentsByPath,
	contextOfComments,
	type FileFingerprint,
	getReviewDraft,
	handOffReview,
	isUnresolved,
	reviewGroups,
	reviewKey,
	reviewRepoLabel,
	seenMarkOf,
	setFileSeen,
	syncSeenVersions,
	useReviewDraft,
} from "../../state/review-drafts";
import {
	type CommentTarget,
	getUnsavedComments,
	resumeComment,
	type UnsavedComment,
} from "../../state/review-unsaved";
import { useIndex, useThread } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import {
	isOrbdOutdated,
	useWidthAtLeast,
	useWorkspaceActivity,
} from "../files/hooks";
import { useOrbOf } from "../thread/ThreadHeader";
import { Badge } from "../ui/data";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon } from "../ui/icons";
import { ManualCopy } from "../ui/ManualCopy";
import {
	Button,
	Checkbox,
	Dialog,
	EmptyState,
	ErrorText,
	IconButton,
	Menu,
	type MenuItem,
	Select,
	TextInput,
} from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import { CommentEditorDialog } from "./CommentEditorDialog";
import { CommitPicker } from "./CommitPicker";
import { FileDiff, syncReviewDiff } from "./FileDiff";
import {
	type ChangeScope,
	changesMountKey,
	changesRootKey,
	DIFF_CONTEXT,
	type GitCommit,
	type GitFileChange,
	type GitStatus,
	type GitTarget,
	getGitDiff,
	getGitStatus,
	isAbort,
	isValidBranch,
	listGitCommits,
	readChangesMount,
	readChangesRoot,
	STATUS_LETTER,
	STATUS_TONE,
	setStaged,
} from "./git";
import { ReviewBar, ReviewOverview } from "./ReviewOverview";
import RunReview from "./RunReview";
import { ShipButton } from "./ShipButton";
import { useRecordedChanges } from "./turn-snapshot";
import { canUndo } from "./turn-undo";

/**
 * 「同步 ▾」：复制在本地检出里运行的 `oryn sync` 命令（持续镜像 / 一次性应用）。
 * 菜单底部一行说明前提：在这个项目的本地检出里运行，且本地没有未提交改动。
 * 复制成功时按钮短暂显示「已复制」；剪贴板不可用或被拒绝时弹出对话框，给出可选中的命令与重试。
 */
export function SyncMenu({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const [copied, setCopied] = useState(false);
	const [failed, setFailed] = useState<string | null>(null);
	useEffect(() => {
		if (!copied) return;
		const timer = setTimeout(() => setCopied(false), 1200);
		return () => clearTimeout(timer);
	}, [copied]);
	const copy = async (text: string) => {
		if (await copyToClipboard(text)) setCopied(true);
		else setFailed(text);
	};
	return (
		<>
			<Menu
				trigger={(p) => (
					<Button
						size="sm"
						variant="ghost"
						icon={copied ? "check" : "pull"}
						{...p}
					>
						{copied ? t("common.copied") : t("changes.sync.button")}
						<Icon name="chevronDown" size={11} className="text-faint" />
					</Button>
				)}
				items={[
					{
						key: "mirror",
						icon: "copy",
						label: t("changes.sync.copyMirror"),
						onSelect: () => void copy(`oryn sync ${threadId}`),
					},
					{
						key: "apply",
						icon: "copy",
						label: t("changes.sync.copyApply"),
						onSelect: () => void copy(`oryn sync --apply ${threadId}`),
					},
				]}
				footer={
					<p className="px-2 pt-1 pb-1.5 text-2xs text-faint">
						{t("changes.sync.hint")}
					</p>
				}
			/>
			{failed !== null && (
				<Dialog
					open
					onClose={() => setFailed(null)}
					title={t("changes.sync.button")}
					footer={
						<Button onClick={() => setFailed(null)}>{t("common.close")}</Button>
					}
				>
					<div className="flex flex-col gap-2">
						<ManualCopy
							text={failed}
							label={t("changes.sync.commandLabel")}
							message={t("changes.sync.copyFailed")}
						/>
						<p className="text-faint text-xs">{t("changes.sync.hint")}</p>
					</div>
				</Dialog>
			)}
		</>
	);
}

/** 后台轮询间隔。 */
export const POLL_MS = 10_000;
const SPLIT_MIN_WIDTH = 720;
/** 仓库选择里主仓库的值（挂载名以字母数字开头，不会与它相同）。 */
const MAIN_REPO = ":main";

/** 判断「已看」是否过期用的文件元数据（含内容版本）：变了说明内容可能变了。 */
function changeSig(f: GitFileChange): string {
	return `${f.status}|${f.oldPath ?? ""}|${f.additions ?? ""}|${f.deletions ?? ""}|${f.contentVersion ?? ""}`;
}

/**
 * 校验已看：有版本的记录直接按 status 里的版本比对（缺失或不同即取消）；没有版本的（旧数据、本次会话内的）
 * 重拉 diff 按 patch 哈希校验，并顺带重新定位评论。`all` 为假时只重拉元数据变了的（后台轮询），为真时（前台刷新、
 * agent 活动）全部重拉，并作废连 patch 哈希都没有的会话内记录；`sigs` 记着每个视图上次的元数据。
 * 逐个请求、以 bg 发出，失败即停（等下一次）。
 */
async function verifySeen(
	target: GitTarget,
	files: GitFileChange[],
	all: boolean,
	sigs: Map<string, Map<string, string>>,
	signal?: AbortSignal,
): Promise<void> {
	const key = reviewKey(target);
	const prev = sigs.get(key);
	const next = new Map(files.map((f) => [f.path, changeSig(f)]));
	sigs.set(key, next);
	syncSeenVersions(key, files, all);
	const seen = getReviewDraft(key).fileSeen;
	const todo = files.filter((f) => {
		const m = seen[f.path];
		return (
			m?.h !== undefined &&
			m.v === undefined &&
			(all || prev?.get(f.path) !== next.get(f.path))
		);
	});
	for (const f of todo) {
		try {
			syncReviewDiff(key, f.path, await getGitDiff(target, f, true, signal));
		} catch {
			return;
		}
	}
}

/**
 * 按各视图当前的 diff 重新定位未处理的评论（交给 agent 之前、打开「全部评论」时）。先取该视图的 status 拿到重命名前的
 * 路径（服务端靠新旧两个路径一起做重命名检测，只给新路径时重命名会变成纯新增、旧侧评论全部过期）。
 * 拿不到 status / diff、或 status 截断且不含该文件时保持原位，并返回这些评论的 id：它们的行号没能核对。
 * 单个提交的内容不会变，不用核对。
 */
async function relocatePending(
	orbId: string | undefined,
	threadId: string,
	signal?: AbortSignal,
): Promise<ReadonlySet<string>> {
	const unlocated = new Set<string>();
	await Promise.all(
		reviewGroups(threadId).map(async ({ key, view, comments: all }) => {
			const pending = all.filter(isUnresolved);
			if (pending.length === 0) return;
			const keep = (comments: readonly { id: string }[]) => {
				if (view.scope.scope !== "commit")
					for (const c of comments) unlocated.add(c.id);
			};
			if (!orbId) return keep(pending);
			const target = { ...view, orbId };
			let status: GitStatus;
			try {
				status = await getGitStatus(target, true, signal);
			} catch {
				return keep(pending);
			}
			const byPath = new Map(status.files.map((f) => [f.path, f]));
			await Promise.all(
				commentsByPath(pending).map(async ([path, comments]) => {
					const f = byPath.get(path);
					if (!f && status.truncated) return keep(comments);
					// 评论写在展开出来的上下文里时，按同样的行数拉 diff 才找得到原文
					const context = contextOfComments(comments);
					try {
						const diff = await getGitDiff(
							target,
							{ path, oldPath: f?.oldPath },
							true,
							signal,
							context === DIFF_CONTEXT ? undefined : context,
						);
						syncReviewDiff(key, path, diff, context);
						// 展开后被截断的 diff 不够比对，定位时没有动它们
						if (diff.truncated && context !== DIFF_CONTEXT) keep(comments);
					} catch {
						keep(comments);
					}
				}),
			);
		}),
	);
	return unlocated;
}

function dirOf(path: string): string {
	const i = path.lastIndexOf("/");
	return i < 0 ? "" : path.slice(0, i);
}

/** 按目录分组（保持服务端顺序内的目录首次出现顺序，组内按路径排序）。 */
export function groupByDir(
	files: GitFileChange[],
): [string, GitFileChange[]][] {
	const groups = new Map<string, GitFileChange[]>();
	for (const f of [...files].sort((a, b) => a.path.localeCompare(b.path))) {
		const d = dirOf(f.path);
		const list = groups.get(d);
		if (list) list.push(f);
		else groups.set(d, [f]);
	}
	return [...groups.entries()];
}

/** 「与分支比较…」弹出的分支名输入；提交前按服务端的分支名规则校验。 */
function BaseBranchForm({
	initial,
	custom,
	onApply,
	onReset,
	onClose,
}: {
	initial: string;
	/** 当前是否为手动指定的基线（是则提供「恢复默认基线」） */
	custom: boolean;
	onApply(name: string): void;
	onReset(): void;
	onClose(): void;
}): ReactNode {
	const { t } = useTranslation();
	const [name, setName] = useState(initial);
	const [invalid, setInvalid] = useState(false);
	const submit = (e: FormEvent) => {
		e.preventDefault();
		const v = name.trim();
		if (!isValidBranch(v)) {
			setInvalid(true);
			return;
		}
		onApply(v);
	};
	return (
		<form
			onSubmit={submit}
			onKeyDown={(e) => {
				if (e.key === "Escape" && !isImeKeyEvent(e.nativeEvent)) {
					e.stopPropagation();
					onClose();
				}
			}}
			className="pop-in flex flex-col gap-1.5 rounded-lg border border-border bg-raised p-2 shadow-xs"
		>
			<div className="flex items-center gap-1.5">
				<Icon
					name="branch"
					size={14}
					aria-hidden
					className="shrink-0 text-faint"
				/>
				<TextInput
					autoFocus
					aria-label={t("changes.base.label")}
					aria-invalid={invalid || undefined}
					placeholder={t("changes.base.placeholder")}
					spellCheck={false}
					autoCapitalize="off"
					autoCorrect="off"
					value={name}
					onChange={(e) => {
						setName(e.target.value);
						setInvalid(false);
					}}
					className="h-7 min-w-0 flex-1 py-0 font-mono text-xs"
				/>
			</div>
			{invalid && (
				<p className="text-2xs text-err">{t("changes.base.invalid")}</p>
			)}
			<div className="flex items-center gap-1">
				{custom && (
					<Button type="button" size="sm" variant="ghost" onClick={onReset}>
						{t("changes.base.reset")}
					</Button>
				)}
				<span className="flex-1" />
				<Button type="button" size="sm" variant="ghost" onClick={onClose}>
					{t("common.cancel")}
				</Button>
				<Button
					type="submit"
					size="sm"
					variant="primary"
					disabled={name.trim() === ""}
				>
					{t("changes.base.apply")}
				</Button>
			</div>
		</form>
	);
}

export default function ChangesPanel({
	threadId,
	orbId,
}: {
	threadId: string;
	orbId?: string;
}): ReactNode {
	const { t } = useTranslation();
	const [editing, setEditing] = useState<UnsavedComment | null>(null);
	const [overview, setOverview] = useState(false);
	const [handing, setHanding] = useState(false);
	const lifetime = useRef<AbortController | null>(null);
	useEffect(() => {
		const ctl = new AbortController();
		lifetime.current = ctl;
		return () => ctl.abort();
	}, []);

	const comment = (target: CommentTarget) =>
		setEditing(resumeComment(threadId, target));
	const handOff = async (again = false) => {
		setHanding(true);
		try {
			const unlocated = await relocatePending(
				orbId,
				threadId,
				lifetime.current?.signal,
			);
			const { n, moved, recorded } = handOffReview(threadId, {
				unlocated,
				again,
			});
			setOverview(false);
			if (!recorded)
				showToast({ tone: "err", text: t("review.store.sentFailed", { n }) });
			else
				showToast({
					text:
						n === 0
							? t("review.handoff.none")
							: moved > 0
								? t("review.handoff.doneMoved", { n, moved })
								: t("review.handoff.done", { n }),
				});
		} finally {
			setHanding(false);
		}
	};
	return (
		<>
			<ChangesView
				threadId={threadId}
				orbId={orbId}
				onComment={comment}
				reviewBar={
					<ReviewBar
						threadId={threadId}
						editingId={editing?.id}
						handing={handing}
						onOpen={() => setOverview(true)}
						onResume={() => {
							// 只有一条就直接接着写，多条时到「全部评论」里挑
							const [only, ...more] = getUnsavedComments(threadId);
							if (only && more.length === 0) setEditing(only);
							else setOverview(true);
						}}
						onHandOff={() => void handOff()}
					/>
				}
			/>
			{overview && (
				<ReviewOverview
					threadId={threadId}
					locate={(signal) => relocatePending(orbId, threadId, signal)}
					handing={handing}
					onComment={comment}
					onResume={setEditing}
					onHandOff={(again) => void handOff(again)}
					onClose={() => setOverview(false)}
				/>
			)}
			{editing && (
				<CommentEditorDialog
					key={editing.id}
					threadId={threadId}
					comment={editing}
					onClose={() => setEditing(null)}
				/>
			)}
		</>
	);
}

/** 工作目录不是 git 仓库：说明之下列出对话里工具记录到的改动（没有时只有说明）。 */
function NotRepoChanges({
	threadId,
	children,
}: {
	threadId: string;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const review = useRecordedChanges(threadId);
	if (review.run.files.length === 0)
		return <div className="min-h-0 flex-1 overflow-y-auto">{children}</div>;
	return (
		<>
			<div className="max-h-[45%] shrink-0 overflow-y-auto">{children}</div>
			<div className="min-h-0 flex-1 border-border border-t">
				<RunReview
					threadId={threadId}
					review={review}
					title={t("runReview.recorded")}
				/>
			</div>
		</>
	);
}

/** 面板没有改动列表可显示时（orb 已删除、orbd 太旧）：说明原因，已写的评论仍有入口。 */
function NoChanges({
	title,
	reviewBar,
}: {
	title: string;
	reviewBar: ReactNode;
}): ReactNode {
	return (
		<div className="flex flex-col items-center">
			<EmptyState icon="alert" title={title} />
			<div>{reviewBar}</div>
		</div>
	);
}

function ChangesView({
	threadId,
	orbId,
	onComment,
	reviewBar,
}: {
	threadId: string;
	orbId?: string;
	/** 新建或编辑一条行评论 */
	onComment(target: CommentTarget): void;
	reviewBar: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const orbState = useThread(threadId, (s) => s.orb?.state);
	const byTurn = canUndo(useOrbOf(threadId));
	const cwd = useThread(threadId, (s) => s.thread?.cwd);
	const threadState = useIndex((s) => s.threads[threadId]?.state);
	const workState = useIndex((s) => s.threads[threadId]?.workState);
	const linkedRepos = useIndex((s) => s.threads[threadId]?.linkedRepos);
	// 可选的关联仓库：只有克隆就绪的，按挂载名
	const readyLinked = useMemo(
		() =>
			(linkedRepos ?? [])
				.filter((r) => r.state === "ready")
				.sort((a, b) => a.mountName.localeCompare(b.mountName)),
		[linkedRepos],
	);
	const [mountSel, setMountSel] = useState<string | undefined>(() =>
		readChangesMount(threadId),
	);
	// 记住的挂载已不在就绪列表里（失败、换了 orb）时回到主仓库
	const linked = readyLinked.find((r) => r.mountName === mountSel);
	const mount = linked?.mountName;
	const repoWork = linked ? linked.workState : workState;
	const workNote =
		threadState === "working" ? null : workAlertOf({ workState: repoWork });
	const [root, setRootState] = useState<string | undefined>(() =>
		readChangesRoot(threadId),
	);
	// 手动指定的基线分支（「与分支比较…」）；缺省由服务端推定
	const [base, setBase] = useState<string | undefined>(undefined);
	const [basePrompt, setBasePrompt] = useState(false);
	const [scope, setScope] = useState<ChangeScope>({ scope: "all" });
	const [status, setStatus] = useState<GitStatus | null>(null);
	const [error, setError] = useState<unknown>(null);
	const [commits, setCommits] = useState<{
		list: GitCommit[];
		truncated: boolean;
	}>({
		list: [],
		truncated: false,
	});
	const [selected, setSelected] = useState<string | null>(null);
	const [staging, setStaging] = useState(false);
	const [refresh, setRefresh] = useState({ n: 0, bg: false });
	const hostRef = useRef<HTMLDivElement>(null);
	const split = useWidthAtLeast(hostRef, SPLIT_MIN_WIDTH, SPLIT_MIN_WIDTH);

	const target = useMemo<GitTarget | null>(
		() => (orbId ? { orbId, threadId, root, mount, base, scope } : null),
		[orbId, threadId, root, mount, base, scope],
	);
	// 私有评审草稿：按线程 + 仓库 + 范围 + 基线 / 提交隔离
	const draftKey = reviewKey({ threadId, mount, root, scope, base });
	const draft = useReviewDraft(draftKey);
	// 各视图里已打开文件最近一次 diff 的内容标识（只记有版本的）：与 status 的版本一致时标已看直接用，不再请求
	const prints = useRef(new Map<string, FileFingerprint>());
	// 已看校验用：各视图上次的文件元数据；agent 活动后的那次刷新校验全部已看文件
	const sigs = useRef(new Map<string, Map<string, string>>());
	const activity = useRef(false);
	const seq = useRef(0);
	const commitSeq = useRef(0);
	// 在途的状态请求数：大于 0 时后台刷新直接跳过
	const inflight = useRef(0);
	// 面板卸载时取消全部请求
	const lifetime = useRef<AbortController | null>(null);
	useEffect(() => {
		const ctl = new AbortController();
		lifetime.current = ctl;
		return () => ctl.abort();
	}, []);
	const headRef = useRef<string | undefined>(undefined);

	const loadCommits = useCallback(
		async (bg = false) => {
			const n = ++commitSeq.current;
			if (!orbId) return;
			try {
				const r = await listGitCommits(
					{ orbId, threadId, root, mount, base },
					bg,
					lifetime.current?.signal,
				);
				if (n !== commitSeq.current) return;
				setCommits({ list: r.commits, truncated: r.truncated });
			} catch {
				// 列表只是选择器的辅助数据；失败时保留旧值，错误由 status 呈现
			}
		},
		[orbId, threadId, root, mount, base],
	);

	const load = useCallback(
		async (bg: boolean) => {
			if (!target) return;
			if (bg && inflight.current > 0) return;
			const n = ++seq.current;
			inflight.current++;
			try {
				const s = await getGitStatus(target, bg, lifetime.current?.signal);
				if (n !== seq.current) return;
				setStatus(s);
				setError(null);
				// 内容版本变了（或没了）的文件，缓存的 diff 标识作废
				const key = reviewKey(target);
				for (const f of s.files) {
					const k = `${key}\0${f.path}`;
					if (prints.current.get(k)?.v !== (f.contentVersion ?? null))
						prints.current.delete(k);
				}
				// 单个 commit 的 diff 不会变，不用校验
				if (s.repo && target.scope.scope !== "commit") {
					const all = !bg || activity.current;
					activity.current = false;
					void verifySeen(
						target,
						s.files,
						all,
						sigs.current,
						lifetime.current?.signal,
					);
				}
				// HEAD 变化（agent 提交了新 commit）时刷新 commit 列表
				if (s.repo && s.head !== headRef.current) {
					const first = headRef.current === undefined;
					headRef.current = s.head;
					if (!first) void loadCommits(bg);
				}
				// 重拉已打开文件的 diff：状态元数据（含增删行数）不变不代表内容未变；
				// 单个 commit 的内容固定，后台刷新时跳过
				if (!bg || target.scope.scope !== "commit")
					setRefresh((r) => ({ n: r.n + 1, bg }));
			} catch (e) {
				if (n !== seq.current) return;
				// 后台请求遇到 orb 不可用 / 取消 / 超时：保留已有数据，等下一次
				if (bg && e instanceof ApiError && e.code === "orb_not_ready") return;
				if (bg && isAbort(e)) return;
				if (lifetime.current?.signal.aborted) return;
				setError(e);
			} finally {
				inflight.current--;
			}
		},
		[target, loadCommits],
	);

	// 打开 / 换范围 / 换仓库目录：前台加载（必要时唤醒 orb）
	useEffect(() => {
		void load(false);
	}, [load]);

	// 打开 / 换仓库目录：拉 commit 列表
	useEffect(() => {
		headRef.current = undefined;
		void loadCommits();
	}, [loadCommits]);

	// 后台轮询
	const pollable = orbState === "ready";
	useEffect(() => {
		if (!pollable) return;
		const timer = setInterval(() => {
			if (host.isForeground()) void load(true);
		}, POLL_MS);
		return () => clearInterval(timer);
	}, [pollable, load]);

	useWorkspaceActivity(
		orbId ? threadId : undefined,
		() => {
			activity.current = true;
			void load(true);
		},
		{ terminal: true },
	);

	/** 换仓库目录或关联仓库后的共同复位：分支名、选中文件与状态都属于原来的仓库。 */
	const resetRepo = () => {
		setSelected(null);
		setStatus(null);
		setScope({ scope: "all" });
		// 分支名属于原来的仓库，换仓库后回到服务端推定的基线
		setBase(undefined);
		setBasePrompt(false);
	};

	const setRoot = (r: string | undefined) => {
		try {
			if (r) localStorage.setItem(changesRootKey(threadId), r);
			else localStorage.removeItem(changesRootKey(threadId));
		} catch {
			// 不可写时只保留在内存
		}
		resetRepo();
		setRootState(r);
	};

	const setMount = (m: string | undefined) => {
		try {
			if (m) localStorage.setItem(changesMountKey(threadId), m);
			else localStorage.removeItem(changesMountKey(threadId));
		} catch {
			// 不可写时只保留在内存
		}
		resetRepo();
		setMountSel(m);
	};

	/** 换基线（`undefined` = 恢复默认）：回到「全部改动」范围查看相对它的改动。 */
	const applyBase = (b: string | undefined) => {
		setBasePrompt(false);
		setSelected(null);
		setScope({ scope: "all" });
		setBase(b);
	};

	const stage = async (files: GitFileChange[], on: boolean) => {
		if (!orbId) return;
		setStaging(true);
		try {
			await setStaged(
				{ orbId, threadId, root: status?.root ?? root, mount },
				files,
				on,
			);
			await load(false);
		} catch (e) {
			setError(e);
		} finally {
			setStaging(false);
		}
	};

	// 文件行的上下文菜单：登记在文件列表上，按命中的行现取数据（写在提前返回之前）
	const ctxRef = useContextTarget<HTMLUListElement>({
		items: (req) => {
			const li = req.target.closest("li[data-change-path]");
			if (!li) return null;
			const path = li.getAttribute("data-change-path");
			const f = (status?.repo ? status.files : []).find((x) => x.path === path);
			if (!f) return null;
			const items: MenuItem[] = [];
			const repoRoot = status?.root;
			if (f.status !== "deleted" && repoRoot)
				items.push({
					key: "openFile",
					icon: "folderOpen",
					label: t("contextMenu.openInFiles"),
					onSelect: () =>
						uiStore.getState().openFile(threadId, joinPath(repoRoot, f.path)),
				});
			items.push({
				key: "copyPath",
				icon: "copy",
				label: t("contextMenu.copyPath"),
				onSelect: () => void copyWithToast(f.path),
			});
			if (scope.scope !== "commit") {
				const staged = f.staged === "full";
				items.push({
					key: "stage",
					icon: staged ? "minusCircle" : "checkCircle",
					label: t(staged ? "contextMenu.unstage" : "contextMenu.stage"),
					disabled: staging,
					onSelect: () => void stage([f], !staged),
				});
			}
			return [{ key: "change", items }];
		},
	});

	if (!orbId)
		return <NoChanges title={t("changes.orbDeleted")} reviewBar={reviewBar} />;
	if (isOrbdOutdated(error))
		return <NoChanges title={t("changes.outdated")} reviewBar={reviewBar} />;

	const files = status?.repo ? status.files : [];
	const stageable = scope.scope !== "commit";
	const selectedFile = files.find((f) => f.path === selected) ?? null;
	const groups = groupByDir(files);
	const isSeen = (f: GitFileChange) => draft.fileSeen[f.path] !== undefined;
	/** 拿不到内容版本、只在本次会话有效的已看 */
	const isTempSeen = (f: GitFileChange) =>
		draft.fileSeen[f.path]?.temp === true;
	const seenCount = files.filter(isSeen).length;
	const openComments = (path: string) =>
		draft.comments.filter((c) => c.path === path && c.status === "open").length;
	/** 显示顺序里当前文件之后的第一个未审文件（回绕）；全部已审时为 null。 */
	const nextUnseen = (): GitFileChange | null => {
		const order = groups.flatMap(([, g]) => g);
		const at = order.findIndex((f) => f.path === selected);
		for (let k = 1; k <= order.length; k++) {
			const f = order[(at + k) % order.length];
			if (f && !isSeen(f)) return f;
		}
		return null;
	};

	const toggleSeen = async (f: GitFileChange) => {
		if (!target) return;
		const key = draftKey;
		if (isSeen(f)) {
			setFileSeen(key, f.path, null);
			return;
		}
		// 打开过的文件：缓存的版本与 status 一致才直接用；否则（没打开、版本变了、拿不到版本）现拉 diff
		let fp = prints.current.get(`${key}\0${f.path}`);
		if (fp?.v === undefined || fp.v !== f.contentVersion)
			try {
				fp = syncReviewDiff(
					key,
					f.path,
					await getGitDiff(
						{ ...target, root: status?.root ?? root },
						f,
						false,
						lifetime.current?.signal,
					),
				);
			} catch (e) {
				if (!isAbort(e)) setError(e);
				return;
			}
		const mark = seenMarkOf(fp);
		setFileSeen(key, f.path, mark);
		if (mark.temp) showToast({ text: t("review.seenTemp") });
	};

	const seenButton = (f: GitFileChange) => (
		<IconButton
			box="xs"
			icon={isSeen(f) ? "check" : "eye"}
			label={t("review.seenFile", { path: f.path })}
			title={
				isTempSeen(f) ? t("review.seenTempHint", { path: f.path }) : undefined
			}
			active={isSeen(f)}
			data-seen={isTempSeen(f) ? "temp" : isSeen(f) ? "" : undefined}
			className={
				isTempSeen(f) ? "text-warn" : isSeen(f) ? "text-ok" : "opacity-70"
			}
			onClick={() => void toggleSeen(f)}
		/>
	);
	const additions = files.reduce((n, f) => n + (f.additions ?? 0), 0);
	const deletions = files.reduce((n, f) => n + (f.deletions ?? 0), 0);
	const modified = files.filter((f) => f.status === "modified").length;
	const linkClass =
		"rounded-xs text-2xs text-muted underline-offset-2 hover:text-fg hover:underline";

	const header = (
		<div className="flex shrink-0 flex-col gap-1.5 border-border border-b px-2 py-2">
			<div className="flex items-center gap-1">
				{readyLinked.length > 0 && (
					<Select
						aria-label={t("changes.repo.label")}
						size="sm"
						className="w-32 shrink-0"
						value={mount ?? MAIN_REPO}
						onChange={(v) => setMount(v === MAIN_REPO ? undefined : v)}
						options={[
							{ value: MAIN_REPO, label: t("changes.repo.main") },
							...readyLinked.map((r) => ({
								value: r.mountName,
								label: r.mountName,
								hint: r.projectName,
							})),
						]}
					/>
				)}
				<CommitPicker
					value={scope}
					onChange={(s) => {
						setSelected(null);
						setScope(s);
					}}
					onCompareBranch={() => setBasePrompt(true)}
					onByTurn={
						byTurn ? () => uiStore.getState().openTurnList(threadId) : undefined
					}
					baseName={status?.base?.name ?? base}
					commits={commits.list}
					truncated={commits.truncated}
				/>
				<IconButton
					icon="refresh"
					label={t("changes.refresh")}
					onClick={() => {
						void load(false);
						void loadCommits();
					}}
				/>
			</div>
			{basePrompt && (
				<BaseBranchForm
					initial={base ?? status?.base?.name ?? ""}
					custom={base !== undefined}
					onApply={applyBase}
					onReset={() => applyBase(undefined)}
					onClose={() => setBasePrompt(false)}
				/>
			)}
			{status?.repo && (
				// 第一行只放摘要（分支、计数、复位链接），整行宽度给它，分支名与计数不再被右侧按钮挤成两行
				<div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 px-0.5 text-faint text-xs">
					{status.branch && (
						<Badge icon="branch" title={status.branch}>
							<span className="font-mono">{status.branch}</span>
						</Badge>
					)}
					{status.base?.approximate && scope.scope === "all" && (
						<Badge tone="warn">{t("changes.approximateBase")}</Badge>
					)}
					{scope.scope === "all" && !status.base && (
						<span>{t("changes.noBase")}</span>
					)}
					<span className="inline-flex items-center gap-1.5 tabular-nums">
						<span>{t("changes.summary", { n: files.length })}</span>
						{modified > 0 && (
							// 「~3」在小号等宽字下像「-3」：改用铅笔图标 + 数字，读屏读整句
							<span
								className="inline-flex items-center gap-0.5 text-warn"
								title={t("changes.modified", { n: modified })}
							>
								<Icon name="edit" size={11} aria-hidden />
								<span aria-hidden>{modified}</span>
								<span className="sr-only">
									{t("changes.modified", { n: modified })}
								</span>
							</span>
						)}
						<span className="text-ok">{`+${additions}`}</span>
						<span className="text-err">{`−${deletions}`}</span>
					</span>
					{base !== undefined && (
						<button
							type="button"
							className={linkClass}
							onClick={() => applyBase(undefined)}
						>
							{t("changes.base.reset")}
						</button>
					)}
					{root && !mount && (
						<button
							type="button"
							className={linkClass}
							onClick={() => setRoot(undefined)}
						>
							{t("changes.resetRoot")}
						</button>
					)}
				</div>
			)}
			{status?.repo && (
				// 第二行是全部动作：暂存类在左，推送 / 同步在右（放不下时右簇整体折到下一行）
				<div className="-mx-1 flex flex-wrap items-center gap-1">
					{stageable && files.length > 0 && (
						<>
							<Button
								size="sm"
								variant="ghost"
								pending={staging}
								disabled={files.every((f) => f.staged === "full")}
								onClick={() =>
									void stage(
										files.filter((f) => f.staged !== "full"),
										true,
									)
								}
							>
								{t("changes.stageAll")}
							</Button>
							<Button
								size="sm"
								variant="ghost"
								pending={staging}
								disabled={files.every((f) => f.staged === "none")}
								onClick={() =>
									void stage(
										files.filter((f) => f.staged !== "none"),
										false,
									)
								}
							>
								{t("changes.unstageAll")}
							</Button>
						</>
					)}
					<div className="ml-auto flex items-center gap-1">
						<ShipButton
							threadId={threadId}
							base={status?.base?.name ?? base}
							linked={linked}
						/>
						{/* `oryn sync` 镜像的是主仓库 */}
						{!mount && <SyncMenu threadId={threadId} />}
					</div>
				</div>
			)}
			{/* 审阅进度：已审 n/m、下一个未审；右侧是评论入口与「交给 agent」（跨线程各视图，与当前列表无关） */}
			<div className="-mx-1 flex flex-wrap items-center gap-1 empty:hidden">
				{status?.repo && files.length > 0 && (
					<>
						<span
							data-testid="review-progress"
							className="px-1 text-muted text-xs tabular-nums"
						>
							{t("review.progress", {
								seen: seenCount,
								total: files.length,
							})}
						</span>
						<Button
							size="sm"
							variant="ghost"
							icon="arrowDown"
							disabled={seenCount === files.length}
							onClick={() => setSelected(nextUnseen()?.path ?? null)}
						>
							{t("review.next")}
						</Button>
					</>
				)}
				{reviewBar}
			</div>
			{status?.repo && repoWork && workNote && (
				// 推送状态的细节：工作中时采样已过时，不显示
				<p
					data-work={workNote}
					className={`flex min-w-0 items-center gap-1 px-0.5 text-xs ${workNote === "push" ? "text-warn" : "text-faint"}`}
				>
					<Icon name="upload" size={11} aria-hidden className="shrink-0" />
					<span className="min-w-0">
						{workStateDetails(t, { workState: repoWork })}
					</span>
				</p>
			)}
		</div>
	);

	let list: ReactNode;
	if (!status) {
		list = error ? (
			<div className="p-3">
				<LoadError
					query={{ error, isFetching: false, refetch: () => load(false) }}
				/>
			</div>
		) : (
			<div className="p-3">
				<Skeleton variant="rows" count={4} />
			</div>
		);
	} else if (!status.repo) {
		list = (
			<div className="p-3 text-sm">
				{/* runner 线程（有 cwd）：orbd 只认工作目录本身是仓库根，子目录里的线程没有改动视图 */}
				<EmptyState icon="branch" title={t("changes.notRepo")}>
					{cwd && t("changes.runnerRepoRoot")}
				</EmptyState>
				{(status.candidates?.length ?? 0) > 0 && (
					<div className="flex flex-col gap-1">
						<p className="text-muted text-xs">{t("changes.pickRepo")}</p>
						{status.candidates?.map((c) => (
							<Button
								key={c}
								size="sm"
								variant="secondary"
								icon="folder"
								className="justify-start font-mono"
								onClick={() => setRoot(c)}
							>
								{c}
							</Button>
						))}
					</div>
				)}
				{root && !mount && (
					<Button
						size="sm"
						variant="ghost"
						className="mt-2"
						onClick={() => setRoot(undefined)}
					>
						{t("changes.resetRoot")}
					</Button>
				)}
			</div>
		);
	} else if (files.length === 0) {
		list = <EmptyState icon="checkCircle" title={t("changes.clean")} />;
	} else {
		list = (
			<ul
				ref={ctxRef}
				aria-label={t("changes.files")}
				className="p-1.5 text-sm"
			>
				{groups.map(([dir, group]) => (
					<li key={dir}>
						<div className="flex items-center gap-1.5 px-2 pt-2 pb-1 text-2xs text-faint">
							<FileTypeIcon name={dir || "root"} kind="dir" open size={13} />
							<span className="min-w-0 truncate font-mono">
								{dir || t("changes.rootDir")}
							</span>
						</div>
						<ul>
							{group.map((f) => (
								<li key={f.path} data-change-path={f.path} data-ctx-touch="">
									<div
										className={`flex h-8 pointer-coarse:h-10 items-center gap-2 rounded-md px-2 transition-colors duration-150 ${selected === f.path ? "bg-hover text-fg" : "hover:bg-hover/60"}`}
									>
										{stageable && (
											<Checkbox
												aria-label={t("changes.stageFile", { path: f.path })}
												checked={f.staged === "full"}
												indeterminate={f.staged === "partial"}
												data-staged={f.staged}
												disabled={staging}
												onChange={() => void stage([f], f.staged !== "full")}
											/>
										)}
										{/* 三个直接子 span 依次为状态字母、名称、统计（验收脚本按此读取） */}
										<button
											type="button"
											aria-current={selected === f.path}
											className="flex h-full min-w-0 flex-1 items-center gap-2 rounded-sm text-left"
											onClick={() => setSelected(f.path)}
										>
											<span
												className={`inline-grid h-[18px] w-[18px] shrink-0 place-items-center rounded font-mono font-semibold text-2xs ${STATUS_TONE[f.status]}`}
												title={t(`changes.status.${f.status}`)}
											>
												{STATUS_LETTER[f.status]}
											</span>
											<span
												className="min-w-0 flex-1 truncate font-mono text-xs"
												title={f.path}
											>
												{f.oldPath
													? `${f.oldPath} → ${f.path}`
													: f.path.slice(dir ? dir.length + 1 : 0)}
											</span>
											{f.binary ? (
												<span className="inline-flex h-[18px] shrink-0 items-center rounded bg-inset px-1.5 font-medium text-2xs text-muted">
													{t("changes.binary")}
												</span>
											) : (
												<span className="shrink-0 font-mono text-2xs tabular-nums">
													{f.additions !== undefined && (
														<span className="text-ok">{`+${f.additions}`}</span>
													)}
													{f.deletions !== undefined && (
														<span className="ml-1.5 text-err">{`−${f.deletions}`}</span>
													)}
												</span>
											)}
										</button>
										{openComments(f.path) > 0 && (
											<span
												className="inline-flex shrink-0 items-center gap-0.5 text-2xs text-warn tabular-nums"
												title={t("review.commentCount", {
													n: openComments(f.path),
												})}
											>
												<Icon name="message" size={11} aria-hidden />
												{openComments(f.path)}
											</span>
										)}
										{seenButton(f)}
									</div>
								</li>
							))}
						</ul>
					</li>
				))}
				{status.truncated && (
					<li className="px-2 py-1.5 text-warn text-xs">
						{t("changes.truncated")}
					</li>
				)}
			</ul>
		);
	}

	const diff =
		target && selectedFile ? (
			<FileDiff
				target={{ ...target, root: status?.root ?? root }}
				file={selectedFile}
				refresh={refresh}
				onBack={split ? undefined : () => setSelected(null)}
				review={{
					key: draftKey,
					repo: reviewRepoLabel({ mount, root }),
					onComment,
				}}
				onDiff={(path, fp) => {
					const k = `${draftKey}\0${path}`;
					if (fp.v === undefined) prints.current.delete(k);
					else prints.current.set(k, fp);
				}}
				actions={
					<>
						{seenButton(selectedFile)}
						<IconButton
							box="xs"
							icon="arrowDown"
							label={t("review.next")}
							disabled={seenCount === files.length}
							onClick={() => setSelected(nextUnseen()?.path ?? null)}
						/>
					</>
				}
			/>
		) : (
			<div className="flex h-full items-center justify-center p-6">
				<EmptyState icon="diff" title={t("changes.pick")} />
			</div>
		);

	return (
		<div ref={hostRef} className="flex h-full min-h-0 flex-col">
			{header}
			{status && error ? (
				<div className="shrink-0 px-3 py-1">
					<ErrorText error={error} />
				</div>
			) : null}
			{status && !status.repo && !error ? (
				<NotRepoChanges threadId={threadId}>{list}</NotRepoChanges>
			) : split ? (
				<div className="flex min-h-0 flex-1">
					<div className="w-80 shrink-0 overflow-y-auto border-border border-r">
						{list}
					</div>
					<div className="min-w-0 flex-1">{diff}</div>
				</div>
			) : selectedFile ? (
				<div className="min-h-0 flex-1">{diff}</div>
			) : (
				<div className="min-h-0 flex-1 overflow-y-auto">{list}</div>
			)}
		</div>
	);
}
