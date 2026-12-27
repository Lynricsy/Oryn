/** 手机上铺满一页的侧栏的页头：左上角返回对话，后面是这一页的名字。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ChromeLead, ChromeTail } from "../layout/WindowControls";
import { IconButton } from "../ui/primitives";

export function RailPageHead({
	onBack,
	children,
}: {
	onBack: () => void;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			data-window-drag=""
			className="flex h-12 shrink-0 items-center gap-1 border-border border-b px-2"
		>
			<ChromeLead />
			<IconButton
				icon="chevronLeft"
				size={18}
				label={t("rail.toChat")}
				data-testid="rail-to-chat"
				onClick={onBack}
			/>
			{children}
			<span className="flex-1" />
			<ChromeTail />
		</div>
	);
}
