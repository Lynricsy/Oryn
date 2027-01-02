/**
 * 侧栏线程行与收件箱行的上下文菜单（M22 步骤 4.1）：`threadRowGroups` 生成菜单组，`ThreadRowDialogs` 渲染菜单打开的对话框。
 * 「助手」分区侧栏的对话行另用 `assistantRowGroups`（同一套打开 / 已读 / 改名 / 复制链接，没有置顶、提醒、分叉这类工作线程动作）。
 * 状态一律读传入的线程对象（索引里的摘要），不读线程 store——非当前线程的 store 是空的。
 * 改名 / 标签 / fork 对话框的初值读线程 store，所以打开前先把线程摘要灌进去（与 `patchThread` 的做法相同）。
 */

import type { TFunction } from "i18next";
import { lazy, type ReactNode, Suspense } from "react";
import type { NavigateFunction } from "react-router";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import type { Thread } from "../../api/client";
import { replaceGonePage } from "../../lib/back-guard";
import { botPath, threadBotId, threadHomePath } from "../../lib/bots";
import { confirmAction } from "../../lib/confirm";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import type { MenuGroup } from "../../lib/context-menu/types";
import { host } from "../../lib/host";
import { threadOrbNow } from "../../lib/orb-swap";
import { openShareSheet } from "../../lib/share-sheet";
import { snoozeAt } from "../../lib/snooze";
import { THREAD_COLORS } from "../../lib/thread-color";
import { parseTitleCard } from "../../lib/title";
import { deleteThread, patchThread } from "../../state/actions";
import { archiveThread } from "../../state/archive";
import { getThreadStore } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { closeOnCompact } from "../layout/pane-parts";
import { describeError, type MenuItem } from "../ui/primitives";
import { ThreadArt } from "./ConfirmArt";

// 线程菜单对话框按需加载，不把 ThreadHeader / Dialogs / ArchiveDialog 拉进冷启动入口
const ArchiveDialog = lazy(() =>
	import("./ArchiveDialog").then((m) => ({ default: m.ArchiveDialog })),
);
const RenameDialog = lazy(() =>
	import("./Dialogs").then((m) => ({ default: m.RenameDialog })),
);
const LabelsDialog = lazy(() =>
	import("./Dialogs").then((m) => ({ default: m.LabelsDialog })),
);
const ForkDialog = lazy(() =>
	import("./Dialogs").then((m) => ({ default: m.ForkDialog })),
);

type RowDialog =
	| { kind: "rename" | "labels" | "fork"; threadId: string }
	| { kind: "archive"; thread: Thread };

const dialogStore = createStore<{ dialog: RowDialog | null }>(() => ({
	dialog: null,
}));

/** 只关 `dialog` 这一个：它的保存晚到时，打开着的可能已经是另一个。 */
function closeOnly(dialog: RowDialog): void {
	dialogStore.setState((s) => (s.dialog === dialog ? { dialog: null } : s));
}

function openThreadDialog(
	kind: "rename" | "labels" | "fork",
	thread: Thread,
): void {
	getThreadStore(thread.id)
		.getState()
		.apply([{ type: "thread", thread }]);
	dialogStore.setState({ dialog: { kind, threadId: thread.id } });
}

const SNOOZE = ["1h", "3h", "tomorrow", "week"] as const;

/** 直接动作：失败时提示（菜单已关，没有别处显示错误） */
function runner(t: TFunction) {
	return (fn: () => Promise<unknown>) => () => {
		fn().catch((e: unknown) =>
			showToast({ text: describeError(e, t), tone: "err" }),
		);
	};
}

function openItems(o: {
	to: string;
	navigate: NavigateFunction;
	t: TFunction;
}): MenuItem[] {
	const open: MenuItem[] = [
		{
			key: "open",
			icon: "message",
			label: o.t("contextMenu.open"),
			onSelect: () => {
				closeOnCompact();
				o.navigate(o.to);
			},
		},
	];
	// 两种壳里 window.open 都会跳去系统浏览器，只在网页里给
	if (host.kind === "web")
		open.push({
			key: "openNewTab",
			icon: "external",
			label: o.t("contextMenu.openNewTab"),
			onSelect: () => void window.open(o.to, "_blank", "noopener"),
		});
	return open;
}

export function threadRowGroups(
	thread: Thread,
	o: { to: string; navigate: NavigateFunction; t: TFunction },
): MenuGroup[] {
	const { t } = o;
	const id = thread.id;
	const run = runner(t);
	const open = openItems(o);
	const snoozeItems: MenuItem[] = SNOOZE.map((k) => ({
		key: k,
		label: t(`thread.snoozeFor.${k}`),
		onSelect: run(() => patchThread(id, { snoozedUntil: snoozeAt(k) })),
	}));
	if ((thread.snoozedUntil ?? 0) > Date.now())
		snoozeItems.push({
			key: "clear",
			label: t("thread.snoozeClear"),
			onSelect: run(() => patchThread(id, { snoozedUntil: 0 })),
		});
	const link = `${location.origin}/t/${id}`;
	return [
		{ key: "thread.open", items: open },
		{
			key: "thread.state",
			items: [
				{
					key: "unread",
					icon: thread.unread ? "check" : "circle",
					label: thread.unread
						? t("inbox.markRead")
						: t("contextMenu.markUnread"),
					onSelect: run(() => patchThread(id, { unread: !thread.unread })),
				},
				{
					key: "pin",
					icon: "pin",
					label: thread.pinned ? t("thread.unpin") : t("thread.pin"),
					onSelect: run(() => patchThread(id, { pinned: !thread.pinned })),
				},
				{
					key: "mute",
					icon: "bell",
					label: thread.muted ? t("thread.unmute") : t("thread.mute"),
					onSelect: run(() => patchThread(id, { muted: !thread.muted })),
				},
				{
					key: "snooze",
					icon: "clock",
					label: t("thread.snooze"),
					children: snoozeItems,
				},
				{
					key: "archive",
					icon: "archive",
					label: thread.archivedAt
						? t("thread.unarchive")
						: t("thread.archive"),
					onSelect: thread.archivedAt
						? run(() => patchThread(id, { archived: false }))
						: thread.worktree
							? () =>
									dialogStore.setState({ dialog: { kind: "archive", thread } })
							: run(() => archiveThread(t, id)),
				},
			],
		},
		{
			key: "thread.edit",
			items: [
				{
					key: "rename",
					icon: "edit",
					label: t("thread.rename"),
					onSelect: () => openThreadDialog("rename", thread),
				},
				{
					key: "labels",
					icon: "list",
					label: t("thread.labels"),
					onSelect: () => openThreadDialog("labels", thread),
				},
				{
					key: "fork",
					icon: "fork",
					label: t("thread.fork"),
					onSelect: () => openThreadDialog("fork", thread),
				},
				{
					key: "color",
					icon: "palette",
					label: t("thread.color"),
					children: [...THREAD_COLORS, "none" as const].map((c) => ({
						key: c,
						label: t(`color.${c}`),
						onSelect: run(() =>
							patchThread(id, { color: c === "none" ? "" : c }),
						),
					})),
				},
				{
					key: "link",
					icon: "copy",
					label: t("thread.copyLink"),
					onSelect: () => void copyWithToast(link),
				},
				{
					key: "systemShare",
					icon: "systemShare",
					label: t("shareSheet.shareLinkAction"),
					onSelect: () =>
						void openShareSheet({
							title: parseTitleCard(thread.title ?? "").text || undefined,
							url: link,
						}),
				},
			],
		},
		{
			key: "thread.danger",
			items: [
				{
					key: "delete",
					icon: "trash",
					danger: true,
					label: t("thread.delete"),
					onSelect: async () => {
						if (
							!(await confirmAction({
								title: t("thread.deleteConfirm", {
									title:
										parseTitleCard(thread.title).text || t("thread.untitled"),
								}),
								art: {
									title: t("thread.deleteThis"),
									picture: <ThreadArt id={id} />,
								},
								body: t(
									threadOrbNow(id)?.missing
										? "thread.deleteConfirmBodyMissing"
										: "thread.deleteConfirmBody",
								),
								action: t("common.delete"),
								danger: true,
							}))
						)
							return;
						run(async () => {
							await deleteThread(id);
							if (location.pathname === o.to)
								replaceGonePage(o.navigate, threadHomePath(thread));
						})();
					},
				},
			],
		},
	];
}

/**
 * 「助手」分区侧栏的对话行菜单。主线（`thread.main`）不能归档、删除，标题是助手的名字：只有打开、已读 / 未读、复制链接；
 * 其余对话另有改名、归档 / 取消归档、删除。归档走 `archive`（与行尾按钮同一路径：同步已归档缓存、必要时回 landing）。
 */
export function assistantRowGroups(
	thread: Thread,
	o: {
		navigate: NavigateFunction;
		t: TFunction;
		archive: (threadId: string) => Promise<void>;
		/** 取消归档、删除之后让「已归档」组重取 */
		refreshArchived: () => void;
	},
): MenuGroup[] {
	const { t } = o;
	const id = thread.id;
	// 主线的地址是它所属 Bot 的落地页（M44）
	const landing = botPath(threadBotId(thread));
	const to = thread.main ? landing : `/assistant/${id}`;
	const run = runner(t);
	const readItem: MenuItem = {
		key: "unread",
		icon: thread.unread ? "check" : "circle",
		label: thread.unread ? t("inbox.markRead") : t("contextMenu.markUnread"),
		onSelect: run(() => patchThread(id, { unread: !thread.unread })),
	};
	const linkItem: MenuItem = {
		key: "link",
		icon: "copy",
		label: t("thread.copyLink"),
		onSelect: () => void copyWithToast(`${location.origin}${to}`),
	};
	const open = { key: "assistant.open", items: openItems({ ...o, to }) };
	if (thread.main)
		return [open, { key: "assistant.state", items: [readItem, linkItem] }];
	return [
		open,
		{
			key: "assistant.state",
			items: [
				readItem,
				{
					key: "archive",
					icon: "archive",
					label: thread.archivedAt
						? t("thread.unarchive")
						: t("thread.archive"),
					onSelect: thread.archivedAt
						? run(async () => {
								await patchThread(id, { archived: false });
								o.refreshArchived();
							})
						: run(() => o.archive(id)),
				},
			],
		},
		{
			key: "assistant.edit",
			items: [
				{
					key: "rename",
					icon: "edit",
					label: t("thread.rename"),
					onSelect: () => openThreadDialog("rename", thread),
				},
				linkItem,
			],
		},
		{
			key: "assistant.danger",
			items: [
				{
					key: "delete",
					icon: "trash",
					danger: true,
					label: t("assistantPane.delete"),
					onSelect: async () => {
						if (
							!(await confirmAction({
								title: t("assistantPane.deleteConfirm", {
									title:
										parseTitleCard(thread.title).text ||
										t("assistant.untitled"),
								}),
								body: t("assistantPane.deleteConfirmBody"),
								action: t("common.delete"),
								danger: true,
							}))
						)
							return;
						run(async () => {
							await deleteThread(id);
							o.refreshArchived();
							if (location.pathname === to)
								replaceGonePage(o.navigate, landing);
						})();
					},
				},
			],
		},
	];
}

/** 线程行菜单打开的对话框；挂在 AppShell 里（与 PaletteHost 并列）。 */
export function ThreadRowDialogs(): ReactNode {
	const dialog = useStore(dialogStore, (s) => s.dialog);
	if (!dialog) return null;
	const closeDialog = () => closeOnly(dialog);
	if (dialog.kind === "archive")
		return (
			<Suspense fallback={null}>
				<ArchiveDialog
					key={dialog.thread.id}
					pending={{ thread: dialog.thread, shipped: false }}
					onClose={closeDialog}
				/>
			</Suspense>
		);
	const { threadId } = dialog;
	return (
		<Suspense fallback={null}>
			{dialog.kind === "rename" ? (
				// 只 PATCH：控制面改标题时自己会把 set_session_name 排给 agent；
				// renameThread 再发一遍命令，对已冻结的非当前线程要等 orb 唤醒才应答，对话框会一直不关
				<RenameDialog
					key={threadId}
					threadId={threadId}
					onClose={closeDialog}
					submit={(title) => patchThread(threadId, { title })}
				/>
			) : dialog.kind === "labels" ? (
				<LabelsDialog
					key={threadId}
					threadId={threadId}
					onClose={closeDialog}
				/>
			) : (
				<ForkDialog key={threadId} threadId={threadId} onClose={closeDialog} />
			)}
		</Suspense>
	);
}
