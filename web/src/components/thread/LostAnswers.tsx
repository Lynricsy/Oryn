import { type ReactNode, useEffect } from "react";
import { useTranslation } from "react-i18next";
import {
	dropAskDraft,
	isOwnerQuestion,
	useAskDrafts,
	writtenText,
} from "../../state/ask-drafts";
import { isAskSending, useAskSends } from "../../state/ask-send";
import { useThread } from "../../state/stores";
import { LostText } from "./LostText";

/**
 * 提问在作答前已在别处作答、被撤回或过期：说明情况，写了一半的文字可以复制，不会带到别的提问上。
 * 自己提交的正在等确认时不显示；刷新前提交的，快照里有它的幂等键就是收下了，否则说明没能确认（内容刷新后已经没有了）。
 */
export function LostAnswers({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const pending = useThread(threadId, (s) => s.pendingUi);
	// 还没收到快照时不知道有哪些待答，不下结论
	const synced = useThread(threadId, (s) => s.snapshotReceived);
	const answered = useThread(threadId, (s) => s.answeredUi);
	const drafts = useAskDrafts(threadId);
	const sends = useAskSends();
	const ended = synced
		? drafts
				.filter(
					(d) =>
						!isOwnerQuestion(d.reqId) &&
						!pending.some((r) => r.id === d.reqId) &&
						!isAskSending(sends, threadId, d.reqId),
				)
				.map((d) => {
					const received =
						d.sent !== undefined &&
						(d.sent.received || answered.some((a) => a.key === d.sent?.key));
					return {
						...d,
						received,
						unsure: !received && d.restored === true,
						text: received && !d.sent?.edited ? "" : writtenText(d),
					};
				})
		: [];
	const lost = ended.filter((d) => d.text !== "" || d.unsure);
	// 已收下的，与没写过字的（只勾了选项、只翻过步）没有可取回的，提问结束就清掉
	const empty = ended
		.filter((d) => d.text === "" && !d.unsure)
		.map((d) => d.reqId)
		.join("\n");
	useEffect(() => {
		if (empty)
			for (const reqId of empty.split("\n")) dropAskDraft(threadId, reqId);
	}, [threadId, empty]);
	if (lost.length === 0) return null;
	return (
		<div className="px-3.5 pt-2.5">
			{lost.map((d) => (
				<LostText
					key={d.reqId}
					testId="ask-lost-answer"
					message={t(
						d.text === ""
							? "ui.lostUnsureAfterReload"
							: d.received
								? "ui.lostRewritten"
								: d.sent
									? "ui.lostUnsure"
									: "ui.lostAnswer",
						{ title: d.title },
					)}
					text={d.text}
					masked={writtenText(d, { masked: true })}
					onDone={() => dropAskDraft(threadId, d.reqId)}
				/>
			))}
		</div>
	);
}
