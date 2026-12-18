/** 应用里的 Markdown 部件文案：取自 i18next 的 `markdown.*`，界面语言切换时跟着变。 */
import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import type { MarkdownText } from "./text";

export function useAppMarkdownText(): MarkdownText {
	const { t } = useTranslation();
	return useMemo(
		() => ({
			directive: (name) => t(`markdown.${name}`, { defaultValue: name }),
			tab: (n) => t("markdown.tab", { n }),
			tag: (name) => t(`markdown.${name}`, { defaultValue: name }),
			tagHint: t("markdown.inferenceHint"),
			expandCode: (count) => t("markdown.expandCode", { count }),
			collapseCode: t("markdown.collapseCode"),
			anchor: t("markdown.anchor"),
			footnotes: t("markdown.footnotes"),
			footnoteBack: t("markdown.footnoteBack"),
		}),
		[t],
	);
}
