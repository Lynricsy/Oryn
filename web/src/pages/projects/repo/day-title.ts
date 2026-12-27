/** 按天分组的标题：今天 / 昨天 / 日期，加星期。 */
import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useNow } from "../../../components/layout/pane-parts";
import { dayKey } from "../../../lib/format";

export interface DayTitle {
	/** 今天、昨天，其余是日期 */
	short: string;
	/** 总是日期 */
	date: string;
	weekday: string;
}

/** 参数是 `YYYY-MM-DD`（本地日期）。 */
export function useDayTitle(): (date: string) => DayTitle {
	const { t, i18n } = useTranslation();
	const now = useNow();
	const today = new Date(now);
	// 建格式化器很慢，一屏要用几百次
	const format = useMemo(() => {
		const date = { month: "long", day: "numeric" } as const;
		return {
			date: new Intl.DateTimeFormat(i18n.language, date),
			dateYear: new Intl.DateTimeFormat(i18n.language, {
				...date,
				year: "numeric",
			}),
			weekday: new Intl.DateTimeFormat(i18n.language, { weekday: "short" }),
		};
	}, [i18n.language]);
	return (key) => {
		const [y = 0, m = 1, d = 1] = key.split("-").map(Number);
		const at = new Date(y, m - 1, d);
		const date = (
			y === today.getFullYear() ? format.date : format.dateYear
		).format(at);
		const yesterday = dayKey(
			+new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1),
		);
		return {
			short:
				key === dayKey(now)
					? t("projectRepo.commits.today")
					: key === yesterday
						? t("projectRepo.commits.yesterday")
						: date,
			date,
			weekday: format.weekday.format(at),
		};
	};
}
