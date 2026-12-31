/**
 * 线程 chip：状态图标（线程索引里的当前状态，实时）+ 标题卡图标 + 标题，点进该线程；索引里没有时用调用方给的标题与状态快照。
 * 建议卡、对象引用与回顾卡里列线程时用它；事项 chip（`WorkItemChip`）与它同一外形。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { ThreadState } from "../../api/client";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";
import { useUi } from "../../state/ui";
import { CardGlyph } from "../layout/pane-parts";
import { ThreadStateIcon } from "../ui/primitives";

const KNOWN_STATES: Record<ThreadState, true> = {
	provisioning: true,
	awaiting_input: true,
	working: true,
	error: true,
	idle: true,
};

/** 可点的 chip 外形（线程与事项 chip 共用）。 */
export const LINK_CHIP =
	"relative z-[1] inline-flex h-6 max-w-[16rem] items-center gap-1.5 rounded-full border border-border bg-panel/70 px-2 pl-1.5 font-medium text-fg text-xs transition-colors duration-150 hover:bg-hover";

/** 线程 chip：状态图标（实时）+ 标题，链到该线程。 */
export function ThreadChip({
	threadId,
	title = "",
	state,
	className = LINK_CHIP,
}: {
	threadId: string;
	/** 索引里没有该线程时的标题快照 */
	title?: string;
	/** 索引里没有该线程时的状态快照 */
	state?: string;
	/** chip 外形（回顾卡用更安静的一种） */
	className?: string;
}): ReactNode {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[threadId]);
	const card = parseTitleCard(thread?.title || title);
	const name = card.text || t("thread.untitled");
	const opened = useUi((s) => s.beside?.id === threadId);
	const now = thread?.state ?? (state && state in KNOWN_STATES ? state : "");
	return (
		<Link
			to={`/t/${threadId}`}
			data-thread-chip={threadId}
			// 正在旁边打开着
			data-opened={opened ? "" : undefined}
			className={`${className} data-opened:bg-accent-soft data-opened:text-accent-ink data-opened:ring-1 data-opened:ring-accent/55 data-opened:ring-inset`}
		>
			{now && (
				<ThreadStateIcon
					state={now as ThreadState}
					size={12}
					error={thread?.error}
				/>
			)}
			{card.icon && <CardGlyph icon={card.icon} />}
			<span className="min-w-0 truncate">{name}</span>
		</Link>
	);
}
