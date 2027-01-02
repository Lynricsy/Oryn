/**
 * 服务升级后旧网页的提示：什么时候插进侧栏、会不会点错、刷新后回不回原处。
 * 位置、悬停、滚动和真的刷新 jsdom 测不出来；要不要提示的规则在 `state/web-build.test.ts`。
 */
import { expect, type Locator, type Page, test } from "@playwright/test";
import { box, fromBottom, LAST, seed, seen, type Win } from "./long-chat";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";
const row = (page: Page) => page.getByTestId("new-version");
const card = (page: Page) => page.getByTestId("new-version-card");

/** 服务端换了一份网页：直接走到「已经核对过」这一步。 */
const updated = (
	page: Page,
	build = "/assets/index-new.js",
	showCard = false,
) =>
	page.evaluate(
		async ([served, card]) => {
			const at = "/src/state/web-build.ts";
			const m = await import(/* @vite-ignore */ at);
			m.webBuildStore.setState({ served, card });
		},
		[build, showCard] as const,
	);

/** 手指往回翻一段。手机 WebKit 没有滚轮 */
const drag = (on: Locator) =>
	on.evaluate(async (el) => {
		const touch = (type: string, clientY: number) => {
			const at = [{ identifier: 1, target: el, clientX: 180, clientY }];
			const on = type === "touchend" ? [] : at;
			el.dispatchEvent(
				Object.assign(new Event(type, { bubbles: true, cancelable: true }), {
					touches: on,
					targetTouches: on,
					changedTouches: at,
				}),
			);
		};
		touch("touchstart", 300);
		for (let i = 1; i <= 24; i++) {
			touch("touchmove", 300 + i * 20);
			el.scrollTop -= 100;
			await new Promise((done) => requestAnimationFrame(done));
		}
		touch("touchend", 780);
	});

/** 假装有一个附件正在传 */
const uploading = (page: Page) =>
	page.evaluate(async () => {
		const at = "/src/state/live-attachments.ts";
		const m = await import(/* @vite-ignore */ at);
		m.liveAttachments("probe", false).items.setState(
			[{ id: "x", status: "uploading" }],
			true,
		);
	});

/** 刚出来的一会儿不接点击，等过了再点 */
async function tapRow(page: Page) {
	await expect(row(page)).toBeInViewport();
	await page.waitForTimeout(600);
	await row(page).click();
}

async function open(page: Page, path = `/t/${THREAD}`) {
	await page.goto(path);
	await expect(page.locator("main")).toBeVisible();
	if (path.startsWith("/t/")) await page.getByTestId("transcript").waitFor();
}

test("服务端换了网页：回到前台后提示，点了刷新", async ({ page, hasTouch }) => {
	test.skip(hasTouch, "判断与宽度无关");
	await open(page);
	await page.mouse.move(900, 400);
	await page.route("**/", async (route) => {
		if (route.request().resourceType() !== "fetch") return route.fallback();
		const res = await route.fetch();
		const body = await res.text();
		await route.fulfill({
			response: res,
			body: body.replace("/src/main.tsx", "/assets/index-new.js"),
		});
	});
	await page.evaluate(() =>
		document.dispatchEvent(new Event("visibilitychange")),
	);
	await expect(row(page)).toBeVisible({ timeout: 20_000 });
	await expect(card(page)).toHaveCount(0);
	await Promise.all([page.waitForEvent("load"), tapRow(page)]);
	await expect(page).toHaveURL(new RegExp(`/t/${THREAD}$`));
});

test("电脑：鼠标停在侧栏上时不插，离开后再出；刚出来时点到别的行不算", async ({
	page,
	hasTouch,
}) => {
	test.skip(hasTouch, "只管电脑");
	await open(page);
	const nav = page.getByRole("navigation").first();
	const inbox = nav.getByTestId("inbox-entry");
	await inbox.hover();
	const before = await inbox.boundingBox();
	await updated(page);
	await page.waitForTimeout(1200);
	await expect(row(page)).toHaveCount(0);
	expect(await inbox.boundingBox()).toEqual(before);
	// 一出来就点到「收件箱」上：不换页；过一会儿照常
	await nav.evaluate((el) => {
		const seen = new MutationObserver(() => {
			if (!el.querySelector("[data-testid=new-version]")) return;
			seen.disconnect();
			el.querySelector<HTMLElement>("[data-testid=inbox-entry]")?.click();
		});
		seen.observe(el, { childList: true, subtree: true });
	});
	await page.mouse.move(900, 400);
	await expect(row(page)).toBeVisible();
	await page.waitForTimeout(700);
	await expect(page).toHaveURL(new RegExp(`/t/${THREAD}$`));
	await inbox.click();
	await expect(page).toHaveURL(/\/inbox/);
});

test("手机：手指按着侧栏时不插，抬起后再出", async ({
	page,
	hasTouch,
	browserName,
}) => {
	test.skip(!hasTouch || browserName !== "chromium", "按住不放只能用 CDP 发");
	await open(page);
	await page.locator("main [data-sidebar-toggle]").first().click();
	await expect(page.getByTestId("inbox-entry")).toBeInViewport();
	const c = await page.context().newCDPSession(page);
	await c.send("Input.dispatchTouchEvent", {
		type: "touchStart",
		touchPoints: [{ x: 200, y: 620 }],
	});
	// 拖着列表停在半路：一动不动会变成长按，系统会收走这次触摸
	for (const y of [605, 585, 560])
		await c.send("Input.dispatchTouchEvent", {
			type: "touchMove",
			touchPoints: [{ x: 200, y }],
		});
	await updated(page);
	await page.waitForTimeout(900);
	await expect(row(page)).toHaveCount(0);
	await c.send("Input.dispatchTouchEvent", {
		type: "touchEnd",
		touchPoints: [],
	});
	await expect(row(page)).toBeInViewport();
});

test("侧栏收着：出一张小卡，几秒后自己收走，再打开侧栏那一行还在", async ({
	page,
}) => {
	await open(page);
	const collapse = page.getByRole("button", { name: "收起侧边栏" }).first();
	if (await collapse.isVisible()) await collapse.click();
	await updated(page, "/assets/index-new.js", true);
	await expect(card(page)).toBeVisible();
	// 不盖页头那排按钮
	const under = await card(page).evaluate((el) => {
		const top = el.getBoundingClientRect().top;
		const head = [
			...document.querySelectorAll("main header button, main header a"),
		]
			.map((b) => b.getBoundingClientRect())
			.filter((b) => b.width > 0 && b.top < 60);
		return head.length > 0 && head.every((b) => b.bottom <= top);
	});
	expect(under).toBe(true);
	await expect(card(page)).toHaveCount(0, { timeout: 12_000 });
	await page.locator("main [data-sidebar-toggle]").first().click();
	await expect(row(page)).toBeInViewport();
});

test("刷新回到原处：翻到一半的对话还停在那一条，没有退出网站", async ({
	page,
	hasTouch,
}) => {
	await open(page);
	await updated(page);
	const log = box(page);
	const at = () =>
		log.evaluate((el) => {
			const top = el.getBoundingClientRect().top + 120;
			const rows = [...el.querySelectorAll<HTMLElement>("[data-index]")];
			const first = rows.find((r) => r.getBoundingClientRect().bottom > top);
			return {
				text: first?.textContent?.replace(/\s+/g, "").slice(0, 60),
				top: Math.round((first?.getBoundingClientRect().top ?? 0) - top),
			};
		});
	if (hasTouch) await drag(log);
	else {
		await log.hover();
		for (let i = 0; i < 6; i++) {
			await page.mouse.wheel(0, -400);
			await page.waitForTimeout(80);
		}
	}
	await page.waitForTimeout(500);
	const before = await at();
	const toggle = page.locator("main [data-sidebar-toggle]:visible").first();
	if (await toggle.count()) await toggle.click();
	await Promise.all([page.waitForEvent("load"), tapRow(page)]);
	await log.waitFor();
	await expect.poll(async () => (await at()).text).toBe(before.text);
	await expect
		.poll(async () => Math.abs((await at()).top - before.top))
		.toBeLessThanOrEqual(3);
	await expect(page).toHaveURL(new RegExp(`/t/${THREAD}$`));
});

test("附件还在传：先问，取消就什么都不动", async ({ page, hasTouch }) => {
	test.skip(hasTouch, "和宽度无关");
	await open(page);
	await updated(page);
	await uploading(page);

	await page.mouse.move(900, 400);
	await tapRow(page);
	const ask = page.getByRole("dialog");
	await expect(ask).toContainText("文件还没传完");
	await expect(ask).not.toContainText("没保存");
	await ask.getByRole("button", { name: "取消" }).click();
	await expect(ask).toHaveCount(0);
	await tapRow(page);
	await Promise.all([
		page.waitForEvent("load"),
		ask.getByRole("button", { name: "刷新" }).click(),
	]);
});

test("有没保存的内容：只问一次，浏览器不再问第二遍", async ({
	page,
	hasTouch,
}) => {
	test.skip(hasTouch, "和宽度无关");
	await page.goto("/settings/assistant-gate");
	const text = page.locator("main textarea:visible").first();
	await text.click();
	await page.keyboard.type("改了一点");
	await updated(page);
	await page.mouse.move(900, 400);
	await tapRow(page);
	const ask = page.getByRole("dialog");
	await expect(ask).toContainText("没保存的内容会丢");
	let again = 0;
	page.on("dialog", (d) => {
		again++;
		void d.accept();
	});
	await Promise.all([
		page.waitForEvent("load"),
		ask.getByRole("button", { name: "刷新" }).click(),
	]);
	expect(again).toBe(0);
});

test("从小卡点刷新要先问时，小卡收走，取消后侧栏那一行还在", async ({
	page,
	hasTouch,
}) => {
	test.skip(!hasTouch, "手机上没保存的内容多半是从小卡看到提示");
	await open(page);
	await uploading(page);
	await updated(page, "/assets/index-new.js", true);
	await card(page).getByRole("button", { name: "刷新" }).click();
	const ask = page.getByRole("dialog");
	await expect(ask).toContainText("文件还没传完");
	await expect(card(page)).toHaveCount(0);
	await ask.getByRole("button", { name: "取消" }).click();
	await page.locator("main [data-sidebar-toggle]").first().click();
	await expect(row(page)).toBeInViewport();
});

test("同时有几样要丢：框里都写着", async ({ page, hasTouch }) => {
	test.skip(hasTouch, "和宽度无关");
	await page.goto("/settings/assistant-gate");
	await page.locator("main textarea:visible").first().click();
	await page.keyboard.type("改了一点");
	await uploading(page);
	await page.evaluate(async () => {
		const at = "/src/lib/reload-page.ts";
		const m = await import(/* @vite-ignore */ at);
		m.holdsDesktop(() => true);
	});
	await updated(page);
	await page.mouse.move(900, 400);
	await tapRow(page);
	const ask = page.getByRole("dialog");
	await expect(ask).toContainText("没保存的内容会丢");
	await expect(ask).toContainText("文件还没传完");
	await expect(ask).toContainText("你正在操作桌面");
	await ask.getByRole("button", { name: "取消" }).click();
	await expect(ask).toHaveCount(0);
});

test("别处登记的也算：没存的文件改动，问过再刷新", async ({
	page,
	hasTouch,
}) => {
	test.skip(hasTouch, "和宽度无关");
	await open(page);
	await page.evaluate(async () => {
		const at = "/src/components/files/drafts.ts";
		const m = await import(/* @vite-ignore */ at);
		m.draftStore.setState({
			drafts: { k: { text: "改过", baseText: "原样", rev: 1 } },
		});
	});
	await updated(page);
	await page.mouse.move(900, 400);
	await tapRow(page);
	await expect(page.getByRole("dialog")).toContainText("没保存的内容会丢");
});

/** 刷新前停在很靠前的一条，要往前翻好几页才到；翻页的应答先扣着。 */
async function reloadFarBack(page: Page) {
	const id = "T-0193a1b2-0000-7000-8000-00000000a002";
	await seed(page, id);
	await page.goto(`/t/${id}`);
	await expect.poll(() => seen(page), { timeout: 30_000 }).toContain(LAST);
	await page.evaluate((thread) => {
		sessionStorage.setItem(
			"oryn.reload.place",
			JSON.stringify({
				path: location.pathname,
				at: Date.now(),
				reading: { [thread]: { seq: 300, top: 120 } },
				boxes: [],
			}),
		);
	}, id);
	await page.reload();
	await expect.poll(() => seen(page)).toContain(LAST);
	await expect
		.poll(() => page.evaluate(() => (globalThis as Win).__probe.asks))
		.toBe(1);
}
const release = (page: Page) =>
	page.evaluate(() => (globalThis as Win).__probe.release());
const asks = (page: Page) =>
	page.evaluate(() => (globalThis as Win).__probe.asks);

test("回原处要翻好几页：没人动就一直翻到那一条", async ({ page }) => {
	await reloadFarBack(page);
	await release(page);
	await expect(box(page).getByText("#300#", { exact: false })).toBeInViewport({
		timeout: 20_000,
	});
	expect(await asks(page)).toBeGreaterThan(2);
});

test("回原处的途中自己滚了：停在滚到的地方，不再往前翻", async ({
	page,
	hasTouch,
}) => {
	await reloadFarBack(page);
	if (hasTouch) await drag(box(page));
	else {
		await box(page).hover();
		await page.mouse.wheel(0, -400);
	}
	await expect.poll(() => fromBottom(page)).toBeGreaterThan(200);
	await page.waitForTimeout(500);
	const before = await fromBottom(page);
	await release(page);
	await page.waitForTimeout(2000);
	expect(Math.abs((await fromBottom(page)) - before)).toBeLessThan(8);
	expect(await asks(page)).toBe(1);
});

test("回原处的途中发了消息：停在最新，不被拉走", async ({ page }) => {
	await reloadFarBack(page);
	const input = page.getByRole("textbox").last();
	await input.click();
	await input.fill("先看最新的");
	await page.getByRole("button", { name: "发送" }).last().click();
	await expect(box(page).getByText("先看最新的")).toBeInViewport();
	await release(page);
	await page.waitForTimeout(2000);
	await expect(box(page).getByText("先看最新的")).toBeInViewport();
	expect(await fromBottom(page)).toBeLessThan(48);
	expect(await asks(page)).toBe(1);
});
