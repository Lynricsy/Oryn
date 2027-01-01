/**
 * 手机上开着对话框时按返回：只关最上面那一层，下面的侧栏、文件页和当前页都不动；没保存的先问；正在提交的不动；
 * 一层一层退，没有空按。用真的浏览器历史走。
 */
import { expect, type Page, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";

test.beforeEach(({ hasTouch }) => {
	test.skip(!hasTouch, "只管手机");
});

const ui = (page: Page, act: "sidebar" | "files" | "open") =>
	page.evaluate(async (a) => {
		const m = await import("/src/state/ui.ts" as string);
		const s = m.uiStore.getState();
		if (a === "sidebar") s.toggleSidebar();
		if (a === "files") s.openPanel("files");
		return m.uiStore.getState().sidebarOpen as boolean;
	}, act);

const sheet = (page: Page) => page.locator(".float-sheet:not([data-ghost] *)");
const dialog = (page: Page) =>
	page
		.locator("[role=dialog][aria-modal=true]:not([data-ghost] *)")
		.filter({ visible: true });
const sidebarOpen = async () => {
	const m = await import("/src/state/ui.ts" as string);
	return m.uiStore.getState().sidebarOpen as boolean;
};

/** 顶上没有拦后退的标记，也没有开着的对话框 */
const settled = (page: Page) =>
	expect
		.poll(() => page.evaluate(() => history.state?.orynBackGuard ?? null))
		.toBeNull();

async function hold(page: Page, selector: string) {
	const el = page.locator(selector).filter({ visible: true }).first();
	await el.scrollIntoViewIfNeeded();
	const box = await el.boundingBox();
	if (!box) throw new Error(`${selector} 不可见`);
	const cdp = await page.context().newCDPSession(page);
	const touchPoints = [
		{ x: box.x + Math.min(box.width / 2, 90), y: box.y + box.height / 2 },
	];
	await cdp.send("Input.dispatchTouchEvent", {
		type: "touchStart",
		touchPoints,
	});
	await sheet(page).waitFor();
	await cdp.send("Input.dispatchTouchEvent", {
		type: "touchEnd",
		touchPoints: [],
	});
	await cdp.detach();
}

/** 先到「项目」，再到要测的页：退过头就会落回「项目」。 */
async function visit(page: Page, url: string) {
	await page.goto("/projects");
	await page.goto(url);
}

test("从侧栏长按改名：返回关对话框，再返回收侧栏，再返回才离开", async ({
	page,
}) => {
	await visit(page, "/");
	await page
		.locator(`a[href="/t/${THREAD}"]`)
		.first()
		.waitFor({ state: "attached" });
	await ui(page, "sidebar");
	await page.waitForTimeout(500);
	for (const key of ["rename", "labels", "delete"]) {
		await hold(page, `a[href="/t/${THREAD}"]`);
		await sheet(page).locator(`[data-menu-key=${key}]`).click();
		await expect(sheet(page)).toHaveCount(0);
		await expect(dialog(page)).toHaveCount(1);
		await page.waitForTimeout(300);
		await page.goBack();
		await expect(dialog(page)).toHaveCount(0);
		await settled(page);
		expect(await ui(page, "open")).toBe(true);
	}
	await page.goBack();
	await expect.poll(() => ui(page, "open")).toBe(false);
	await expect(page).toHaveURL(/\/$/);
	await page.goBack();
	await expect(page).toHaveURL(/\/projects$/);
});

test("文件页里重命名、删除：返回只关对话框，文件页还在", async ({ page }) => {
	await visit(page, `/t/${THREAD}`);
	await page.getByTestId("transcript").waitFor();
	await ui(page, "files");
	const row = '[role=treeitem][data-path$="README.md"]';
	for (const key of ["rename", "delete"]) {
		await hold(page, row);
		await sheet(page).locator(`[data-menu-key=${key}]`).click();
		await expect(dialog(page)).toHaveCount(1);
		await page.waitForTimeout(300);
		await page.goBack();
		await expect(dialog(page)).toHaveCount(0);
		await page.waitForTimeout(300);
		await expect(page.locator(row).filter({ visible: true })).toHaveCount(1);
	}
	await page.goBack();
	await expect(page.locator(row).filter({ visible: true })).toHaveCount(0);
	await expect(page).toHaveURL(new RegExp(THREAD));
	await page.goBack();
	await expect(page).toHaveURL(/\/projects$/);
});

test("来回开关几次不积历史：再按一次就离开", async ({ page }) => {
	await visit(page, "/artifacts");
	const length = () => page.evaluate(() => history.length);
	let first = 0;
	for (let i = 0; i < 3; i++) {
		await page.getByTestId("artifact-menu").first().click();
		await sheet(page).locator("[data-menu-key=rename]").click();
		await expect(
			dialog(page).getByRole("heading", { name: "重命名 Artifact" }),
		).toBeVisible();
		await page.waitForTimeout(200);
		if (i % 2) await dialog(page).getByRole("button", { name: "取消" }).click();
		else await page.goBack();
		await expect(dialog(page)).toHaveCount(0);
		await settled(page);
		await expect(page).toHaveURL(/\/artifacts$/);
		first ||= await length();
		expect(await length()).toBe(first);
	}
	await page.goBack();
	await expect(page).toHaveURL(/\/projects$/);
});

test("定时写了一半：返回先问，按返回等于留下，字还在；选丢弃才关", async ({
	page,
}) => {
	await visit(page, "/automations");
	await page.locator("article[data-schedule] h3 button").first().click();
	const text = dialog(page).getByRole("textbox").last();
	await text.fill("改到一半的内容");
	for (let i = 0; i < 2; i++) {
		await page.goBack();
		await expect(dialog(page)).toHaveCount(2);
		await page.waitForTimeout(200);
		// 确认框也是一层：返回 = 留下
		await page.goBack();
		await expect(dialog(page)).toHaveCount(1);
		await expect(text).toHaveValue("改到一半的内容");
		await page.waitForTimeout(300);
	}
	await page.goBack();
	await page.getByTestId("confirm-ok").click();
	await expect(dialog(page)).toHaveCount(0);
	await settled(page);
	await expect(page).toHaveURL(/\/automations$/);
	await page.goBack();
	await expect(page).toHaveURL(/\/projects$/);
});

// 浏览器按系统返回时会跳过「主人没碰过就压进去」的历史，测试里的返回不受这条规矩管，照它跳过去的结果来走
test("返回被浏览器多跳了几步：对话框和字都还在，也不新压历史", async ({
	page,
}) => {
	// 前一页要在同一次打开里：整页重新加载的，跳回去就不是这个页面了
	await visit(page, "/projects");
	await ui(page, "sidebar");
	await page.waitForTimeout(500);
	await page
		.getByTestId("section-tabbar")
		.getByRole("button", { name: "更多" })
		.click();
	await page.locator('a[href="/automations"]:visible').click();
	await expect(page).toHaveURL(/\/automations$/);
	await page.locator("article[data-schedule] h3 button").first().click();
	const text = dialog(page).getByRole("textbox").last();
	await text.fill("改到一半的内容");
	const length = await page.evaluate(() => history.length);
	for (let i = 0; i < 2; i++) {
		// 一步跳过这一整页，落到「项目」
		await page.evaluate(() => history.go(-2));
		await expect(dialog(page)).toHaveCount(2);
		await expect(page).toHaveURL(/\/automations$/);
		await page.evaluate(() => history.go(-2));
		await expect(dialog(page)).toHaveCount(1);
		await expect(text).toHaveValue("改到一半的内容");
		await expect(page).toHaveURL(/\/automations$/);
		expect(await page.evaluate(() => history.length)).toBe(length);
	}
});

test("浏览器有 CloseWatcher：系统返回只关最上面一层，Esc 不多关一层", async ({
	page,
}) => {
	// 系统返回在这里按不出来：把浏览器会叫响的那个记下来，照它的规矩（同一组一起响，后建的先响）叫
	await page.addInitScript(() => {
		const live: { onclose: (() => void) | null }[] = [];
		class Watcher {
			onclose: (() => void) | null = null;
			constructor() {
				live.push(this);
			}
			destroy() {
				const at = live.indexOf(this);
				if (at >= 0) live.splice(at, 1);
			}
		}
		Object.assign(window, {
			CloseWatcher: Watcher,
			systemBack: async () => {
				for (const w of live.splice(0).reverse()) {
					w.onclose?.();
					// 浏览器在两次回调之间会跑完微任务：先响的那层已经卸掉了
					await new Promise((done) => setTimeout(done));
				}
			},
		});
	});
	const back = () =>
		page.evaluate(() =>
			(window as unknown as { systemBack: () => void }).systemBack(),
		);
	// 按 Esc 时浏览器也会叫响它
	await page.addInitScript(() => {
		addEventListener("keydown", (e) => {
			if (e.key === "Escape")
				(window as unknown as { systemBack: () => void }).systemBack();
		});
	});
	await visit(page, "/automations");
	await page.locator("article[data-schedule] h3 button").first().click();
	const text = dialog(page).getByRole("textbox").last();
	await text.fill("改到一半的内容");
	for (const step of [back, () => page.keyboard.press("Escape")]) {
		await step();
		await expect(dialog(page)).toHaveCount(2);
		await page.waitForTimeout(200);
		await step();
		await expect(dialog(page)).toHaveCount(1);
		await expect(text).toHaveValue("改到一半的内容");
	}
	await back();
	await page.getByTestId("confirm-ok").click();
	await expect(dialog(page)).toHaveCount(0);
	await settled(page);
	await page.goBack();
	await expect(page).toHaveURL(/\/projects$/);
});

test("不认识 popover 的旧系统（iOS 16.4）：返回照样先问，再返回留下", async ({
	page,
}) => {
	await page.addInitScript(() => {
		Reflect.deleteProperty(HTMLElement.prototype, "showPopover");
		const find = Element.prototype.querySelector;
		Element.prototype.querySelector = function (this: Element, s: string) {
			if (s.includes(":popover-open")) throw new SyntaxError(s);
			return find.call(this, s);
		};
	});
	await visit(page, "/automations");
	await page.locator("article[data-schedule] h3 button").first().click();
	const text = dialog(page).getByRole("textbox").last();
	await text.fill("改到一半的内容");
	await page.goBack();
	await expect(dialog(page)).toHaveCount(2);
	await page.goBack();
	await expect(dialog(page)).toHaveCount(1);
	await expect(text).toHaveValue("改到一半的内容");
});

test("首次使用的同意框关不掉：返回照旧离开这一页，到了别的页框还在", async ({
	page,
}) => {
	await page.addInitScript(() => {
		Object.assign(window, {
			__ORYN_HOST__: { kind: "tauri", platform: "ios", bridge: 6 },
			__TAURI_INTERNALS__: {
				invoke: async (cmd: string) => {
					if (/^host_(header|tab_bar|sink)_/.test(cmd))
						throw new Error("native chrome off");
					return cmd === "host_ready" ? { bridge: 6, visible: true } : null;
				},
			},
		});
	});
	await page.goto("/settings");
	await page.locator('a[href="/settings/privacy"]:visible').click();
	await page.getByRole("button", { name: "撤回同意" }).first().click();
	await page.getByTestId("confirm-ok").click();
	const gate = page.getByRole("dialog", {
		name: "AI 功能会把你的数据发给这些服务",
	});
	await expect(gate).toBeVisible();
	await expect(dialog(page)).toHaveCount(1);
	await settled(page);
	await page.goBack();
	await expect(page).toHaveURL(/\/settings$/);
	await expect(gate).toBeVisible();
	await gate.getByRole("button", { name: "不同意" }).click();
	const declined = page.getByRole("dialog", {
		name: "不同意就无法使用 AI 功能",
	});
	await expect(declined).toBeVisible();
	await page.goForward();
	await expect(page).toHaveURL(/\/settings\/privacy$/);
	await page.goBack();
	await expect(page).toHaveURL(/\/settings$/);
	await expect(declined).toBeVisible();
});

test("手机上从侧栏打开、展开成宽屏再合上：返回不换页，问过才关，字还在", async ({
	page,
}) => {
	await visit(page, "/");
	await ui(page, "sidebar");
	await page.waitForTimeout(500);
	await page.getByRole("button", { name: "新建空间" }).click();
	const goal = page.getByRole("textbox", { name: /^目标/ });
	await goal.fill("展开也不能丢的目标");
	const asked = page.getByRole("dialog", { name: "放弃没保存的内容？" });
	for (const [i, width] of [390, 1000, 390].entries()) {
		await page.setViewportSize({ width, height: 844 });
		await page.waitForTimeout(600);
		await page.evaluate(() => history.back());
		await page.waitForTimeout(400);
		// 刚展开成宽屏时，侧栏留下的那条在最上面：第一次退掉的是它，再退才问
		if (i === 1) {
			await expect(goal).toHaveValue("展开也不能丢的目标");
			await page.evaluate(() => history.back());
		}
		await asked.getByRole("button", { name: "取消" }).click();
		await expect(asked).toHaveCount(0);
		await expect(goal).toHaveValue("展开也不能丢的目标");
		await expect(page).toHaveURL(/\/$/);
		await page.waitForTimeout(300);
	}
});

test("在侧栏里删掉正在看的线程：侧栏还开着，返回收侧栏，再返回离开，不落到已删的页", async ({
	page,
}) => {
	await visit(page, `/t/${THREAD}`);
	await page.getByTestId("transcript").waitFor();
	await ui(page, "sidebar");
	await page.waitForTimeout(500);
	await hold(page, `a[href="/t/${THREAD}"]`);
	await sheet(page).locator("[data-menu-key=delete]").click();
	await page.getByTestId("confirm-ok").click();
	await expect(page).not.toHaveURL(new RegExp(THREAD));
	await expect(dialog(page)).toHaveCount(0);
	await page.waitForTimeout(400);
	const home = page.url();
	expect(await page.evaluate(sidebarOpen)).toBe(true);
	await page.evaluate(() => history.back());
	await expect.poll(() => page.evaluate(sidebarOpen)).toBe(false);
	expect(page.url()).toBe(home);
	await page.evaluate(() => history.back());
	await expect(page).toHaveURL(/\/projects$/);
});

test("付款正在提交：返回不关也不换页，交完自己收", async ({ page }) => {
	await visit(page, "/settings/payments");
	await page.getByRole("button", { name: "安装" }).first().click();
	// 把提交压住，等返回按过了再放
	await page.evaluate(() => {
		const send = window.fetch;
		const w = window as unknown as { release: () => void };
		const held = new Promise<void>((done) => {
			w.release = done;
		});
		window.fetch = async (input, init) => {
			const url = input instanceof Request ? input.url : String(input);
			if (url.includes("alipay/wallet")) await held;
			return send(input, init);
		};
	});
	const bind = page.getByRole("button", { name: "输入授权码" });
	await expect(bind).toBeEnabled({ timeout: 20_000 });
	await bind.click();
	await dialog(page).getByRole("textbox").fill("123456");
	const submit = dialog(page).getByRole("button", { name: "提交" });
	await submit.click();
	await expect(submit).toBeDisabled();
	for (let i = 0; i < 2; i++) {
		await page.evaluate(() => history.back());
		await page.waitForTimeout(300);
		await expect(dialog(page)).toHaveCount(1);
		await expect(page).toHaveURL(/\/settings\/payments$/);
	}
	await page.evaluate(() =>
		(window as unknown as { release: () => void }).release(),
	);
	await expect(dialog(page)).toHaveCount(0);
	await settled(page);
	await page.goBack();
	await expect(page).toHaveURL(/\/projects$/);
});

test("从 Bot 侧栏打开建议：返回关建议，侧栏还在", async ({ page }) => {
	await visit(page, "/assistant/b/bot_primary");
	await page
		.getByRole("button", { name: /打开侧栏/ })
		.first()
		.click();
	const row = page
		.locator("button")
		.filter({ hasText: "webapp#142", visible: true })
		.first();
	await row.click();
	await expect(dialog(page)).toHaveCount(1);
	await page.waitForTimeout(300);
	await page.goBack();
	await expect(dialog(page)).toHaveCount(0);
	await expect(row).toBeVisible();
	await page.goBack();
	await expect(row).toBeHidden();
	await expect(page).toHaveURL(/bot_primary$/);
});

test("收件箱「做完了」长按出面板：返回只关面板，列表不动，点开着的那条还开着", async ({
	page,
}) => {
	await page.addInitScript(() =>
		localStorage.setItem("oryn.mock.done", "many"),
	);
	await page.goto("/projects");
	await page.goto("/inbox");
	await page.locator("[data-inbox-filter=ready]").click();
	const rows = page.locator("[data-done-row]");
	await expect(rows.nth(1)).toBeVisible();
	const [a, b] = await rows.evaluateAll((els) =>
		els.map((el) => el.getAttribute("data-done-row") ?? ""),
	);
	const toggle = page.locator(
		`[data-done-row="${a}"] [data-inbox-row] button[aria-expanded]`,
	);
	await page.waitForTimeout(900);
	await toggle.click();
	await expect(page.locator("[data-done-reply] .md")).toBeVisible();
	const scroll = page.locator("[data-inbox-scroll]");
	// 点开的那条滚出去一截，长按的是下面那条
	await page.locator(`[data-done-row="${b}"]`).evaluate((row) => {
		const box = row.closest("[data-inbox-scroll]");
		if (box) box.scrollTop += row.getBoundingClientRect().top - 300;
	});
	const at = await scroll.evaluate((el) => el.scrollTop);
	expect(at).toBeGreaterThan(0);
	const same = async () => {
		await expect(toggle).toHaveAttribute("aria-expanded", "true");
		await expect(page).toHaveURL(/\/inbox/);
		expect(
			Math.abs((await scroll.evaluate((el) => el.scrollTop)) - at),
		).toBeLessThanOrEqual(1);
	};
	for (let i = 0; i < 2; i++) {
		await hold(page, `[data-done-row="${b}"] [data-inbox-row]`);
		await page.waitForTimeout(300);
		await page.goBack();
		await expect(sheet(page)).toHaveCount(0);
		await settled(page);
		await same();
	}
	// 面板里再开对话框：返回也只关对话框
	await hold(page, `[data-done-row="${b}"] [data-inbox-row]`);
	await sheet(page).locator("[data-menu-key=rename]").click();
	await expect(dialog(page)).toHaveCount(1);
	await page.waitForTimeout(300);
	await page.goBack();
	await expect(dialog(page)).toHaveCount(0);
	await settled(page);
	await same();
});
