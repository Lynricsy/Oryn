import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { dropAskDraft, useAskDrafts } from "../../state/ask-drafts";
import { useThread } from "../../state/stores";
import { LostText } from "./LostText";

/** 提问在作答前已在别处作答、被撤回或过期：说明情况，写了一半的文字可以取回，不会带到别的提问上。 */
export function LostAnswers({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const pending = useThread(threadId, (s) => s.pendingUi);
	// 还没收到快照时不知道有哪些待答，不下结论
	const synced = useThread(threadId, (s) => s.snapshotReceived);
	const drafts = useAskDrafts(threadId);
	const lost = synced
		? drafts.filter(
				(d) =>
					d.text.trim() !== "" &&
					d.text !== d.from &&
					!pending.some((r) => r.id === d.reqId),
			)
		: [];
	if (lost.length === 0) return null;
	return (
		<div className="px-3.5 pt-2.5">
			{lost.map((d) => (
				<LostText
					key={d.reqId}
					testId="ask-lost-answer"
					threadId={threadId}
					message={t("ui.lostAnswer", { title: d.title })}
					text={d.text}
					onDone={() => dropAskDraft(threadId, d.reqId)}
				/>
			))}
		</div>
	);
}
