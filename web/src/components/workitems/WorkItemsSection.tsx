/**
 * Bot 主线右栏的「事项」（M49，在「它的电脑」与「接下来」之间）：三组——在做的（working + waiting）、计划的、已关闭的。
 * 只有「在做的」默认展开；每组先显示 5 行，其余点「再显示 N 个」就地展开。标题行右侧「新建」；一件都没有时只有一句空态
 * 和「新建事项」。不列 worker（派出的线程在侧栏「它派出的」里）。行的规则见 `WorkItemRow`、分组规则见 `work-item-view.ts`。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useWorkItems, type WorkItem } from "../../api/workitem-queries";
import type { AttentionWaiting } from "../../lib/attention";
import { Icon } from "../ui/icons";
import { Button, ErrorText, Spinner } from "../ui/primitives";
import { useOpenWorkItem } from "./item-link";
import { WorkItemCreateDialog } from "./WorkItemCreateDialog";
import { WorkItemRow } from "./WorkItemRow";
import { groupWorkItems, type WorkItemGroups } from "./work-item-view";

/** 每组先显示的行数。 */
export const GROUP_PREVIEW = 5;

type GroupKey = keyof WorkItemGroups;

const GROUP_ORDER: GroupKey[] = ["active", "planned", "closed"];

function Group({
	group,
	items,
	more,
	now,
	waiting,
	defaultOpen,
}: {
	group: GroupKey;
	items: readonly WorkItem[];
	/** 服务端还有更多（只读了第一页） */
	more: boolean;
	now: number;
	waiting: readonly AttentionWaiting[];
	defaultOpen: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(defaultOpen);
	const [all, setAll] = useState(false);
	const shown = all ? items : items.slice(0, GROUP_PREVIEW);
	const rest = items.length - shown.length;
	return (
		<section data-work-item-group={group} className="flex flex-col">
			<h4 className="m-0 flex h-6 items-center px-3 font-medium text-2xs text-faint">
				{/* 箭头在标题之后、计数之前（守则：行首那一列留给状态点） */}
				<button
					type="button"
					aria-expanded={open}
					className="-mx-1 flex min-w-0 items-center gap-1 rounded-md px-1 py-0.5 transition-colors duration-150 hover:bg-hover hover:text-fg"
					onClick={() => setOpen(!open)}
				>
					<span className="truncate">{t(`workItems.group.${group}`)}</span>
					<Icon
						name={open ? "chevronDown" : "chevronRight"}
						size={11}
						aria-hidden
						className="shrink-0"
					/>
					<span className="shrink-0 tabular-nums">
						{more ? `${items.length}+` : items.length}
					</span>
				</button>
			</h4>
			{open && (
				<ul className="m-0 flex list-none flex-col p-0">
					{shown.map((it) => (
						<WorkItemRow key={it.id} item={it} now={now} waiting={waiting} />
					))}
					{rest > 0 && (
						<li>
							<button
								type="button"
								data-work-item-more=""
								className="flex w-full items-center gap-2 rounded-md px-3 py-1.5 text-left text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
								onClick={() => setAll(true)}
							>
								<span className="grid h-5 w-5 shrink-0 place-items-center">
									<Icon
										name="chevronDown"
										size={12}
										aria-hidden
										className="text-faint"
									/>
								</span>
								{t("workItems.showMore", { count: rest })}
							</button>
						</li>
					)}
				</ul>
			)}
		</section>
	);
}

export function WorkItemsSection({
	botId,
	now,
	waiting,
}: {
	botId: string;
	now: number;
	/** 这个 Bot 的等你项（「在等你」退成深链时用） */
	waiting: readonly AttentionWaiting[];
}): ReactNode {
	const { t } = useTranslation();
	const open = useWorkItems(botId, "open");
	const closed = useWorkItems(botId, "closed");
	const openItem = useOpenWorkItem();
	const [creating, setCreating] = useState(false);
	const groups = useMemo(
		() => groupWorkItems(open.data?.items ?? [], closed.data?.items ?? []),
		[open.data, closed.data],
	);
	const more: Record<GroupKey, boolean> = {
		// 只有读满一页时才可能还有；open 一页里两组混在一起，分不出是哪组的，两组都标
		active: open.data?.nextCursor !== undefined,
		planned: open.data?.nextCursor !== undefined,
		closed: closed.data?.nextCursor !== undefined,
	};
	const pending = open.isPending || closed.isPending;
	const error = open.error ?? closed.error;
	const empty =
		!pending && !error && GROUP_ORDER.every((g) => groups[g].length === 0);
	return (
		<section data-testid="bot-side-items" className="flex flex-col gap-1">
			{/* 与 BotSide 的小节标题同款 */}
			<h3 className="m-0 flex h-7 items-center gap-1.5 px-3 font-semibold text-muted text-xs">
				<span className="min-w-0 flex-1 truncate">{t("workItems.title")}</span>
				{!empty && !pending && (
					<Button size="sm" icon="plus" onClick={() => setCreating(true)}>
						{t("workItems.new")}
					</Button>
				)}
			</h3>
			{pending ? (
				<div className="px-3">
					<Spinner size={12} />
				</div>
			) : error ? (
				<div className="px-3">
					<ErrorText error={error} />
				</div>
			) : empty ? (
				<div
					data-testid="bot-side-items-empty"
					className="flex flex-col items-start gap-2 px-3"
				>
					<p className="m-0 text-faint text-xs">{t("workItems.empty")}</p>
					<Button size="sm" icon="plus" onClick={() => setCreating(true)}>
						{t("workItems.newLong")}
					</Button>
				</div>
			) : (
				<div className="flex flex-col gap-2">
					{GROUP_ORDER.map((g) =>
						groups[g].length > 0 ? (
							<Group
								key={g}
								group={g}
								items={groups[g]}
								more={more[g]}
								now={now}
								waiting={waiting}
								defaultOpen={g === "active"}
							/>
						) : null,
					)}
				</div>
			)}
			{creating && (
				<WorkItemCreateDialog
					botId={botId}
					onClose={() => setCreating(false)}
					onCreated={(it) => {
						setCreating(false);
						openItem(it.number);
					}}
				/>
			)}
		</section>
	);
}
