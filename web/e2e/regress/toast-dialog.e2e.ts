/** 开着弹窗时来了通知：不盖住弹窗里能点的；放不下就先收着，关掉弹窗再出。整屏的层不收着，照常出。 */
import { expect, type Page, test } from "@playwright/test";

const toast = (page: Page) => page.locator("#toast-layer-notify [role=status]");

async function notify(page: Page, id: string) {
	const url = "/src/state/notifications.ts";
	await page.evaluate(
		async ([url, id]) => {
			const { notificationsStore } = await import(/* @vite-ignore */ url);
			notificationsStore.getState().onNotification({
				id,
				kind: "done",
				threadId: null,
				title: "图片压缩做完了",
				body: "首页小了一半",
				url: "/inbox",
				createdAt: Date.now(),
			});
		},
		[url, id] as const,
	);
}

/** 来一条不会自己收走的：只看放在哪儿，不和停留的 6 秒抢时间（慢机器上换一页就要五秒多）。 */
async function stay(page: Page, id: string) {
	await page.evaluate(async (url) => {
		const { notificationsStore } = await import(/* @vite-ignore */ url);
		notificationsStore.getState().holdToasts(true);
	}, "/src/state/notifications.ts");
	await notify(page, id);
}

async function quick(page: Page) {
	await page.goto("/inbox");
	await expect(
		page.locator('[data-inbox-section="you"] li').nth(2),
	).toBeVisible();
	if ((page.viewportSize()?.width ?? 0) < 768)
		await page.getByRole("button", { name: "侧边栏", exact: true }).click();
	await page
		.locator("button", { hasText: "件等你" })
		.filter({ visible: true })
		.first()
		.click();
	await expect(page.locator("[data-quick-panel]")).toBeVisible();
	await page.waitForTimeout(500);
}

/** 弹窗里露在屏幕上、点下去却点到通知的按钮。 */
const covered = (page: Page) =>
	page.evaluate(() => {
		const top = [...document.querySelectorAll('[aria-modal="true"]')].at(-1);
		return [...(top?.querySelectorAll("button, input, textarea") ?? [])]
			.filter((e) => {
				const r = e.getBoundingClientRect();
				return document
					.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)
					?.closest("#toast-layer-notify");
			})
			.map((e) => e.textContent || e.getAttribute("aria-label"));
	});

test("手机横屏：快速作答上面来了通知，换到右下，「先跳过」、关闭和通知都点得到", async ({
	page,
}) => {
	test.skip(!test.info().project.use.hasTouch, "手机");
	await page.setViewportSize({ width: 844, height: 390 });
	await quick(page);
	await notify(page, "ntf_land");
	await expect(toast(page)).toBeVisible();
	await page.waitForTimeout(300);
	expect(await covered(page)).toEqual([]);
	await toast(page).getByRole("button", { name: "关闭" }).click();
	await expect(toast(page)).toHaveCount(0);
	await expect(page.locator("[data-quick-panel]")).toBeVisible();
});

test("手机横屏：弹窗上下都占满时通知先收着，关掉弹窗再出，从那时起算时间", async ({
	page,
}) => {
	test.skip(!test.info().project.use.hasTouch, "手机");
	await page.setViewportSize({ width: 844, height: 390 });
	await quick(page);
	// 第二件长，占满上下
	await page.locator("[data-quick-skip]").click();
	await page.waitForTimeout(700);
	await notify(page, "ntf_held");
	await expect(toast(page)).toBeAttached();
	await expect(toast(page)).toBeHidden();
	// 收着的时候不计时
	await page.waitForTimeout(7000);
	await expect(toast(page)).toBeAttached();
	await page
		.locator("[data-quick-panel]")
		.getByRole("button", { name: "关闭" })
		.click();
	await expect(toast(page)).toBeVisible();
	await expect(toast(page)).toHaveCount(0, { timeout: 9000 });
});

test("竖屏、电脑：通知还在原来的地方", async ({ page }) => {
	await quick(page);
	await notify(page, "ntf_top");
	await expect(toast(page)).toBeVisible();
	await page.waitForTimeout(300);
	expect((await toast(page).boundingBox())?.y).toBeLessThan(80);
	expect(await covered(page)).toEqual([]);
});

/** 占满整屏的层：怎么打开、顶上哪个按钮要点得到。 */
const FULL: Record<string, { open(page: Page): Promise<void>; head: string }> =
	{
		放大编辑: {
			head: "收起",
			open: async (page) => {
				await page.goto("/t/T-0193a1b2-0000-7000-8000-00000000a001");
				const expand = page.getByRole("button", { name: "放大编辑" }).first();
				const input = page.locator('textarea, [contenteditable="true"]').last();
				await expect(input).toBeVisible();
				if (!(await expand.isVisible())) await input.click();
				await expand.click();
			},
		},
		环境抽屉: {
			head: "关闭",
			open: async (page) => {
				await page.goto("/stats/orbs");
				await page.locator("[data-orb-row]").first().click();
			},
		},
	};

for (const [name, { open, head }] of Object.entries(FULL))
	for (const [dir, width, height] of [
		["竖屏", 390, 844],
		["横屏", 844, 390],
	] as const)
		test(`手机整屏的层（${name}，${dir}）：通知照常出、到点收，顶上的按钮点得到`, async ({
			page,
		}) => {
			test.skip(!test.info().project.use.hasTouch, "手机");
			await page.setViewportSize({ width, height });
			await open(page);
			const layer = page.locator('[aria-modal="true"]').last();
			await expect(layer).toBeVisible();
			await page.waitForTimeout(600);
			await notify(page, "ntf_full");
			await expect(toast(page)).toBeVisible({ timeout: 1500 });
			await page.waitForTimeout(300);
			await expect(toast(page)).toBeVisible();
			expect(await covered(page)).toEqual([]);
			await expect(toast(page)).toHaveCount(0, { timeout: 9000 });
			await notify(page, "ntf_full_2");
			await expect(toast(page)).toBeVisible();
			await layer.getByRole("button", { name: head }).first().click();
			await expect(layer).toHaveCount(0);
		});

test("滚出弹窗、看不见的不算：命令面板下面空着就放下面", async ({ page }) => {
	test.skip(!test.info().project.use.hasTouch, "手机");
	await page.goto("/inbox");
	await expect(
		page.locator('[data-inbox-section="you"] li').first(),
	).toBeVisible();
	await page.keyboard.press("Control+k");
	const panel = page.locator('[aria-modal="true"]').last();
	await expect(panel.getByRole("option").first()).toBeVisible();
	await page.waitForTimeout(500);
	// 列表比面板长，滚出去的几行正好落在通知要放的地方
	const end = await panel.evaluate((e) => e.getBoundingClientRect().bottom);
	const rows = await panel
		.getByRole("option")
		.evaluateAll((all) => all.map((e) => e.getBoundingClientRect().bottom));
	expect(Math.max(...rows)).toBeGreaterThan(end + 200);
	await notify(page, "ntf_palette");
	await expect(toast(page)).toBeVisible();
	expect((await toast(page).boundingBox())?.y).toBeGreaterThan(end);
});

/** 标题栏和里面能点的，被通知压住的有哪些；`gap` 是通知离它们的底边多远。 */
const overHead = (page: Page, at?: "under") =>
	page.evaluate((at) => {
		const layer = document.querySelector<HTMLElement>(
			"#toast-layer-notify section",
		);
		if (layer && at) layer.dataset.at = at;
		const t = layer?.getBoundingClientRect();
		if (!layer || !t) throw new Error("没有通知");
		const head = [...document.querySelectorAll('[data-window-drag=""]')]
			.filter((bar) => {
				const r = bar.getBoundingClientRect();
				return r.height > 0 && r.top < 40 && r.bottom > 0;
			})
			.flatMap((bar) => [
				bar,
				...bar.querySelectorAll("button, a[href], input"),
			])
			.map((e) => ({ e, r: e.getBoundingClientRect() }))
			.filter(({ r }) => r.height > 0 && r.right > t.left && r.left < t.right);
		return {
			buttons: head.length - 1,
			covered: head
				.filter(({ r }) => r.bottom > t.top)
				.map(({ e }) => e.getAttribute("aria-label") ?? e.textContent),
			gap: t.top - Math.max(...head.map(({ r }) => r.bottom)),
		};
	}, at);

const PAGES = [
	["线程页", "/t/T-0193a1b2-0000-7000-8000-00000000a001", "textarea"],
	["收件箱", "/inbox", "[data-inbox-summary]"],
	["Bot", "/assistant", "[data-testid=bot-hero-avatar]"],
	[
		"Artifact",
		"/artifacts/art_01JDNAVARIANTS000000000000",
		'[role=toolbar][data-window-drag=""]',
	],
] as const;

for (const [name, path, ready] of PAGES)
	for (const turn of ["竖屏", "横屏"] as const)
		test(`手机${turn}（${name}）：通知在整个页头下面，页头里能点的都不压`, async ({
			page,
		}) => {
			test.skip(!test.info().project.use.hasTouch, "手机");
			if (turn === "横屏")
				await page.setViewportSize({ width: 844, height: 390 });
			await page.goto(path);
			await expect(page.locator(ready).first()).toBeVisible();
			await stay(page, "ntf_head");
			await expect(toast(page)).toBeVisible();
			await page.waitForTimeout(600);
			const seen = await overHead(page);
			expect(seen.buttons).toBeGreaterThan(0);
			expect(seen.covered).toEqual([]);
			expect(seen.gap).toBeLessThan(12);
		});

test("手机横屏（Bot）：批准卡的「拒绝」「看全文」也不压", async ({ page }) => {
	test.skip(!test.info().project.use.hasTouch, "手机");
	await page.setViewportSize({ width: 844, height: 390 });
	await page.goto("/assistant");
	const keys = [/^拒绝/, /看全文/].map((name) =>
		page.getByRole("button", { name }).first(),
	);
	for (const key of keys) await expect(key).toBeVisible();
	await stay(page, "ntf_gate");
	await expect(toast(page)).toBeVisible();
	await page.waitForTimeout(600);
	const end = await page
		.locator("#toast-layer-notify section")
		.evaluate((e) => e.getBoundingClientRect().bottom);
	for (const key of keys)
		expect((await key.boundingBox())?.y).toBeGreaterThan(end);
});

test("通知还露着时换到页头更高的页面，跟着往下让", async ({ page }) => {
	test.skip(!test.info().project.use.hasTouch, "手机");
	await page.goto("/inbox");
	await expect(page.locator("[data-inbox-summary]")).toBeVisible();
	await stay(page, "ntf_move");
	await expect(toast(page)).toBeVisible();
	await page.evaluate(() => {
		history.pushState(null, "", "/assistant");
		dispatchEvent(new PopStateEvent("popstate"));
	});
	await expect(page.locator("[data-testid=bot-hero-avatar]")).toBeVisible();
	await expect.poll(async () => (await overHead(page)).covered).toEqual([]);
	await expect(toast(page)).toBeVisible();
});

test("电脑上放在「页头下面」时也按真实的页头量", async ({ page }) => {
	test.skip(!!test.info().project.use.hasTouch, "电脑");
	for (const [, path, ready] of PAGES.slice(1)) {
		await page.goto(path);
		await expect(page.locator(ready).first()).toBeVisible();
		await stay(page, "ntf_under");
		await expect(toast(page)).toBeVisible();
		await page.waitForTimeout(600);
		const seen = await overHead(page, "under");
		expect(seen.covered).toEqual([]);
		expect(seen.gap).toBeLessThan(12);
	}
});
