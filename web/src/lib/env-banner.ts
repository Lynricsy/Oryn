/**
 * 线程页环境提示条（计划 I.7；M39 加工作区回收与恢复）：选哪条提示、按「线程 + 运行记录」关闭、给 agent 的修复提示词。
 * 纯函数，组件只负责渲染与发送。
 */
import type { Orb, Project, Schemas, Thread } from "../api/client";
import { inert } from "./ask-secret";
import { swapActive, swapFailed } from "./orb-swap";
import type { ThreadWorkspace } from "./workspace-archive";

export type SetupRun = Schemas["OrbSetupRun"];

/** setup 耗时达到该值即提示「让 agent 优化」。 */
export const SLOW_SETUP_MS = 120_000;
/** 修复提示词里附带的日志行数。 */
export const LOG_TAIL_LINES = 80;
/** 日志尾部字符上限：极长的单行不会把提示词撑爆。 */
const LOG_TAIL_MAX_CHARS = 16_000;

export type EnvBanner =
	| {
			kind: "orb_missing";
			key: string;
			missing: Schemas["OrbMissing"];
			/** 上一次「在新环境继续」没成功 */
			failed?: Schemas["OrbSwap"];
	  }
	| { kind: "orb_renewing"; key: string; swap: Schemas["OrbSwap"] }
	| { kind: "orb_found"; key: string; orb: Orb }
	| ({ kind: "orb_failed" | "agent_failed"; key: string } & FailureReason)
	| { kind: "restore_failed"; key: string; workspace: ThreadWorkspace }
	| { kind: "workspace_saved"; key: string; workspace: ThreadWorkspace }
	| { kind: "run_failed"; key: string; run: SetupRun }
	| { kind: "orb_rescued"; key: string; rescue: Schemas["JobRescue"] }
	| { kind: "reclaim_soon"; key: string; reclaimAt: number }
	| { kind: "slow_setup"; key: string; run: SetupRun }
	| { kind: "missing_config"; key: string; run: SetupRun };

/** 失败原因：原文，以及后端认得出时的归类与抽出的参数（镜像名、目录、退出码）。 */
export interface FailureReason {
	reason: string;
	cause?: Schemas["ThreadError"]["cause"];
	detail?: string;
}

/** orb 或 agent 没能启动：不会自己恢复，要点提示条里的「重试」。 */
export function startFailed(
	thread: Pick<Thread, "error"> | null | undefined,
): boolean {
	const kind = thread?.error?.kind;
	return kind === "orb_failed" || kind === "agent_failed";
}

const MISSING_REASONS = [
	"runtime_unreachable",
	"status_timeout",
	"store_mismatch",
	"store_unverified",
	"not_recorded",
	"files_remain",
	"removing",
	"rescuing",
	"rescue_no_space",
	"state_unreadable",
	"interrupted",
	"provider_outdated",
	"provider_offline",
	"missing",
	"missing_files_unknown",
	"dead_empty",
	"dead_unreadable",
	"disk_only",
	"replaced",
] as const;

/** `Orb.missing.reason` 的文案键；以后新增、这里还不认识的返回 null，由界面显示原文。 */
export function missingReasonKey(reason: string) {
	const known = MISSING_REASONS.find((r) => r === reason);
	return known ? (`envBanner.missing.${known}` as const) : null;
}

/** 只有失败原文（`Orb.failureReason`）的地方：环境丢失的给出文案键，其余返回 null。 */
export function lostReasonKey(failureReason: string) {
	const [code, reason] = failureReason.split(": ", 2);
	return code === "orb_lost" && reason ? missingReasonKey(reason) : null;
}

/** 线程级失败（orb 或 agent 没能启动）：带原因与重试，不可关闭。 */
export type FailureBanner = Extract<
	EnvBanner,
	{ kind: "orb_failed" | "agent_failed" }
>;

/** 带一次 setup / resume 运行、可以「新开线程」让 agent 处理的提示。 */
export type RunBanner = Extract<
	EnvBanner,
	{ kind: "run_failed" | "slow_setup" | "missing_config" }
>;

export function isFailureBanner(b: EnvBanner): b is FailureBanner {
	return b.kind === "orb_failed" || b.kind === "agent_failed";
}

/** 不可关闭：线程级失败与环境不见了要用户处理，工作区已保存是线程当前的状态（发消息即恢复），不是一次性的提醒。 */
export function isPersistentBanner(b: EnvBanner): boolean {
	return (
		isFailureBanner(b) ||
		b.kind === "orb_missing" ||
		b.kind === "orb_renewing" ||
		b.kind === "restore_failed" ||
		b.kind === "workspace_saved"
	);
}

export interface EnvBannerInput {
	thread: Pick<Thread, "error" | "state" | "workspace"> | undefined;
	orb:
		| Pick<
				Orb,
				| "state"
				| "failureReason"
				| "missing"
				| "swap"
				| "rescue"
				| "lastSetup"
				| "lastResume"
				| "reclaimAt"
				| "reclaimBlocked"
				| "reclaimNoticeAt"
		  >
		| undefined;
	project: Pick<Project, "repoUrl" | "hosted"> | undefined;
	/** 线程换走时找不到、一直保留着的旧环境（`Orb.kept`） */
	kept?: Orb[];
	/** 判断到期提示用的当前时刻；缺省取 `Date.now()` */
	now?: number;
}

/**
 * 按优先级列出当前适用的提示条（第一条之外的在前者被关闭后才显示）：
 * 工作区恢复失败 → 工作区已保存（含恢复中）→ 环境不见了（暂时查不到或已丢失）→ orb 失败 → agent 没能启动 → setup 失败 → resume 失败 → 换走之前的环境找到了 →
 * 从损坏的容器里恢复过 → 即将释放 → setup 过慢 → 缺少环境配置。
 * - 线程带 `workspace`（orb 已因闲置被保存并释放，M39）时只给出工作区的那一条：orb 已删除，其余提示无从谈起；
 *   恢复失败时线程同时进入 error（`agent_failed`，原因以 `restore_failed:` 开头），以工作区的提示为准，重试走恢复接口。
 * - orb / agent 失败时只给出它本身（线程已进入 error，其余提示没有意义）。
 * - 即将释放：`Orb.reclaimNoticeAt` 已到（服务端在 `reclaim_notice = 0` 时省略它，于是不出）。排在失败之后、
 *   优化建议之前：它有期限，释放后运行中的程序与缓存不再保留。
 */
export function envBannerCandidates(input: EnvBannerInput): EnvBanner[] {
	const { thread, orb, project } = input;
	const workspace = thread?.workspace;
	if (workspace?.state === "restore_failed")
		return [{ kind: "restore_failed", key: "restore_failed", workspace }];
	// `saved`、`restoring` 与以后可能追加的状态都按「已保存」显示，组件按状态换文案
	if (workspace)
		return [{ kind: "workspace_saved", key: "workspace_saved", workspace }];
	const renew = orb?.swap?.kind === "renew" ? orb.swap : undefined;
	if (renew && swapActive(renew))
		return [{ kind: "orb_renewing", key: "orb_renewing", swap: renew }];
	if (orb?.missing)
		return [
			{
				kind: "orb_missing",
				key: "orb_missing",
				missing: orb.missing,
				failed: swapFailed(renew) ? renew : undefined,
			},
		];
	const error = thread?.error;
	if (error?.kind === "orb_failed" || orb?.state === "failed") {
		// 线程的 agent_failed 原因说的是 agent，不是 orb：orb 已失败时只取 orb 的原因
		const own = error?.kind === "orb_failed" && error.reason ? error : null;
		return [
			{
				kind: "orb_failed",
				key: "orb_failed",
				reason: own?.reason ?? orb?.failureReason ?? "",
				cause: own?.cause,
				detail: own?.detail,
			},
		];
	}
	if (error?.kind === "agent_failed")
		return [
			{
				kind: "agent_failed",
				key: "agent_failed",
				reason: error.reason,
				cause: error.cause,
				detail: error.detail,
			},
		];
	// `agent_crashed`（回合被 agent 崩溃打断，issue #9）不是环境问题：agent 已重启或下一条消息会拉起它，提示与「继续」
	// 在转录里的崩溃提示上，这里不弹「重试 / 唤醒」的失败条，照常给出环境提示
	if (!orb || orb.state === "deleted" || orb.state === "deleting") return [];
	const now = input.now ?? Date.now();
	const out: EnvBanner[] = [];
	const setup = orb.lastSetup;
	const resume = orb.lastResume;
	if (setup && !setup.ok)
		out.push({ kind: "run_failed", key: `failed:${setup.id}`, run: setup });
	if (resume && !resume.ok)
		out.push({ kind: "run_failed", key: `failed:${resume.id}`, run: resume });
	const found = input.kept?.find((k) => !k.missing && k.state !== "failed");
	if (found)
		out.push({ kind: "orb_found", key: `found:${found.id}`, orb: found });
	if (orb.rescue)
		out.push({
			kind: "orb_rescued",
			key: `rescued:${orb.rescue.container}`,
			rescue: orb.rescue,
		});
	if (
		orb.reclaimAt !== undefined &&
		!orb.reclaimBlocked && // 没能释放：信息面板写着原因，不再预告时刻
		orb.reclaimNoticeAt !== undefined &&
		orb.reclaimNoticeAt <= now
	)
		out.push({
			kind: "reclaim_soon",
			key: `reclaim:${orb.reclaimAt}`,
			reclaimAt: orb.reclaimAt,
		});
	if (setup?.ok && setup.setupRan && setup.durationMs >= SLOW_SETUP_MS)
		out.push({ kind: "slow_setup", key: `slow:${setup.id}`, run: setup });
	if (
		(project?.repoUrl || project?.hosted) &&
		setup?.ok &&
		!setup.hasRepoScript &&
		!setup.hasProjectScript
	)
		out.push({
			kind: "missing_config",
			key: `missing:${setup.id}`,
			run: setup,
		});
	return out;
}

/**
 * 当前应显示的提示条：第一条未被关闭的候选。失败与「工作区已保存」不可关闭（`isPersistentBanner`）。
 * 关闭记录里可以是某条的 `key`（只关这一次运行的提示），也可以是 `kind`（整类不再提示，
 * 例如专为生成环境配置新建的线程里不再提示「还没有环境配置」）。
 */
export function selectEnvBanner(
	input: EnvBannerInput,
	dismissed: ReadonlySet<string>,
): EnvBanner | null {
	for (const b of envBannerCandidates(input)) {
		if (
			isPersistentBanner(b) ||
			!(dismissed.has(b.key) || dismissed.has(b.kind))
		)
			return b;
	}
	return null;
}

// ---------------------------------------------------------------- 关闭记录

const STORAGE_PREFIX = "oryn:env-banner-dismissed:";
/** 每个线程最多记住的关闭项，旧的先淘汰。 */
const MAX_DISMISSED = 20;

function storage(): Storage | null {
	try {
		return typeof localStorage === "undefined" ? null : localStorage;
	} catch {
		return null;
	}
}

export function loadDismissed(threadId: string): Set<string> {
	const raw = storage()?.getItem(STORAGE_PREFIX + threadId);
	if (!raw) return new Set();
	try {
		const list: unknown = JSON.parse(raw);
		return new Set(
			Array.isArray(list)
				? list.filter((k): k is string => typeof k === "string")
				: [],
		);
	} catch {
		return new Set();
	}
}

/**
 * 关闭记录变化的订阅者：提示条与日志对话框里的操作都会关闭提示，提示条据此刷新。
 * 带上新集合而不是让订阅者重读存储：存储不可用时也能按内存状态关闭。
 */
const dismissListeners = new Set<
	(threadId: string, dismissed: Set<string>) => void
>();

export function onDismissedChange(
	fn: (threadId: string, dismissed: Set<string>) => void,
): () => void {
	dismissListeners.add(fn);
	return () => dismissListeners.delete(fn);
}

export function dismissBanner(threadId: string, key: string): void {
	const next = [...loadDismissed(threadId)].filter((k) => k !== key);
	next.push(key);
	const kept = next.slice(-MAX_DISMISSED);
	try {
		storage()?.setItem(STORAGE_PREFIX + threadId, JSON.stringify(kept));
	} catch {
		// 存储不可用（隐私模式 / 配额满）：本次会话内仍按内存状态关闭
	}
	for (const fn of dismissListeners) fn(threadId, new Set(kept));
}

// ---------------------------------------------------------------- 提示词

/** 日志最后 n 行（忽略结尾换行），并限制总长度只保留末尾。 */
export function tailLines(text: string, n = LOG_TAIL_LINES): string {
	const lines = text.replace(/\s+$/u, "").split("\n");
	const tail = lines.slice(-n).join("\n");
	return tail.length > LOG_TAIL_MAX_CHARS
		? tail.slice(tail.length - LOG_TAIL_MAX_CHARS)
		: tail;
}

function minutes(ms: number): string {
	const m = ms / 60_000;
	return m >= 10 ? String(Math.round(m)) : m.toFixed(1);
}

function logBlock(log: string): string {
	const tail = inert(tailLines(log));
	if (!tail) return "（日志为空）";
	// 日志里可能本身含 ``` ，用更长的围栏
	return `\`\`\`\`text\n${tail}\n\`\`\`\``;
}

/**
 * 「新开线程修复 / 优化 / 生成」新线程的首条提示词（中文；点名 `oryn-setup` 技能）。
 * 新线程跑在同一项目新建的 orb 上，失败 / 过慢的记录来自另一台 orb，提示词据此措辞。
 */
export function buildEnvPrompt(
	banner: RunBanner,
	log: string,
	baseBranch?: string,
): string {
	const run = banner.run;
	const branch = baseBranch ? `基线分支 \`${baseBranch}\`` : "项目的基线分支";
	switch (banner.kind) {
		case "run_failed": {
			const phase = run.phase;
			return [
				`这个项目的 orb 环境配置在 **${phase}** 阶段失败了（另一台 orb 上的记录；触发方式：${run.trigger === "manual" ? "手动重跑" : "自动"}，耗时 ${minutes(run.durationMs)} 分钟）。你在同一项目新建的 orb 里，它的 setup 已自动跑过一次，可用 \`oryn orb setup status\` 查看本机结果。`,
				"",
				`错误：${inert(run.error ?? "") || "（未给出错误信息）"}`,
				"",
				`${phase} 日志最后 ${LOG_TAIL_LINES} 行：`,
				logBlock(log),
				"",
				`请使用 \`oryn-setup\` 技能排查并修复：找出失败原因，修改 \`.oryn/${phase}\`（仓库里已有 \`.agents/${phase}\` 则原地修改）或项目的 ${phase} 脚本，然后运行 \`oryn orb setup run${phase === "resume" ? " --resume" : ""}\` 重跑直到成功${phase === "setup" ? "（再跑一次确认可重复执行）" : ""}。`,
				`仓库内脚本的改动需要提交并推送到${branch}，以后的新 orb 才会生效；未推送前不要宣称完成。`,
			].join("\n");
		}
		case "slow_setup":
			return [
				`这个项目的 orb setup 耗时 ${minutes(run.durationMs)} 分钟（另一台 orb 上的记录），太慢了。你在同一项目新建的 orb 里，可用 \`oryn orb setup status\` 对照本机这次的耗时。`,
				"",
				`setup 日志最后 ${LOG_TAIL_LINES} 行：`,
				logBlock(log),
				"",
				"请使用 `oryn-setup` 技能优化环境配置：找出最耗时的步骤，改用锁文件 / 缓存 / 预编译产物 / 并行安装，跳过已完成的步骤，长期进程不要放进 setup。",
				`改完后运行 \`oryn orb setup run\` 两次并分别计时（冷 / 暖），确认结果正确且更快，再提交并推送到${branch}。`,
			].join("\n");
		case "missing_config":
			return [
				"这个项目还没有 Oryn orb 环境配置（仓库里没有 `.oryn/setup`，项目设置里也没有 setup 脚本）。",
				"",
				"请使用 `oryn-setup` 技能为它生成环境配置：调查仓库（锁文件、版本钉、env 模板、数据库、CI 安装步骤、已有脚本），写出 `.oryn/setup`（需要时再写 `.oryn/resume`）并 `chmod +x`，",
				`在当前 orb 里用 \`oryn orb setup run\` 跑两次验证（第二次应明显更快），用干净的 \`bash -lc\` 确认环境可用，然后提交并推送到${branch}。`,
			].join("\n");
	}
}

/** 每个项目最近一次 setup 运行（取各 orb 的 `lastSetup` 中最晚结束的），项目设置页显示「仓库内脚本：有 / 无」用。 */
export function latestSetupByProject(
	orbs: readonly Pick<Orb, "projectId" | "lastSetup">[],
): Map<string, SetupRun> {
	const out = new Map<string, SetupRun>();
	for (const o of orbs) {
		if (!o.projectId || !o.lastSetup) continue;
		const prev = out.get(o.projectId);
		if (!prev || o.lastSetup.finishedAt > prev.finishedAt)
			out.set(o.projectId, o.lastSetup);
	}
	return out;
}
