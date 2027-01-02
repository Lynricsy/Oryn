/** 设置里的一行：左边是名字（细节进小问号，要留在外面的一句写在下面），右边是控件。控件宽的用 `stack`，窄屏时换到下一行。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { InfoTip } from "../ui/InfoTip";

export function SettingRow({
	title,
	tip,
	note,
	stack = false,
	children,
}: {
	title: string;
	tip?: ReactNode;
	note?: ReactNode;
	stack?: boolean;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			className={`flex min-h-12 gap-x-4 gap-y-2 py-2 not-first:border-border not-first:border-t ${stack ? "flex-col justify-center sm:flex-row sm:items-center" : "items-center"}`}
		>
			<div className="flex min-w-0 flex-1 flex-col gap-0.5">
				<span className="flex items-center gap-1.5 font-medium text-sm">
					{title}
					{tip && (
						<InfoTip label={t("settingRow.about", { title })}>{tip}</InfoTip>
					)}
				</span>
				{note && <span className="text-muted text-xs">{note}</span>}
			</div>
			<div
				className={`flex min-w-0 items-center gap-2 ${stack ? "sm:shrink-0" : "shrink-0"}`}
			>
				{children}
			</div>
		</div>
	);
}
