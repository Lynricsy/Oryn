/** 按天分组的标题：今天 / 昨天 / 日期，加星期。 */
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
	return (key) => {
		const [y = 0, m = 1, d = 1] = key.split("-").map(Number);
		const at = new Date(y, m - 1, d);
		const date = new Intl.DateTimeFormat(i18n.language, {
			month: "long",
			day: "numeric",
			...(y === today.getFullYear() ? {} : { year: "numeric" }),
		}).format(at);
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
			weekday: new Intl.DateTimeFormat(i18n.language, {
				weekday: "short",
			}).format(at),
		};
	};
}
