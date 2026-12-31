/** 侧栏的分页条：一条底槽、一块滑动的底板。Bot、群聊、Space 三种栏共用；线程栏页签多，用 `ui/FitTabs`。 */
import type { ReactNode } from "react";
import { Icon, type IconName } from "../ui/icons";

export interface RailTab<T extends string> {
	id: T;
	label: string;
	icon: IconName;
	/** 有没看过的新内容 */
	news?: boolean;
	/** 有几件等你；0 不写 */
	count?: number;
}

export function RailTabs<T extends string>({
	label,
	tabs,
	at,
	onTab,
	labels = false,
}: {
	label: string;
	tabs: readonly RailTab<T>[];
	/** 选中第几个 */
	at: number;
	onTab: (tab: T) => void;
	/** 每个都带字；不给时只有选中的带 */
	labels?: boolean;
}): ReactNode {
	return (
		<div
			role="tablist"
			aria-label={label}
			className="rail-tabs"
			onKeyDown={(e) => {
				const d = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
				if (!d) return;
				e.preventDefault();
				const n = (at + d + tabs.length) % tabs.length;
				const next = tabs[n];
				if (next) onTab(next.id);
				e.currentTarget.querySelectorAll<HTMLElement>("[role=tab]")[n]?.focus();
			}}
		>
			<span
				aria-hidden
				className="rail-tabs-thumb"
				style={{
					width: `calc((100% - 6px) / ${tabs.length})`,
					transform: `translateX(${at * 100}%)`,
				}}
			/>
			{tabs.map((x, i) => (
				<button
					key={x.id}
					type="button"
					role="tab"
					aria-selected={i === at}
					aria-label={x.count ? `${x.label} ${x.count}` : x.label}
					title={x.label}
					tabIndex={i === at ? 0 : -1}
					data-rail-tab={x.id}
					onClick={() => onTab(x.id)}
				>
					<Icon name={x.icon} size={labels ? 16 : 18} aria-hidden />
					{(labels || i === at) && <span className="truncate">{x.label}</span>}
					{x.count ? (
						<span className="rail-tabs-count">
							{x.count > 99 ? "99+" : x.count}
						</span>
					) : null}
					{x.news && i !== at && <span className="rail-tabs-news" />}
				</button>
			))}
		</div>
	);
}
