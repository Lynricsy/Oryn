/**
 * 手机上 agent 正在输出时往上翻，画面卡住一阵才出下一帧：滚动事件晚到，仍要认作主人在翻，不拉回底部。
 * iOS 与桌面 App 是 WebKit，两种内核都跑（playwright.regress.config.ts）。
 */
import { expect, type Page, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";
const REPLY = "一段还在往下写的回复，每一行都会把画面顶高一点。\n\n".repeat(
	400,
);
/** 比 Transcript.tsx 的 INTENT_MS（600ms）长 */
const STALL_MS = 800;

/** 打开线程，agent 一直在输出，画面跟在底部 */
async function streaming(page: Page) {
	await page.goto("/artifacts");
	await page.getByText("本周习惯打卡").first().waitFor();
	await page.evaluate(async (id) => {
		const url = "/src/mock/index.ts";
		const { mockServer } = await import(/* @vite-ignore */ url);
		Object.assign(globalThis, { mockServer });
		history.pushState({}, "", `/t/${id}`);
		dispatchEvent(new PopStateEvent("popstate"));
	}, THREAD);
	await page.getByTestId("transcript").waitFor();
	await expect.poll(() => fromEnd(page)).toBeLessThan(2);
	// 刚打开的 1.5 秒里一律直接贴底，等它过去
	await page.waitForTimeout(1800);
	await page.evaluate(
		([id, reply]) => {
			const { mockServer } = globalThis as unknown as {
				mockServer: { runTextReply(id: string, reply: string): Promise<void> };
			};
			void mockServer.runTextReply(id, reply);
		},
		[THREAD, REPLY] as const,
	);
	await growth(page, 80);
	await expect.poll(() => fromEnd(page)).toBeLessThan(48);
}

const scroller = (page: Page) => page.getByTestId("transcript");
const fromEnd = (page: Page) =>
	scroller(page).evaluate(
		(el) => el.scrollHeight - el.scrollTop - el.clientHeight,
	);
/** 等内容再长高 `px` */
async function growth(page: Page, px: number) {
	const height = () => scroller(page).evaluate((el) => el.scrollHeight);
	const from = await height();
	await expect.poll(height).toBeGreaterThan(from + px);
}

/**
 * 按下、（`px` 不为 0 时）往下拖 `px`，画面跟着手指走，随后主线程卡住 `stall` 毫秒，这一步的滚动事件卡完才到。
 * 一个任务里做完，中间不会出帧，每次都是同一个次序。`lift`：卡住时就松了手。
 */
const press = (page: Page, px: number, stall: number, lift: boolean) =>
	scroller(page).evaluate(
		(el, [px, stall, lift]) => {
			const touch = (type: string, clientY: number) => {
				const at = [{ identifier: 1, target: el, clientX: 180, clientY }];
				const e = new Event(type, { bubbles: true, cancelable: true });
				for (const [key, value] of Object.entries({
					touches: type === "touchend" ? [] : at,
					targetTouches: type === "touchend" ? [] : at,
					changedTouches: at,
				}))
					Object.defineProperty(e, key, { value });
				el.dispatchEvent(e);
			};
			touch("touchstart", 300);
			if (px) {
				touch("touchmove", 300 + px);
				el.scrollTop -= px;
			}
			const until = performance.now() + stall;
			while (performance.now() < until);
			if (lift) touch("touchend", 300 + px);
		},
		[px, stall, lift] as const,
	);
const release = (page: Page) =>
	scroller(page).evaluate((el) => {
		el.dispatchEvent(new Event("touchend", { bubbles: true }));
	});

test.beforeEach(({ isMobile }) => {
	test.skip(!isMobile, "只有触屏");
});

for (const lift of [false, true])
	test(`往上翻时画面卡住，${lift ? "卡着时松了手" : "手指还按着"}：不拉回底部，点「回到底部」才接着跟`, async ({
		page,
	}) => {
		await streaming(page);
		await press(page, 160, STALL_MS, lift);
		await growth(page, 80);
		if (!lift) await release(page);
		const top = await scroller(page).evaluate((el) => el.scrollTop);
		await growth(page, 200);
		expect(
			Math.abs((await scroller(page).evaluate((el) => el.scrollTop)) - top),
		).toBeLessThan(2);
		expect(await fromEnd(page)).toBeGreaterThan(200);

		await page.getByRole("button", { name: "回到底部" }).click();
		await expect.poll(() => fromEnd(page)).toBeLessThan(48);
		await growth(page, 200);
		await expect.poll(() => fromEnd(page)).toBeLessThan(48);
	});

test("手指只是按在底部，没有翻：松手后接着跟新内容", async ({ page }) => {
	await streaming(page);
	await press(page, 0, STALL_MS, false);
	await growth(page, 80);
	await release(page);
	await growth(page, 80);
	await expect.poll(() => fromEnd(page)).toBeLessThan(48);
});
