import type { TFunction } from "i18next";
import type { Thread } from "../api/client";
import { restoreFailLabel } from "./workspace-archive";

/** 线程为什么失败；保存的环境没恢复成时原文只有错误码，按错误码说。 */
export function threadFailure(
	t: TFunction,
	thread: Pick<Thread, "error" | "workspace">,
): string {
	return thread.workspace?.state === "restore_failed"
		? t(restoreFailLabel(thread.workspace.errorCode))
		: threadFailureText(t, thread.error);
}

/** 线程出错的一句原因：认得出的说人话，认不出的取原文第一行；没有原因时为空串。 */
export function threadFailureText(
	t: TFunction,
	error: Thread["error"],
): string {
	if (!error) return "";
	if (error.kind === "agent_crashed") return t("threadState.agentCrashed");
	if (error.cause && error.cause !== "unknown")
		return t(`inbox.cause.${error.cause}`);
	return (
		error.reason
			?.split("\n")
			.find((line) => line.trim())
			?.trim() ?? ""
	);
}
