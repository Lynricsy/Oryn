/**
 * 手机上的操作面板（长按与「…」）：离屏幕边一样宽、点得到 44 高、字不截断；旧菜单里的每一项都在；
 * 返回键先退面板里的一页，再关面板，不动下面那层。电脑上仍是下拉与右键菜单。
 */
import { expect, type Page, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";
const ROOM = "room_01JDROOMLAUNCH000000000001";

const sheet = (page: Page) => page.locator(".float-sheet:not([data-ghost] *)");

async function hold(page: Page, selector: string) {
	const el = page.locator(selector).filter({ visible: true }).first();
	await el.scrollIntoViewIfNeeded();
	const r = await el.boundingBox();
	if (!r) throw new Error("没有位置");
	const at = { x: r.x + Math.min(r.width / 2, 90), y: r.y + 20 };
	const cdp = await page.context().newCDPSession(page);
	await cdp.send("Input.dispatchTouchEvent", {
		type: "touchStart",
		touchPoints: [at],
	});
	await sheet(page).waitFor();
	await cdp.send("Input.dispatchTouchEvent", {
		type: "touchEnd",
		touchPoints: [],
	});
	await cdp.detach();
}

const openSidebar = (page: Page) =>
	page.evaluate(async () => {
		const m = await import("/src/state/ui.ts" as string);
		m.uiStore.getState().toggleSidebar();
	});

async function holdThread(page: Page) {
	await page.goto("/");
	await page.locator(`a[href="/t/${THREAD}"]`).first().waitFor({
		state: "attached",
	});
	await openSidebar(page);
	await page.waitForTimeout(500);
	await hold(page, `a[href="/t/${THREAD}"]`);
}

const places: Record<string, (page: Page) => Promise<void>> = {
	长按线程: holdThread,
	群聊标题: async (page) => {
		await page.goto(`/assistant/rooms/${ROOM}`);
		await page.getByTestId("room-title").click();
	},
	"Bot 名字": async (page) => {
		await page.goto("/assistant");
		await page.getByTestId("bot-hero").click();
	},
	自动化: async (page) => {
		await page.goto("/automations");
		await page
			.locator("article[data-schedule] button[aria-haspopup=menu]")
			.first()
			.click();
	},
	"Artifact 卡片": async (page) => {
		await page.goto("/artifacts");
		await page.getByTestId("artifact-menu").first().click();
	},
	消息操作: async (page) => {
		await page.goto(`/t/${THREAD}`);
		await page
			.getByRole("button", { name: "消息操作" })
			.filter({ visible: true })
			.last()
			.click();
	},
};

test.beforeEach(({ isMobile }) => {
	test.skip(!isMobile, "电脑上还是下拉与右键菜单");
});

for (const [name, go] of Object.entries(places))
	for (const width of [390, 320])
		test(`${name}（${width} 宽）：四边的缝一样，字不截断，点得到`, async ({
			page,
		}) => {
			await page.setViewportSize({ width, height: 844 });
			await go(page);
			await sheet(page).waitFor();
			await page.waitForTimeout(400);
			const m = await sheet(page).evaluate((s) => {
				const r = s.getBoundingClientRect();
				return {
					gap: [r.left, innerWidth - r.right, innerHeight - r.bottom],
					low: [...s.querySelectorAll("button")]
						.filter((b) => b.getBoundingClientRect().height < 44)
						.map((b) => b.textContent),
					cut: [...s.querySelectorAll(".act-name")]
						.filter((n) => n.scrollWidth > n.clientWidth + 1)
						.map((n) => n.textContent),
				};
			});
			expect(m.gap.map(Math.round)).toEqual([8, 8, 8]);
			expect(m.low).toEqual([]);
			expect(m.cut).toEqual([]);
		});

test("长按线程：旧菜单的每一项都在，没有重复", async ({ page }) => {
	await holdThread(page);
	const want = await page.evaluate(async () => {
		const m = await import("/src/lib/context-menu/store.ts" as string);
		return m.contextMenuStore
			.getState()
			.menu.groups.flatMap((g: { items: { key: string }[] }) =>
				g.items.map((i) => i.key),
			);
	});
	expect(want.length).toBeGreaterThan(8);
	const got = await sheet(page)
		.locator("[data-menu-key]")
		.evaluateAll((els) => els.map((e) => (e as HTMLElement).dataset.menuKey));
	expect([...got].sort()).toEqual([...want].sort());
});

test("返回键：先退回第一页，再关面板，侧栏还开着", async ({ page }) => {
	await holdThread(page);
	const open = () =>
		page.evaluate(async () => {
			const m = await import("/src/state/ui.ts" as string);
			return m.uiStore.getState().sidebarOpen as boolean;
		});
	await sheet(page).locator("[data-menu-key=snooze]").click();
	await expect(sheet(page).getByRole("heading")).toHaveText("稍后提醒");
	// 没有图标的行不画空底座
	await expect(sheet(page).locator(".act-tile:empty")).toHaveCount(0);
	await page.goBack();
	await expect(sheet(page).locator("[data-menu-key=snooze]")).toBeVisible();
	await page.goBack();
	await expect(sheet(page)).toHaveCount(0);
	expect(await open()).toBe(true);
	// 面板自己关掉时不留历史：再按一次返回就是收侧栏
	await hold(page, `a[href="/t/${THREAD}"]`);
	await sheet(page).getByRole("button", { name: "关闭" }).click();
	await expect(sheet(page)).toHaveCount(0);
	await page.waitForTimeout(300);
	await page.goBack();
	await expect.poll(open).toBe(false);
	await expect(page).toHaveURL(/\/$/);
});

test("从面板去别的页，返回一次就回来", async ({ page }) => {
	await page.goto("/artifacts");
	await page.getByTestId("artifact-menu").first().click();
	await sheet(page).locator("[data-menu-key=history]").click();
	await expect(page).toHaveURL(/\/artifacts\/art_.*history=1/);
	await page.goBack();
	await expect(page).toHaveURL(/\/artifacts$/);
});

for (const [key, title] of [
	["rename", "改名"],
	["labels", "标签"],
	["delete", "删除这条线程？"],
] as const)
	test(`从面板点「${key}」开的对话框，不会被面板收掉时退的那步历史带走`, async ({
		page,
	}) => {
		await holdThread(page);
		await sheet(page).locator(`[data-menu-key=${key}]`).click();
		await expect(sheet(page)).toHaveCount(0);
		// 等面板那条标记弹完
		await page.waitForTimeout(500);
		await expect(
			page.getByRole("dialog").getByRole("heading", { name: title }),
		).toBeVisible();
	});

test("从面板去别的页来回两遍：再按一次返回就离开，不留空的一步", async ({
	page,
}) => {
	await page.goto("/projects");
	await page.goto("/artifacts");
	for (let i = 0; i < 2; i++) {
		await page.getByTestId("artifact-menu").first().click();
		await sheet(page).locator("[data-menu-key=history]").click();
		await expect(page).toHaveURL(/history=1/);
		await page.goBack();
		await expect(page).toHaveURL(/\/artifacts$/);
	}
	await page.goBack();
	await expect(page).toHaveURL(/\/projects$/);
});
