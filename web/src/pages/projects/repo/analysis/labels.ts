import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useDayTitle } from "../day-title";
import type { Column, Range } from "./model";

/** 格子图列名的写法：完整的给提示和读屏，短的写在列头。 */
export function useColumnNames(range: Range): {
	full: (c: Column) => string;
	/** `fromEnd` 是离最后一列多远；这一列不写字时为空 */
	head: (
		c: Column,
		fromEnd: number,
	) => { day: string; week?: string } | undefined;
} {
	const { t, i18n } = useTranslation();
	const title = useDayTitle();
	const narrow = useMemo(
		() => new Intl.DateTimeFormat(i18n.language, { weekday: "narrow" }),
		[i18n.language],
	);
	return {
		full: (c) => {
			const d = title(c.key);
			return range === "h1"
				? t("projectRepo.analysis.week", { date: d.date })
				: `${d.date} ${d.weekday}`;
		},
		head: (c, fromEnd) => {
			const d = new Date(c.start);
			const short = `${d.getMonth() + 1}/${d.getDate()}`;
			if (range === "w3")
				return { day: String(d.getDate()), week: narrow.format(d) };
			if (range === "w6") return fromEnd % 7 === 0 ? { day: short } : undefined;
			return fromEnd % 2 === 0 ? { day: short } : undefined;
		},
	};
}
