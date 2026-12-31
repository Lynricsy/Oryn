/** 删之前再确认一次：要删的分支列在里面，后果写在外面，怎么恢复放进小图标。没开始成的原因也留在这里。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { RepoBranch } from "../../../../api/repo-queries";
import { InfoTip } from "../../../../components/ui/InfoTip";
import { Icon } from "../../../../components/ui/icons";
import {
	Button,
	Dialog,
	describeError,
} from "../../../../components/ui/primitives";
import { BranchLine, type Faces } from "./CleanRow";

/** 确认要删的；`noThread` 是主人单独勾的、没有线程记录的 */
export interface Asked {
	branch: RepoBranch;
	noThread?: boolean;
}

export function CleanConfirm({
	open,
	asked,
	base,
	faces,
	pending,
	error,
	onClose,
	onConfirm,
}: {
	open: boolean;
	asked: readonly Asked[];
	base: string;
	faces: Faces;
	pending: boolean;
	error: unknown;
	onClose: () => void;
	onConfirm: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const count = asked.length;
	const loose = asked.filter((x) => x.noThread);
	const row = ({ branch: b }: Asked) => (
		<BranchLine
			key={b.name}
			branch={b}
			faces={faces}
			compact
			end={
				b.pull && (
					<span className="shrink-0 text-faint text-xs tabular-nums">
						#{b.pull.number}
					</span>
				)
			}
		/>
	);
	return (
		<Dialog
			open={open}
			onClose={pending ? undefined : onClose}
			title={t("projectRepo.clean.confirm.title", { count })}
			wrapTitle
			floating
			footer={
				<>
					<Button
						variant="ghost"
						autoFocus
						disabled={pending}
						className="max-sm:min-h-11 max-sm:flex-1 max-sm:bg-inset"
						onClick={onClose}
					>
						{t("common.cancel")}
					</Button>
					<Button
						variant="danger"
						icon="trash"
						data-testid="clean-confirm"
						className="max-sm:min-h-11 max-sm:flex-1"
						pending={pending}
						onClick={onConfirm}
					>
						{t("projectRepo.clean.confirm.action", { count })}
					</Button>
				</>
			}
		>
			<div className="flex flex-col gap-3">
				{/* 露出半行，看得出下面还有 */}
				<ul
					data-testid="clean-confirm-list"
					className="max-h-[17.25rem] overflow-y-auto overscroll-contain rounded-lg bg-inset p-1"
				>
					{asked.filter((x) => !x.noThread).map(row)}
					{loose.length > 0 && (
						<li className="px-2.5 pt-2 pb-1 text-muted text-xs">
							{t("projectRepo.clean.noThread.title")}{" "}
							<span className="text-faint tabular-nums">{loose.length}</span>
						</li>
					)}
					{loose.map(row)}
				</ul>
				<p className="flex items-center gap-1.5 text-muted text-sm">
					{t("projectRepo.clean.confirm.body", { base })}
					<InfoTip label={t("projectRepo.clean.confirm.tipLabel")}>
						{t("projectRepo.clean.confirm.tip")}
					</InfoTip>
				</p>
				{error != null && (
					<p role="alert" className="flex items-start gap-1.5 text-err text-sm">
						<Icon
							name="alert"
							size={14}
							aria-hidden
							className="mt-0.5 shrink-0"
						/>
						{describeError(error, t)}
					</p>
				)}
			</div>
		</Dialog>
	);
}
