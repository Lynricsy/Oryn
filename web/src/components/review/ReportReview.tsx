/** 线程回报里的一行：谁查过、退回几次，主人收下时还有几处没改，或改到一半断在哪。 */
import type { TFunction } from "i18next";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { OrynReportReview } from "../../lib/oryn-message";
import { MoodFace, useFaceOf } from "./who";

export function ReportReview({
	review,
}: {
	review: OrynReportReview;
}): ReactNode {
	const { t } = useTranslation();
	const faceOf = useFaceOf();
	const by = review.by;
	const face = faceOf(by.includes("/") ? { model: by } : { role: by });
	return (
		<p
			data-testid="report-review"
			title={face.tip}
			className="flex min-w-0 items-center gap-1.5 text-muted text-xs"
		>
			<MoodFace
				face={face}
				size={18}
				mood={review.result === "passed" ? "ok" : "back"}
			/>
			<span className="min-w-0 truncate">{text(t, review, face.name)}</span>
		</p>
	);
}

function text(t: TFunction, r: OrynReportReview, name: string): string {
	switch (r.result) {
		case "accepted":
			return t("crosscheck.acceptedLeft", { count: r.open });
		case "unfinished":
			// 每退回一次就是查过一遍
			return [
				t("crosscheck.checkedTimes", { count: r.backs }),
				t("crosscheck.sentBack", { count: r.backs }),
				r.open > 0 && t("crosscheck.leftUndone", { count: r.open }),
			]
				.filter(Boolean)
				.join(" · ");
		case "passed":
			return r.backs > 0
				? t("crosscheck.markBacks", { name, count: r.backs })
				: t("crosscheck.mark", { name });
	}
}
