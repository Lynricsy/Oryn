/** 右侧栏页头那一句状态：等你 > 出错 > 在做 > 空闲，只写最要紧的。 */
import type { TFunction } from "i18next";
import type { Thread } from "../../api/client";
import type { Mood } from "../rail/RailStage";

export interface BotStatus {
	mood: Mood;
	text: string;
	/** 只有一条线程对应时，点了进它 */
	threadId?: string;
}

export function botStatus(
	{
		waiting,
		workers,
		running,
		headline,
	}: {
		/** 等你的事（含派出的线程） */
		waiting: readonly { kind: string; threadId: string; state?: string }[];
		/** 派出的线程，活的在前 */
		workers: readonly Thread[];
		/** Bot 自己正在回 */
		running: boolean;
		/** 头衔，空闲时显示 */
		headline: string;
	},
	t: TFunction,
): BotStatus {
	const [only] = waiting;
	if (only) {
		const worker = waiting.length === 1 && only.kind === "worker";
		return {
			mood: only.state === "error" && waiting.length === 1 ? "err" : "wait",
			text: t("attention.entry", { count: waiting.length }),
			...(worker ? { threadId: only.threadId } : {}),
		};
	}
	const failed = workers.filter((w) => w.state === "error");
	if (failed[0])
		return {
			mood: "err",
			text: t("rail.status.failed", { count: failed.length }),
			...(failed.length === 1 ? { threadId: failed[0].id } : {}),
		};
	const busy = workers.filter(
		(w) => w.state === "working" || w.state === "provisioning",
	);
	if (busy[0])
		return {
			mood: "run",
			text:
				busy.length === 1
					? busy[0].activity || t("rail.status.running", { count: 1 })
					: t("rail.status.running", { count: busy.length }),
			...(busy.length === 1 ? { threadId: busy[0].id } : {}),
		};
	if (running) return { mood: "run", text: t("rail.status.replying") };
	return { mood: "idle", text: headline || t("rail.status.idle") };
}
