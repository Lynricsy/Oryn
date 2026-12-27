import type { TFunction } from "i18next";
import { formatShortDateTime } from "../../lib/format";
import type { RunReviewSel } from "../../state/ui";

/** 回看的标题：「本轮改动」加时间。 */
export function reviewTitle(
	review: Pick<RunReviewSel, "startedAt">,
	t: TFunction,
): string {
	return review.startedAt === undefined
		? t("runReview.title")
		: t("runReview.titleAt", { time: formatShortDateTime(review.startedAt) });
}
