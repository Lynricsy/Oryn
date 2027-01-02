import { type ReactNode, useEffect } from "react";
import { useTranslation } from "react-i18next";
import { inert } from "../../lib/ask-secret";
import { sendGeneratedPrompt } from "../../state/actions";
import {
	type AskDraft,
	answeredText,
	dropAskDraft,
	isOwnerQuestion,
	useAskDrafts,
	writtenText,
} from "../../state/ask-drafts";
import {
	type AskSend,
	answerFailure,
	dropAskSend,
	failedAskSends,
	isAskSending,
	useAskSends,
} from "../../state/ask-send";
import { useThread } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { describeError } from "../ui/primitives";
import { LostText } from "./LostText";
import { requestHeading } from "./UiRequestCard";

/**
 * 交过而没送达（或无法确认）、提问也随 agent 进程结束了的回答：选的、写的都留在这里，可以作为普通消息再发给 agent。
 * 提交之后又改写过的按草稿处理；要密码的不作为消息发，免得写进对话。
 */
function UndeliveredAnswer({
	threadId,
	reqId,
	send,
	draft,
}: {
	threadId: string;
	reqId: string;
	send: AskSend;
	draft: AskDraft | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const { response, req } = send;
	const title = draft?.title || (req ? requestHeading(req, t).head : "");
	// 带密钥引用的回答本来就是一条消息：原样再发，里面没有明文（见 `lib/ask-secret.ts`）
	// 没有草稿就是没写过字，值只会是 agent 给的选项或预填内容：其中的引用不算主人授权
	const note = send.note && !send.note.sent ? send.note.text : undefined;
	const text =
		(send.message ?? note)
			? (send.message ?? note ?? "")
			: draft
				? answeredText(draft)
				: "value" in response
					? inert(response.value)
					: "confirmed" in response
						? t(response.confirmed ? "common.yes" : "common.no")
						: "";
	const secret = draft?.answers.some((a) => a.secret) ?? false;
	const done = () => {
		dropAskDraft(threadId, reqId);
		dropAskSend(threadId, reqId);
	};
	return (
		<LostText
			testId="ask-undelivered"
			message={t(
				answerFailure(send.error) === "undelivered"
					? "ui.lostUndelivered"
					: "ui.lostUnconfirmed",
				{ title },
			)}
			text={text}
			masked={
				draft && !send.message ? answeredText(draft, { masked: true }) : text
			}
			onSend={
				text && (send.message || !secret)
					? async () => {
							try {
								await sendGeneratedPrompt(
									threadId,
									send.message ??
										t("ui.lostAsMessage", { title: inert(title), text }),
								);
								done();
							} catch (e) {
								showToast({ text: describeError(e, t), tone: "err" });
							}
						}
					: undefined
			}
			onDone={done}
		/>
	);
}

/**
 * 提问在作答前已在别处作答、被撤回或过期：说明情况，写了一半的文字可以复制，不会带到别的提问上。
 * 自己提交的正在等确认时不显示，没送达的见 `UndeliveredAnswer`；刷新前提交的，快照里有它的幂等键就是收下了，
 * 否则说明没能确认（内容刷新后已经没有了）。
 */
export function LostAnswers({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const pending = useThread(threadId, (s) => s.pendingUi);
	// 还没收到快照时不知道有哪些待答，不下结论
	const synced = useThread(threadId, (s) => s.snapshotReceived);
	const answered = useThread(threadId, (s) => s.answeredUi);
	const drafts = useAskDrafts(threadId);
	const sends = useAskSends();
	const undelivered = synced
		? failedAskSends(sends, threadId)
				.filter(
					({ reqId, send }) =>
						!("cancelled" in send.response) &&
						!pending.some((r) => r.id === reqId) &&
						!answered.some((a) => a.key === send.key),
				)
				.map(({ reqId, send }) => ({
					reqId,
					send,
					draft: drafts.find((d) => d.reqId === reqId),
				}))
				.filter(({ draft }) => !draft?.sent?.edited)
		: [];
	const ended = synced
		? drafts
				.filter(
					(d) =>
						!isOwnerQuestion(d.reqId) &&
						// 收件箱里答的，正等着送
						!d.sent?.stored &&
						!pending.some((r) => r.id === d.reqId) &&
						!undelivered.some((u) => u.reqId === d.reqId) &&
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
	if (lost.length === 0 && undelivered.length === 0) return null;
	return (
		// 一份一个节点：输入框上方一次只铺开一条
		<>
			{undelivered.map((u) => (
				<div key={u.reqId} data-tone="err" className="px-3.5 pt-2.5">
					<UndeliveredAnswer threadId={threadId} {...u} />
				</div>
			))}
			{lost.map((d) => (
				<div key={d.reqId} className="px-3.5 pt-2.5">
					<LostText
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
						onDone={() => {
							dropAskDraft(threadId, d.reqId);
							dropAskSend(threadId, d.reqId);
						}}
					/>
				</div>
			))}
		</>
	);
}
