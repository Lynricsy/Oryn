/**
 * orb 热换（M37；M39 加跨 provider 的 `transfer` 与从备份恢复的 `restore`）的前端判定：能不能换、搬迁进行到哪、
 * 失败原因的文案键。`OrbSwap.kind` / `stage` / `errorCode` 是会追加值的枚举，这里按字符串处理：
 * 不认识的阶段当作「进行中」，不认识的失败码退到通用文案。
 */
import type { Orb, Schemas } from "../api/client";
import { indexStore, peekThreadStore } from "../state/stores";

export type OrbSwap = Schemas["OrbSwap"];

/** 有文案的进行中阶段；其它未结束的阶段显示通用的「进行中」。 */
export const SWAP_STAGES = [
	"quiesce",
	"snapshot",
	"export",
	"create_orb",
	"import",
	"probe",
	"rebind",
] as const;
export type SwapStageKey = (typeof SWAP_STAGES)[number] | "unknown";

const FINISHED: Record<string, true> = {
	done: true,
	failed: true,
	cancelled: true,
};

/** 有文案的失败原因（`OrbSwap.errorCode`）；其它退到通用文案。 */
export const SWAP_FAIL_CODES = [
	"quiesce_timeout",
	"snapshot_failed",
	"incomplete",
	"orbd_outdated",
	"export_failed",
	"create_failed",
	"import_failed",
	"probe_failed",
	"threads_changed",
	"rebind_failed",
	"quota_exceeded",
	"disk_full",
	"host_disk_full",
	"host_inodes_full",
	"untrusted_profile",
	"no_provider",
	"found",
] as const;
export type SwapFailKey = (typeof SWAP_FAIL_CODES)[number] | "unknown";

/** 搬迁未结束（含未知阶段）：期间新消息被暂存、不能再发起搬迁。 */
export function swapActive(swap: { stage: string } | undefined): boolean {
	return swap !== undefined && !FINISHED[swap.stage];
}

/** 搬迁以失败结束（服务端在失败后一段时间内仍把它放在 `Orb.swap` 里）。 */
export function swapFailed(swap: { stage: string } | undefined): boolean {
	return swap?.stage === "failed";
}

export function swapStageKey(stage: string): SwapStageKey {
	return (SWAP_STAGES as readonly string[]).includes(stage)
		? (stage as SwapStageKey)
		: "unknown";
}

export function swapFailKey(code: string | undefined): SwapFailKey {
	return code && (SWAP_FAIL_CODES as readonly string[]).includes(code)
		? (code as SwapFailKey)
		: "unknown";
}

/** 「在新环境继续」的失败原因：没有备份可存，镜像太旧时缺的是写回对话的能力。 */
export function renewFailKey(code: string | undefined) {
	return code === "orbd_outdated" ? "renew_outdated" : swapFailKey(code);
}

/** 不能更换 orb 的原因（菜单置灰的提示）；`null` = 可以换。 */
export type SwapBlock =
	| "noOrb"
	| "runner"
	| "box"
	| "computer"
	| "sandbox"
	| "coordinator"
	| "pool"
	| "deleted"
	| "swapping";

/** 与服务端受理校验同一口径（`swap_unsupported` / `orb_swapping`），先在界面上拦下。 */
export function swapBlock(orb: Orb | undefined): SwapBlock | null {
	if (!orb) return "noOrb";
	if (orb.kind === "runner") return "runner";
	if (orb.box) return "box";
	if (orb.computer) return "computer";
	if (orb.sandbox) return "sandbox";
	if (orb.coordinator) return "coordinator";
	if (orb.pool) return "pool";
	if (
		orb.state === "deleting" ||
		orb.state === "deleted" ||
		orb.state === "requested"
	)
		return "deleted";
	if (swapActive(orb.swap)) return "swapping";
	return null;
}

/** 线程此刻的 orb（非 hook 版的 `useOrbOf`：索引与线程 store 里取 `stateChangedAt` 较新的）。 */
export function threadOrbNow(threadId: string): Orb | undefined {
	const s = peekThreadStore(threadId)?.getState();
	const fromThread = s?.orb;
	const orbId = s?.thread?.orbId;
	const fromIndex = orbId ? indexStore.getState().orbs[orbId] : undefined;
	if (fromIndex && fromThread)
		return fromIndex.stateChangedAt >= fromThread.stateChangedAt
			? fromIndex
			: fromThread;
	return fromIndex ?? fromThread;
}

/** 暂存的消息最多等多久应答：等回合结束（默认上限 2h）加快照、建 orb、探测。 */
export const SWAP_HOLD_TIMEOUT_MS = 3 * 3600_000;
