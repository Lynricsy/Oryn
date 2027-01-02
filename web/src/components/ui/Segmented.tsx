/**
 * 分段选择器：灰槽里一块白色滑块（`tabClass` 的约定），用于「点一下筛选 / 换一种看法」。放不下时横向滚动。
 */
import type { ReactNode } from "react";
import { tabClass } from "./primitives";

/** 分段按钮里的一格；选中的浮在槽上。自己排版的分段（链接、带条数的）也用它，深浅两色才一致。 */
export const segmentClass = (on: boolean): string =>
	`${tabClass(on)} h-6 ${on ? "bg-[var(--segment-on)] shadow-xs" : ""}`;

export function Segmented<T extends string>({
	label,
	value,
	options,
	attr,
	text,
	onChange,
}: {
	label: string;
	value: T;
	options: readonly T[];
	/** 每个按钮上标自己是哪一项的 data 属性 */
	attr: `data-${string}`;
	text: (v: T) => ReactNode;
	onChange: (v: T) => void;
}): ReactNode {
	return (
		// biome-ignore lint/a11y/useSemanticElements: 分段按钮（aria-pressed），不是表单字段集
		<div
			role="group"
			aria-label={label}
			className="focus-inset flex min-w-0 items-center gap-0.5 overflow-x-auto rounded-full bg-inset p-0.5"
		>
			{options.map((o) => (
				<button
					key={o}
					type="button"
					{...{ [attr]: o }}
					aria-pressed={value === o}
					onClick={() => onChange(o)}
					className={segmentClass(value === o)}
				>
					{text(o)}
				</button>
			))}
		</div>
	);
}
