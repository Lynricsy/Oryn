/**
 * 主线的提醒（M19；M48 起从 Bot 主线右栏「接下来」打开）：主线上的线程内定时（可有多条，按名字区分），含已暂停的。
 * 每行可启停、编辑、删除（删除先确认，再 `DELETE schedules/{id}`）；「新建」打开定时对话框（目标是主线，名称必填）。
 * 编辑时先收起这个列表，定时对话框关掉后再回来。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { type Schedule, useSchedules } from "../../api/schedule-queries";
import { ScheduleDialog } from "../schedule/ScheduleDialog";
import { ScheduleRow } from "../schedule/ScheduleRow";
import { Button, Dialog } from "../ui/primitives";
import { EmptyLine, LoadError, Skeleton } from "../ui/QueryState";
import { GroupList } from "../ui/workbench";

export function RemindersDialog({
	threadId,
	onClose,
}: {
	threadId: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const schedules = useSchedules({ thread: threadId });
	const [editing, setEditing] = useState<Schedule | "new" | null>(null);
	const list = schedules.data?.schedules ?? [];
	return (
		<>
			<Dialog
				open={editing === null}
				wide
				onClose={onClose}
				title={t("mainline.reminders.title")}
				footer={
					<>
						<Button onClick={onClose}>{t("common.close")}</Button>
						<Button
							variant="primary"
							icon="plus"
							onClick={() => setEditing("new")}
						>
							{t("mainline.reminders.new")}
						</Button>
					</>
				}
			>
				<div data-testid="main-reminders" className="flex flex-col gap-2">
					<p className="text-muted text-xs">{t("mainline.reminders.hint")}</p>
					{schedules.isPending && <Skeleton count={2} />}
					<LoadError query={schedules} />
					{schedules.data && list.length === 0 && (
						<EmptyLine>{t("mainline.reminders.empty")}</EmptyLine>
					)}
					{list.length > 0 && (
						<GroupList>
							{list.map((s) => (
								<ScheduleRow
									key={s.id}
									schedule={s}
									onEdit={() => setEditing(s)}
								/>
							))}
						</GroupList>
					)}
				</div>
			</Dialog>
			{editing !== null && (
				<ScheduleDialog
					{...(editing === "new" ? {} : { scheduleId: editing.id })}
					target={{ mode: "thread", threadId }}
					onClose={() => setEditing(null)}
				/>
			)}
		</>
	);
}
