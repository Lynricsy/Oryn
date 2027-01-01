/**
 * 终端标签多到放不下时，选中的那个连关闭按钮一起露出来。名字是打开之后才变长的（正在跑的命令），
 * 只在切换时滚一次不够。手机与电脑上最窄的右侧栏都看。
 */
import { expect, type Page, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";
const LONG = `bun run dev --filter ${"packages/很长的名字 ".repeat(8)}`;

async function open(page: Page, touch: boolean) {
	await page.addInitScript(() =>
		localStorage.setItem("oryn.panel.width", "360"),
	);
	await page.goto(`/t/${THREAD}`);
	if (touch) {
		await page.getByTestId("thread-view-menu").first().click();
		await page.locator("[data-view=terminal]").first().click();
	} else {
		// 窄栏里「终端」可能收在「更多」里
		await page.evaluate(async () => {
			const url = "/src/state/ui.ts";
			const { uiStore } = await import(/* @vite-ignore */ url);
			uiStore.getState().openPanel("terminal");
		});
	}
	await page.locator("[data-terminal-tab]").first().waitFor();
}

/** 选中的标签与它的关闭按钮都在标签区里 */
async function expectWhole(page: Page) {
	await expect
		.poll(() =>
			page
				.locator("[data-terminal-tab][aria-selected=true]")
				.evaluate((tab) => {
					const strip = tab.closest("[role=tablist]") as HTMLElement;
					const close = tab.nextElementSibling as HTMLElement;
					const s = strip.getBoundingClientRect();
					const t = tab.getBoundingClientRect();
					const c = close.getBoundingClientRect();
					return t.left >= s.left - 1 && c.width > 0 && c.right <= s.right + 1;
				}),
		)
		.toBe(true);
}

test("选中的终端标签连关闭按钮一起露出来", async ({ page, hasTouch }) => {
	await open(page, hasTouch);
	const tabs = page.locator("[data-terminal-tab]");
	for (let n = 2; n <= 4; n++) {
		await page.getByRole("button", { name: "新终端" }).first().click();
		await expect(tabs).toHaveCount(n);
		await expectWhole(page);
	}
	// 名字变长
	await page.locator(".xterm-helper-textarea").last().focus();
	await page.keyboard.type(LONG);
	await page.keyboard.press("Enter");
	const active = page.locator("[data-terminal-tab][aria-selected=true]");
	await expect(active).toContainText("很长的名字");
	await expectWhole(page);
	// 切回最左边的
	await tabs.first().click();
	await expectWhole(page);
});
