/**
 * 手机上浮起来的操作面板：离屏幕边一样宽、每一项都点得到 44 高、横屏放得下、大字号时格子排成行；
 * 拨开关面板不动，进剪贴板再返回还在原处。jsdom 量不出尺寸，所以在真实浏览器里跑。
 */
import { expect, type Page, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";

async function openMore(page: Page) {
	await page.goto(`/t/${THREAD}`);
	await page.getByTestId("thread-view-menu").first().click();
	await page.locator("[data-view=desktop]").first().click();
	await page.getByTestId("desktop-enlarge-button").click();
	await page.getByTestId("desktop-more").last().click();
	await expect(page.getByTestId("desktop-sheet")).toBeVisible();
}

const measure = (page: Page) =>
	page.evaluate(async () => {
		const panel = document.querySelector<HTMLElement>(".float-sheet");
		if (!panel) throw new Error("面板没打开");
		await Promise.all(
			panel
				.getAnimations({ subtree: true })
				.map((a) => a.finished.catch(() => {})),
		);
		const r = panel.getBoundingClientRect();
		// 点按范围包括按钮伸出去的那一圈
		const low = [...panel.querySelectorAll<HTMLElement>("button")]
			.map((b) => {
				const extra = Math.max(
					...["::before", "::after"].map((at) => {
						const s = getComputedStyle(b, at);
						const top = Number.parseFloat(s.top);
						return s.content !== "none" && top < 0 ? -2 * top : 0;
					}),
				);
				return {
					name: b.textContent || b.ariaLabel,
					h: b.getBoundingClientRect().height + extra,
				};
			})
			.filter((b) => b.h < 43.9);
		return {
			left: r.left,
			right: innerWidth - r.right,
			bottom: innerHeight - r.bottom,
			top: r.top,
			height: r.height,
			low,
		};
	});

test.beforeEach(({ hasTouch }) => {
	test.skip(!hasTouch, "只有触屏有这种面板");
});

test("竖屏三边留 8，横屏居中放得下，每一项至少 44 高", async ({ page }) => {
	await openMore(page);
	const port = await measure(page);
	expect([port.left, port.right, port.bottom]).toEqual([8, 8, 8]);
	expect(port.low).toEqual([]);
	await page.setViewportSize({ width: 844, height: 390 });
	const land = await measure(page);
	expect(Math.abs(land.top - land.bottom)).toBeLessThan(1.5);
	expect(land.top).toBeGreaterThanOrEqual(8);
	expect(land.low).toEqual([]);
});

test("拨开关、进剪贴板再返回，面板都不关；点确认的那一条高度不变", async ({
	page,
}) => {
	await openMore(page);
	const before = await measure(page);
	const watch = page.getByRole("switch", { name: "仅观看" });
	await watch.click();
	await expect(watch).toBeChecked();
	await page.getByTestId("desktop-sheet-browser").click();
	await expect(page.getByTestId("desktop-sheet-browser-confirm")).toBeVisible();
	expect((await measure(page)).height).toBe(before.height);
	await page
		.getByTestId("desktop-sheet")
		.getByRole("button", { name: "取消" })
		.click();
	await page.getByTestId("desktop-sheet-clipboard").click();
	await expect(page.getByTestId("desktop-clipboard")).toBeVisible();
	await page.getByRole("dialog").getByRole("button", { name: "返回" }).click();
	await expect(watch).toBeChecked();
	await page.keyboard.press("Escape");
	await expect(page.getByTestId("desktop-sheet")).toHaveCount(0);
});

test("英文大字号：格子排成行，字不断在词中间", async ({ page }) => {
	await openMore(page);
	await page.evaluate(async () => {
		const url = performance
			.getEntriesByType("resource")
			.map((e) => e.name)
			.filter((n) => /src\/i18n\/index\.ts/.test(n))
			.pop();
		const { default: i18n } = await import(url ?? "");
		await i18n.changeLanguage("en");
		document.documentElement.style.fontSize = "24px";
	});
	const tiles = page.locator(".act-tiles .act-item");
	await expect(tiles).toHaveCount(3);
	const boxes = await tiles.evaluateAll((els) =>
		els.map((e) => {
			const r = e.getBoundingClientRect();
			return { x: r.x, y: r.y, over: e.scrollWidth - e.clientWidth };
		}),
	);
	expect(new Set(boxes.map((b) => b.x)).size).toBe(1);
	expect(boxes.every((b) => b.over <= 0)).toBe(true);
});

test("剪贴板里写了没发：返回和往下拖都先问，取消后字还在；发过的直接收起", async ({
	page,
}) => {
	await openMore(page);
	await page.getByTestId("desktop-sheet-clipboard").click();
	const box = page.getByTestId("desktop-clipboard").getByRole("textbox");
	await box.pressSequentially("一段要发到桌面的字");
	const ask = page.getByRole("dialog", { name: /放弃没保存/ });
	const sheet = page.getByTestId("desktop-sheet");
	await page.getByRole("dialog").getByRole("button", { name: "返回" }).click();
	await ask.getByRole("button", { name: "取消" }).click();
	await expect(box).toHaveValue("一段要发到桌面的字");
	const cdp = await page.context().newCDPSession(page);
	const touch = (
		type: "touchStart" | "touchMove" | "touchEnd",
		touchPoints: { x: number; y: number }[],
	) => cdp.send("Input.dispatchTouchEvent", { type, touchPoints });
	const pull = async () => {
		const head = await page.locator(".fs-head").boundingBox();
		if (!head) throw new Error("没有标题");
		const x = head.x + head.width / 2;
		await touch("touchStart", [{ x, y: head.y + 10 }]);
		for (let i = 1; i <= 8; i++)
			await touch("touchMove", [{ x, y: head.y + 10 + i * 18 }]);
		await touch("touchEnd", []);
	};
	await pull();
	await ask.getByRole("button", { name: "取消" }).click();
	await expect(box).toHaveValue("一段要发到桌面的字");
	await page
		.getByTestId("desktop-clipboard")
		.getByRole("button", { name: "发送到桌面" })
		.click();
	await expect(page.getByRole("status").getByText("已发到桌面")).toBeVisible();
	await pull();
	await expect(ask).toHaveCount(0);
	await expect(sheet).toHaveCount(0);
});

test("选 Profile 在面板里翻页：缝宽不变、每一项 44 高；换完还在这一页，返回一层层退", async ({
	page,
}) => {
	await openMore(page);
	const sheet = page.locator(".float-sheet");
	const back = sheet.getByRole("button", { name: "返回" });
	await page.getByTestId("desktop-sheet-profile").click();
	await expect(sheet.getByRole("heading")).toHaveText("浏览器 Profile");
	await expect(page.getByTestId("desktop-sheet-current")).toContainText(
		"已登录 14 个站点",
	);
	const port = await measure(page);
	expect([port.left, port.right, port.bottom]).toEqual([8, 8, 8]);
	expect(port.low).toEqual([]);

	await page.getByTestId("desktop-sheet-egress").click();
	await expect(sheet.getByRole("heading")).toHaveText("出口");
	await back.click();
	await expect(sheet.getByRole("heading")).toHaveText("浏览器 Profile");

	await sheet.getByRole("button", { name: /淘宝采购/ }).click();
	await page.getByRole("button", { name: "切换", exact: true }).click();
	const current = page.getByTestId("desktop-sheet-current");
	await expect(current).toContainText("淘宝采购");
	// 当前的只在卡里，原来那个回到清单
	await expect(sheet.getByText("淘宝采购")).toHaveCount(1);
	await expect(
		sheet.getByRole("button", { name: /工作账号/ }),
	).not.toHaveAttribute("aria-current", "true");

	// 没用 Profile 时点卡片说一句登录态留在哪；换了就收
	await sheet.getByRole("button", { name: "不使用 Profile" }).click();
	await page.getByRole("button", { name: "切换", exact: true }).click();
	await expect(current).toContainText("不使用 Profile");
	await current.click();
	await expect(current).toContainText("登录态只留在这台 orb 上");
	await sheet.getByRole("button", { name: /淘宝采购/ }).click();
	const sure = page.getByRole("button", { name: "切换", exact: true });
	await expect(sure.or(current.getByText("淘宝采购")).first()).toBeVisible();
	if (await sure.isVisible()) await sure.click();
	await expect(current).toContainText("淘宝采购");
	await expect(sheet.getByText("登录态只留在这台 orb 上")).toHaveCount(0);

	await page.setViewportSize({ width: 844, height: 390 });
	const land = await measure(page);
	expect(land.top).toBeGreaterThanOrEqual(8);
	expect(land.low).toEqual([]);
	await back.click();
	await expect(page.getByTestId("desktop-sheet-profile")).toContainText(
		"淘宝采购",
	);
	await page.getByTestId("desktop-sheet-clipboard").click();
	expect((await measure(page)).low).toEqual([]);
});
