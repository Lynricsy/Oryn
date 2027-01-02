/** 收件箱：上下键换卡；断线时写内容停在几分钟前，出现和消失都不挪下面的卡。 */
import { expect, type Page, test } from "@playwright/test";

const cards = (page: Page) =>
	page.locator("[data-ask-list] > li:not([inert]) article");

/** 焦点在第几张卡上；不在卡上是 -1。 */
const at = (page: Page) =>
	cards(page).evaluateAll((all) =>
		all.findIndex((c) => c === document.activeElement),
	);

async function inbox(page: Page) {
	await page.goto("/inbox");
	await expect(cards(page).nth(2)).toBeVisible();
	await page.waitForTimeout(900);
}

test("上下键换卡：焦点看得见、整张露出来、名字念得出", async ({ page }) => {
	test.skip(!!test.info().project.use.hasTouch, "键盘");
	await inbox(page);
	// 只能写字的那张不抢焦点
	expect(await page.evaluate(() => document.activeElement?.tagName)).toBe(
		"BODY",
	);
	await page.keyboard.press("ArrowDown");
	expect(await at(page)).toBe(0);
	const total = await cards(page).count();
	for (let i = 1; i < total; i++) {
		// 比屏幕高的卡先滚到头再换
		for (let n = 0; n < 40 && (await at(page)) < i; n++)
			await page.keyboard.press("ArrowDown");
		expect(await at(page)).toBe(i);
		const look = await cards(page)
			.nth(i)
			.evaluate((c) => {
				const r = c.getBoundingClientRect();
				const view = c
					.closest("[data-inbox-scroll]")
					?.getBoundingClientRect() as DOMRect;
				return {
					top: r.top >= view.top - 1,
					whole: r.bottom <= view.bottom + 1 || r.height > view.height - 24,
					ring: getComputedStyle(c).outlineStyle,
					name: c.getAttribute("aria-label"),
				};
			});
		expect(look).toMatchObject({ top: true, whole: true });
		expect(look.ring).not.toBe("none");
		expect(look.name).toBeTruthy();
	}
	await page.keyboard.press("ArrowUp");
	expect(await at(page)).toBeGreaterThanOrEqual(total - 2);
});

test("正在打字、选着字、开着弹窗、按着 Shift 时不接管上下键", async ({
	page,
}) => {
	test.skip(!!test.info().project.use.hasTouch, "键盘");
	await inbox(page);
	await cards(page)
		.filter({ has: page.getByRole("button", { name: "说别的" }) })
		.first()
		.getByRole("button", { name: "说别的" })
		.click();
	const box = page.locator("[data-ask-list] textarea").first();
	await box.fill("第一行\n第二行");
	await page.keyboard.press("ArrowUp");
	await expect(box).toBeFocused();
	await box.evaluate((e) => (e as HTMLElement).blur());

	await cards(page)
		.first()
		.evaluate((c) => getSelection()?.selectAllChildren(c));
	await page.keyboard.press("ArrowDown");
	expect(await at(page)).toBe(-1);
	await page.evaluate(() => getSelection()?.removeAllRanges());
	await page.keyboard.press("Shift+ArrowDown");
	expect(await at(page)).toBe(-1);

	await page.keyboard.press("Control+k");
	await expect(page.locator('[aria-modal="true"]')).toBeVisible();
	await page.keyboard.press("ArrowDown");
	expect(await at(page)).toBe(-1);
	await page.keyboard.press("Escape");
	await expect(page.locator('[aria-modal="true"]')).toHaveCount(0);
	await page.evaluate(() => (document.activeElement as HTMLElement)?.blur());
	await page.keyboard.press("ArrowDown");
	expect(await at(page)).toBeGreaterThanOrEqual(0);
});

test("断线：写内容停在几分钟前，连上自己消失，卡片不挪", async ({ page }) => {
	await inbox(page);
	const note = page.locator("[data-inbox-stale]");
	const tops = () =>
		cards(page).evaluateAll((all) =>
			all.map((c) => Math.round(c.getBoundingClientRect().top)),
		);
	const before = await tops();
	const connect = (status: string, ago?: number) =>
		page.evaluate(
			async ([url, status, ago]) => {
				const { connectionStore } = await import(/* @vite-ignore */ url);
				connectionStore.setState({
					status,
					...(ago === undefined ? {} : { heardAt: Date.now() - ago }),
					...(status === "open" ? { heardAt: undefined } : {}),
				});
			},
			["/src/state/stores.ts", status, ago] as const,
		);
	await connect("reconnecting", 3 * 60_000);
	// 一两秒就连上的不说
	await page.waitForTimeout(1500);
	await expect(note).toHaveCount(0);
	await expect(note).toHaveText(/内容停在\s*3\s*分钟前/);
	expect(await tops()).toEqual(before);
	// 切回前台、网络恢复会从头重连，状态在两个之间来回换：那句一直在
	await page.evaluate(() => {
		const w = window as unknown as { gone: number };
		w.gone = 0;
		new MutationObserver(() => {
			if (!document.querySelector("[data-inbox-stale]")) w.gone++;
		}).observe(document.body, { childList: true, subtree: true });
	});
	for (const s of ["connecting", "reconnecting", "connecting"]) {
		await connect(s);
		await page.waitForTimeout(200);
	}
	await expect(note).toHaveText(/内容停在\s*3\s*分钟前/);
	expect(
		await page.evaluate(() => (window as unknown as { gone: number }).gone),
	).toBe(0);
	await connect("open");
	await expect(note).toHaveCount(0);
	expect(await tops()).toEqual(before);
});
