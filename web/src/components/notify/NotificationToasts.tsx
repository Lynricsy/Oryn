/**
 * 应用内通知 toast（M5 计划 6.3）：右上角玻璃卡片，6s 自动消失（计时在通知 store 里）。
 * 点正文 → 跳到它的 `url` 并按 `readTargetOf` 标已读（有没保存的内容或开着弹窗时先确认）；× 只关闭。挂在 AppShell，
 * 弹窗开着时也能操作（`ToastLayer`），不盖住弹窗里能点的（`toast-place.ts`）。
 * 最上面一张的右上角与屏幕圆角同心（`.dc-tr`，离边 12px），其余保持令牌圆角。
 */
import { type ReactNode, useLayoutEffect, useMemo, useRef } from "react";
import { useTranslation } from "react-i18next";
import { useIntentNavigation } from "../../lib/intent";
import { leaveThen } from "../../lib/leave-page";
import { TOAST_CLOSE } from "../../lib/modal";
import { useBreakpoint } from "../../lib/viewport";
import {
	type AppNotification,
	agentAccountAction,
	notificationHref,
	notificationsStore,
	notificationText,
	readTargetOf,
	useNotifications,
} from "../../state/notifications";
import { useWebBuild } from "../../state/web-build";
import { NewVersionCard } from "../layout/NewVersion";
import { Icon } from "../ui/icons";
import { Button, IconButton } from "../ui/primitives";
import { ToastLayer, useToastFocusReturn } from "../ui/ToastLayer";
import { kindIcon } from "./NotificationBell";
import { useToastPlace } from "./toast-place";

function Toast({ n }: { n: AppNotification }) {
	const { t } = useTranslation();
	const navigate = useIntentNavigation();
	const { title, body } = notificationText(n, t);
	const kind = kindIcon(n.kind);
	const store = notificationsStore.getState();
	const ref = useToastFocusReturn();
	const action = agentAccountAction(n);
	const open = () =>
		leaveThen(t, () => {
			store.dismissToast(n.id);
			navigate(notificationHref(n));
			void store.markRead(readTargetOf(n)).catch(() => {});
		});
	return (
		<div
			ref={ref}
			role="status"
			className="glass pop-in dc-tr pointer-events-auto flex items-start gap-1 rounded-lg py-1.5 pr-1.5 pl-1 [--dc-gap:100vmax] [--dc-r:var(--r-lg)] first:[--dc-gap:var(--toast-gap)]"
		>
			<div className="flex min-w-0 flex-1 flex-col items-start">
				<button
					type="button"
					className="flex w-full min-w-0 items-start gap-2.5 rounded-md px-2 py-1 text-left"
					onClick={open}
				>
					<Icon
						name={kind.icon}
						size={16}
						className={`mt-0.5 shrink-0 ${kind.className}`}
						aria-label={t(`notify.kind.${n.kind}`)}
					/>
					<span className="flex min-w-0 flex-1 flex-col gap-0.5">
						<span className="truncate font-medium text-fg text-sm">
							{title}
						</span>
						<span
							className={`break-words text-muted text-xs ${action ? "" : n.kind === "error" ? "line-clamp-3" : "line-clamp-2"}`}
						>
							{body}
						</span>
					</span>
				</button>
				{action && (
					<Button size="sm" className="my-1 ml-[34px]" onClick={open}>
						{t(`notify.${action}`)}
					</Button>
				)}
			</div>
			<IconButton
				icon="close"
				box="xs"
				label={t("common.close")}
				{...{ [TOAST_CLOSE]: "" }}
				onMouseDown={(e) => e.preventDefault()}
				onClick={() => store.dismissToast(n.id)}
			/>
		</div>
	);
}

export function NotificationToasts(): ReactNode {
	const { t } = useTranslation();
	const toasts = useNotifications((s) => s.toasts);
	// `--under` 是页头下面，按真实的页头量（`toast-place.ts`），这里写的是没有页头时用的。手机横竖都放在那里：
	// 横幅停留 6 秒，不能挡住返回、标题和视图按钮
	const compact = useBreakpoint() === "compact";
	const build = useWebBuild((s) => s.card);
	const shown = useMemo(
		() => (build ? [...toasts, build] : toasts),
		[toasts, build],
	);
	const layer = useRef<HTMLElement>(null);
	// 「已更新」的小卡停得久，电脑和横屏上也让开页头那排按钮；手机竖屏本来就在页头下面
	const home = build && !compact ? "under" : "top";
	const held = useToastPlace(layer, shown, home) === "held";
	useLayoutEffect(() => {
		notificationsStore.getState().holdToasts(held);
		return () => notificationsStore.getState().holdToasts(false);
	}, [held]);
	return (
		<ToastLayer id="toast-layer-notify">
			{shown.length > 0 && (
				<section
					ref={layer}
					aria-label={t("notify.toastRegion")}
					className={`pointer-events-none fixed data-[at=held]:invisible data-[at=under]:top-(--under)! data-[at=bottom]:top-auto! data-[at=bottom]:bottom-[calc(max(var(--safe-bottom),var(--kb-inset))+0.75rem)] data-[at=bottom]:pt-0! ${compact ? "top-(--under) [--toast-gap:100vmax] [--under:3.5rem]" : "top-3 [--toast-gap:0.75rem] [--under:4rem] short:top-(--under) short:[--toast-gap:100vmax]"} right-3 z-[60] flex w-[min(22rem,calc(100vw-1.5rem))] flex-col gap-2 pt-safe pr-safe`}
				>
					{toasts.map((n) => (
						<Toast key={n.id} n={n} />
					))}
					{build && <NewVersionCard held={held} />}
				</section>
			)}
		</ToastLayer>
	);
}
