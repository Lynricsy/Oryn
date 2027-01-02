/**
 * `confirmAction` 的宿主：用通用 Dialog 渲染当前确认请求。标题是问句、可换行；有图时图在标题下面；正文是后果说明；
 * 页脚「取消」与动作按钮，初始焦点在「取消」（误按 Enter 不会执行删除这类操作）。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useStore } from "zustand";
import { confirmStore, settleConfirm } from "../../lib/confirm";
import { Button, Dialog } from "./primitives";
import { useSettled } from "./twice";

export function ConfirmHost(): ReactNode {
	const { t } = useTranslation();
	const pending = useStore(confirmStore, (s) => s.pending);
	const settled = useSettled(pending?.settle ? pending : null);
	return (
		<Dialog
			open={pending !== null}
			onClose={() => {
				// 连点的第二下常落在框外：那不是取消，别让它一闪就没
				if (pending?.settle && !settled) return;
				settleConfirm(false);
			}}
			title={pending?.title ?? ""}
			header={
				pending?.art && (
					<h2 className="pt-0.5 font-semibold text-base text-fg tracking-tight">
						{pending.art.title}
					</h2>
				)
			}
			confirm
			wrapTitle
			footer={
				<>
					<Button
						variant="secondary"
						data-testid="confirm-cancel"
						autoFocus
						onClick={() => settleConfirm(false)}
					>
						{t("common.cancel")}
					</Button>
					<Button
						variant={pending?.danger ? "danger" : "primary"}
						data-testid="confirm-ok"
						disabled={pending?.settle && !settled}
						onClick={() => settleConfirm(true)}
					>
						{pending?.action}
					</Button>
				</>
			}
		>
			{pending?.art && <div className="mb-3">{pending.art.picture}</div>}
			{pending?.body && (
				<p className="whitespace-pre-line text-pretty text-muted text-sm">
					{pending.body}
				</p>
			)}
		</Dialog>
	);
}
