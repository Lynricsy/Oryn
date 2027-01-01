/** 过程很长时，读到答复跟前也能收起来 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "../ui/icons";

export function FoldShutLine({ onShut }: { onShut: () => void }): ReactNode {
	const { t } = useTranslation();
	return (
		<button
			type="button"
			className="flex h-7 w-full min-w-0 items-center gap-2 rounded-md text-left text-[12.5px] text-faint transition-colors duration-150 hover:text-fg focus-visible:outline-2 focus-visible:outline-ring focus-visible:outline-offset-2 active:text-fg pointer-coarse:h-9"
			data-fold-shut=""
			onClick={onShut}
		>
			<Icon name="chevronUp" size={14} className="shrink-0" />
			{t("transcript.turnFold.shut")}
		</button>
	);
}
