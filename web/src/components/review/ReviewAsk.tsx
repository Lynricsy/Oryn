/** 输入框上方，等主人定的那张卡：查了几遍还没谈拢，或没查成。待答请求由控制面挂上（`oryn.action = "review"`），应答走它。 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useReview } from "../../api/review-queries";
import {
	checkerOf,
	type Review,
	type ReviewDetail,
	whyText,
} from "../../lib/review";
import { useBreakpoint } from "../../lib/viewport";
import type {
	AskQuestion,
	ExtensionUiRequest,
	ExtensionUiRequestOf,
} from "../../omp/types";
import { sendAskAnswer, useAskSend } from "../../state/ask-send";
import { useThread } from "../../state/stores";
import { isRecord } from "../../tool-render/util";
import { AskBody } from "../thread/AskBody";
import { AskSendStatus } from "../thread/AskSendStatus";
import { RequestFrame, UiRequestCard } from "../thread/UiRequestCard";
import { Button } from "../ui/primitives";
import { MoodFace, useDoer, useFaceOf, WhoFace } from "./who";

type ReviewRequest = ExtensionUiRequestOf<"ask">;

export const isReviewAsk = (req: ExtensionUiRequest): req is ReviewRequest =>
	req.method === "ask" &&
	"oryn" in req &&
	isRecord(req.oryn) &&
	req.oryn.action === "review";

interface CardProps {
	threadId: string;
	req: ReviewRequest;
	review: Review;
	detail: ReviewDetail;
}

export function ReviewAsk({
	threadId,
	req,
	queued,
}: {
	threadId: string;
	req: ReviewRequest;
	queued: number;
}): ReactNode {
	const { detail } = useReview(threadId);
	const review = detail.review;
	// 明细还没到：先按普通提问卡给，照样能答
	if (review?.state !== "asking")
		return <UiRequestCard threadId={threadId} req={req} queued={queued} />;
	const Card = review.reason === "rounds" ? Stuck : Failed;
	return <Card threadId={threadId} req={req} review={review} detail={detail} />;
}

function useSending(threadId: string, req: ReviewRequest): boolean {
	const send = useAskSend(threadId, req.id);
	return send !== undefined && send.error === undefined;
}

/** 做的那边最后一句话：退回去改时要它逐条说清楚。 */
function useLastWords(threadId: string): string | undefined {
	const entries = useThread(threadId, (s) => s.entries);
	return useMemo(() => {
		for (const e of entries.toReversed()) {
			const p = e.type === "message" && isRecord(e.payload) ? e.payload : null;
			const m = p && isRecord(p.message) ? p.message : null;
			if (m?.role !== "assistant" || !Array.isArray(m.content)) continue;
			const text = m.content
				.flatMap((c) =>
					isRecord(c) && c.type === "text" ? String(c.text) : [],
				)
				.join(" ")
				.replace(/^```.*$/gm, "")
				.replace(/[*`#>]+/g, "")
				.replace(/\s+/g, " ")
				.trim();
			if (text) return text;
		}
	}, [entries]);
}

/** 退回够次数了还没过：两边各说一句，主人挑一个，或自己写一句再改。 */
function Stuck({ threadId, req, review, detail }: CardProps): ReactNode {
	const { t } = useTranslation();
	const busy = useSending(threadId, req);
	const faceOf = useFaceOf();
	const doer = useDoer(threadId);
	const words = useLastWords(threadId);
	const check = detail.steps.findLast((s) => s.check)?.check;
	const work = detail.steps.findLast((s) => !s.check);
	const item = check?.verdict?.items[0];
	const shown: ReviewRequest = {
		...req,
		questions: (req.questions as AskQuestion[]).map((q) => ({
			...q,
			question: item?.title ?? q.question,
		})),
	};
	const sides = [
		check && { who: checkerOf(check), text: item?.detail },
		words && {
			who:
				doer.agent || !(work?.role || work?.model)
					? doer
					: { role: work.role, alias: work.roleAlias, model: work.model },
			text: words,
		},
	].filter((s) => s !== undefined && s !== "");
	return (
		<RequestFrame
			data-testid="review-ask"
			head={t("crosscheck.askHead", {
				n: review.backs + 1,
				count: review.items,
			})}
			actions={null}
		>
			<AskSendStatus threadId={threadId} reqId={req.id} />
			<div
				inert={busy}
				className={`flex min-h-0 flex-1 flex-col overflow-y-auto overflow-x-hidden px-4 py-3 ${busy ? "opacity-60" : ""}`}
			>
				<AskBody
					threadId={threadId}
					req={shown}
					lead={
						<dl className="mb-2 flex flex-col gap-1.5 text-sm">
							{sides.map((s) => {
								const face = faceOf(s.who);
								return (
									<div key={face.name} className="flex items-center gap-2.5">
										<WhoFace face={face} size={26} />
										<dt className="max-w-32 shrink-0 truncate font-medium">
											{face.name}
										</dt>
										<dd
											className="line-clamp-2 min-w-0 text-muted"
											title={s.text}
										>
											{s.text}
										</dd>
									</div>
								);
							})}
						</dl>
					}
					answer={(res) => void sendAskAnswer(threadId, res)}
				/>
			</div>
		</RequestFrame>
	);
}

/** 没查成：谁、为什么，再查一次还是不查了。 */
function Failed({ threadId, req, review, detail }: CardProps): ReactNode {
	const { t } = useTranslation();
	const busy = useSending(threadId, req);
	const pick = (q: AskQuestion, label: string) =>
		void sendAskAnswer(threadId, {
			type: "extension_ui_response",
			id: req.id,
			answers: [{ id: q.id, selectedOptions: [label] }],
		});
	const phone = useBreakpoint() === "compact";
	const face = useFaceOf()(checkerOf(review));
	const check = detail.steps.findLast((s) => s.check)?.check;
	return (
		<div
			data-testid="review-failed"
			className={`flex gap-x-3 gap-y-2.5 px-4 py-3 ${phone ? "flex-col" : "items-center"}`}
		>
			<div className="flex min-w-0 flex-1 items-center gap-2.5">
				<MoodFace face={face} size={34} mood="alert" />
				<div className="min-w-0">
					<h3 className="truncate font-semibold text-[14px] leading-5">
						{t("crosscheck.failedTitle", { name: face.name })}
					</h3>
					<p
						className="truncate text-muted text-xs"
						title={review.detail ?? check?.detail}
					>
						{whyText(t, review.reason)}
					</p>
				</div>
			</div>
			<div
				className={`flex items-center gap-1.5 ${phone ? "justify-end" : "shrink-0"}`}
			>
				{(req.questions as AskQuestion[]).flatMap((q) =>
					// 主要的那个放右边
					q.options.toReversed().map((o, i, all) => (
						<Button
							key={o.label}
							variant={
								i === all.length - 1 && all.length > 1 ? "primary" : "ghost"
							}
							disabled={busy}
							onClick={() => pick(q, o.label)}
						>
							{o.label}
						</Button>
					)),
				)}
			</div>
		</div>
	);
}
