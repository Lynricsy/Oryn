/**
 * 归档线程并给一条带「撤销」的提示（侧栏行菜单、线程页、收件箱、Space、批量归档共用）。撤销只取消归档：置顶、项目、Space
 * 归档时都没动过，线程回到原来的位置。
 */
import type { TFunction } from "i18next";
import type { Thread } from "../api/client";
import { describeError } from "../components/ui/primitives";
import { parseTitleCard } from "../lib/title";
import { patchThread } from "./actions";
import { indexStore } from "./stores";
import { showToast } from "./toasts";

/** 一个线程的归档状态提示共用一个 id：归档后马上又移出，只留最后一条。 */
export const archiveToastId = (threadId: string) => `archive:${threadId}`;

export function archivedToast(
	t: TFunction,
	threads: readonly Thread[],
	shipped: boolean,
	/** 撤销成功之后（重取别处缓存的归档列表） */
	onUndone?: () => void,
): void {
	const [first] = threads;
	if (!first) return;
	const undo = () =>
		Promise.all(
			threads.map((th) =>
				patchThread(th.id, {
					archived: false,
					...(shipped ? { shipped: false } : {}),
				}),
			),
		);
	showToast({
		id: archiveToastId(first.id),
		text:
			threads.length > 1
				? t("archive.doneMany", { count: threads.length })
				: t("archive.done", {
						title: parseTitleCard(first.title).text || t("thread.untitled"),
					}),
		action: {
			label: t("archive.undo"),
			// 点撤销时可能已经离开这一页，失败要自己说
			run: () =>
				void undo().then(onUndone, (e: unknown) =>
					showToast({ tone: "err", text: describeError(e, t) }),
				),
		},
	});
}

/** 归档一个线程；失败时拒绝，由调用方显示。`undo` 为 false 时不提示（接着要移除 worktree，撤销不回来）。 */
export async function archiveThread(
	t: TFunction,
	id: string,
	{ shipped = false, undo = true }: { shipped?: boolean; undo?: boolean } = {},
): Promise<void> {
	// 之前就标过已交付（PR 合并时自动标的）：撤销只取消归档，交付记录留着
	const had = Boolean(indexStore.getState().threads[id]?.shippedAt);
	const thread = await patchThread(id, {
		archived: true,
		...(shipped ? { shipped: true } : {}),
	});
	if (undo) archivedToast(t, [thread], shipped && !had);
}

/** 一次归档多个：归档成了的合成一条提示、一起撤销；没成的说明原因，线程留在原处。 */
export async function archiveThreads(
	t: TFunction,
	ids: readonly string[],
): Promise<void> {
	const results = await Promise.allSettled(
		ids.map((id) => patchThread(id, { archived: true })),
	);
	archivedToast(
		t,
		results.flatMap((r) => (r.status === "fulfilled" ? [r.value] : [])),
		false,
	);
	const failed = results.find((r) => r.status === "rejected");
	if (failed) showToast({ tone: "err", text: describeError(failed.reason, t) });
}
