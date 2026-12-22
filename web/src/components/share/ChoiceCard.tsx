/** 单选卡片：单选钮 + 标题 + 一行说明。分享方式、导出格式与导出范围共用。 */
import type { ReactNode } from "react";
import { Icon, type IconName } from "../ui/icons";
import { Radio } from "../ui/primitives";

export function ChoiceCard({
	name,
	checked,
	onSelect,
	icon,
	label,
	hint,
	disabled = false,
}: {
	/** 同一组单选共用的名字 */
	name: string;
	checked: boolean;
	onSelect: () => void;
	icon?: IconName;
	label: string;
	hint: string;
	disabled?: boolean;
}): ReactNode {
	return (
		// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Radio 组件（内含原生 input）
		<label
			className={`flex gap-3 rounded-lg border p-3 transition-colors duration-150 ${disabled ? "cursor-default opacity-50" : "cursor-pointer"} ${checked ? "border-accent bg-accent-soft" : `border-border bg-panel/60 ${disabled ? "" : "hover:bg-hover"}`}`}
		>
			<Radio
				name={name}
				checked={checked}
				disabled={disabled}
				onChange={onSelect}
				className="mt-0.5"
			/>
			<span className="min-w-0">
				<span className="flex items-center gap-1.5 font-medium text-sm">
					{icon && (
						<Icon name={icon} size={14} aria-hidden className="text-faint" />
					)}
					{label}
				</span>
				<span className="block text-muted text-xs">{hint}</span>
			</span>
		</label>
	);
}
