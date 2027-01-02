/**
 * 项目设置的保存条：卡比窗口长时，在上面改一项，条贴着窗口底边就看得到；还原后收起、不留空档。
 * 位置、贴边与收放过程 jsdom 测不出来。
 */
import { expect, test } from "@playwright/test";

const ENV = "/projects/prj_01JCZ0000000000000000ORYN/settings/environment";

test("在长卡上面改一项：保存条整条露在窗口里，还原后卡回到原来的高度", async ({
	page,
}) => {
	await page.goto(ENV);
	const card = page.locator("section:has(> div > form)");
	const row = page.getByLabel("节点", { exact: true });
	await expect(row).toBeVisible();
	// 等「现在」读完，下面的卡不再挪
	await expect(page.getByTestId("env-snapshots")).toContainText("份");
	await expect(page.getByText(/存着 \d+ 份/)).toBeVisible();
	const before = await card.evaluate((e) => e.getBoundingClientRect().height);
	const view = page.viewportSize();
	if (!view) throw new Error("没有视口");
	// 让卡的下半截留在窗口外
	await row.evaluate((e) => e.scrollIntoView({ block: "center" }));
	const end = await card.evaluate((e) => e.getBoundingClientRect().bottom);
	expect(end).toBeGreaterThan(view.height);

	await page.getByRole("switch", { name: "从快照启动" }).press("Space");
	const bar = page.getByTestId("save-bar");
	await expect(bar).toContainText("从快照启动");
	const save = bar.getByRole("button", { name: "保存" });
	await expect(save).toBeInViewport({ ratio: 1 });
	const box = await save.boundingBox();
	expect(box?.y).toBeGreaterThan(view.height / 2);

	await bar.getByRole("button", { name: "还原" }).click();
	await expect(bar).toHaveCount(0);
	await expect(page.getByRole("switch", { name: "从快照启动" })).toBeChecked();
	expect(await card.evaluate((e) => e.getBoundingClientRect().height)).toBe(
		before,
	);
});
