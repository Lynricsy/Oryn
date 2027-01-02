/**
 * 手机的整页侧栏：占满整页、翻分区不动底下的对话、三条路回去都还在原处、底栏四周是列表、点数字跳过去看得见。
 * 位置、手势、真实历史 jsdom 测不出来。
 */
import { expect, type Page, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";

test.beforeEach(({ hasTouch }) => {
	test.skip(!hasTouch, "只管手机");
});

const card = (page: Page) => page.getByTestId("sink-card");
const left = (page: Page) =>
	card(page).evaluate((el) => Math.round(el.getBoundingClientRect().left));
const scroller = (page: Page) => page.locator("[data-active] [data-ps-scroll]");

async function swipe(page: Page, from: number, to: number, y = 420) {
	const c = await page.context().newCDPSession(page);
	const at = (x: number) => [{ x, y }];
	await c.send("Input.dispatchTouchEvent", {
		type: "touchStart",
		touchPoints: at(from),
	});
	for (let i = 1; i <= 8; i++)
		await c.send("Input.dispatchTouchEvent", {
			type: "touchMove",
			touchPoints: at(from + ((to - from) * i) / 8),
		});
	await c.send("Input.dispatchTouchEvent", {
		type: "touchEnd",
		touchPoints: [],
	});
}

const shown = async (page: Page, open: boolean) => {
	const width = page.viewportSize()?.width ?? 0;
	await expect.poll(() => left(page)).toBe(open ? width : 0);
};

async function openSide(page: Page) {
	// 首页有等你的事时，这颗按钮的名字会带上件数
	await page.locator("main [data-sidebar-toggle]").click();
	await shown(page, true);
}

test("翻分区不换底下的页；「对话」、左滑、返回键回去都在原处，没发的字还在", async ({
	page,
}) => {
	await page.goto("/projects");
	await page.goto(`/t/${THREAD}`);
	const box = page.getByTestId("transcript");
	await box.waitFor();
	const input = page.getByRole("textbox").last();
	await input.fill("写到一半的话");
	// 往上翻一段，不停在底部
	await box.evaluate((el) => {
		el.scrollTop -= 400;
	});
	const at = () => box.evaluate((el) => Math.round(el.scrollTop));
	await openSide(page);
	const before = await at();
	const ways = [
		() => page.getByTestId("sidebar-back").click(),
		() => swipe(page, 340, 60),
		() => page.goBack(),
	];
	for (const [i, back] of ways.entries()) {
		if (i > 0) await openSide(page);
		await page.locator('[data-tab="projects"]').click();
		await expect(page.getByTestId("sidebar-projects")).toBeVisible();
		await back();
		await shown(page, false);
		await expect(page).toHaveURL(new RegExp(THREAD));
		await expect(input).toHaveValue("写到一半的话");
		expect(Math.abs((await at()) - before)).toBeLessThanOrEqual(1);
	}
	// 开合三次没有多留历史：再按一次就离开
	await page.goBack();
	await expect(page).toHaveURL(/\/projects$/);
});

test("四个分区各记各的滚动位置", async ({ page }) => {
	await page.goto("/");
	await openSide(page);
	const y = await scroller(page).evaluate((el) => {
		el.scrollTop = 260;
		return el.scrollTop;
	});
	expect(y).toBeGreaterThan(0);
	for (const key of ["assistant", "projects", "more", "threads"])
		await page.locator(`[data-tab="${key}"]`).click();
	await expect
		.poll(() => scroller(page).evaluate((el) => el.scrollTop))
		.toBe(y);
	// 再点一次当前这项回到最上面
	await page.locator('[data-tab="threads"]').click();
	await expect
		.poll(() => scroller(page).evaluate((el) => el.scrollTop))
		.toBe(0);
});

test("底栏四周点到的是列表，滑到底时最后一块整个在底栏上面", async ({
	page,
}) => {
	await page.goto("/");
	await openSide(page);
	const around = await page.evaluate(() => {
		const bar = document
			.querySelector("[data-tabbar-slot]")
			?.getBoundingClientRect();
		if (!bar) return null;
		const list = (x: number, y: number) =>
			!!document.elementFromPoint(x, y)?.closest("[data-ps-scroll]");
		return {
			left: list(bar.left / 2, bar.top + 20),
			right: list((bar.right + innerWidth) / 2, bar.top + 20),
			below: list(innerWidth / 2, (bar.bottom + innerHeight) / 2),
			self: !list(innerWidth / 2, bar.top + 20),
		};
	});
	expect(around).toEqual({ left: true, right: true, below: true, self: true });
	for (const key of ["threads", "assistant"]) {
		await page.locator(`[data-tab="${key}"]`).click();
		await expect
			.poll(() =>
				scroller(page).evaluate((el) => {
					el.scrollTop = el.scrollHeight;
					const last = el.querySelector(".ps-pane")?.lastElementChild;
					const bar = document.querySelector("[data-tabbar-slot]");
					if (!last || !bar) return -1;
					return Math.round(
						bar.getBoundingClientRect().top -
							last.getBoundingClientRect().bottom,
					);
				}),
			)
			.toBe(12);
	}
});

test("点块头上的数字：跳到那条，停在底栏上面看得见", async ({ page }) => {
	await page.goto("/");
	await openSide(page);
	const jump = page.locator(".ps-jumps button").last();
	await jump.scrollIntoViewIfNeeded();
	await jump.click();
	const lit = page.locator("[data-flash]").first();
	await expect(lit).toBeVisible();
	await expect
		.poll(() =>
			lit.evaluate((el) => {
				const r = el.getBoundingClientRect();
				const bar = document
					.querySelector("[data-tabbar-slot]")
					?.getBoundingClientRect();
				return r.top >= 48 && !!bar && r.bottom <= bar.top;
			}),
		)
		.toBe(true);
});

test("横过来：侧栏和右侧栏后打开的那个留下，对话不被挤成一条", async ({
	page,
}) => {
	await page.setViewportSize({ width: 844, height: 390 });
	await page.goto(`/t/${THREAD}`);
	await page.getByTestId("transcript").waitFor();
	const ui = (fn: "side" | "panel") =>
		page.evaluate(async (fn) => {
			const m = await import("/src/state/ui.ts" as string);
			const s = m.uiStore.getState();
			if (fn === "panel") s.setPanel(true);
			else s.toggleSidebar();
		}, fn);
	const width = () =>
		page
			.getByTestId("transcript")
			.evaluate((el) => el.getBoundingClientRect().width);
	const nav = page.getByRole("navigation", { name: "侧边栏" });
	await expect(nav).toBeVisible();
	await ui("panel");
	await expect(page.locator("[data-sidebar=collapsed]")).toHaveCount(1);
	await expect.poll(width).toBeGreaterThan(300);
	await ui("side");
	await expect(page.locator("[data-sidebar=shown]")).toHaveCount(1);
	await expect.poll(width).toBeGreaterThan(300);
});

test("横过来：左边一列收得起、再打得开，底下那页不动", async ({ page }) => {
	for (const size of [
		{ width: 952, height: 440 },
		{ width: 700, height: 360 },
	]) {
		await page.setViewportSize(size);
		await page.goto(`/t/${THREAD}`);
		const column = page.locator(".ps[data-land]");
		const header = page.locator("[data-sidebar-toggle]:not(.ps-ib):visible");
		await page.getByTestId("transcript").waitFor();
		// 左列收着时页头才有开关
		if (await header.count()) await header.first().click();
		await expect(column).toBeInViewport();
		await column.getByRole("button", { name: "收起侧边栏" }).click();
		await expect(column).not.toBeInViewport();
		await header.first().click();
		await expect(column).toBeInViewport();
		expect(new URL(page.url()).pathname).toBe(`/t/${THREAD}`);
	}
});

test("横过来：点左列的分区只是看，不弹键盘；点「＋」才聚焦输入框", async ({
	page,
}) => {
	await page.setViewportSize({ width: 952, height: 440 });
	await page.goto("/projects");
	const column = page.locator(".ps[data-land]");
	const box = page.locator("main").getByRole("textbox").first();
	await column.locator('[data-tab="threads"]').click();
	await expect(page).toHaveURL(/\/$/);
	await expect(box).toBeVisible();
	// 聚焦发生在首页挂载时：输入框已经露出来，再多等一会儿也不该聚焦
	await page.waitForTimeout(400);
	await expect(box).not.toBeFocused();
	await column.locator(".ps-new").click();
	await expect(box).toBeFocused();
	await column.locator('[data-tab="projects"]').click();
	await expect(page).toHaveURL(/\/projects/);
	await column.locator(".ps-new").click();
	await expect(box).toBeFocused();
});

for (const lang of ["zh-CN", "en"])
	test(`「N 件等你」那行再窄也不贴着「收件箱」：放不下的头像不画半个，字不换行（${lang}）`, async ({
		page,
	}) => {
		await page.addInitScript((language) => {
			localStorage.setItem("oryn.language", language);
			localStorage.setItem("oryn.debug", "1");
			let mock: { languageSettings: unknown } | undefined;
			Object.defineProperty(window, "__orynMock", {
				get: () => mock,
				set: (m) => {
					m.languageSettings = { language };
					mock = m;
				},
			});
		}, lang);
		for (const [width, height] of [
			[320, 640],
			[952, 440],
			[700, 360],
		] as const) {
			await page.setViewportSize({ width, height });
			await page.goto(`/t/${THREAD}`);
			await page.getByTestId("transcript").waitFor();
			const toggle = page.locator("main [data-sidebar-toggle]:visible").first();
			if (await toggle.count()) await toggle.click();
			const row = page.locator("[data-active] .ps-inbox");
			await expect(row).toBeInViewport();
			await expect(row).toContainText(lang === "en" ? "waiting" : "件等你");
			// 量的是版式：件数和头像直接改成要看的几种
			const seen = await row.evaluate((el) => {
				const text = el.querySelector("b") as HTMLElement;
				const stack = el.querySelector(".ps-stack") as HTMLElement;
				const box = el.querySelector("a > span") as HTMLElement;
				const word = text.textContent ?? "";
				const all = [...stack.children];
				return [3, 2, 1].flatMap((faces) => {
					stack.replaceChildren(...all.slice(0, faces));
					return ["1", "12", "123", "999+"].map((n) => {
						text.textContent = word.replace(/^\d+/, n);
						const at = text.getBoundingClientRect();
						const top = stack.getBoundingClientRect().top;
						const kept = [...stack.children]
							.map((c) => c.getBoundingClientRect())
							.filter((r) => r.top < top + 20);
						return {
							faces,
							text: text.textContent,
							kept: kept.length,
							beside: at.left - Math.max(...kept.map((r) => r.right)),
							gap: box.getBoundingClientRect().left - at.right,
							cut: text.scrollWidth - text.clientWidth,
							high: at.height,
						};
					});
				});
			});
			for (const one of seen) {
				const at = `${width} ${JSON.stringify(one)}`;
				expect(one.gap, at).toBeGreaterThanOrEqual(12);
				expect(one.kept, at).toBeGreaterThanOrEqual(1);
				expect(one.beside, at).toBeGreaterThanOrEqual(7.9);
				expect(one.beside, at).toBeLessThan(27);
				expect(one.high, at).toBeLessThan(30);
				// 最窄的横屏放不下 999+，只有它截
				if (width > 700 || !one.text?.startsWith("999+"))
					expect(one.cut, at).toBeLessThanOrEqual(0);
			}
			if (width < 400) expect(seen[1]?.kept, `${width}`).toBe(3);
		}
	});
