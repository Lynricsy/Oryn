/** 设置里的一行：左边是名字（细节进小问号，要留在外面的一句写在下面），右边是控件。控件宽的用 `stack`，窄屏时换到下一行。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { InfoTip } from "../ui/InfoTip";

export function SettingRow({
	title,
	badge,
	tip,
	note,
	stack = false,
	children,
}: {
	title: string;
	/** 名字后面的状态标签 */
	badge?: ReactNode;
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
					{badge}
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

/** 一张卡里的一组设置：上面一条线、一个小标题，行与行之间的线由 `SettingRow` 自己画。 */
export function SettingGroup({
	title,
	badge,
	tip,
	note,
	action,
	children,
}: {
	title: string;
	/** 标题后面的状态标签 */
	badge?: ReactNode;
	tip?: ReactNode;
	note?: ReactNode;
	/** 标题右边的按钮 */
	action?: ReactNode;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<section aria-label={title} className="border-border border-t pt-3">
			<div className="flex items-center gap-1.5">
				<h4 className="font-medium text-muted text-xs">{title}</h4>
				{badge}
				{tip && (
					<InfoTip label={t("settingRow.about", { title })}>{tip}</InfoTip>
				)}
				{action && <span className="ml-auto shrink-0">{action}</span>}
			</div>
			{note && <p className="pt-1 text-muted text-xs">{note}</p>}
			<div>{children}</div>
		</section>
	);
}
