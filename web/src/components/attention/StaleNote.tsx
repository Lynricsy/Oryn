/** 收件箱断线时：内容停在几分钟前；连上就没了。 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useSharedClock } from "../../lib/clock";
import { formatRelative } from "../../lib/format";
import { useConnection } from "../../state/stores";
import { StatusDot } from "../ui/data";

/** 断这么久才说：切回前台、换网络时多半一两秒就连上了 */
const SHOW_AFTER_MS = 3000;

/** 断线有一会儿了时，最后一次收到消息的时刻。 */
export function useStaleSince(): number | undefined {
	// 不看连接状态：切回前台、网络恢复会从头重连，状态在「连接中」和「重连中」之间来回换
	const lost = useConnection((s) => s.heardAt);
	const [shown, setShown] = useState(false);
	useEffect(() => {
		if (lost === undefined) return setShown(false);
		const timer = setTimeout(() => setShown(true), SHOW_AFTER_MS);
		return () => clearTimeout(timer);
	}, [lost]);
	return shown ? lost : undefined;
}

export function StaleNote({
	since,
	className = "",
}: {
	since: number;
	className?: string;
}): ReactNode {
	const { t } = useTranslation();
	const now = useSharedClock(5_000);
	return (
		<span
			role="status"
			data-inbox-stale=""
			className={`inline-flex min-w-0 items-center gap-1.5 font-normal text-muted text-xs tracking-normal ${className}`}
		>
			<StatusDot tone="warn" pulse />
			<span className="min-w-0">
				{now - since < 60_000
					? t("connection.reconnecting")
					: t("inbox.stale", { ago: formatRelative(since, now) })}
			</span>
		</span>
	);
}
