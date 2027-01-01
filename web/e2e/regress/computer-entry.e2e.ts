/**
 * 点「去电脑上操作」：电脑那一层和助手页一起下载，不等页面画出来才开始；没下成照样到得了，别的路不多下。
 */
import { expect, type Page, test } from "@playwright/test";

const BOT_MAIN = "T-0193a1b2-0000-7000-8000-00000000b011";
const REASON = "登录 GitHub 测试号";
const PAGE = "**/src/pages/AssistantPage.tsx*";
const LAYER = "**/src/components/assistant/ComputerLayer.tsx*";

/** 收件箱里那件电脑上的事，电脑已经在跑；过了刚变过不接点击的 450 毫秒再交回 */
async function askInInbox(page: Page) {
	await page.goto("/inbox");
	const act = page
		.locator("[data-ask-main]")
		.filter({ hasText: "去电脑上操作" });
	await act.waitFor();
	await page.evaluate(
		async ([threadId, reason]) => {
			const { mockServer } = await import("/src/mock/index.ts" as string);
			mockServer.entries.set(threadId, []);
			await fetch("/api/v1/bots/bot_primary/computer/wake", { method: "POST" });
			const slot = mockServer.assistant.sharedComputer;
			for (let i = 0; i < 50 && !slot.orbId; i++)
				await new Promise((r) => setTimeout(r, 100));
			mockServer.desktop.setAsk(slot.orbId, {
				threadId,
				requestId: "bot1",
				kind: "sign_in",
				reason,
			});
		},
		[BOT_MAIN, REASON] as const,
	);
	await page.waitForTimeout(600);
	return act;
}

const card = (page: Page) =>
	page.getByTestId("desktop-ask").filter({ visible: true });

test("页面还没下完就开始下电脑那一层，没点之前不下", async ({ page }) => {
	const { promise: held, resolve: release } = Promise.withResolvers<void>();
	let asked = 0;
	await page.route(PAGE, async (route) => {
		await held;
		await route.continue();
	});
	await page.route(LAYER, async (route) => {
		asked++;
		await route.continue();
	});
	const act = await askInInbox(page);
	expect(asked).toBe(0);
	await act.click();
	await expect.poll(() => asked).toBe(1);
	release();
	await expect(card(page)).toContainText(REASON, { timeout: 30_000 });
});

test("提前下的那次没下成：照样到得了电脑", async ({ page }) => {
	const { promise: failed, resolve: release } = Promise.withResolvers<void>();
	let asked = 0;
	// 页面等到那次失败之后才下完：随后画到那里时再下的是新的一次
	await page.route(PAGE, async (route) => {
		await failed;
		await route.continue();
	});
	await page.route(LAYER, async (route) => {
		asked++;
		if (asked > 1) return route.continue();
		await route.fulfill({ status: 503, body: "" });
		release();
	});
	await (await askInInbox(page)).click();
	await expect(card(page)).toContainText(REASON, { timeout: 30_000 });
	expect(asked).toBe(2);
});

test("平常打开助手页不下电脑那一层", async ({ page }) => {
	let asked = 0;
	await page.route(LAYER, async (route) => {
		asked++;
		await route.continue();
	});
	await page.goto("/assistant/b/bot_primary");
	await expect(page.getByTestId("transcript")).toBeVisible({ timeout: 30_000 });
	expect(asked).toBe(0);
});
