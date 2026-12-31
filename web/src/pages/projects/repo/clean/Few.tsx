/** 列表很长时先露前几个，点一下就地全部露出来；只多一个时直接露出来。 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";

const FEW = 5;

export function Few<T>({
	items,
	className,
	children,
}: {
	items: readonly T[];
	/** 「再看」那一行的外边距：和各行的文字对齐 */
	className?: string;
	children: (item: T) => ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const [all, setAll] = useState(false);
	const rest = items.length - FEW;
	if (all || rest <= 1) return items.map(children);
	return (
		<>
			{items.slice(0, FEW).map(children)}
			<li className={className}>
				<button
					type="button"
					onClick={() => setAll(true)}
					className="-ml-1.5 flex min-h-8 items-center rounded-md px-1.5 text-accent-ink text-xs transition-colors duration-150 hover:bg-hover active:bg-active pointer-coarse:min-h-11"
				>
					{t("projectRepo.clean.more", { count: rest })}
				</button>
			</li>
		</>
	);
}
