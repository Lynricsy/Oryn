/**
 * 线程菜单里的「忘掉这个线程的记忆」：项目记忆与助手记忆一起忘。没有记忆、记忆服务停着时也能用：先记下从哪里起重新写，删除稍后进行。
 */
import { ApiError, api, unwrap } from "../../api/client";
import i18n from "../../i18n";
import { confirmAction } from "../../lib/confirm";
import { parseTitleCard } from "../../lib/title";
import { showToast } from "../../state/toasts";

export async function forgetThreadMemory(threadId: string): Promise<void> {
	const params = { path: { id: threadId } };
	const { forks } = await unwrap(
		api.GET("/api/v1/memory/threads/{id}/forget", { params }),
	);
	const t = i18n.t;
	const body = [t("thread.forgetMemory.body")];
	if (forks.length > 0)
		body.push(
			t("thread.forgetMemory.forks", {
				names: forks
					.map((f) => parseTitleCard(f.title).text || t("thread.untitled"))
					.join(t("thread.forgetMemory.separator")),
			}),
		);
	if (
		!(await confirmAction({
			title: t("thread.forgetMemory.title"),
			body: body.join("\n\n"),
			action: t("thread.forgetMemory.action"),
			danger: true,
		}))
	)
		return;
	const project = await unwrap(
		api.POST("/api/v1/memory/threads/{id}/forget", { params }),
	);
	const owner = await unwrap(
		api.DELETE("/api/v1/owner-memory/sources/{id}", { params }),
	).catch((error: unknown) => {
		// 助手记忆里本来就没有这个线程
		if (error instanceof ApiError && error.status === 404)
			return { deleted: 0, pending: 0 };
		throw error;
	});
	const pending = project.pending + owner.pending;
	showToast({
		text:
			pending > 0
				? t("thread.forgetMemory.pending", { n: pending })
				: t("thread.forgetMemory.done", { n: project.deleted + owner.deleted }),
	});
}
