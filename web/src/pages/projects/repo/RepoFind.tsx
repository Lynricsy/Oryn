/** 仓库各子页工具条右侧的搜索框：窄屏占满一行。Esc 清空。 */
import type { ReactNode } from "react";
import { Icon } from "../../../components/ui/icons";
import { isImeKeyEvent } from "../../../lib/ime";

export function RepoFind({
	label,
	value,
	onChange,
	onEnter,
}: {
	label: string;
	value: string;
	onChange: (v: string) => void;
	onEnter?: () => void;
}): ReactNode {
	return (
		<label className="flex h-8 w-full items-center gap-2 rounded-md bg-inset px-2.5 text-sm focus-within:outline-2 focus-within:outline-[var(--ring)] sm:ml-auto sm:w-60">
			<Icon
				name="search"
				size={14}
				aria-hidden
				className="shrink-0 text-faint"
			/>
			<input
				type="search"
				data-testid="repo-find"
				aria-label={label}
				placeholder={label}
				spellCheck={false}
				autoCapitalize="off"
				autoCorrect="off"
				maxLength={200}
				value={value}
				onChange={(e) => onChange(e.target.value)}
				onKeyDown={(e) => {
					if (isImeKeyEvent(e.nativeEvent)) return;
					if (e.key === "Escape") onChange("");
					if (e.key === "Enter") onEnter?.();
				}}
				className="min-w-0 flex-1 bg-transparent text-fg outline-none placeholder:text-faint"
			/>
		</label>
	);
}
