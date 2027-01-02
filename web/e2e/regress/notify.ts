/** 让页面收到一条通知，走和真的一样的入口。 */
import type { Page } from "@playwright/test";

export async function notify(page: Page, id: string) {
	const url = "/src/state/notifications.ts";
	await page.evaluate(
		async ([url, id]) => {
			const { notificationsStore } = await import(/* @vite-ignore */ url);
			notificationsStore.getState().onNotification({
				id,
				kind: "done",
				threadId: null,
				title: "图片压缩做完了",
				body: "首页小了一半",
				url: "/inbox",
				createdAt: Date.now(),
			});
		},
		[url, id] as const,
	);
}
