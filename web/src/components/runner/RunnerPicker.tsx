/**
 * 新建线程的执行位置：「Runners」分组（M11b）。每个 runner 一行（在线点、名字、主机名），在线的点开后列出它声明的目录；
 * 目录行右侧是「当前目录 / 新 worktree」切换（只有目录本身是 git 仓库时才有）。选中的目录下方可填子路径，
 * 新 worktree 时再给一个名字（缺省取提示词前几个词的 slug）。选择不关闭弹层：子路径与名字就地填写。
 * 上报 `any-dir` 的 runner 另列最近用过的目录与「其他路径…」（任意绝对路径）。桌面壳里（bridge ≥ 18）最前面是
 * 「这台电脑」：本机 Agent 托管的、绑定到本设备的 runner，用系统文件夹选择框选目录；其它客户端上它就是一条普通 runner。
 */
import { useQueryClient } from "@tanstack/react-query";
import {
	type ReactNode,
	useCallback,
	useEffect,
	useMemo,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import {
	qk,
	type Runner,
	useMe,
	useRunnerOnline,
	useRunners,
} from "../../api/queries";
import type { PickedFolder } from "../../lib/host";
import { type LocalAgent, useLocalAgent } from "../../lib/local-agent";
import { normalizeRunnerPath, runnerBaseName } from "../../lib/runner-path";
import { useIndex } from "../../state/stores";
import { Badge, StatusDot } from "../ui/data";
import { Icon } from "../ui/icons";
import { PopoverLabel } from "../ui/PickerPopover";
import { ErrorText, Spinner } from "../ui/primitives";

export type RunnerDir = Schemas["RunnerDir"];
export type RunnerMode = "current" | "worktree";

/** 首页选中的 runner 位置。`sub` 是相对 `dir.path` 的子路径；`name` 为空表示用提示词的 slug。 */
export interface RunnerPick {
	runnerId: string;
	runnerName: string;
	dir: RunnerDir;
	sub: string;
	mode: RunnerMode;
	name: string;
}

/** worktree 名（同 orbd 的校验）：字母或数字开头，其余字母、数字、`.`、`_`、`-`，最长 63。 */
const WORKTREE_NAME_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$/;

/** 提示词前几个词的 slug（只取 ASCII 字母数字；中文等提示词退到 `task`，重名时 orbd 自己加 `-2`…）。 */
export function worktreeSlug(prompt: string): string {
	const words = prompt
		.normalize("NFKD")
		.toLowerCase()
		.replace(/[^a-z0-9]+/g, " ")
		.trim()
		.split(" ")
		.filter(Boolean)
		.slice(0, 4);
	return words.join("-").slice(0, 40).replace(/-+$/, "") || "task";
}

/** 子路径规范化：去掉首尾斜杠；含 `.` / `..` 段或空段时不合法（返回 null）。 */
export function normalizeSub(sub: string): string | null {
	const s = sub
		.trim()
		.replace(/\\/g, "/")
		.replace(/^\/+|\/+$/g, "");
	if (!s) return "";
	const parts = s.split("/");
	return parts.some((p) => p === "" || p === "." || p === "..")
		? null
		: parts.join("/");
}

/** 选中位置的问题：子路径不合法、worktree 名不合法；没问题为 null。 */
export function runnerPickError(
	pick: RunnerPick,
): "subpath" | "worktreeName" | null {
	if (pick.mode === "current" && normalizeSub(pick.sub) === null)
		return "subpath";
	if (
		pick.mode === "worktree" &&
		pick.name &&
		!WORKTREE_NAME_RE.test(pick.name)
	)
		return "worktreeName";
	return null;
}

/**
 * 线程的工作目录：当前目录模式 = 声明的目录 + 子路径；新 worktree 模式 = 仓库目录本身（worktree 建在仓库根旁，
 * 子路径不适用）。子路径不合法时退回目录本身（发送前已由 `runnerPickError` 拦下）。
 */
export function runnerPickDir(pick: RunnerPick): string {
	const sub = pick.mode === "current" ? normalizeSub(pick.sub) : "";
	return sub ? `${pick.dir.path.replace(/\/+$/, "")}/${sub}` : pick.dir.path;
}

export function runnerExecutor(
	pick: RunnerPick,
	prompt: string,
): Schemas["ThreadExecutorRunner"] {
	return {
		kind: "runner",
		runnerId: pick.runnerId,
		dir: runnerPickDir(pick),
		...(pick.mode === "worktree"
			? { worktree: { name: pick.name || worktreeSlug(prompt) } }
			: {}),
	};
}

/** 两段切换（目录行右侧）：选中项是纸面底 + 墨色字，未选为弱色字。 */
function ModeToggle({
	mode,
	selected,
	onMode,
}: {
	mode: RunnerMode;
	selected: boolean;
	onMode: (mode: RunnerMode) => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<span className="inline-flex shrink-0 rounded-sm bg-inset p-0.5">
			{(["current", "worktree"] as const).map((m) => {
				const on = selected && mode === m;
				return (
					<button
						key={m}
						type="button"
						aria-pressed={on}
						onClick={() => onMode(m)}
						className={`inline-flex h-6 items-center rounded-xs px-1.5 text-2xs transition-colors duration-150 ${on ? "bg-panel font-medium text-fg shadow-xs" : "text-muted hover:text-fg"}`}
					>
						{t(m === "current" ? "runner.modeCurrent" : "runner.modeWorktree")}
					</button>
				);
			})}
		</span>
	);
}

const FIELD =
	"h-7 min-w-0 flex-1 rounded-sm border border-border bg-panel px-2 font-mono text-fg text-xs placeholder:font-sans placeholder:text-faint focus-visible:border-accent focus-visible:outline-none focus-visible:ring-3 focus-visible:ring-accent/20";

/** 选中目录下方的就地设置：子路径、worktree 名。 */
function DirConfig({
	pick,
	prompt,
	onPick,
}: {
	pick: RunnerPick;
	prompt: string;
	onPick: (pick: RunnerPick) => void;
}): ReactNode {
	const { t } = useTranslation();
	const error = runnerPickError(pick);
	return (
		<div
			data-testid="runner-dir-config"
			className="mx-1 mb-1 flex flex-col gap-1.5 rounded-md bg-inset px-2.5 py-2"
		>
			{pick.mode === "current" ? (
				<label className="flex items-center gap-2 text-muted text-xs">
					<span className="w-16 shrink-0">{t("runner.subpath")}</span>
					<input
						className={FIELD}
						value={pick.sub}
						placeholder={t("runner.subpathPlaceholder")}
						aria-invalid={error === "subpath"}
						onChange={(e) => onPick({ ...pick, sub: e.target.value })}
					/>
				</label>
			) : (
				<label className="flex items-center gap-2 text-muted text-xs">
					<span className="w-16 shrink-0">{t("runner.worktreeName")}</span>
					<input
						className={FIELD}
						value={pick.name}
						placeholder={worktreeSlug(prompt)}
						maxLength={63}
						aria-invalid={error === "worktreeName"}
						onChange={(e) => onPick({ ...pick, name: e.target.value.trim() })}
					/>
				</label>
			)}
			<p className="break-all text-2xs text-faint">
				{pick.mode === "worktree"
					? t("runner.worktreeHint", { dir: runnerPickDir(pick) })
					: runnerPickDir(pick)}
			</p>
			{error && (
				<p role="alert" className="text-2xs text-err">
					{t(
						error === "subpath"
							? "runner.subpathInvalid"
							: "runner.worktreeNameInvalid",
					)}
				</p>
			)}
		</div>
	);
}

/** 一台 runner 在 index 里最近用过的工作目录（按线程更新时间降序、去重，最多 5 个）。 */
export function useRecentRunnerDirs(orbId: string | undefined): string[] {
	const threads = useIndex((s) => s.threads);
	return useMemo(() => {
		if (!orbId) return [];
		const out: string[] = [];
		const sorted = Object.values(threads)
			.filter((t) => t.orbId === orbId && t.cwd)
			.sort((a, b) => b.updatedAt - a.updatedAt);
		for (const t of sorted) {
			if (t.cwd && !out.includes(t.cwd)) out.push(t.cwd);
			if (out.length === 5) break;
		}
		return out;
	}, [threads, orbId]);
}

/** 不在声明目录里的位置（最近目录、手填路径、选择的文件夹）；`git` 不明时按否。 */
function adHocDir(path: string, git = false): RunnerDir {
	return { path, name: runnerBaseName(path), git };
}

/**
 * 某台 runner 的目录列表：声明的目录在前，再是「最近」（不与声明目录重复）；当前选中的位置若两者都不是
 * （手填路径、选择的文件夹），排在「最近」最前，好让它的就地设置可见。
 */
function DirList({
	runnerId,
	runnerName,
	declared,
	recent,
	pick,
	prompt,
	onPick,
}: {
	runnerId: string;
	runnerName: string;
	declared: RunnerDir[];
	recent: string[];
	pick: RunnerPick | null;
	prompt: string;
	onPick: (pick: RunnerPick) => void;
}): ReactNode {
	const { t } = useTranslation();
	const mine = pick?.runnerId === runnerId ? pick : null;
	const extra = recent
		.filter((p) => !declared.some((d) => d.path === p))
		.map((p) => (mine?.dir.path === p ? mine.dir : adHocDir(p)));
	if (
		mine &&
		!declared.some((d) => d.path === mine.dir.path) &&
		!extra.some((d) => d.path === mine.dir.path)
	)
		extra.unshift(mine.dir);
	const choose = (dir: RunnerDir, mode: RunnerMode) => {
		const same = mine?.dir.path === dir.path;
		onPick({
			runnerId,
			runnerName,
			dir,
			sub: same ? mine.sub : "",
			mode,
			name: same ? mine.name : "",
		});
	};
	const entry = (dir: RunnerDir) => {
		const selected = mine?.dir.path === dir.path;
		return (
			<div key={dir.path}>
				<div
					className={`flex items-center gap-1 rounded-md pr-1 transition-colors duration-150 ${selected ? "bg-hover" : "hover:bg-hover"}`}
				>
					<button
						type="button"
						aria-pressed={selected}
						onClick={() => choose(dir, selected ? mine.mode : "current")}
						className="flex min-w-0 flex-1 items-center gap-2 py-1.5 pl-2 text-left text-sm"
					>
						<Icon
							name={dir.git ? "branch" : "folder"}
							size={14}
							aria-hidden
							className="shrink-0 text-faint"
						/>
						<span title={dir.path} className="min-w-0 flex-1 truncate">
							{dir.name}
						</span>
						{selected && !dir.git && (
							<Icon name="check" size={13} className="shrink-0 text-muted" />
						)}
					</button>
					{dir.git && (
						<ModeToggle
							mode={selected ? mine.mode : "current"}
							selected={selected}
							onMode={(m) => choose(dir, m)}
						/>
					)}
				</div>
				{selected && mine && (
					<DirConfig pick={mine} prompt={prompt} onPick={onPick} />
				)}
			</div>
		);
	};
	return (
		<>
			{declared.map(entry)}
			{extra.length > 0 && (
				<p className="px-2 pt-1.5 pb-0.5 text-2xs text-faint">
					{t("runner.recent")}
				</p>
			)}
			{extra.map(entry)}
		</>
	);
}

/** 「其他路径…」：点开后就地填 runner 上的绝对路径，回车选中；不是绝对路径时提示。 */
function OtherPathRow({
	os,
	onChoose,
}: {
	os: string | undefined;
	onChoose: (path: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const [editing, setEditing] = useState(false);
	const [value, setValue] = useState("");
	const [invalid, setInvalid] = useState(false);
	return (
		<div data-testid="runner-any-path">
			{editing ? (
				<div className="flex flex-col gap-1 px-2 py-1">
					<input
						// biome-ignore lint/a11y/noAutofocus: 点「其他路径…」后就地输入
						autoFocus
						className={FIELD}
						value={value}
						spellCheck={false}
						autoCapitalize="off"
						placeholder={t("runner.otherPathPlaceholder")}
						aria-label={t("runner.otherPath")}
						aria-invalid={invalid}
						onChange={(e) => {
							setValue(e.target.value);
							setInvalid(false);
						}}
						onKeyDown={(e) => {
							if (e.key !== "Enter" || e.nativeEvent.isComposing) return;
							e.preventDefault();
							const path = normalizeRunnerPath(os, value);
							if (path) onChoose(path);
							else setInvalid(true);
						}}
					/>
					{invalid && (
						<p role="alert" className="text-2xs text-err">
							{t("runner.pathInvalid")}
						</p>
					)}
				</div>
			) : (
				<button
					type="button"
					onClick={() => setEditing(true)}
					className="flex w-full items-center gap-2 rounded-md py-1.5 pl-2 text-left text-muted text-sm transition-colors duration-150 hover:bg-hover hover:text-fg"
				>
					<Icon name="edit" size={14} aria-hidden className="shrink-0" />
					<span>{t("runner.otherPath")}</span>
				</button>
			)}
		</div>
	);
}

function RunnerRow({
	runner,
	expanded,
	onToggle,
	pick,
	prompt,
	onPick,
}: {
	runner: Runner;
	expanded: boolean;
	onToggle: () => void;
	pick: RunnerPick | null;
	prompt: string;
	onPick: (pick: RunnerPick) => void;
}): ReactNode {
	const { t } = useTranslation();
	const online = useRunnerOnline(runner);
	const anyDir = runner.features.includes("any-dir");
	const recent = useRecentRunnerDirs(anyDir ? runner.orbId : undefined);
	const open = online && expanded;
	return (
		<div data-testid="runner-row">
			<button
				type="button"
				disabled={!online}
				aria-expanded={online ? expanded : undefined}
				onClick={onToggle}
				className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-fg text-sm transition-colors duration-150 hover:bg-hover disabled:cursor-default disabled:hover:bg-transparent"
			>
				<span
					aria-hidden
					className="inline-flex w-[18px] shrink-0 justify-center"
				>
					<StatusDot tone={online ? "ok" : "neutral"} />
				</span>
				<span className="flex min-w-0 flex-1 items-baseline gap-2">
					<span
						className={`min-w-0 shrink truncate ${online ? "" : "text-muted"}`}
					>
						{runner.name}
					</span>
					{runner.hostname && (
						<span className="min-w-0 shrink-[2] truncate text-faint text-xs">
							{runner.hostname}
						</span>
					)}
				</span>
				{online ? (
					<Icon
						name={expanded ? "chevronDown" : "chevronRight"}
						size={13}
						className="shrink-0 text-faint"
					/>
				) : (
					<Badge>
						{runner.lastSeenAt
							? t("runner.offline")
							: t("runner.neverConnected")}
					</Badge>
				)}
			</button>
			{open && (
				<div className="pl-[22px]">
					{runner.dirs.length === 0 && !anyDir && (
						<p className="px-2 py-1.5 text-faint text-xs">
							{t("runner.noDirs")}
						</p>
					)}
					<DirList
						runnerId={runner.id}
						runnerName={runner.name}
						declared={runner.dirs}
						recent={recent}
						pick={pick}
						prompt={prompt}
						onPick={onPick}
					/>
					{anyDir && (
						<OtherPathRow
							os={runner.os}
							onChoose={(path) =>
								onPick({
									runnerId: runner.id,
									runnerName: runner.name,
									dir: adHocDir(path),
									sub: "",
									mode: "current",
									name: "",
								})
							}
						/>
					)}
				</div>
			)}
		</div>
	);
}

/**
 * 「这台电脑」（桌面壳的本机 Agent）：状态行、本机 runner 的最近目录与「选择文件夹…」。选文件夹时本机 Agent 没开就先打开；
 * 本机 runner 还没出现在列表里（首次登记、刚启动）时记下所选目录，每 2 秒重取一次列表，出现后再选中。
 */
function LocalAgentRow({
	agent,
	runner,
	pick,
	prompt,
	onPick,
}: {
	agent: LocalAgent;
	runner: Runner | undefined;
	pick: RunnerPick | null;
	prompt: string;
	onPick: (pick: RunnerPick) => void;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const online = useRunnerOnline(runner);
	const recent = useRecentRunnerDirs(runner?.orbId);
	const [pending, setPending] = useState<PickedFolder | null>(null);
	const [error, setError] = useState<unknown>(null);
	const name = t("runner.thisComputer");
	const state = agent.info?.state;

	const select = useCallback(
		(runnerId: string, folder: PickedFolder) =>
			onPick({
				runnerId,
				runnerName: name,
				dir: adHocDir(folder.path, folder.git),
				sub: "",
				mode: "current",
				name: "",
			}),
		[onPick, name],
	);

	useEffect(() => {
		if (!pending) return;
		if (runner) {
			setPending(null);
			select(runner.id, pending);
			return;
		}
		const timer = setInterval(
			() => void qc.invalidateQueries({ queryKey: qk.runners }),
			2000,
		);
		return () => clearInterval(timer);
	}, [pending, runner, qc, select]);

	const chooseFolder = async () => {
		setError(null);
		try {
			const folder = await agent.pickFolder();
			if (!folder) return;
			if (!agent.info?.enabled) await agent.setEnabled(true);
			if (runner) select(runner.id, folder);
			else setPending(folder);
		} catch (e) {
			setError(e);
		}
	};

	return (
		<div data-testid="runner-local">
			<div className="flex items-center gap-2 px-2 py-1.5 text-fg text-sm">
				<span
					aria-hidden
					className="inline-flex w-[18px] shrink-0 justify-center"
				>
					{state === "starting" || pending ? (
						<Spinner size={12} />
					) : (
						<StatusDot
							tone={state === "failed" ? "err" : online ? "ok" : "neutral"}
						/>
					)}
				</span>
				<span className="min-w-0 flex-1 truncate">{name}</span>
				<Icon name="laptop" size={13} className="shrink-0 text-faint" />
			</div>
			<div className="pl-[22px]">
				{state === "starting" && (
					<p className="px-2 pb-1 text-faint text-xs">
						{t("runner.localStarting")}
					</p>
				)}
				{state === "failed" && (
					<div role="alert" className="px-2 pb-1 text-err text-xs">
						<p>{t("runner.localFailed")}</p>
						{agent.info?.message && (
							<p className="break-all font-mono text-2xs">
								{agent.info.message}
							</p>
						)}
					</div>
				)}
				{runner && (
					<DirList
						runnerId={runner.id}
						runnerName={name}
						declared={[]}
						recent={recent}
						pick={pick}
						prompt={prompt}
						onPick={onPick}
					/>
				)}
				<button
					type="button"
					data-testid="runner-choose-folder"
					onClick={() => void chooseFolder()}
					className="flex w-full items-center gap-2 rounded-md py-1.5 pl-2 text-left text-muted text-sm transition-colors duration-150 hover:bg-hover hover:text-fg"
				>
					<Icon name="folder" size={14} aria-hidden className="shrink-0" />
					<span>{t("runner.chooseFolder")}</span>
				</button>
				{error ? <ErrorText error={error} /> : null}
			</div>
		</div>
	);
}

/** 执行位置弹层里的「Runners」分组；没有 runner、也没有「这台电脑」时不出现。 */
export function RunnerOptions({
	pick,
	prompt,
	onPick,
}: {
	pick: RunnerPick | null;
	prompt: string;
	onPick: (pick: RunnerPick) => void;
}): ReactNode {
	const { t } = useTranslation();
	const all = useRunners().data?.runners ?? [];
	const agent = useLocalAgent();
	const deviceId = useMe().data?.auth.deviceId;
	// 展开的 runner：默认是已选中的那台；再点一次收起
	const [expanded, setExpanded] = useState<string | null>(
		pick?.runnerId ?? null,
	);
	const showLocal = agent?.info != null && agent.info.state !== "unsupported";
	const localRunner = deviceId
		? all.find((r) => r.deviceId === deviceId)
		: undefined;
	const runners = showLocal ? all.filter((r) => r !== localRunner) : all;
	if (runners.length === 0 && !showLocal) return null;
	return (
		<>
			<PopoverLabel>{t("runner.group")}</PopoverLabel>
			{showLocal && agent && (
				<LocalAgentRow
					agent={agent}
					runner={localRunner}
					pick={pick}
					prompt={prompt}
					onPick={onPick}
				/>
			)}
			{runners.map((r) => (
				<RunnerRow
					key={r.id}
					runner={r}
					expanded={expanded === r.id}
					onToggle={() => setExpanded(expanded === r.id ? null : r.id)}
					pick={pick}
					prompt={prompt}
					onPick={onPick}
				/>
			))}
		</>
	);
}
