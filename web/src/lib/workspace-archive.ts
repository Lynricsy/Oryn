/**
 * 工作区备份（M39 闲置回收与恢复）的前端判定：线程是否处在「已保存」、发出的消息是否等恢复后才下发、恢复失败原因的文案键。
 * `ThreadWorkspace.state` 与 `errorCode` 是会追加值的枚举，按字符串处理：不认识的状态按「已保存」，不认识的失败码退到通用文案。
 */
import type { Schemas } from "../api/client";
import { type SwapFailKey, swapFailKey } from "./orb-swap";

export type ThreadWorkspace = Schemas["ThreadWorkspace"];

/** 恢复可能产生的失败原因（`ThreadWorkspace.errorCode`），措辞按恢复写，文案在 `workspace.restoreFail`。 */
export const RESTORE_FAIL_CODES = [
	"create_failed",
	"import_failed",
	"probe_failed",
	"threads_changed",
	"rebind_failed",
	"untrusted_profile",
	"no_provider",
] as const;
export type RestoreFailKey = (typeof RESTORE_FAIL_CODES)[number] | "unknown";

/**
 * 恢复失败原因的文案键。恢复与热换共用一套失败码（服务端 `threads.SwapFail*`）：恢复的码取 `workspace.restoreFail`，
 * 其它热换认识的码退到 `orbSwap.fail`，都不认识才是通用文案。
 */
export function restoreFailLabel(
	code: string | undefined,
):
	| `workspace.restoreFail.${RestoreFailKey}`
	| `orbSwap.fail.${Exclude<SwapFailKey, "unknown">}` {
	if (code && (RESTORE_FAIL_CODES as readonly string[]).includes(code)) {
		return `workspace.restoreFail.${code as RestoreFailKey}`;
	}
	const swap = swapFailKey(code);
	return swap === "unknown"
		? "workspace.restoreFail.unknown"
		: `orbSwap.fail.${swap}`;
}

/**
 * 线程有 `workspace`（orb 已被保存并释放）时发出的消息类命令由服务端暂存进 `startup_frames` 并触发恢复，恢复成功后才下发
 * （恢复失败时再发一条同样会重试）。暂存的命令最多等这么久应答：建 orb、导入工作区、探测会话，与热换的暂存同一量级。
 */
export const RESTORE_HOLD_TIMEOUT_MS = 3 * 3600_000;

/** 有文案的保存失败原因（`WorkspaceArchiveFailure.errorCode`，也用于 `Orb.reclaimBlocked`）；其它退到通用文案。 */
export const ARCHIVE_FAIL_CODES = [
	"quota_exceeded",
	"disk_full",
	"host_disk_full",
	"host_inodes_full",
	"no_sandbox",
	"incomplete",
	"export_failed",
	"export_interrupted",
	"verify_failed",
	"user_activity",
	"orbd_outdated",
	"image_outdated",
] as const;

/** 需要主人动手（或该知道不用动手）的原因各有做法；其余会自动重试。 */
const ARCHIVE_FIX_CODES = [
	"quota_exceeded",
	"disk_full",
	"host_disk_full",
	"host_inodes_full",
	"no_sandbox",
	"incomplete",
	"orbd_outdated",
	"image_outdated",
] as const;

/** 没能释放时怎么处理。 */
export function archiveFixLabel(
	code: string,
): `workspace.failureFix.${(typeof ARCHIVE_FIX_CODES)[number] | "unknown"}` {
	const known = ARCHIVE_FIX_CODES.find((c) => c === code);
	return `workspace.failureFix.${known ?? "unknown"}`;
}

export function archiveFailLabel(
	code: string,
): `workspace.failure.${(typeof ARCHIVE_FAIL_CODES)[number] | "unknown"}` {
	const known = ARCHIVE_FAIL_CODES.find((c) => c === code);
	return `workspace.failure.${known ?? "unknown"}`;
}

/** 有文案的「不能保存」原因（`WorkspaceArchiveIssue.reason`）。 */
export const ARCHIVE_ISSUE_REASONS = [
	"unreadable",
	"changed",
	"unsupported_type",
	"docker_data",
	"no_baseline",
	"profile_unsaved",
	"config_unsaved",
] as const;

export function archiveIssueLabel(
	reason: string,
): `workspace.blocked.reason.${(typeof ARCHIVE_ISSUE_REASONS)[number] | "unknown"}` {
	const known = ARCHIVE_ISSUE_REASONS.find((r) => r === reason);
	return `workspace.blocked.reason.${known ?? "unknown"}`;
}
