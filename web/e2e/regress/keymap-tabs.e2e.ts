/** 两个真实页面（同一浏览器 context）各改一个快捷键：互不覆盖，另一页立即显示并生效。 */
import { expect, type Page, test } from "@playwright/test";

const open = async (page: Page) => {
	await page.goto("/settings/input?tab=shortcuts");
	await expect(row(page, "打开 Artifacts")).toBeVisible();
};
const row = (page: Page, name: string) =>
	page
		.getByRole("region", { name: "快捷键" })
		.locator("li")
		.filter({ has: page.getByText(name, { exact: true }) });
const record = async (page: Page, name: string, combo: string) => {
	await row(page, name)
		.getByRole("button", { name: /^录制快捷键/ })
		.first()
		.click();
	await page.keyboard.press(combo);
};

test("两个标签页各改各的快捷键：都保留、都显示，刷新后还在", async ({
	context,
}) => {
	const a = await context.newPage();
	const b = await context.newPage();
	await open(a);
	await open(b);
	await record(a, "打开 Artifacts", "Control+j");
	await expect(row(b, "打开 Artifacts")).toContainText("Ctrl+J");
	await record(b, "打开统计", "Control+m");
	await expect(row(a, "打开统计")).toContainText("Ctrl+M");
	await expect(row(b, "打开 Artifacts")).toContainText("Ctrl+J");

	// 不刷新就生效
	await a.locator("body").click({ position: { x: 2, y: 2 } });
	await a.keyboard.press("Control+m");
	await expect(a).toHaveURL(/\/stats/);

	// 单个恢复只动这一个
	await row(b, "打开统计")
		.getByRole("button", { name: /恢复默认快捷键/ })
		.click();
	await expect(row(b, "打开统计")).not.toContainText("Ctrl+M");
	await b.reload();
	await expect(row(b, "打开 Artifacts")).toContainText("Ctrl+J");
	await open(a);
	await expect(row(a, "打开统计")).not.toContainText("Ctrl+M");

	// 全部恢复清空两边
	await a.getByRole("button", { name: "全部恢复默认" }).click();
	await expect(row(b, "打开 Artifacts")).not.toContainText("Ctrl+J");
});
