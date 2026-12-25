/**
 * 等待时长（T17）：「已等 12 分钟」，越久越醒目——颜色在 0→30 分钟内用 color-mix 从 `--accent-ink` 过渡到 `--caution-ink`，之后保持 warn。
 * 刷新节奏由调用方的分钟钟（`pane-parts` 的 `useNow`）决定：每分钟重算一次。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { formatUptime } from "../../lib/format";

/** 颜色到达 warn 的等待时长。 */
export const WAIT_WARN_MS = 30 * 60_000;

/** 等了 `ms` 毫秒时的文字颜色。 */
export function waitedColor(ms: number): string {
	const p = Math.round(Math.min(1, Math.max(0, ms / WAIT_WARN_MS)) * 100);
	return `color-mix(in oklab, var(--caution-ink) ${p}%, var(--accent-ink))`;
}

export function Waited({
	since,
	now,
	className = "",
}: {
	/** 等待起点（服务端时间） */
	since: number;
	now: number;
	className?: string;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const ms = Math.max(0, now - since);
	return (
		<span
			data-waited=""
			className={`tabular-nums ${className}`}
			style={{ color: waitedColor(ms) }}
		>
			{t("attention.waited", { d: formatUptime(ms, i18n.language) })}
		</span>
	);
}
