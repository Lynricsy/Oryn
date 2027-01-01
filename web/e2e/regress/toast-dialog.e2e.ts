/** 开着弹窗时来了通知：不盖住弹窗里能点的；放不下就先收着，关掉弹窗再出。 */
import { expect, type Page, test } from "@playwright/test";

const toast = (page: Page) => page.locator("#toast-layer-notify [role=status]");

async function notify(page: Page, id: string) {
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

async function quick(page: Page) {
	await page.goto("/inbox");
	await expect(
		page.locator('[data-inbox-section="you"] li').nth(2),
	).toBeVisible();
	if ((page.viewportSize()?.width ?? 0) < 768)
		await page.getByRole("button", { name: "侧边栏", exact: true }).click();
	await page
		.locator("button", { hasText: "件等你" })
		.filter({ visible: true })
		.first()
		.click();
	await expect(page.locator("[data-quick-panel]")).toBeVisible();
	await page.waitForTimeout(500);
}

/** 弹窗里露在屏幕上、点下去却点到通知的按钮。 */
const covered = (page: Page) =>
	page.evaluate(() => {
		const top = [...document.querySelectorAll('[aria-modal="true"]')].at(-1);
		return [...(top?.querySelectorAll("button, input, textarea") ?? [])]
			.filter((e) => {
				const r = e.getBoundingClientRect();
				return document
					.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)
					?.closest("#toast-layer-notify");
			})
			.map((e) => e.textContent || e.getAttribute("aria-label"));
	});

test("手机横屏：快速作答上面来了通知，换到右下，「先跳过」、关闭和通知都点得到", async ({
	page,
}) => {
	test.skip(test.info().project.name !== "touch", "手机");
	await page.setViewportSize({ width: 844, height: 390 });
	await quick(page);
	await notify(page, "ntf_land");
	await expect(toast(page)).toBeVisible();
	await page.waitForTimeout(300);
	expect(await covered(page)).toEqual([]);
	await toast(page).getByRole("button", { name: "关闭" }).click();
	await expect(toast(page)).toHaveCount(0);
	await expect(page.locator("[data-quick-panel]")).toBeVisible();
});

test("手机横屏：弹窗上下都占满时通知先收着，关掉弹窗再出，从那时起算时间", async ({
	page,
}) => {
	test.skip(test.info().project.name !== "touch", "手机");
	await page.setViewportSize({ width: 844, height: 390 });
	await quick(page);
	// 第二件长，占满上下
	await page.locator("[data-quick-skip]").click();
	await page.waitForTimeout(700);
	await notify(page, "ntf_held");
	await expect(toast(page)).toBeAttached();
	await expect(toast(page)).toBeHidden();
	// 收着的时候不计时
	await page.waitForTimeout(7000);
	await expect(toast(page)).toBeAttached();
	await page
		.locator("[data-quick-panel]")
		.getByRole("button", { name: "关闭" })
		.click();
	await expect(toast(page)).toBeVisible();
	await expect(toast(page)).toHaveCount(0, { timeout: 9000 });
});

test("竖屏、电脑：通知还在原来的地方", async ({ page }) => {
	await quick(page);
	await notify(page, "ntf_top");
	await expect(toast(page)).toBeVisible();
	await page.waitForTimeout(300);
	expect((await toast(page).boundingBox())?.y).toBeLessThan(80);
	expect(await covered(page)).toEqual([]);
});
