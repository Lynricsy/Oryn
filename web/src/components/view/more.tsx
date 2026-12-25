/** 数据块很长时先画一部分：几百行一次画完要上百毫秒，下方写明总数，点一下全部显示。 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";

/** 一个数据块先画的条数。 */
export const FIRST_ITEMS = 100;

/** 共 `total` 条时此刻画多少条，以及下方的总数与「全部显示」（不超过 `FIRST_ITEMS` 条时没有）。 */
export function useFirstItems(
	total: number,
	unit: "rows" | "items",
): { limit: number; note: ReactNode } {
	const { t } = useTranslation();
	const [all, setAll] = useState(false);
	if (total <= FIRST_ITEMS) return { limit: total, note: null };
	return {
		limit: all ? total : FIRST_ITEMS,
		note: (
			<p className="m-0 flex flex-wrap items-center gap-x-2 text-muted text-xs tabular-nums">
				{all
					? t(`view.block.more.${unit}`, { total })
					: t(`view.block.more.${unit}Partial`, { total, shown: FIRST_ITEMS })}
				{!all && (
					<button
						type="button"
						className="rounded-xs py-1 font-medium text-accent hover:underline"
						onClick={() => setAll(true)}
					>
						{t("view.block.more.showAll")}
					</button>
				)}
			</p>
		),
	};
}
