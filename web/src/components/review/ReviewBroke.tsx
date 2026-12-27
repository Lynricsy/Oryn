/** 做的那边断了：审查停在这里等主人，点一下从断的地方接着做，做完照常查。 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useReview } from "../../api/review-queries";
import { stopsOf } from "../../lib/review";
import { realtime } from "../../realtime/socket";
import { useThread } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { Button, describeError } from "../ui/primitives";
import { MoodFace, useDoer, useFaceOf } from "./who";

export function ReviewBroke({ threadId }: { threadId: string }): ReactNode {
	const broke = useThread(
		threadId,
		(s) =>
			s.thread?.review?.state === "asking" &&
			s.thread.review.reason === "broke" &&
			s.thread.state !== "working",
	);
	return broke ? <Bar threadId={threadId} /> : null;
}

function Bar({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const [busy, setBusy] = useState(false);
	const { review, detail } = useReview(threadId);
	const doer = useDoer(threadId);
	const face = useFaceOf()(
		stopsOf(t, detail, doer).findLast((s) => s.who)?.who ?? doer,
	);
	const fixing = !!review?.backs;
	const go = async () => {
		setBusy(true);
		try {
			await realtime.cmd(threadId, { type: "resume" });
		} catch (e) {
			showToast({ tone: "err", text: describeError(e, t) });
		}
		setBusy(false);
	};
	return (
		<div
			data-testid="review-broke"
			data-dock-decision=""
			className="flex items-center gap-3 px-4 py-3"
		>
			<MoodFace face={face} size={34} mood="err" />
			<div className="min-w-0 flex-1">
				<h3 className="truncate font-semibold text-[14px] leading-5">
					{t(fixing ? "crosscheck.brokeFix" : "crosscheck.brokeWork", {
						name: face.name,
					})}
				</h3>
				{fixing && review.items > 0 && (
					<p className="truncate text-muted text-xs">
						{t("crosscheck.leftUndone", { count: review.items })}
					</p>
				)}
			</div>
			<Button variant="primary" busy={busy} onClick={() => void go()}>
				{t(fixing ? "crosscheck.goOnFix" : "crosscheck.goOnWork")}
			</Button>
		</div>
	);
}
