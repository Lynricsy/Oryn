/**
 * 工作区备份（M39 闲置回收与恢复）的前端判定：线程是否处在「已保存」、发出的消息是否等恢复后才下发、恢复失败原因的文案键。
 * `ThreadWorkspace.state` 与 `errorCode` 是会追加值的枚举，按字符串处理：不认识的状态按「已保存」，不认识的失败码退到通用文案。
 */
import type { Schemas } from "../api/client";

export type ThreadWorkspace = Schemas["ThreadWorkspace"];

/** 有文案的恢复失败原因（`ThreadWorkspace.errorCode`）；其它退到通用文案。 */
export const RESTORE_FAIL_CODES = [
	"create_failed",
	"import_failed",
	"probe_failed",
	"rebind_failed",
	"untrusted_profile",
] as const;
export type RestoreFailKey = (typeof RESTORE_FAIL_CODES)[number] | "unknown";

export function restoreFailKey(code: string | undefined): RestoreFailKey {
	return code && (RESTORE_FAIL_CODES as readonly string[]).includes(code)
		? (code as RestoreFailKey)
		: "unknown";
}

/**
 * 线程有 `workspace`（orb 已被保存并释放）时发出的消息类命令由服务端暂存进 `startup_frames` 并触发恢复，恢复成功后才下发
 * （恢复失败时再发一条同样会重试）。暂存的命令最多等这么久应答：建 orb、导入工作区、探测会话，与热换的暂存同一量级。
 */
export const RESTORE_HOLD_TIMEOUT_MS = 3 * 3600_000;
