/** 侧栏里的提问卡不画标题栏（外面已经写了是谁在问）：窗口很矮时照样滚得到「提交」，真浏览器才看得出来。 */

import { expect, test } from "@playwright/test";

const SPACE = "/space/spc_01JD0000000000000000SPC001";

test("Space 侧栏：窗口很矮时提问卡的「提交」滚得到、点得了", async ({
	page,
	isMobile,
	browserName,
}) => {
	test.skip(isMobile && browserName === "webkit", "手机 WebKit 不支持模拟滚轮");
	await page.setViewportSize(
		isMobile ? { width: 390, height: 520 } : { width: 1280, height: 430 },
	);
	await page.goto(SPACE);
	const open = page
		.locator("[data-space-tab=threads], [data-testid=rail-toggle]")
		.filter({ visible: true });
	const card = page.getByTestId("worker-ask").filter({ visible: true });
	await expect(open.or(card).first()).toBeVisible();
	if (!(await card.isVisible())) await open.first().click();
	await expect(card).toBeVisible();
	const submit = card.getByRole("button", { name: "提交" });
	const at = await card.boundingBox();
	await page.mouse.move((at?.x ?? 0) + 60, (at?.y ?? 0) + 20);
	// 只靠滚动把它带进视野，并且没有别的东西盖在上面
	await expect(async () => {
		await page.mouse.wheel(0, 80);
		const clear = await submit.evaluate((el) => {
			const r = el.getBoundingClientRect();
			const top = document.elementFromPoint(
				r.x + r.width / 2,
				r.y + r.height / 2,
			);
			return r.bottom <= innerHeight && el.contains(top);
		});
		expect(clear).toBe(true);
	}).toPass();
	await submit.click();
	await expect(card).toHaveCount(0);
});
