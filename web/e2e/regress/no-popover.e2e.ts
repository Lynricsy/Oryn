/** 不认识 popover 的旧系统（iOS 16.4～16.x、Chrome 113 以下）：选择器里带 `:popover-open` 就抛错，按键和收起输入框会没反应。 */
import { expect, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";

test.beforeEach(async ({ page }) => {
	await page.addInitScript(() => {
		Reflect.deleteProperty(HTMLElement.prototype, "showPopover");
		const refuse = (proto: Document | Element, names: string[]) => {
			for (const name of names) {
				const real = Reflect.get(proto, name);
				Reflect.set(proto, name, function (this: unknown, s: string) {
					if (s.includes(":popover-open")) throw new SyntaxError(s);
					return real.call(this, s);
				});
			}
		};
		refuse(Document.prototype, ["querySelector", "querySelectorAll"]);
		refuse(Element.prototype, ["querySelector", "querySelectorAll", "matches"]);
	});
});

test("电脑：Esc 收起查找条，再按不报错", async ({ page, hasTouch }) => {
	test.skip(hasTouch, "只管电脑");
	const errors: string[] = [];
	page.on("pageerror", (e) => errors.push(e.message));
	await page.goto(`/t/${THREAD}`);
	await page.getByTestId("transcript").waitFor();
	await page.keyboard.press("ControlOrMeta+f");
	await expect(page.getByTestId("find-bar")).toBeVisible();
	await page.keyboard.press("Escape");
	await expect(page.getByTestId("find-bar")).toHaveCount(0);
	await page.keyboard.press("Escape");
	expect(errors).toEqual([]);
});

test("手机：离开输入框后照常收成一行", async ({ page, hasTouch }) => {
	test.skip(!hasTouch, "只管手机");
	const errors: string[] = [];
	page.on("pageerror", (e) => errors.push(e.message));
	await page.goto(`/t/${THREAD}`);
	await page.getByTestId("transcript").waitFor();
	const input = page.getByRole("textbox").last();
	await input.tap();
	await expect(input).toBeFocused();
	const height = () =>
		page
			.locator("[data-composer]")
			.last()
			.evaluate((el) => el.getBoundingClientRect().height);
	const open = await height();
	// 点别处离开：刚点过输入框的那一下，单纯失焦不算离开
	await page.getByTestId("transcript").tap({ position: { x: 4, y: 120 } });
	await expect.poll(height).toBeLessThan(open);
	expect(errors).toEqual([]);
});
