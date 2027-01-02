/**
 * 项目设置的保存条：卡比窗口长时，在上面改一项，条贴着窗口底边就看得到；还原后收起、不留空档。
 * 在窗口底边的框里打字时，条浮出来不盖住它。位置、贴边与收放过程 jsdom 测不出来。
 */
import { expect, type Page, test } from "@playwright/test";

const SETTINGS = "/projects/prj_01JCZ0000000000000000ORYN/settings";
const ENV = `${SETTINGS}/environment`;
const OVERVIEW = `${SETTINGS}/overview`;
const formCard = (page: Page) => page.locator("section:has(> div > form)");

test("在长卡上面改一项：保存条整条露在窗口里，还原后卡回到原来的高度", async ({
	page,
}) => {
	await page.goto(ENV);
	const card = formCard(page);
	const row = page.getByLabel("节点", { exact: true });
	await expect(row).toBeVisible();
	// 等「现在」读完，下面的卡不再挪
	await expect(page.getByTestId("env-snapshots")).toContainText("份");
	await expect(page.getByText(/存着 \d+ 份/)).toBeVisible();
	const before = await card.evaluate((e) => e.getBoundingClientRect().height);
	const view = page.viewportSize();
	if (!view) throw new Error("没有视口");
	// 让卡的下半截留在窗口外
	await row.evaluate((e) => e.scrollIntoView({ block: "center" }));
	const end = await card.evaluate((e) => e.getBoundingClientRect().bottom);
	expect(end).toBeGreaterThan(view.height);

	await page.getByRole("switch", { name: "从快照启动" }).press("Space");
	const bar = page.getByTestId("save-bar");
	await expect(bar).toContainText("从快照启动");
	const save = bar.getByRole("button", { name: "保存" });
	await expect(save).toBeInViewport({ ratio: 1 });
	const box = await save.boundingBox();
	expect(box?.y).toBeGreaterThan(view.height / 2);

	await bar.getByRole("button", { name: "还原" }).click();
	await expect(bar).toHaveCount(0);
	await expect(page.getByRole("switch", { name: "从快照启动" })).toBeChecked();
	expect(await card.evaluate((e) => e.getBoundingClientRect().height)).toBe(
		before,
	);
});

test("在窗口底边的脚本框里打字：保存条浮出来，不盖住正在写的框", async ({
	page,
}) => {
	await page.goto(ENV);
	const box = page.getByLabel("初始化脚本");
	await expect(box).toBeVisible();
	await expect(page.getByTestId("env-snapshots")).toContainText("份");
	await expect(page.getByText(/存着 \d+ 份/)).toBeVisible();
	await box.evaluate((e) => {
		(e as HTMLElement).focus({ preventScroll: true });
		let s = e.parentElement;
		while (s && !/auto|scroll/.test(getComputedStyle(s).overflowY))
			s = s.parentElement;
		// 框的底边正好贴着窗口底边
		s?.scrollBy(0, e.getBoundingClientRect().bottom - innerHeight + 2);
	});
	await page.keyboard.type("x");
	const bar = page.getByTestId("save-bar");
	await expect(bar).toBeVisible();
	await expect
		.poll(async () => {
			const b = await bar.getByRole("button", { name: "保存" }).boundingBox();
			const r = await box.boundingBox();
			return !!b && !!r && r.y + r.height <= b.y;
		})
		.toBe(true);
	await expect(box).toBeFocused();
});

test("保存条收放不跳：刚挂上时和卸下前，卡和没有条时一样高，中间一路连着变", async ({
	page,
}) => {
	await page.emulateMedia({ reducedMotion: "no-preference" });
	await page.goto(OVERVIEW);
	const branch = page.getByLabel("基线分支");
	await expect(branch).toBeVisible();
	await expect(page.getByTestId("project-repo-mirror")).toContainText("同步于");
	const plain = await formCard(page).evaluate((card) => {
		const bar = () => card.querySelector("[data-testid=save-bar]");
		const height = () => card.getBoundingClientRect().height;
		const w = window as unknown as { seen: number[]; first?: number };
		w.seen = [];
		new MutationObserver(() => {
			if (bar() && w.first === undefined) w.first = height();
		}).observe(card, { childList: true, subtree: true });
		const tick = () => {
			if (bar()) w.seen.push(height());
			requestAnimationFrame(tick);
		};
		tick();
		return height();
	});
	const bar = page.getByTestId("save-bar");
	await branch.fill("develop");
	await expect(bar).toContainText("基线分支");
	await page.waitForTimeout(400);
	await branch.fill("main");
	await expect(bar).toHaveCount(0);
	const { first, seen } = await page.evaluate(() => {
		const w = window as unknown as { seen: number[]; first?: number };
		return { first: w.first, seen: w.seen };
	});
	expect(Math.abs((first ?? 0) - plain)).toBeLessThan(1);
	expect(Math.abs((seen.at(-1) ?? 0) - plain)).toBeLessThan(1);
	expect(Math.max(...seen)).toBeGreaterThan(plain + 40);
	// 只先长高、后变矮，中途不来回
	const top = seen.indexOf(Math.max(...seen));
	const grows = (a: number[]) => a.every((h, i) => h + 0.5 >= (a[i - 1] ?? 0));
	expect(grows(seen.slice(0, top + 1))).toBe(true);
	expect(grows(seen.slice(top).reverse())).toBe(true);
});

test("保存条让开屏幕底部的横条；弹出键盘时贴着键盘，两份不叠加", async ({
	page,
}) => {
	await page.goto(ENV);
	await expect(page.getByTestId("env-snapshots")).toContainText("份");
	await page
		.getByLabel("节点", { exact: true })
		.evaluate((e) => e.scrollIntoView({ block: "center" }));
	await page.getByRole("switch", { name: "从快照启动" }).press("Space");
	const save = page
		.getByTestId("save-bar")
		.getByRole("button", { name: "保存" });
	/** 「保存」底边离窗口底边多远 */
	const gap = async () => {
		const b = await save.boundingBox();
		const view = page.viewportSize();
		return b && view ? view.height - b.y - b.height : 0;
	};
	const inset = (name: string, px: number) =>
		page.evaluate(
			([k, v]) => document.documentElement.style.setProperty(k, v),
			[name, `${px}px`] as const,
		);
	const near = async (want: number) =>
		expect.poll(async () => Math.abs((await gap()) - want)).toBeLessThan(3);
	// 等它浮到位：条底到「保存」底边约 23
	await expect.poll(gap).toBeGreaterThan(20);
	await expect(page.getByTestId("save-bar")).toHaveCSS("opacity", "1");
	const plain = await gap();
	await inset("--host-safe-bottom", 34);
	// 宽屏的纸面自己离窗口底边有一段，和横条取大的
	await expect.poll(gap).toBeGreaterThanOrEqual(34 + 20);
	expect(await gap()).toBeLessThanOrEqual(plain + 34 + 1);
	await inset("--kb-inset", 300);
	await near(300 + 23);
});

test("不认 field-sizing 的浏览器：介绍有几行就露几行，改短了跟着变矮", async ({
	page,
}) => {
	await page.addInitScript(() => {
		const real = CSS.supports.bind(CSS);
		CSS.supports = ((...a: [string, string]) =>
			a[0] === "field-sizing" ? false : real(...a)) as typeof CSS.supports;
	});
	await page.goto(OVERVIEW);
	await page.addStyleTag({
		content: "textarea { field-sizing: fixed !important }",
	});
	const box = page.getByLabel("介绍");
	await box.fill("控制面、运行时和网页端都在这里。".repeat(11));
	const size = () =>
		box.evaluate((e) => ({ all: e.scrollHeight, shown: e.clientHeight }));
	const tall = await size();
	expect(tall.shown).toBeGreaterThan(50);
	// 边框占的 2px 在内边距里，不挡字
	expect(tall.all - tall.shown).toBeLessThanOrEqual(2);
	await box.fill("短");
	expect((await size()).shown).toBeLessThan(40);
});

test("软键盘弹出：正在写的脚本框滚到键盘和保存条上面，条贴着键盘", async ({
	page,
	hasTouch,
}) => {
	test.skip(!hasTouch, "只有触屏弹软键盘");
	// Chromium 没有软键盘：换上高度可以改的视觉视口，走和真机一样的 resize
	await page.addInitScript(() => {
		const vv = Object.assign(new EventTarget(), {
			height: innerHeight,
			width: innerWidth,
			scale: 1,
			offsetTop: 0,
			offsetLeft: 0,
			pageTop: 0,
			pageLeft: 0,
		});
		Object.defineProperty(window, "visualViewport", { value: vv });
	});
	await page.goto(ENV);
	const box = page.getByLabel("初始化脚本");
	await expect(box).toBeVisible();
	await expect(page.getByTestId("env-snapshots")).toContainText("份");
	await expect(page.getByText(/存着 \d+ 份/)).toBeVisible();
	await box.evaluate((e) => {
		e.scrollIntoView({ block: "end" });
		(e as HTMLElement).focus({ preventScroll: true });
	});
	const KEYBOARD = 380;
	await page.evaluate((kb) => {
		const vv = window.visualViewport as unknown as { height: number };
		vv.height = innerHeight - kb;
		window.visualViewport?.dispatchEvent(new Event("resize"));
	}, KEYBOARD);
	await page.keyboard.type("x");
	const view = page.viewportSize();
	if (!view) throw new Error("没有视口");
	const keyboardTop = view.height - KEYBOARD;
	const save = page
		.getByTestId("save-bar")
		.getByRole("button", { name: "保存" });
	await expect
		.poll(async () => {
			const b = await save.boundingBox();
			return b ? Math.abs(keyboardTop - 23 - b.y - b.height) : 999;
		})
		.toBeLessThan(3);
	const b = await save.boundingBox();
	const r = await box.boundingBox();
	expect(r && b && r.y + r.height).toBeLessThanOrEqual(b?.y ?? 0);
	expect(r?.y).toBeGreaterThan(0);
});
