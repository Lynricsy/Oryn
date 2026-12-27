/**
 * 开合记在地址里的弹窗（事项）写到一半：后退先确认，取消后弹窗、内容与地址都在；侧栏里打开的弹窗在窗口变窄后还在。
 * 真的浏览器历史与断点切换。
 */
import { expect, type Page, test } from "@playwright/test";

const LONG = "这段说明写了很久，还没有保存。";
const HOME = "/assistant/b/bot_primary";

/** 打开第一件在做的事项，开始改说明。返回事项的地址 */
async function editItem(page: Page) {
	const row = page.locator("[data-work-item] a").first();
	const toggle = page.getByTestId("rail-toggle");
	await expect(row.or(toggle).first()).toBeVisible();
	if (!(await row.isVisible())) await toggle.click();
	await row.click();
	await page.getByTestId("work-item-dialog").waitFor();
	await page.getByRole("dialog").getByRole("button", { name: "编辑" }).click();
	await page.getByRole("textbox", { name: "说明" }).fill(LONG);
	await expect(page).toHaveURL(/\?item=/);
	return page.url();
}

/** 离开主线：手机上侧栏盖着聊天，先退回聊天，再退一步才离开 */
async function leave(page: Page) {
	const covered = page.locator("[data-testid=assistant-chat][inert]");
	if ((await covered.count()) > 0) {
		await page.goBack();
		await expect(covered).toHaveCount(0);
		await expect(page).toHaveURL(new RegExp(`${HOME}$`));
	}
	await page.goBack();
	await expect(page).toHaveURL(/\/projects/);
}

test("事项写到一半：后退先确认，取消后都还在、再退还会问，确认后只关掉弹窗", async ({
	page,
}) => {
	await page.goto("/projects");
	await page.goto(HOME);
	const url = await editItem(page);
	const text = page.getByRole("textbox", { name: "说明" });
	const ask = page.getByRole("dialog", { name: "放弃没保存的内容？" });
	for (let i = 0; i < 2; i++) {
		await page.evaluate(() => history.back());
		await ask.getByRole("button", { name: "取消" }).click();
		await expect(ask).toBeHidden();
		await expect(text).toHaveValue(LONG);
		expect(page.url()).toBe(url);
	}
	await page.evaluate(() => history.back());
	await ask.getByRole("button", { name: "放弃并关闭" }).click();
	await expect(page.getByTestId("work-item-dialog")).toBeHidden();
	await expect(page).toHaveURL(new RegExp(`${HOME}$`));
	// 主线页自己没被退掉，再退一步才离开
	await page.waitForTimeout(300);
	await expect(page).toHaveURL(new RegExp(`${HOME}$`));
	await leave(page);
});

test("事项写到一半：按 Esc 确认后关掉，后退不会再打开它", async ({ page }) => {
	await page.goto("/projects");
	await page.goto(HOME);
	await editItem(page);
	await page.keyboard.press("Escape");
	await page
		.getByRole("dialog", { name: "放弃没保存的内容？" })
		.getByRole("button", { name: "放弃并关闭" })
		.click();
	await expect(page).toHaveURL(new RegExp(`${HOME}$`));
	await leave(page);
	await expect(page.getByRole("dialog")).toHaveCount(0);
});

test("新建空间写到一半：窗口缩窄、旋转后内容还在", async ({ page }) => {
	await page.setViewportSize({ width: 1366, height: 768 });
	await page.goto("/");
	await page.getByRole("button", { name: "新建空间" }).click();
	const goal = page.getByRole("textbox", { name: /^目标/ });
	await goal.fill(LONG);
	for (const size of [
		{ width: 700, height: 800 },
		{ width: 390, height: 844 },
		{ width: 844, height: 390 },
	]) {
		await page.setViewportSize(size);
		await page.waitForTimeout(400);
		await expect(goal).toHaveValue(LONG);
	}
	await page.evaluate(() => history.back());
	await page
		.getByRole("dialog", { name: "放弃没保存的内容？" })
		.getByRole("button", { name: "取消" })
		.click();
	await expect(goal).toHaveValue(LONG);
});
