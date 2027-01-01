/**
 * 手机上放大的桌面：横着看得到整块，竖着铺满高度，双指张合放大，画面跟着指针走。
 * 尺寸要真排版才量得出来，手势要真的触摸事件。
 */
import { expect, type Page, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";

type Finger = { x: number; y: number; id: number };

async function open(page: Page) {
	await page.goto(`/t/${THREAD}`);
	await page.getByTestId("thread-view-menu").first().click();
	await page.locator("[data-view=desktop]").first().click();
	await page.getByTestId("desktop-enlarge-button").click();
	await expect(
		page.locator("[data-testid=desktop-status][data-state=connected]"),
	).toHaveCount(1);
	// 只留放大后的那一份面板
	await expect(page.getByTestId("desktop-panel")).toHaveCount(1);
}

const rect = async (page: Page, sel: string) => {
	const r = await page.locator(sel).boundingBox();
	if (!r) throw new Error(`看不到 ${sel}`);
	return r;
};

async function touch(page: Page) {
	const cdp = await page.context().newCDPSession(page);
	return (type: "touchStart" | "touchMove" | "touchEnd", points: Finger[]) =>
		cdp.send("Input.dispatchTouchEvent", { type, touchPoints: points });
}

test.beforeEach(({ isMobile }) => {
	test.skip(!isMobile, "只有触屏有这一页");
});

test("横着看得到整块桌面，两边的按钮不压在画面上；收回后还在桌面页", async ({
	page,
}) => {
	await open(page);
	await page.setViewportSize({ width: 844, height: 390 });
	await expect
		.poll(async () => (await rect(page, ".remote-view")).height)
		.toBe(390);
	const view = await rect(page, ".remote-view");
	expect(view.width).toBeCloseTo(624, 0);
	// 桌面占屏幕四分之三左右
	expect((view.width * view.height) / (844 * 390)).toBeGreaterThan(0.7);
	const cells = await page.locator(".desk-cell").all();
	expect(cells.length).toBeGreaterThan(4);
	for (const c of cells) {
		const b = await c.boundingBox();
		if (!b) continue;
		expect(b.x + b.width <= view.x + 1 || b.x >= view.x + view.width - 1).toBe(
			true,
		);
		expect(b.y + b.height).toBeLessThanOrEqual(390);
	}
	await page.getByTestId("desktop-back").click();
	await page.setViewportSize({ width: 390, height: 844 });
	await expect(page.getByTestId("desktop-enlarge-button")).toBeVisible();
});

test("竖着放大、收回各放一段过渡；换走再回来不重放", async ({ page }) => {
	await page.addInitScript(() => {
		const w = window as unknown as { played: string[] };
		w.played = [];
		addEventListener("animationstart", (e) => {
			if (e.animationName.startsWith("desk-")) w.played.push(e.animationName);
		});
	});
	const played = () =>
		page.evaluate(() => (window as unknown as { played: string[] }).played);
	await open(page);
	await expect.poll(played).toEqual(["desk-full-in"]);
	await page.getByTestId("desktop-back").click();
	await expect.poll(played).toEqual(["desk-full-in", "desk-small-in"]);
	await page.getByTestId("rail-to-chat").first().click();
	await page.getByTestId("thread-view-menu").first().click();
	await page.locator("[data-view=desktop]").first().click();
	await expect(page.getByTestId("desktop-enlarge-button")).toBeVisible();
	await page.waitForTimeout(400);
	expect(await played()).toEqual(["desk-full-in", "desk-small-in"]);
});

test("接管后双指张开放大，单指滑动时画面跟着指针走，指针一直看得见", async ({
	page,
}) => {
	await open(page);
	const take = page.getByTestId("desktop-take");
	if (await take.count()) await take.click();
	await expect(page.getByTestId("desktop-release")).toBeVisible();
	await page.setViewportSize({ width: 844, height: 390 });
	await expect
		.poll(async () => (await rect(page, ".remote-view")).height)
		.toBe(390);
	const send = await touch(page);
	const two = (gap: number): Finger[] => [
		{ id: 1, x: 420 - gap, y: 200 },
		{ id: 2, x: 420 + gap, y: 200 },
	];
	await send("touchStart", two(40));
	for (const g of [50, 60, 80]) await send("touchMove", two(g));
	await send("touchEnd", []);
	const big = await rect(page, ".remote-view");
	expect(big.width).toBeCloseTo(1248, -1);

	const pad = await rect(page, "[data-testid=desktop-pad]");
	for (let i = 0; i < 4; i++) {
		await send("touchStart", [{ id: 1, x: 250, y: 200 }]);
		for (let x = 270; x <= 550; x += 40)
			await send("touchMove", [{ id: 1, x, y: 200 }]);
		await send("touchEnd", []);
		const dot = await rect(page, ".remote-pointer svg");
		expect(dot.x).toBeGreaterThanOrEqual(pad.x - 1);
		expect(dot.x).toBeLessThanOrEqual(pad.x + pad.width);
	}
	// 走到最右边：画面跟到头，不露出空白
	const end = await rect(page, ".remote-view");
	expect(end.x).toBeLessThan(big.x);
	expect(end.x + end.width).toBeGreaterThanOrEqual(pad.x + pad.width - 1);
});
