/**
 * 要删掉整个工作区或仓库：哪个目录、在哪台机器。收件箱、快速作答、对话和 Bot 侧栏的审批卡共用。
 * 认不出写法时照 Core 的原句显示。
 */
import type { TFunction } from "i18next";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type {
	DeletionMachine,
	WorkspaceDeletion,
} from "../../lib/workspace-deletion";
import { Icon } from "../ui/icons";

export function WorkspaceDeletionNote({
	wipe,
	backup = true,
}: {
	wipe: WorkspaceDeletion;
	/** 写不写「没有备份」；卡上另有一行写后果时不重复 */
	backup?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const { dirs, machine } = wipe;
	if (!machine)
		return (
			<p
				data-approval-wipe=""
				className="m-0 rounded-md bg-err/7 px-3.5 py-3 font-medium text-fg text-sm leading-relaxed ring-1 ring-err/25 ring-inset [overflow-wrap:anywhere]"
			>
				{wipe.text}
			</p>
		);
	const on = machineName(machine, t);
	return (
		<div
			data-approval-wipe=""
			className="overflow-hidden rounded-md bg-err/7 ring-1 ring-err/25 ring-inset"
		>
			<ul
				aria-label={t("ui.approval.wipe.dirs")}
				className="m-0 flex list-none flex-col gap-3 px-3.5 py-3"
			>
				{dirs.map((dir) => {
					const at = dir.replace(/\/+$/, "").lastIndexOf("/") + 1;
					return (
						<li key={dir} className="flex min-w-0 items-center gap-3">
							<span
								aria-hidden
								className="grid h-9 w-9 shrink-0 place-items-center rounded-sm bg-err/13 text-err"
							>
								<Icon name="folder" size={18} />
							</span>
							{/* 上级在前、名字在后，合起来就是完整路径 */}
							<span className="flex min-w-0 flex-col font-mono [overflow-wrap:anywhere]">
								<span className="text-muted text-xs leading-snug">
									{dir.slice(0, at)}
								</span>
								<span className="font-semibold text-base text-fg leading-snug">
									{dir.slice(at)}
								</span>
							</span>
						</li>
					);
				})}
			</ul>
			<div className="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-1 border-err/15 border-t px-3.5 py-2 text-sm">
				<span
					data-approval-machine={machine.is}
					className="flex min-w-0 items-center gap-2"
				>
					<Icon
						name={machine.is === "runner" ? "device" : "monitor"}
						size={15}
						aria-hidden
						className="shrink-0 text-muted"
					/>
					<span className="flex min-w-0 flex-wrap items-baseline gap-x-2">
						<span className="font-medium text-fg">{on.kind}</span>
						{on.name && (
							<span className="min-w-0 font-mono text-muted text-xs [overflow-wrap:anywhere]">
								{on.name}
							</span>
						)}
					</span>
				</span>
				{backup && (
					<span
						className={`font-medium text-err text-xs ${wipe.unsure ? "sm:ml-auto" : "ml-auto"}`}
					>
						{wipeNote(wipe, t)}
					</span>
				)}
			</div>
		</div>
	);
}

function machineName(
	m: DeletionMachine,
	t: TFunction,
): { kind: string; name?: string } {
	switch (m.is) {
		case "runner":
			return { kind: "Runner", name: m.name };
		case "own":
			return { kind: t("ui.approval.wipe.own"), name: m.name };
		case "other":
			return { kind: m.name };
		default:
			return { kind: t(`ui.approval.wipe.${m.is}`) };
	}
}

/** 后果那句。 */
export function wipeNote(wipe: WorkspaceDeletion, t: TFunction): string {
	return t(
		wipe.unsure
			? "ui.approval.wipe.noBackupUnsure"
			: "ui.approval.wipe.noBackup",
	);
}
