/**
 * 手机横竖屏切换、调整窗口宽度时布局换档：写到一半的内容、光标、滚动位置与焦点都留着，输入框不重建。
 */
import { expect, type Page, test } from "@playwright/test";

const PORTRAIT = { width: 390, height: 844 };
const LANDSCAPE = { width: 844, height: 390 };
const SCRIPT = Array.from({ length: 40 }, (_, i) => `echo step-${i}`).join(
	"\n",
);

/** 视口内能看到输入框（光标所在的控件没有被转出屏幕）。 */
const inView = (page: Page, selector: string) =>
	page.locator(selector).evaluate((el) => {
		const r = el.getBoundingClientRect();
		return r.bottom > 48 && r.top < innerHeight;
	});

test("项目设置：旋转后 setup 脚本、光标、输入框里的滚动位置都在", async ({
	page,
}) => {
	await page.setViewportSize(PORTRAIT);
	await page.goto("/projects");
	const href = await page
		.locator('a[href^="/projects/prj"]')
		.first()
		.getAttribute("href");
	await page.goto(`${href}/settings/environment`);
	const box = page.getByLabel(/^setup 脚本/);
	await box.fill(SCRIPT);
	await box.evaluate((el: HTMLTextAreaElement) => {
		el.dataset.probe = "setup";
		el.setSelectionRange(150, 155);
		el.scrollTop = 180;
	});
	// 选区在露出的几行里：选到露不出来的行时，浏览器会自己滚过去
	const place = () =>
		page
			.locator('[data-probe="setup"]')
			.evaluate((el: HTMLTextAreaElement) => [
				el.selectionStart,
				el.selectionEnd,
				el.scrollTop,
			]);
	await page.waitForTimeout(300);
	const before = await place();
	expect(before).toEqual([150, 155, 180]);
	for (const size of [LANDSCAPE, PORTRAIT, { width: 700, height: 800 }]) {
		await page.setViewportSize(size);
		await page.waitForFunction((w) => innerWidth === w, size.width);
		await page.waitForTimeout(300);
		const probe = page.locator('[data-probe="setup"]');
		await expect(probe).toHaveValue(SCRIPT);
		await expect(probe).toBeFocused();
		expect(await place()).toEqual(before);
		expect(await inView(page, '[data-probe="setup"]')).toBe(true);
	}
});

for (const [name, path] of [
	["Bot 主线", "/assistant/b/bot_primary"],
	["Space", "/space/spc_01JD0000000000000000SPC001"],
] as const)
	test(`${name}：换布局后输入框不重建，草稿、焦点与光标都在`, async ({
		page,
	}) => {
		await page.setViewportSize(PORTRAIT);
		await page.goto(path);
		const box = page.getByRole("textbox", { name: "消息", exact: true });
		await box.fill("写到一半的一句话");
		await box.evaluate((el: HTMLTextAreaElement) => {
			el.dataset.probe = "composer";
			el.setSelectionRange(2, 4);
		});
		for (const size of [LANDSCAPE, { width: 700, height: 800 }, PORTRAIT]) {
			await page.setViewportSize(size);
			await page.waitForTimeout(300);
			const probe = page.locator('[data-probe="composer"]');
			await expect(probe).toHaveValue("写到一半的一句话");
			await expect(probe).toBeFocused();
			expect(
				await probe.evaluate((el: HTMLTextAreaElement) => [
					el.selectionStart,
					el.selectionEnd,
				]),
			).toEqual([2, 4]);
			expect(await inView(page, '[data-probe="composer"]')).toBe(true);
		}
	});
