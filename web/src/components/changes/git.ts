/** Changes 面板用到的 orb git 接口（`/api/v1/orbs/{id}/git/*`）。 */
import { api, type Schemas, unwrap } from "../../api/client";

export type GitStatus = Schemas["GitStatus"];
/** status 文件项与 diff 透传 contentVersion?: string；缺失时无法据此判断内容是否相同。 */
export type GitFileChange = Schemas["GitFileChange"];
export type GitFileDiff = Schemas["GitFileDiff"];
export type GitSnapshotDiff = Schemas["GitSnapshotDiff"];
export type GitSnapshotReason = Schemas["GitSnapshotReason"];
export type GitCommit = Schemas["GitCommit"];
export type GitTurnShip = Schemas["GitTurnShip"];
export type GitTurnShipRepo = Schemas["GitTurnShipRepo"];
export type GitTurnShipped = Schemas["GitTurnShipped"];
export type GitScope = Schemas["GitScope"];

/** 状态字母（改动列表与文件树共用）。 */
export const STATUS_LETTER: Record<GitFileChange["status"], string> = {
	added: "A",
	modified: "M",
	deleted: "D",
	renamed: "R",
	copied: "C",
	typechange: "T",
	untracked: "U",
	conflicted: "!",
};

/** 状态字母方块的底色与字色（语义色 12–15% 底）。 */
export const STATUS_TONE: Record<GitFileChange["status"], string> = {
	added: "bg-ok/12 text-ok-ink",
	modified: "bg-warn/15 text-warn",
	deleted: "bg-err/10 text-err",
	conflicted: "bg-err/10 text-err",
	renamed: "bg-frost/12 text-frost",
	copied: "bg-frost/12 text-frost",
	typechange: "bg-inset text-muted",
	untracked: "bg-inset text-muted",
};

/** 当前查看的范围；`commit` 时带 sha。 */
export type ChangeScope =
	| { scope: "all" | "uncommitted" }
	| { scope: "commit"; sha: string };

/**
 * 一个仓库：在哪台 orb、以哪个线程的身份（runner 线程的范围是它的工作目录）、哪个目录、对比哪个基线。
 * 关联仓库（M53）用 `mount`：请求带 `mount=<挂载名>` 而不带 `root`（两者同时出现服务端回 400），
 * 基线由控制面按挂载注入关联项目的 `baseBranch`。
 */
export interface GitRepo {
	orbId: string;
	/** 当前线程：请求都带 `thread`（runner 的 orb 必须带，控制面据此转发线程的工作目录） */
	threadId: string;
	/** 仓库所在目录；缺省 = 线程工作目录（普通 orb 为 orb 当前工作目录）。有 `mount` 时不发送 */
	root?: string;
	/** 关联仓库的挂载名（`$HOME/workspace/linked/<mount>`）；缺省 = 主仓库 */
	mount?: string;
	/** 基线分支名；缺省由服务端按项目 `baseBranch` / `origin/HEAD` / `main` / `master` 推定 */
	base?: string;
}

export interface GitTarget extends GitRepo {
	scope: ChangeScope;
}

/** 仓库定位参数：关联仓库只带 `mount`，否则带 `root`。 */
function repoQuery({ root, mount }: Pick<GitRepo, "root" | "mount">) {
	return mount ? { mount } : { root };
}

function scopeQuery({ threadId, root, mount, base, scope }: GitTarget) {
	return {
		thread: threadId,
		...repoQuery({ root, mount }),
		base,
		scope: scope.scope,
		commit: scope.scope === "commit" ? scope.sha : undefined,
	};
}

/** 与 `GitBaseQuery` 的 pattern 一致：先在前端拦下服务端必然拒绝的分支名。 */
const BRANCH_RE = /^[A-Za-z0-9][A-Za-z0-9._/-]{0,200}$/;

export function isValidBranch(name: string): boolean {
	return BRANCH_RE.test(name);
}

/** 线程在改动面板里选定的仓库目录（`repo=false` 时从候选里挑的）存在 localStorage 的键。 */
export function changesRootKey(threadId: string): string {
	return `oryn.changes.root.${threadId}`;
}

/** 读取线程选定的仓库目录；未选或 localStorage 不可用时为 `undefined`。 */
export function readChangesRoot(threadId: string): string | undefined {
	try {
		return localStorage.getItem(changesRootKey(threadId)) ?? undefined;
	} catch {
		return undefined;
	}
}

/** 线程在改动面板里选定的关联仓库（挂载名，M53）存在 localStorage 的键；未选 = 主仓库。 */
export function changesMountKey(threadId: string): string {
	return `oryn.changes.mount.${threadId}`;
}

/** 读取线程选定的关联仓库挂载名；未选或 localStorage 不可用时为 `undefined`。 */
export function readChangesMount(threadId: string): string | undefined {
	try {
		return localStorage.getItem(changesMountKey(threadId)) ?? undefined;
	} catch {
		return undefined;
	}
}

/** 单文件 diff 改动前后各保留的行数：缺省、每次展开增加、服务端允许的上限。 */
export const DIFF_CONTEXT = 3;
export const DIFF_CONTEXT_STEP = 20;
export const DIFF_CONTEXT_MAX = 200;

/** 单次 git 请求的上限；超时以 `TimeoutError` 结束（服务端 45s 后回 504）。 */
export const GIT_REQUEST_TIMEOUT_MS = 30_000;

/**
 * 调用方的取消信号叠加超时：谁先结束就以谁的原因结束（`AbortError` / `TimeoutError`）。
 * 不用 `AbortSignal.any`：Safari 17.4 才有，缺了它改动面板与文件面板都打不开。
 */
function withTimeout(signal: AbortSignal | undefined, ms: number): AbortSignal {
	const timeout = AbortSignal.timeout(ms);
	if (!signal) return timeout;
	const ctl = new AbortController();
	for (const source of [signal, timeout]) {
		if (source.aborted) {
			ctl.abort(source.reason);
			break;
		}
		source.addEventListener("abort", () => ctl.abort(source.reason), {
			once: true,
			signal: ctl.signal,
		});
	}
	return ctl.signal;
}

/** 调用方的取消信号（面板卸载）叠加请求超时。 */
export function requestSignal(signal?: AbortSignal): AbortSignal {
	return withTimeout(signal, GIT_REQUEST_TIMEOUT_MS);
}

/** 请求被取消或超时（而不是服务端报错）。 */
export function isAbort(e: unknown): boolean {
	return (
		e instanceof DOMException &&
		(e.name === "AbortError" || e.name === "TimeoutError")
	);
}

/**
 * `bg=true`：后台轮询，orb 不可用时 409 `orb_not_ready`，不唤醒、不计用户交互。
 * `light=true`：轻量状态（后台改动提示用）：不做重命名检测、不读未跟踪文件（无行数），工作区不返回 contentVersion。
 */
export function getGitStatus(
	target: GitTarget,
	bg: boolean,
	signal?: AbortSignal,
	light = false,
): Promise<GitStatus> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/git/status", {
			params: {
				path: { id: target.orbId },
				query: {
					...scopeQuery(target),
					light: light || undefined,
					bg: bg || undefined,
				},
			},
			signal: requestSignal(signal),
		}),
	);
}

export function getGitDiff(
	target: GitTarget,
	file: Pick<GitFileChange, "path" | "oldPath">,
	bg = false,
	signal?: AbortSignal,
	context?: number,
): Promise<GitFileDiff> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/git/diff", {
			params: {
				path: { id: target.orbId },
				query: {
					...scopeQuery(target),
					path: file.path,
					oldPath: file.oldPath,
					bg: bg || undefined,
					context,
				},
			},
			signal: requestSignal(signal),
		}),
	);
}

/**
 * 只读本轮首尾快照，不传当前视图的基线或范围。未指定文件时列出净改动。
 * `from` 是更早的一轮：从它开始的那份算到 `turn` 结束的那份。
 */
export function getSnapshotDiff(
	turn: string,
	target: GitRepo,
	file?: Pick<GitFileChange, "path" | "oldPath">,
	signal?: AbortSignal,
	context?: number,
	from?: string,
): Promise<GitSnapshotDiff> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/git/snapshot-diff", {
			params: {
				path: { id: target.orbId },
				query: {
					thread: target.threadId,
					...repoQuery(target),
					turn,
					from,
					path: file?.path,
					oldPath: file?.oldPath,
					context,
				},
			},
			signal: requestSignal(signal),
		}),
	);
}

/** `bg=true` 仅用于后台触发的刷新（HEAD 变化）；打开与手动刷新走前台。 */
export function listGitCommits(
	{ orbId, threadId, root, mount, base }: GitRepo,
	bg = false,
	signal?: AbortSignal,
): Promise<Schemas["GitCommitList"]> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/git/commits", {
			params: {
				path: { id: orbId },
				query: {
					thread: threadId,
					...repoQuery({ root, mount }),
					base,
					bg: bg || undefined,
				},
			},
			signal: requestSignal(signal),
		}),
	);
}

/** 文件级暂存 / 取消暂存；重命名把新旧路径一起提交，否则只暂存了一半。 */
export async function setStaged(
	{ orbId, threadId, root, mount }: Omit<GitRepo, "base">,
	files: GitFileChange[],
	staged: boolean,
): Promise<void> {
	const paths = files.flatMap((f) =>
		f.oldPath ? [f.oldPath, f.path] : [f.path],
	);
	if (paths.length === 0) return;
	const body = { ...repoQuery({ root, mount }), paths };
	const params = { path: { id: orbId }, query: { thread: threadId } };
	await unwrap(
		staged
			? api.POST("/api/v1/orbs/{id}/git/stage", { params, body })
			: api.POST("/api/v1/orbs/{id}/git/unstage", { params, body }),
	);
}

export type GitTurnList = Schemas["GitTurnList"];
export type GitTurn = Schemas["GitTurn"];
export type TurnUndoItem = Schemas["TurnUndoItem"];
export type TurnUndoPreview = Schemas["TurnUndoPreview"];
export type TurnUndoRepo = Schemas["TurnUndoRepo"];
export type TurnUndoReason = Schemas["TurnUndoReason"];
export type TurnUndoRecord = Schemas["TurnUndoRecord"];

/** 撤回相关请求的上限：要逐个核对文件，大仓库比普通请求久（服务端 5 分钟）。 */
const UNDO_REQUEST_TIMEOUT_MS = 300_000;

export type UndoTarget = Pick<GitRepo, "orbId" | "threadId">;

function undoParams({ orbId, threadId }: UndoTarget) {
	return { path: { id: orbId }, query: { thread: threadId } };
}

function undoSignal(signal?: AbortSignal): AbortSignal {
	return withTimeout(signal, UNDO_REQUEST_TIMEOUT_MS);
}

/** 有快照的各轮与还没恢复的撤回；`undos` 为真时只要后者，`lines` 是另数行数的那几轮。不唤醒 orb。 */
export function listTurns(
	{ orbId, threadId }: UndoTarget,
	undos: boolean,
	signal?: AbortSignal,
	lines?: string[],
): Promise<GitTurnList> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/git/turns", {
			params: {
				path: { id: orbId },
				query: {
					thread: threadId,
					undos: undos || undefined,
					lines,
				},
			},
			signal: requestSignal(signal),
		}),
	);
}

/** 主仓库的基线走 `base`，关联仓库的走 `bases`（`挂载名:分支`）。 */
export interface ShipBase {
	mount?: string;
	base: string;
}

function baseQuery(list: readonly ShipBase[]) {
	return {
		base: list.find((x) => !x.mount)?.base,
		bases: list.filter((x) => x.mount).map((x) => `${x.mount}:${x.base}`),
	};
}

/** 交付这一轮会带上什么；会唤醒 orb。 */
export function getTurnShip(
	{ orbId, threadId }: UndoTarget,
	turn: string,
	bases: readonly ShipBase[],
	signal?: AbortSignal,
): Promise<GitTurnShip> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/git/turn-ship", {
			params: {
				path: { id: orbId },
				query: { thread: threadId, turn, ...baseQuery(bases) },
			},
			signal: undoSignal(signal),
		}),
	);
}

/** 这一轮里实际提交了哪些文件；不唤醒 orb。 */
export function getTurnShipped(
	{ orbId, threadId }: UndoTarget,
	turn: string,
	bases: readonly ShipBase[],
	signal?: AbortSignal,
): Promise<GitTurnShipped> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/git/turn-shipped", {
			params: {
				path: { id: orbId },
				query: { thread: threadId, turn, ...baseQuery(bases) },
			},
			signal: requestSignal(signal),
		}),
	);
}

/** 看撤回这几轮会做什么；不改工作区，会唤醒 orb。 */
export function previewTurnUndo(
	target: UndoTarget,
	turns: string[],
	signal?: AbortSignal,
): Promise<TurnUndoPreview> {
	return unwrap(
		api.POST("/api/v1/orbs/{id}/git/turn-undo/preview", {
			params: undoParams(target),
			body: { turns },
			signal: undoSignal(signal),
		}),
	);
}

/** 预览里一个文件在两棵树之间的差异。 */
export function getTurnUndoDiff(
	{ orbId, threadId, mount }: GitRepo,
	trees: { from: string; to: string },
	file: Pick<GitFileChange, "path" | "oldPath">,
	signal?: AbortSignal,
	context?: number,
): Promise<GitFileDiff> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/git/turn-undo/diff", {
			params: {
				path: { id: orbId },
				query: {
					thread: threadId,
					mount,
					...trees,
					path: file.path,
					oldPath: file.oldPath,
					context,
				},
			},
			signal: requestSignal(signal),
		}),
	);
}

export function undoTurns(
	target: UndoTarget,
	body: Schemas["TurnUndoRequest"],
): Promise<TurnUndoRecord> {
	return unwrap(
		api.POST("/api/v1/orbs/{id}/git/turn-undo", {
			params: undoParams(target),
			body,
			signal: undoSignal(),
		}),
	);
}

export function restoreTurnUndo(
	target: UndoTarget,
	id: string,
): Promise<Schemas["TurnUndoRestoreResult"]> {
	return unwrap(
		api.POST("/api/v1/orbs/{id}/git/turn-undo/restore", {
			params: undoParams(target),
			body: { id },
			signal: undoSignal(),
		}),
	);
}
