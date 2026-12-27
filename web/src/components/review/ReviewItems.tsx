/** 检查列出的意见：要改什么、在哪、后来改了没有。转录里的退回卡与右栏的检查过程共用。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Fate, ReviewItem } from "../../lib/review";
import { useBreakpoint } from "../../lib/viewport";
import { uiStore } from "../../state/ui";
import { Icon } from "../ui/icons";
import { Spinner } from "../ui/primitives";

const FATE_INK: Record<Fate, string> = {
	open: "",
	doing: "text-muted",
	rechecking: "text-muted",
	changed: "text-muted",
	fixed: "text-ok",
	still: "text-warn-ink",
};

function FateIcon({ fate }: { fate: Fate }): ReactNode {
	if (fate === "doing" || fate === "rechecking")
		return (
			<span className="mt-[3.5px] inline-flex shrink-0 text-muted">
				<Spinner size={13} />
			</span>
		);
	const done = fate === "fixed";
	return (
		<Icon
			name={done ? "checkCircle" : fate === "changed" ? "check" : "circle"}
			weight={done ? "fill" : "regular"}
			size={16}
			className={`mt-0.5 shrink-0 ${done ? "text-ok" : fate === "changed" ? "text-muted" : "text-warn"}`}
		/>
	);
}

export function ReviewItems({
	threadId,
	items,
	fates,
	narrow = false,
	still = false,
}: {
	threadId: string;
	items: readonly ReviewItem[];
	fates: readonly Fate[];
	/** 右栏里：位置另起一行 */
	narrow?: boolean;
	/** 分享页：点不开文件 */
	still?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const phone = useBreakpoint() === "compact";
	const stacked = phone || narrow;
	return (
		<ul className="divide-y divide-border/70">
			{items.map((it, k) => {
				const fate = fates[k] ?? "open";
				const word = fate !== "open" && t(`crosscheck.fate.${fate}`);
				const loc = it.path && `${it.path}${it.line ? `:${it.line}` : ""}`;
				const base = loc?.slice(loc.lastIndexOf("/") + 1);
				const open = () =>
					it.path && uiStore.getState().openFile(threadId, it.path, it.line);
				return (
					// 意见没有 id；一遍检查的意见不会再变
					// biome-ignore lint/suspicious/noArrayIndexKey: 见上
					<li key={k}>
						<button
							type="button"
							disabled={!loc || still}
							onClick={open}
							title={loc}
							className="flex w-full items-start gap-2.5 px-3.5 py-2 text-left transition-colors hover:bg-hover disabled:hover:bg-transparent"
						>
							<FateIcon fate={fate} />
							<span className="min-w-0 flex-1">
								<span className="flex flex-wrap items-baseline gap-x-2">
									<span
										className={`font-medium text-[13.5px] leading-5 [overflow-wrap:anywhere] ${fate === "fixed" ? "text-muted" : "text-fg"}`}
									>
										{it.title}
									</span>
									{stacked && word && (
										<span className={`text-xs ${FATE_INK[fate]}`}>{word}</span>
									)}
								</span>
								<span className="block text-muted text-xs leading-[18px] [overflow-wrap:anywhere]">
									{it.detail}
								</span>
								{stacked && base && (
									<span className="mt-0.5 block truncate font-mono text-2xs text-faint">
										{base}
									</span>
								)}
							</span>
							{!stacked && word && (
								<span className={`shrink-0 pt-px text-xs ${FATE_INK[fate]}`}>
									{word}
								</span>
							)}
							{!stacked && base && (
								<span className="max-w-48 shrink-0 truncate pt-px font-mono text-2xs text-faint leading-5">
									{base}
								</span>
							)}
						</button>
					</li>
				);
			})}
		</ul>
	);
}
