/** 手机线程标题菜单：少用的在「更多」里，返回回到第一层；矮屏放不下时能滚到「删除线程」。 */
import { expect, test } from "@playwright/test";

const THREAD = "/t/T-0193a1b2-0000-7000-8000-00000000a001";

for (const [name, size] of [
	["一屏放得下", { width: 390, height: 844 }],
	["矮屏", { width: 375, height: 667 }],
] as const)
	test(`${name}：打开「更多」再返回，看得到「删除线程」`, async ({
		page,
		isMobile,
	}) => {
		test.skip(!isMobile, "电脑上是另一个菜单");
		await page.setViewportSize(size);
		await page.goto(THREAD);
		await page
			.getByTestId("compact-thread-header")
			.getByTestId("thread-title")
			.click();
		const menu = page.getByTestId("title-menu");
		const item = (label: string) =>
			menu.getByRole("menuitem", { name: label, exact: true });
		await expect(item("改名")).toBeVisible();
		await expect(item("标签")).toHaveCount(0);

		await item("更多").click();
		await expect(item("标签")).toBeVisible();
		await expect(item("改名")).toHaveCount(0);
		await item("更多").click(); // 顶上一行写着「更多」，点了返回
		await expect(item("改名")).toBeVisible();

		const remove = item("删除线程");
		const inside = () =>
			remove.evaluate((el) => {
				const r = el.getBoundingClientRect();
				const at = document.elementFromPoint(
					r.left + r.width / 2,
					r.bottom - 4,
				);
				return r.bottom <= innerHeight && el.contains(at);
			});
		if (size.height > 800) expect(await inside()).toBe(true);
		else {
			expect(await inside()).toBe(false);
			await menu.evaluate((el) => el.scrollTo(0, el.scrollHeight));
			expect(await inside()).toBe(true);
		}
		await remove.click();
		await expect(page.getByRole("dialog").last()).toContainText("删除");
	});
