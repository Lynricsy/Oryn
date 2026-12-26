/** 线程回报里的一行：谁查过、退回几次，或主人收下时还有几处没改。 */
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
	const passed = review.result === "passed";
	return (
		<p
			data-testid="report-review"
			title={face.tip}
			className="flex min-w-0 items-center gap-1.5 text-muted text-xs"
		>
			<MoodFace face={face} size={18} mood={passed ? "ok" : "back"} />
			<span className="min-w-0 truncate">
				{passed
					? review.backs > 0
						? t("crosscheck.markBacks", {
								name: face.name,
								count: review.backs,
							})
						: t("crosscheck.mark", { name: face.name })
					: t("crosscheck.acceptedLeft", { count: review.open })}
			</span>
		</p>
	);
}
