/**
 * 分段选择器：灰槽里一块白色滑块（`tabClass` 的约定），用于「点一下筛选 / 换一种看法」。放不下时横向滚动。
 */
import type { ReactNode } from "react";
import { tabClass } from "./primitives";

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
					className={`${tabClass(value === o)} h-6 ${value === o ? "bg-panel shadow-xs" : ""}`}
				>
					{text(o)}
				</button>
			))}
		</div>
	);
}
