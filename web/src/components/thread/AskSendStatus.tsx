/**
 * 提问卡里这次提交的状况：等得久了说明正在等确认；没送达时写明原因，可以重试，写的文字可以放进输入框或复制。
 * 重试发的是上次那份；之后改写过就不再给，由卡片自己的「提交」交出现在这份。
 * 刷新页面后提问还在，说明刷新前提交的没有收下，同样提示一句。
 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	holdsSensitive,
	useAskDrafts,
	writtenText,
} from "../../state/ask-drafts";
import { sendAskAnswer, useAskSend } from "../../state/ask-send";
import { insertIntoComposer } from "../../state/composer-drafts";
import { CopyButton } from "../ui/CopyButton";
import { Callout } from "../ui/data";
import { Button, describeError } from "../ui/primitives";

/** 正常情况下几十毫秒就有回执，超过这么久才显示「正在等确认」。 */
const SLOW_MS = 1_000;

export function AskSendStatus({
	threadId,
	reqId,
}: {
	threadId: string;
	reqId: string;
}): ReactNode {
	const { t } = useTranslation();
	const send = useAskSend(threadId, reqId);
	const draft = useAskDrafts(threadId).find((d) => d.reqId === reqId);
	const sending = send !== undefined && send.error === undefined;
	const [slow, setSlow] = useState(false);
	useEffect(() => {
		if (!sending) return;
		const timer = setTimeout(() => setSlow(true), SLOW_MS);
		return () => {
			clearTimeout(timer);
			setSlow(false);
		};
	}, [sending]);
	if (sending ? !slow : !send && !draft?.sent) return null;
	const text = draft ? writtenText(draft) : "";
	// 忽略没送达之后才写的，草稿里没有那次提交的记录
	const rewritten =
		send !== undefined &&
		draft !== undefined &&
		draft.answers.length > 0 &&
		(draft.sent?.key !== send.key || draft.sent.edited === true);
	return (
		<div data-testid="ask-send-status" className="shrink-0 px-4 pt-3">
			<Callout
				tone={sending ? "neutral" : "warn"}
				role={sending ? "status" : "alert"}
			>
				<div className="flex flex-col gap-1.5">
					<span>
						{sending
							? t("ui.answerSending")
							: send
								? t(rewritten ? "ui.answerRewritten" : "ui.answerFailed", {
										reason: describeError(send.error, t),
									})
								: t("ui.answerUnsent")}
					</span>
					<div className="flex flex-wrap items-center gap-1.5">
						{send && !sending && !rewritten && (
							<Button
								size="sm"
								icon="refresh"
								onClick={() => void sendAskAnswer(threadId, send.response)}
							>
								{t("actionError.retry")}
							</Button>
						)}
						{text && (
							<>
								{draft && !holdsSensitive(draft) && (
									<Button
										size="sm"
										variant="ghost"
										onClick={() => insertIntoComposer(threadId, text)}
									>
										{t("queue.lostToComposer")}
									</Button>
								)}
								<CopyButton text={text} />
							</>
						)}
					</div>
				</div>
			</Callout>
		</div>
	);
}
