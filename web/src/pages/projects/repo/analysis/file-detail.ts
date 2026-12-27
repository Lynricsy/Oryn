import { useTranslation } from "react-i18next";
import { formatCount } from "../../../../lib/format";
import { type Detail, useAnalysis } from "./context";
import type { Merge } from "./model";

/** 一个文件点开后的内容。 */
export function useFileDetail(): (path: string, merges: Merge[]) => Detail {
	const { t } = useTranslation();
	const { model, span } = useAnalysis();
	return (path, merges) => {
		const f = model.files.find((x) => x.path === path);
		const lines = f?.lines ?? -1;
		const fixes = merges.filter((m) => m.fix).length;
		const n = { count: merges.length, n: formatCount(merges.length), span };
		return {
			title: path,
			path,
			kind: lines < 0 ? "gone" : "file",
			facts: [
				lines < 0
					? t("projectRepo.analysis.gone")
					: t("projectRepo.analysis.lines", {
							count: lines,
							n: formatCount(lines),
						}),
				t("projectRepo.analysis.changed", n),
				...(fixes
					? [t("projectRepo.analysis.fixes", { count: fixes, n: fixes })]
					: []),
			],
			merges,
			...(lines < 0
				? {}
				: {
						ask: t("projectRepo.analysis.ask.file", {
							path,
							lines: formatCount(lines),
							span,
							n: merges.length,
							fixes,
						}),
					}),
		};
	};
}
