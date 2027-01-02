import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { PROJECT_GLYPHS } from "../../lib/glyphs";
import { ProjectBadge } from "../ui/data";
import { type FeaturedGlyphs, GlyphPicker } from "./GlyphPicker";

const FEATURED: FeaturedGlyphs = { icons: PROJECT_GLYPHS, emoji: [] };

/**
 * 项目与空间的图标：点徽标打开字形弹层（常用精选 + 完整目录，可模糊搜索）；弹层里的「自动」清空图标，
 * 之后由首个线程标题卡的图标自动填入（这条说明是「自动」按钮的悬停提示）。
 */
export function BadgeIconPicker({
	label,
	name,
	icon,
	onChange,
	hideLabel = false,
}: {
	label: string;
	name: string;
	icon?: string;
	onChange: (icon: string | undefined) => void;
	/** 和名字并排时不另写标题 */
	hideLabel?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div className="flex flex-col gap-1.5">
			{!hideLabel && (
				<span className="font-[550] text-[13px] text-fg">{label}</span>
			)}
			<GlyphPicker
				value={icon}
				featured={FEATURED}
				label={label}
				removeLabel={t("projects.iconAuto")}
				removeHint={t("projects.iconAutoHint")}
				onRemove={() => onChange(undefined)}
				onPick={(c) => onChange(c)}
				triggerClassName="rounded-md p-1 transition-colors duration-150 hover:bg-hover aria-expanded:bg-hover"
			>
				<ProjectBadge name={name || "?"} icon={icon} size={40} />
			</GlyphPicker>
		</div>
	);
}
