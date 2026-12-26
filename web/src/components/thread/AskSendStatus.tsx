/**
 * 提问卡里这次提交的状况：等得久了说明正在等确认；没送达时写明原因，可以重试，写的文字可以复制。
 * 重试发的是上次那份；之后改写过就不再给，由卡片自己的「提交」交出现在这份。
 * 刷新页面后提问还在，说明刷新前提交的没有收下，同样提示一句；写的内容刷新后没有了，要重新填。
 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useAskDrafts, writtenText } from "../../state/ask-drafts";
import { answerFailure, sendAskAnswer, useAskSend } from "../../state/ask-send";
import { useConnection } from "../../state/stores";
import { CopyButton } from "../ui/CopyButton";
import { Callout } from "../ui/data";
import { Button, describeError } from "../ui/primitives";

/** 正常情况下几十毫秒就有回执，超过这么久才显示「正在等确认」。 */
const SLOW_MS = 1_000;

export function AskSendStatus({
	threadId,
	reqId,
	approval = false,
}: {
	threadId: string;
	reqId: string;
	/** 审批：不给一点就重交的「重试」，批准要重新走卡里的看全文与确认 */
	approval?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const send = useAskSend(threadId, reqId);
	const draft = useAskDrafts(threadId).find((d) => d.reqId === reqId);
	const sending = send !== undefined && send.error === undefined;
	const online = useConnection((s) => s.status === "open");
	const cancel = online ? undefined : send?.cancel;
	const [slow, setSlow] = useState(false);
	useEffect(() => {
		if (!sending) return;
		const timer = setTimeout(() => setSlow(true), SLOW_MS);
		return () => {
			clearTimeout(timer);
			setSlow(false);
		};
	}, [sending]);
	if (sending ? !slow && !cancel : !send && !draft?.sent) return null;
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
							? t(cancel ? "ui.answerOffline" : "ui.answerSending")
							: send
								? approval
									? t(
											`ui.approval.${send.note?.sent ? "noteSent" : "unsent"}.${answerFailure(send.error) === "undelivered" ? "failed" : "unsure"}`,
											{ reason: describeError(send.error, t) },
										)
									: t(
											answerFailure(send.error) === "undelivered"
												? rewritten
													? "ui.answerRewritten"
													: "ui.answerFailed"
												: rewritten
													? "ui.answerRewrittenUnsure"
													: "ui.answerUnsure",
											{ reason: describeError(send.error, t) },
										)
								: t(
										draft?.restored && draft.answers.length === 0
											? "ui.answerUnsentAfterReload"
											: "ui.answerUnsent",
									)}
					</span>
					<div className="flex flex-wrap items-center gap-1.5">
						{cancel && (
							<Button size="sm" onClick={cancel}>
								{t("common.cancel")}
							</Button>
						)}
						{send && !sending && !rewritten && !approval && (
							<Button
								size="sm"
								icon="refresh"
								onClick={() =>
									void sendAskAnswer(threadId, send.response, send)
								}
							>
								{t("actionError.retry")}
							</Button>
						)}
						{text && <CopyButton text={text} />}
					</div>
				</div>
			</Callout>
		</div>
	);
}
