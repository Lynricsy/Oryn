/** 收件箱「做完了」：点开、收起、换一条、看完，页面都不跳。 */
import { expect, type Page, test } from "@playwright/test";

const top = (page: Page) =>
	page.locator("[data-inbox-scroll]").evaluate((el) => el.scrollTop);
const scrollTo = (page: Page, y: number) =>
	page.locator("[data-inbox-scroll]").evaluate((el, v) => {
		el.scrollTop = v;
	}, y);
const rowTop = (page: Page, id: string) =>
	page
		.locator(`[data-done-row="${id}"]`)
		.evaluate((el) => el.getBoundingClientRect().top);
const toggle = (page: Page, id: string) =>
	page.locator(`[data-done-row="${id}"] button[aria-expanded]`);

/** 把第一条滚到屏幕中间，返回前两条的 id。 */
async function open(page: Page): Promise<[string, string]> {
	await page.addInitScript(() =>
		localStorage.setItem("oryn.mock.done", "many"),
	);
	await page.goto("/inbox");
	await page.locator("[data-inbox-filter=ready]").click();
	const rows = page.locator("[data-done-row]");
	await expect(rows.nth(1)).toBeVisible();
	const [a, b] = await rows.evaluateAll((els) =>
		els.map((e) => e.getAttribute("data-done-row") ?? ""),
	);
	if (!a || !b) throw new Error("没有做完的线程");
	// 首次进入的依次出场放完再量
	await page.waitForTimeout(900);
	await scrollTo(page, 120);
	return [a, b];
}

test("点开读到底再收起，回到点开前的位置", async ({ page }) => {
	const [id] = await open(page);
	const before = await top(page);
	const at = await rowTop(page, id);
	expect(before).toBeGreaterThan(0);
	await toggle(page, id).click();
	await expect(page.locator("[data-done-reply]")).toBeVisible();
	expect(Math.abs((await rowTop(page, id)) - at)).toBeLessThanOrEqual(1);
	await scrollTo(page, before + 420);
	expect(await top(page)).toBeGreaterThan(before + 200);
	await toggle(page, id).click();
	await expect(page.locator("[data-done-reply]")).toHaveCount(0);
	expect(Math.abs((await top(page)) - before)).toBeLessThanOrEqual(1);
	expect(Math.abs((await rowTop(page, id)) - at)).toBeLessThanOrEqual(1);
});

test("读着一条时点开下一条：点的那条留在手指底下", async ({ page }) => {
	const [a, b] = await open(page);
	await toggle(page, a).click();
	await expect(page.locator("[data-done-seen]")).toBeVisible();
	await expect(page.locator("[data-done-reply]")).toBeVisible();
	// 留够余量：离页首太近时，上面收起后没有可滚的了，对不齐是正常的
	await scrollTo(page, (await top(page)) + (await rowTop(page, b)) - 200);
	const at = await rowTop(page, b);
	await toggle(page, b).click();
	await expect(toggle(page, b)).toHaveAttribute("aria-expanded", "true");
	await expect(toggle(page, a)).toHaveAttribute("aria-expanded", "false");
	expect(Math.abs((await rowTop(page, b)) - at)).toBeLessThanOrEqual(1);
});

test("读到底点「看完了」：回到点开前的位置，下一条补上来；能放回去", async ({
	page,
}) => {
	const [a, b] = await open(page);
	const before = await top(page);
	const at = await rowTop(page, a);
	await toggle(page, a).click();
	await expect(page.locator("[data-done-reply]")).toBeVisible();
	await page.locator("[data-done-seen]").scrollIntoViewIfNeeded();
	await page.locator("[data-done-seen]").click();
	await expect(page.locator(`[data-done-row="${a}"]`)).toHaveCount(0);
	expect(Math.abs((await top(page)) - before)).toBeLessThanOrEqual(1);
	expect(Math.abs((await rowTop(page, b)) - at)).toBeLessThanOrEqual(2);
	await page.getByRole("button", { name: "放回去" }).click();
	await expect(page.locator(`[data-done-row="${a}"]`)).toBeVisible();
});

test("标看完时那一行原地收起，中间没有一帧先消失再冒出来", async ({ page }) => {
	const [a] = await open(page);
	await page.evaluate((id) => {
		const seen: boolean[] = [];
		Object.assign(window, { __seen: seen });
		const tick = () => {
			seen.push(document.querySelector(`[data-done-row="${id}"]`) !== null);
			requestAnimationFrame(tick);
		};
		requestAnimationFrame(tick);
	}, a);
	await page
		.locator(`[data-done-row="${a}"]`)
		.getByRole("button", { name: "看完了" })
		.click();
	await expect(page.locator(`[data-done-row="${a}"]`)).toHaveCount(0);
	await page.waitForTimeout(300);
	const seen = await page.evaluate(
		() => (window as unknown as { __seen: boolean[] }).__seen,
	);
	expect(seen.slice(seen.indexOf(false))).not.toContain(true);
});
