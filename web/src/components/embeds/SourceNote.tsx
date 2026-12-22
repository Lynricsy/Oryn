/** 协调者从工作线程取来的文件（`share_thread_file`）的来源：「来自 <线程标题>」，点开到那条线程。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";

export function SourceNote({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const title = useIndex((s) => s.threads[threadId]?.title);
	return (
		<span className="inline-flex min-w-0 max-w-full gap-1" data-embed-source="">
			<span className="shrink-0">{t("embed.sourceThread")}</span>
			<Link
				to={`/t/${threadId}`}
				data-lightbox-skip=""
				className="min-w-0 truncate text-accent-ink hover:underline"
			>
				{(title && parseTitleCard(title).text) || threadId.slice(0, 12)}
			</Link>
		</span>
	);
}
