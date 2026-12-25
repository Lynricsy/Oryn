/**
 * 操作结果的轻提示（`state/toasts.ts`）：屏幕底部居中的一列玻璃条，带可选的操作按钮（撤销、重试）与关闭。
 * 与右上角的通知 toast 分开放，互不遮挡。挂在 AppShell 的底部提示栏（`BottomDock`），排在服务端错误提示下面。
 * 弹窗开着时也能操作（`ToastLayer`）；会换页的操作先走未保存确认。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { leaveThen } from "../../lib/leave-page";
import { TOAST_CLOSE } from "../../lib/modal";
import { dismissToast, type Toast, useToasts } from "../../state/toasts";
import { Icon } from "./icons";
import { Button, IconButton, Spinner } from "./primitives";
import { useToastFocusReturn } from "./ToastLayer";

function ToastRow({ toast }: { toast: Toast }): ReactNode {
	const { t } = useTranslation();
	const ref = useToastFocusReturn();
	const { action } = toast;
	const run = () => {
		dismissToast(toast.id);
		action?.run();
	};
	return (
		<div
			ref={ref}
			role={toast.tone === "err" ? "alert" : "status"}
			data-testid="action-toast"
			className="glass pop-in pointer-events-auto flex items-center gap-2 rounded-lg py-1.5 pr-1.5 pl-3"
		>
			{toast.busy ? (
				<span className="shrink-0 text-faint">
					<Spinner size={13} />
				</span>
			) : (
				toast.tone === "err" && (
					<Icon name="alert" size={14} className="shrink-0 text-err" />
				)
			)}
			<span className="min-w-0 flex-1 break-words text-fg text-sm">
				{toast.text}
			</span>
			{action && (
				<Button
					size="sm"
					variant="ghost"
					onClick={action.leaves ? () => leaveThen(t, run) : run}
				>
					{action.label}
				</Button>
			)}
			<IconButton
				icon="close"
				box="xs"
				label={t("common.close")}
				{...{ [TOAST_CLOSE]: "" }}
				onMouseDown={(e) => e.preventDefault()}
				onClick={() => dismissToast(toast.id)}
			/>
		</div>
	);
}

export function Toasts(): ReactNode {
	const { t } = useTranslation();
	const toasts = useToasts();
	if (toasts.length === 0) return null;
	return (
		<section
			aria-label={t("toasts.region")}
			className="pointer-events-none flex w-full flex-col items-center gap-2"
		>
			{toasts.map((x) => (
				<div key={x.id} className="w-[min(26rem,100%)]">
					<ToastRow toast={x} />
				</div>
			))}
		</section>
	);
}
