/**
 * 每个都带文字的标签条：按实际字宽摆，不缩小、不截断；放不下的收进末尾的「更多」，正在看的那个总在外面。
 * 一份看不见的副本量每个标签的宽度，窗口缩放、换语言、换字号时重新量。
 */
import {
	type ReactNode,
	useCallback,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { focusKeys } from "../../lib/roving";
import { Icon, type IconName } from "./icons";
import { Menu, type MenuItem } from "./primitives";

export interface FitTab<T extends string> {
	id: T;
	label: string;
	icon: IconName;
	/** 右上角的提醒点（自带绝对定位） */
	dot?: ReactNode;
}

const GAP = 1;
const MORE = "more";

/**
 * 放得下的标签，保持 `tabs` 里的顺序。`rank` 是留下的先后（不在里面的排最后）；`at` 不在留下的里面时换掉最后一个。
 * `width(id)` 给每个标签的宽度，`more` 是「更多」的宽度。
 */
export function fitTabs<T extends string>(
	tabs: readonly T[],
	rank: readonly T[],
	at: T,
	avail: number,
	width: (id: T) => number,
	more: number,
): T[] {
	const total = (ids: readonly T[]) =>
		ids.reduce((sum, id) => sum + width(id) + GAP, -GAP);
	if (total(tabs) <= avail) return [...tabs];
	const order = tabs.toSorted((a, b) => place(rank, a) - place(rank, b));
	for (let n = tabs.length - 1; n > 1; n--) {
		const keep = order.slice(0, n);
		if (!keep.includes(at)) keep[n - 1] = at;
		if (total(keep) + GAP + more <= avail)
			return tabs.filter((id) => keep.includes(id));
	}
	return [at];
}

function place<T>(rank: readonly T[], id: T): number {
	const i = rank.indexOf(id);
	return i < 0 ? rank.length : i;
}

const CELL = {
	stacked:
		"flex min-h-12 max-w-24 flex-col items-center justify-center gap-[3px] rounded-[11px] px-[5px] py-1 text-2xs leading-[13px]",
	inline: "inline-flex h-7 items-center gap-1.5 rounded-full px-2.5 text-xs",
};

export function FitTabs<T extends string>({
	tabs,
	rank,
	at,
	onSelect,
	label,
	moreItems,
	stacked = false,
	reserve = 0,
	testId,
}: {
	tabs: readonly FitTab<T>[];
	/** 放不下时先留哪些 */
	rank: readonly T[];
	at: T;
	onSelect: (id: T) => void;
	label: string;
	/** 「更多」里的菜单项 */
	moreItems: (rest: readonly T[]) => MenuItem[];
	/** 图标在上、文字在下 */
	stacked?: boolean;
	/** 旁边此刻没显示、换个标签就会出现的按钮宽度：按它在时算，免得换标签时忽多忽少 */
	reserve?: number;
	testId?: string;
}): ReactNode {
	const { t } = useTranslation();
	const box = useRef<HTMLDivElement>(null);
	const probe = useRef<HTMLDivElement>(null);
	const list = useRef<HTMLDivElement>(null);
	const plate = useRef<HTMLSpanElement>(null);
	const placed = useRef(false);
	const ids = tabs.map((x) => x.id).join();
	// 标签换了一批、还没重新量时全放在外面
	const [fit, setFit] = useState({ ids, keep: ids });
	const kept = fit.ids === ids ? fit.keep : ids;

	const measure = useCallback(() => {
		// 藏着（display:none）时量不出来，露出来会再量
		if (!box.current?.clientWidth || !probe.current) return;
		const w = new Map<string, number>();
		for (const el of probe.current.children)
			if (el instanceof HTMLElement)
				w.set(el.dataset.fit ?? "", el.offsetWidth);
		const keep = fitTabs(
			ids.split(",") as T[],
			rank,
			at,
			box.current.clientWidth - reserve,
			(id) => w.get(id) ?? 0,
			w.get(MORE) ?? 0,
		).join();
		setFit((was) =>
			was.ids === ids && was.keep === keep ? was : { ids, keep },
		);
	}, [ids, rank, at, reserve]);
	useLayoutEffect(() => {
		measure();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(measure);
		for (const el of [box.current, probe.current]) if (el) ro.observe(el);
		return () => ro.disconnect();
	}, [measure]);

	// 滑动底板：首次定位与尺寸变化直接到位，只有切换标签时滑动
	// biome-ignore lint/correctness/useExhaustiveDependencies: 选中的与留在外面的变了，按钮位置跟着变
	useLayoutEffect(() => {
		const root = list.current;
		if (!root) return;
		const put = (animate: boolean) => {
			const el = root.querySelector<HTMLElement>("[aria-selected=true]");
			const p = plate.current;
			if (!el || !p) return;
			p.style.transitionDuration = animate ? "" : "0ms";
			p.style.translate = `${el.offsetLeft}px`;
			p.style.width = `${el.offsetWidth}px`;
			p.style.opacity = "1";
		};
		put(placed.current);
		placed.current = true;
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(() => put(false));
		for (const el of root.querySelectorAll("[role=tab]")) ro.observe(el);
		return () => ro.disconnect();
	}, [at, kept]);

	const inside = new Set(kept.split(","));
	const shown = tabs.filter((x) => inside.has(x.id));
	const rest = tabs.filter((x) => !inside.has(x.id));
	const cell = `relative z-10 shrink-0 grow whitespace-nowrap font-medium transition-[background-color,color,scale] duration-150 active:scale-[.97] ${stacked ? CELL.stacked : `${CELL.inline} grow-0`}`;
	const face = (icon: IconName, text: string, dot?: ReactNode, on = false) => (
		<>
			<span className="relative inline-flex">
				<Icon
					name={icon}
					size={stacked ? 18 : 14}
					weight={stacked && on ? "fill" : undefined}
					aria-hidden
				/>
				{dot}
			</span>
			<span>{text}</span>
		</>
	);
	return (
		<div
			ref={box}
			data-testid={testId}
			className="focus-inset relative flex min-w-0 flex-1 items-center gap-px"
		>
			<div
				ref={probe}
				aria-hidden
				className="pointer-events-none invisible absolute top-0 left-0 flex h-0 w-max overflow-hidden"
			>
				{tabs.map((x) => (
					<span key={x.id} data-fit={x.id} className={`${cell} grow-0`}>
						{face(x.icon, x.label)}
					</span>
				))}
				<span data-fit={MORE} className={`${cell} grow-0`}>
					{face("more", t("rightPanel.more"))}
				</span>
			</div>
			<div
				ref={list}
				role="tablist"
				aria-label={label}
				onKeyDown={focusKeys}
				className={`relative flex items-stretch gap-px ${stacked ? "grow" : ""}`}
			>
				<span
					ref={plate}
					aria-hidden
					className={`absolute inset-y-0 left-0 opacity-0 transition-[translate,width] duration-[220ms] ease-[cubic-bezier(0.22,0.9,0.3,1)] motion-reduce:transition-none ${stacked ? "rounded-[11px] bg-active" : "rounded-full bg-hover shadow-xs ring-1 ring-border"}`}
				/>
				{shown.map((x) => (
					<button
						key={x.id}
						type="button"
						role="tab"
						aria-selected={x.id === at}
						data-panel-tab={x.id}
						className={`${cell} ${x.id === at ? "text-fg" : "text-muted hover:bg-hover/60 hover:text-fg"}`}
						onClick={() => onSelect(x.id)}
					>
						{face(x.icon, x.label, x.dot, x.id === at)}
					</button>
				))}
			</div>
			{rest.length > 0 && (
				<Menu
					items={moreItems(rest.map((x) => x.id))}
					trigger={(p) => (
						<button
							type="button"
							data-testid="more-tabs"
							className={`${cell} grow-0 text-muted hover:bg-hover/60 hover:text-fg aria-expanded:bg-hover aria-expanded:text-fg`}
							{...p}
						>
							{face("more", t("rightPanel.more"), rest.find((x) => x.dot)?.dot)}
						</button>
					)}
				/>
			)}
		</div>
	);
}
