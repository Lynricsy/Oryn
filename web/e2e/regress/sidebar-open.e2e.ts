/**
 * 从侧栏打开东西：手机上盖着内容的侧栏抽屉要收起，目标真的看得见（在视口内、没有别的层盖着）；
 * 桌面常驻侧栏不动。位置与遮挡 jsdom 测不出来。
 */
import { expect, type Locator, type Page, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";
const ORB = "orb-01jcz8m3w4x5y6z7a8b9c0d1e2";
const DIR = "/home/user/workspace/repo";
const NEEDLE = "寻找这一行内容";

/** 侧栏此刻露在屏上（手机的下沉侧栏一直挂着，只看它的中点是不是自己）。 */
const sidebarOnTop = (page: Page) =>
	page.evaluate(() => {
		const el = document.querySelector("nav");
		if (!el) return false;
		const hit = document.elementFromPoint(60, innerHeight / 2);
		return !!hit && el.contains(hit);
	});

/** 中点在视口内，且点中的就是它。 */
const reachable = (target: Locator) =>
	target.evaluate((el) => {
		const r = el.getBoundingClientRect();
		// 长行可能横向超出：取露在视口里的那一段的中点
		const x = (Math.max(r.left, 0) + Math.min(r.right, innerWidth)) / 2;
		const y = r.top + r.height / 2;
		const inside = x > 0 && x < innerWidth && y > 0 && y < innerHeight;
		return inside && el.contains(document.elementFromPoint(x, y));
	});
const expectSeen = (target: Locator) =>
	expect.poll(() => reachable(target), { timeout: 10_000 }).toBe(true);

async function openThread(page: Page, isMobile: boolean) {
	await page.goto(`/t/${THREAD}`);
	await page.locator("[data-composer], textarea").first().waitFor();
	await page.evaluate(
		async ([orb, path, body]) => {
			const res = await fetch(
				`/api/v1/orbs/${orb}/fs/file?path=${encodeURIComponent(path)}`,
				{ method: "PUT", body },
			);
			if (!res.ok) throw new Error(await res.text());
		},
		[
			ORB,
			`${DIR}/needle.txt`,
			Array.from({ length: 800 }, (_, i) =>
				i === 599 ? NEEDLE : `第 ${i + 1} 行`,
			).join("\n"),
		] as const,
	);
	if (isMobile) {
		await page.getByRole("button", { name: "侧边栏", exact: true }).click();
		await expect.poll(() => sidebarOnTop(page)).toBe(true);
	}
}

/** 侧栏里的搜索入口 → 命令面板 → 一个动作。 */
async function runFromSidebar(page: Page, name: string) {
	await page.getByTestId("sidebar-search").click();
	await page.getByRole("combobox").fill(name);
	await page.getByRole("option", { name }).click();
}

/** 换到了 `url`：手机上侧栏让开了，桌面上还在原处。 */
const expectPage = async (page: Page, url: RegExp, isMobile: boolean) => {
	await expect(page).toHaveURL(url);
	if (isMobile) await expect.poll(() => sidebarOnTop(page)).toBe(false);
	else expect(await sidebarOnTop(page)).toBe(true);
};

test("侧栏进内容搜索、点结果：抽屉收起，目标行看得见", async ({
	page,
	isMobile,
}) => {
	await openThread(page, isMobile);
	await runFromSidebar(page, "搜索项目内容");
	const box = page.getByRole("combobox", { name: "搜索文件内容" });
	await box.fill(NEEDLE);
	await page.getByRole("option", { name: new RegExp(NEEDLE) }).click();
	await expect(page.getByRole("dialog")).toHaveCount(0);
	await expectSeen(
		page.locator(".cm-line").filter({ hasText: NEEDLE }).first(),
	);
	// 桌面常驻侧栏不动
	expect(await sidebarOnTop(page)).toBe(!isMobile);
});

test("侧栏里点「N 件等你」去处理：抽屉收起", async ({ page, isMobile }) => {
	await openThread(page, isMobile);
	const from = page.url();
	await page.getByTestId("inbox-waiting").click();
	const go = page.locator("[data-quick-card] header button").first();
	// 排在最前的可能就是当前线程，翻到别的那张
	await page.locator("[data-quick-skip]").click();
	await go.click();
	await expect(page).not.toHaveURL(from);
	await expectPage(page, /./, isMobile);
});

test("侧栏进命令面板、去下一个等我的线程：抽屉收起", async ({
	page,
	isMobile,
}) => {
	await openThread(page, isMobile);
	const from = page.url();
	await runFromSidebar(page, "下一个等我的线程");
	await expect(page).not.toHaveURL(from);
	await expectPage(page, /./, isMobile);
});

test("侧栏进命令面板、分叉当前线程：抽屉收起", async ({ page, isMobile }) => {
	await openThread(page, isMobile);
	const from = page.url();
	await runFromSidebar(page, "分叉线程");
	await page
		.getByRole("dialog")
		.getByRole("button", { name: "分叉", exact: true })
		.click();
	await expect(page).not.toHaveURL(from);
	await expectPage(page, /\/t\//, isMobile);
});

test("侧栏里新建空间：抽屉收起", async ({ page, isMobile }) => {
	await openThread(page, isMobile);
	await page.getByRole("button", { name: "新建空间" }).click();
	await page.getByRole("textbox", { name: /^名称/ }).fill("发版");
	await page.getByRole("button", { name: "创建", exact: true }).click();
	await expectPage(page, /\/space\//, isMobile);
});

test("侧栏线程行的菜单里点「打开」：抽屉收起", async ({ page, isMobile }) => {
	await openThread(page, isMobile);
	const link = page
		.locator(`nav a[href^="/t/"]:not([href$="${THREAD}"])`)
		.first();
	const href = await link.getAttribute("href");
	await link.click({ button: "right" });
	await page.getByRole("menuitem", { name: "打开", exact: true }).click();
	await expectPage(page, new RegExp(`${href}$`), isMobile);
});
