/** orb 状态的显示口径：页头、信息面板与侧栏悬停卡片共用。 */
import type { TFunction } from "i18next";
import { useMemo } from "react";
import type { Orb } from "../api/client";
import { useRenderAt } from "./use-render-at";

/** 与环境的连接断开多久之后不再显示「就绪」：短于它的抖动自己会好，不闪一下。 */
const LINK_LOST_MS = 5_000;

/**
 * 显示状态用的 orb：记作就绪、连接却断着的（`linkDownAt`）显示成「连接中」——它可能正在重连，也可能机器已经没了、正等着
 * 重新拉起，此刻都用不了。只用于显示，操作与查询仍看原来的 orb。
 */
export function useShownOrb(orb: Orb | undefined): Orb | undefined {
	const at = orb?.state === "ready" ? orb.linkDownAt : undefined;
	const lostAt = at === undefined ? undefined : at + LINK_LOST_MS;
	useRenderAt(lostAt);
	const lost = lostAt !== undefined && lostAt <= Date.now();
	return useMemo(
		() => (orb && lost ? { ...orb, state: "connecting" } : orb),
		[orb, lost],
	);
}

/**
 * orb 的状态文案：orb 本身就绪、但最近一次 setup / resume 失败时报环境失败（`failed`），与托盘里的提示条一致；
 * 其它状态（冻结、停机、唤醒、恢复、失败等）照实呈现生命周期，历史失败不覆盖。
 */
export function orbStatus(
	orb: Orb,
	t: TFunction,
): { failed: boolean; label: string } {
	const failedRun =
		orb.state !== "ready"
			? undefined
			: orb.lastSetup && !orb.lastSetup.ok
				? orb.lastSetup
				: orb.lastResume && !orb.lastResume.ok
					? orb.lastResume
					: undefined;
	return failedRun
		? {
				failed: true,
				label: t(
					failedRun.phase === "resume" ? "env.resumeFailed" : "env.setupFailed",
				),
			}
		: { failed: false, label: t(`orbState.${orb.state}`) };
}
