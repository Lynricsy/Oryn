/** 手机横过来是三栏，输入框只剩两百多像素宽：底排的按钮不能叠在一起。 */

import { expect, test } from "@playwright/test";

test("横屏三栏：模型、思考级别、放大、发送各占各的位置，都点得到", async ({
	page,
	isMobile,
}) => {
	test.skip(!isMobile, "只有手机横屏会这么窄");
	await page.setViewportSize({ width: 844, height: 390 });
	await page.goto("/space/spc_01JD0000000000000000SPC001");
	const chip = page.getByTestId("model-chip").filter({ visible: true });
	const buttons = [
		chip.getByRole("button").first(),
		page.getByRole("button", { name: /^思考级别/ }).filter({ visible: true }),
		page.getByRole("button", { name: "放大编辑" }).filter({ visible: true }),
		page
			.getByRole("button", { name: "发送", exact: true })
			.filter({ visible: true }),
	];
	for (const b of buttons) await expect(b).toBeVisible();
	const boxes = await Promise.all(
		buttons.map(async (b) => {
			const r = await b.boundingBox();
			if (!r) throw new Error("按钮不见了");
			return r;
		}),
	);
	for (const [i, a] of boxes.entries()) {
		expect(a.width).toBeGreaterThanOrEqual(24);
		for (const b of boxes.slice(i + 1)) {
			const x = Math.min(a.x + a.width, b.x + b.width) - Math.max(a.x, b.x);
			const y = Math.min(a.y + a.height, b.y + b.height) - Math.max(a.y, b.y);
			expect(Math.min(x, y)).toBeLessThanOrEqual(0.5);
		}
	}
	await buttons[2]?.click();
	await expect(page.getByRole("dialog", { name: "放大编辑" })).toBeVisible();
});
