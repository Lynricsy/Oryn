/**
 * Space 侧栏的「定时」：`listSchedules?space=<id>`（本 Space 的「每次新建线程」定时，加上挂在本 Space 线程上的线程内定时）。
 * 点一行编辑，开关启停，其余操作在行尾菜单里；「新建定时」打开新建线程定时的对话框（项目预填 Space 的项目，`spaceId` 固定）。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { type Schedule, useSchedules } from "../../api/schedule-queries";
import type { Space } from "../../api/space-queries";
import { formatRelative } from "../../lib/format";
import { describeSchedule } from "../../lib/schedule";
import { BotTag } from "../assistant/bot-options";
import { RailEmpty, RailLoadError, RailRow, RailTile } from "../rail/parts";
import { ScheduleDialog } from "../schedule/ScheduleDialog";
import {
	editTarget,
	LAST_TONE,
	useScheduleActions,
	useScheduleTitle,
} from "../schedule/ScheduleRow";
import { InfoTag } from "../thread/info-parts";
import { Icon, type IconName } from "../ui/icons";
import { ErrorText, IconButton, Menu, Toggle } from "../ui/primitives";
import { Skeleton } from "../ui/QueryState";

function Mark({ icon, title }: { icon: IconName; title: string }): ReactNode {
	return (
		<span role="img" aria-label={title} title={title} className="shrink-0">
			<Icon name={icon} size={12} aria-hidden />
		</span>
	);
}

function SpaceScheduleRow({
	schedule: s,
	onEdit,
}: {
	schedule: Schedule;
	onEdit: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const title = useScheduleTitle(s);
	const { items, toggle, switching, error } = useScheduleActions(
		s,
		title,
		onEdit,
	);
	const last = s.lastRun?.status;
	return (
		<li data-schedule={s.id}>
			<div className="flex items-center gap-1.5 pr-2">
				<div className="min-w-0 flex-1">
					<RailRow
						pic={
							<RailTile
								icon={s.mode === "new_thread" ? "repeat" : "clock"}
								tone={s.enabled ? "neutral" : "faint"}
							/>
						}
						title={title}
						sub={
							<>
								<BotTag botId={s.botId} />
								<span className="truncate text-faint">
									{describeSchedule(s, t)}
									{s.nextRunAt !== undefined &&
										` · ${formatRelative(s.nextRunAt)}`}
								</span>
								{s.createdBy === "agent" && (
									<Mark icon="robot" title={t("automation.byAgent")} />
								)}
								{s.webhook && (
									<Mark icon="webhook" title={t("schedule.webhook.badge")} />
								)}
								{s.gate && <Mark icon="funnel" title={s.gate.command} />}
							</>
						}
						{...(s.enabled ? {} : { tone: "faint" as const })}
						onClick={onEdit}
					/>
				</div>
				{!s.enabled ? (
					<InfoTag>
						{s.pausedReason
							? t(`schedule.pausedReason.${s.pausedReason}`)
							: t("schedule.paused")}
					</InfoTag>
				) : (
					last && (
						<InfoTag tone={LAST_TONE[last]}>
							{t(`schedule.lastStatus.${last}`)}
						</InfoTag>
					)
				)}
				<Menu
					items={items}
					trigger={(p) => (
						<IconButton
							icon="more"
							box="xs"
							label={t("automation.menu", { name: title })}
							{...p}
						/>
					)}
				/>
				<Toggle
					hideLabel
					checked={s.enabled}
					busy={switching}
					onChange={toggle}
					label={t("automation.toggle", { name: title })}
				/>
			</div>
			<div className="px-2 empty:hidden">
				<ErrorText error={error} />
			</div>
		</li>
	);
}

export function SpaceSchedules({ space }: { space: Space }): ReactNode {
	const { t } = useTranslation();
	const schedules = useSchedules({ space: space.id });
	const [editing, setEditing] = useState<Schedule | "new" | null>(null);
	const list = schedules.data?.schedules;
	return (
		<section data-testid="space-schedules" aria-label={t("space.schedules")}>
			<RailLoadError queries={[schedules]} />
			{schedules.isPending && (
				<div className="px-4 pt-2">
					<Skeleton variant="rows" count={2} />
				</div>
			)}
			{list?.length === 0 && (
				<RailEmpty
					action={t("space.newSchedule")}
					onAction={() => setEditing("new")}
				>
					{t("space.noSchedules")}
				</RailEmpty>
			)}
			{list && list.length > 0 && (
				<div className="px-2">
					<ul className="m-0 list-none p-0">
						{list.map((s) => (
							<SpaceScheduleRow
								key={s.id}
								schedule={s}
								onEdit={() => setEditing(s)}
							/>
						))}
					</ul>
					<button
						type="button"
						className="mt-1 flex min-h-10 w-full items-center gap-2.5 rounded-md px-2 text-left text-muted text-sm transition-colors duration-150 hover:bg-hover hover:text-fg"
						onClick={() => setEditing("new")}
					>
						<span aria-hidden className="grid w-8 shrink-0 place-items-center">
							<Icon name="plus" size={16} />
						</span>
						{t("space.newSchedule")}
					</button>
				</div>
			)}
			{editing === "new" && (
				<ScheduleDialog
					target={{
						mode: "new_thread",
						projectId: space.projectId ?? null,
						spaceId: space.id,
					}}
					onClose={() => setEditing(null)}
				/>
			)}
			{editing && editing !== "new" && (
				<ScheduleDialog
					scheduleId={editing.id}
					target={editTarget(editing)}
					onClose={() => setEditing(null)}
				/>
			)}
		</section>
	);
}
