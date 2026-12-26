/** 设置页每一页的页头：分组颜色的图标、大标题、一句说明，分成几块的页再带标签。 */
import type { CSSProperties, ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { Icon, type IconName } from "../../components/ui/icons";
import {
	SETTINGS_TABS,
	type SettingsSection,
	type SettingsTab,
	settingsEntry,
} from "./registry";

/** 分组颜色的图标块；颜色只帮着认分组，旁边总有文字。 */
export function HueTile({
	icon,
	hue,
	size,
}: {
	icon: IconName;
	hue: string;
	size: "sm" | "md" | "lg";
}): ReactNode {
	const [box, glyph] = {
		sm: ["h-[22px] w-[22px] rounded-xs", 14],
		md: ["h-[30px] w-[30px] rounded-sm", 18],
		lg: ["h-11 w-11 rounded-md", 26],
	}[size] as [string, number];
	return (
		<span
			aria-hidden
			className={`hue-tile grid shrink-0 place-items-center ${box}`}
			style={{ "--hue": hue } as CSSProperties}
		>
			<Icon name={icon} size={glyph} />
		</span>
	);
}

export function SettingsHead({
	section,
	tab,
	titled,
}: {
	section: SettingsSection;
	/** 当前标签（`SettingsTab.at`） */
	tab: string;
	/** 带图标与大标题；iOS 悬浮页头里已有时只留说明与标签 */
	titled: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const { icon, hue } = settingsEntry(section);
	const tabs: readonly SettingsTab[] | undefined = SETTINGS_TABS[section];
	const scope =
		section === "appearance" || section === "mcp"
			? t(`settings.scope.${section}`)
			: section === "bots" && tab === "/defaults"
				? t("settings.scope.botDefaults")
				: null;
	return (
		<header className="flex flex-col gap-4">
			<div className="flex items-start gap-3.5">
				{titled && <HueTile icon={icon} hue={hue} size="lg" />}
				<div className="flex min-w-0 flex-1 flex-col gap-0.5">
					{(titled || scope) && (
						<div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
							{titled && (
								<h1 className="font-semibold text-2xl text-fg">
									{t(`settings.${section}`)}
								</h1>
							)}
							{scope && (
								<span className="rounded-full bg-accent-soft px-2.5 py-0.5 text-fg text-xs">
									{scope}
								</span>
							)}
						</div>
					)}
					<p className="text-pretty text-muted text-sm">
						{t(`settings.desc.${section}`)}
					</p>
				</div>
			</div>
			{tabs && (
				<nav
					aria-label={t(`settings.${section}`)}
					className="inline-flex w-fit max-w-full rounded-full border border-border bg-inset p-0.5"
				>
					{tabs.map(({ at, labelKey }) => (
						<Link
							key={at}
							to={`/settings/${section}${at}`}
							aria-current={at === tab ? "page" : undefined}
							className={`tap inline-flex h-8 items-center rounded-full px-4 font-medium text-[13px] transition-[background-color,color,box-shadow] duration-150 ${at === tab ? "bg-panel text-fg shadow-xs ring-1 ring-border" : "text-muted hover:text-fg"}`}
						>
							{t(labelKey)}
						</Link>
					))}
				</nav>
			)}
		</header>
	);
}
