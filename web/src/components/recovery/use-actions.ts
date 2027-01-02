/**
 * 卡上几个按钮做什么。要改状态的都带着眼前这张卡的版本；控制面说状态变过时什么也没做，照实说。
 * 换角色、重试没成时卡照着控制面送来的新状态画，这里不先改。
 */
import { useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { ApiError } from "../../api/client";
import {
	continueAfterLogin,
	continueAs,
	retryNow,
	stopWaiting,
} from "../../api/recovery";
import { confirmAction } from "../../lib/confirm";
import type { Recovery } from "../../lib/recovery";
import { stopRun } from "../../state/stop-run";
import { indexStore } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { relaySettingsUrl } from "../stats/quota/relay";
import { describeError } from "../ui/primitives";
import type { Action } from "./view";

/** 旧卡：眼前看到的已经不是现在的状态 */
const STALE: Record<string, true> = {
	recovery_changed: true,
	recovery_replaced: true,
	recovery_sent: true,
	recovery_gone: true,
};
const codeOf = (e: unknown) => (e instanceof ApiError ? e.code : undefined);
const isStale = (e: unknown) => STALE[codeOf(e) ?? ""] === true;
/** 重试可能把上一步再做一遍的两种停法 */
const MAY_REPEAT: Record<string, true> = {
	unsafe_retry: true,
	delivery_unknown: true,
};

export interface RecoveryActions {
	/** 正在办的那一个 */
	busy: Action | null;
	act: (action: Action) => void;
	/** 换成这个角色并马上接着做 */
	pick: (role: string, name: string) => void;
}

export function useRecoveryActions(
	threadId: string,
	recovery: Recovery,
	/** 看上一步：滚过去并标出来 */
	onPrevious: (() => void) | undefined,
): RecoveryActions {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const [busy, setBusy] = useState<Action | null>(null);
	// 连点时状态还没渲染出来，用 ref 挡第二下
	const running = useRef(false);
	const toastId = `recovery:${threadId}`;
	const fail = (text: string) => showToast({ id: toastId, tone: "err", text });
	const say = (text: string) => showToast({ id: toastId, text });
	const run = (action: Action, job: () => Promise<void>) => {
		if (running.current) return;
		running.current = true;
		setBusy(action);
		void job()
			.catch((e: unknown) => fail(describeError(e, t)))
			.finally(() => {
				running.current = false;
				setBusy(null);
			});
	};

	const stop = () =>
		run("stop_waiting", async () => {
			try {
				await stopWaiting(threadId, recovery);
			} catch (e) {
				if (!isStale(e)) throw e;
				const working =
					indexStore.getState().threads[threadId]?.state === "working";
				if (codeOf(e) === "recovery_sent" || working)
					showToast({
						id: toastId,
						text: t("recovery.toast.running"),
						action: {
							label: t("recovery.toast.stopRun"),
							run: () => void stopRun(threadId, { type: "abort" }),
						},
					});
				else say(t("recovery.toast.notStopped"));
			}
		});

	const retry = async () => {
		if (
			MAY_REPEAT[recovery.reason] &&
			!(await confirmAction({
				title: t("recovery.confirmRetry"),
				action: t("recovery.confirmRetryAction"),
				danger: true,
			}))
		)
			return;
		run("retry", async () => {
			try {
				await retryNow(threadId, recovery);
			} catch (e) {
				if (!isStale(e)) throw e;
				say(t("recovery.toast.notRetried"));
			}
		});
	};

	return {
		busy,
		pick: (role, name) =>
			run("change_role", async () => {
				try {
					await continueAs(threadId, recovery, role);
				} catch (e) {
					if (codeOf(e) === "model_unavailable")
						fail(t("recovery.toast.noModel", { name }));
					else if (codeOf(e) === "model_switch_failed")
						fail(t("recovery.toast.switchFailed", { name }));
					// 角色已经换了，卡照控制面送来的停下状态画；这里只说没接着做成
					else if (codeOf(e) === "model_start_failed")
						fail(t("recovery.toast.notStarted", { name }));
					else if (isStale(e)) say(t("recovery.toast.notSwitched"));
					else throw e;
				}
			}),
		act: (action) => {
			switch (action) {
				case "stop_waiting":
					stop();
					break;
				case "retry":
					void retry();
					break;
				case "continue":
					run("continue", async () => {
						const result = await continueAfterLogin(threadId, recovery);
						if (result?.status === "changed")
							say(t("recovery.toast.notContinued"));
						else if (result?.status === "failed")
							fail(t("recovery.toast.continueFailed"));
					});
					break;
				case "settings":
					navigate(relaySettingsUrl(recovery.provider));
					break;
				case "login":
					navigate(
						`/settings/provider-logins?provider=${encodeURIComponent(recovery.provider)}`,
					);
					break;
				case "view_budget":
					navigate("/stats");
					break;
				case "view_environment":
					uiStore.getState().openPanel("info");
					break;
				case "view_previous":
					onPrevious?.();
					break;
				case "change_role":
					// 由 RolePicker 自己打开
					break;
			}
		},
	};
}
