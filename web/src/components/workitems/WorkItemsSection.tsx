/**
 * Bot 主线右栏的「进行中」（M49 事项）：在做的（working + waiting）每件一行（两行以内，见 `WorkItemRow`），先显示 5 件，
 * 其余点「再显示 N 个」就地展开；计划的、已关闭的各折成一行入口，点开就地列出。一件都没有（或还在读）时整段不显示，
 * 读失败时一句错误。新建事项在右栏页头的「…」菜单里。不列 worker（派出的线程在侧栏「它派出的」里）。
 * 巡视对某件在做事项的建议（链接 `/items/N`）由调用方按编号传进来，挂在那一行上（`onSuggestion`）。分组规则见 `work-item-view.ts`。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useWorkItems, type WorkItem } from "../../api/workitem-queries";
import type { AttentionWaiting } from "../../lib/attention";
import { SIDE_ROW, SideHeading, SideIcon } from "../assistant/side-parts";
import { Icon } from "../ui/icons";
import { ErrorText } from "../ui/primitives";
import { WorkItemRow } from "./WorkItemRow";
import { groupWorkItems } from "./work-item-view";

/** 在做的先显示的件数。 */
export const GROUP_PREVIEW = 5;

/** 计划的 / 已关闭的：一行入口（「计划中 3」），点开就地列出。 */
function Folded({
	group,
	items,
	more,
	now,
	waiting,
}: {
	group: "planned" | "closed";
	items: readonly WorkItem[];
	/** 服务端还有更多（只读了第一页） */
	more: boolean;
	now: number;
	waiting: readonly AttentionWaiting[];
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	return (
		<li data-work-item-group={group}>
			<button
				type="button"
				aria-expanded={open}
				className={`${SIDE_ROW} text-muted hover:text-fg`}
				onClick={() => setOpen(!open)}
			>
				<SideIcon>
					<Icon
						name={group === "planned" ? "list" : "archive"}
						size={13}
						aria-hidden
					/>
				</SideIcon>
				<span className="min-w-0 flex-1 truncate text-[13px] leading-5">
					{t(`workItems.group.${group}`)}
				</span>
				<span className="shrink-0 text-2xs text-faint leading-5 tabular-nums">
					{more ? `${items.length}+` : items.length}
				</span>
				<Icon
					name={open ? "chevronDown" : "chevronRight"}
					size={12}
					aria-hidden
					className="mt-1 shrink-0 text-faint"
				/>
			</button>
			{open && (
				<ul className="m-0 flex list-none flex-col p-0 pl-3">
					{items.map((it) => (
						<WorkItemRow key={it.id} item={it} now={now} waiting={waiting} />
					))}
				</ul>
			)}
		</li>
	);
}

export function WorkItemsSection({
	botId,
	now,
	waiting,
	suggestions,
}: {
	botId: string;
	now: number;
	/** 这个 Bot 的等你项（「在等你」退成深链时用） */
	waiting: readonly AttentionWaiting[];
	/** 事项编号 → 打开对它的建议 */
	suggestions?: ReadonlyMap<number, () => void>;
}): ReactNode {
	const { t } = useTranslation();
	const open = useWorkItems(botId, "open");
	const closed = useWorkItems(botId, "closed");
	const [all, setAll] = useState(false);
	const groups = useMemo(
		() => groupWorkItems(open.data?.items ?? [], closed.data?.items ?? []),
		[open.data, closed.data],
	);
	// 在等你的在前，其次是挂着建议的（巡视觉得该看一眼了），其余保持最近活动的顺序
	const active = useMemo(
		() =>
			groups.active.toSorted(
				(a, b) =>
					Number(b.needsYou) - Number(a.needsYou) ||
					Number(suggestions?.has(b.number) ?? false) -
						Number(suggestions?.has(a.number) ?? false),
			),
		[groups.active, suggestions],
	);
	const error = open.error ?? closed.error;
	if (error)
		return (
			<section data-testid="bot-side-items" className="flex flex-col gap-0.5">
				<SideHeading>{t("botSide.inProgress")}</SideHeading>
				<div className="px-3">
					<ErrorText error={error} />
				</div>
			</section>
		);
	if (
		open.isPending ||
		closed.isPending ||
		groups.active.length + groups.planned.length + groups.closed.length === 0
	)
		return null;
	// 只有读满一页时才可能还有；open 一页里两组混在一起，分不出是哪组的，两组都标
	const openMore = open.data?.nextCursor !== undefined;
	const shown = all ? active : active.slice(0, GROUP_PREVIEW);
	const rest = active.length - shown.length;
	return (
		<section data-testid="bot-side-items" className="flex flex-col gap-0.5">
			<SideHeading count={active.length}>{t("botSide.inProgress")}</SideHeading>
			<ul className="m-0 flex list-none flex-col p-0">
				{shown.map((it) => (
					<WorkItemRow
						key={it.id}
						item={it}
						now={now}
						waiting={waiting}
						onSuggestion={suggestions?.get(it.number)}
					/>
				))}
				{rest > 0 && (
					<li>
						<button
							type="button"
							data-work-item-more=""
							className={`${SIDE_ROW} text-muted text-xs hover:text-fg`}
							onClick={() => setAll(true)}
						>
							<SideIcon>
								<Icon name="chevronDown" size={12} aria-hidden />
							</SideIcon>
							<span className="leading-5">
								{t("workItems.showMore", { count: rest })}
							</span>
						</button>
					</li>
				)}
				{groups.planned.length > 0 && (
					<Folded
						group="planned"
						items={groups.planned}
						more={openMore}
						now={now}
						waiting={waiting}
					/>
				)}
				{groups.closed.length > 0 && (
					<Folded
						group="closed"
						items={groups.closed}
						more={closed.data?.nextCursor !== undefined}
						now={now}
						waiting={waiting}
					/>
				)}
			</ul>
		</section>
	);
}
