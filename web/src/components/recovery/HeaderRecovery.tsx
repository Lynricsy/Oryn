/** 页头里的等额度小标：往上翻着看时，靠它知道还在等。点了滑到那张卡。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useSharedClock } from "../../lib/clock";
import { turnHeld } from "../../lib/recovery";
import { useIndex } from "../../state/stores";
import { revealEnd } from "../transcript/reveal";
import { RecoveryTag } from "./RecoveryTag";
import { type RecoveryView, recoveryView } from "./view";

/** 页头写什么；这个线程没在等、也没停下时 undefined。 */
export function useHeaderRecovery(threadId: string): RecoveryView | undefined {
	const { t, i18n } = useTranslation();
	const r = useIndex((s) => s.threads[threadId]?.recovery);
	const held = turnHeld(r);
	const now = useSharedClock(60_000, held);
	return held ? recoveryView(r, now, i18n.language, t) : undefined;
}

export function HeaderRecovery({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const view = useHeaderRecovery(threadId);
	if (!view) return null;
	return (
		<button
			type="button"
			data-testid="header-recovery"
			className="tap inline-flex shrink-0 items-center gap-1.5 rounded-sm text-muted text-xs tabular-nums hover:text-fg"
			title={t("recovery.seeCard", { tag: view.tag })}
			onClick={() => revealEnd(threadId)}
		>
			<RecoveryTag view={view} />
			{view.line && <span>{view.line}</span>}
		</button>
	);
}
