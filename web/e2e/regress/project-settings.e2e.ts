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
		const w = window as unknown as {
			seen: number[];
			first?: number;
			last?: number;
		};
		w.seen = [];
		// 卸下的那一刻量，不靠逐帧采样：机器忙时会漏掉最后几帧
		const remove = Node.prototype.removeChild;
		Node.prototype.removeChild = function <T extends Node>(child: T): T {
			if (child === (bar() as Node | null)) w.last = height();
			return remove.call(this, child) as T;
		};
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
	const { first, last, seen } = await page.evaluate(() => {
		const w = window as unknown as {
			seen: number[];
			first?: number;
			last?: number;
		};
		return { first: w.first, last: w.last, seen: w.seen };
	});
	expect(Math.abs((first ?? 0) - plain)).toBeLessThan(1);
	expect(Math.abs((last ?? 0) - plain)).toBeLessThan(1);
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

for (const [where, url, name] of [
	["环境页的脚本", ENV, "初始化脚本"],
	["GitHub 页的检查命令", ENV.replace("environment", "github"), "检查"],
] as const)
	test(`软键盘弹出：${where}和保存条都整个露在键盘上面，框在条的上面`, async ({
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
		await page.goto(url);
		const box = page.getByRole("textbox", { name, exact: true });
		await expect(box).toBeVisible();
		// 上面的卡还在读数据时会变高
		if (url === ENV) {
			await expect(page.getByTestId("env-snapshots")).toContainText("份");
			await expect(page.getByText(/存着 \d+ 份/)).toBeVisible();
		} else await expect(page.getByTestId("github-trigger-row")).toBeVisible();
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
		const view = page.viewportSize();
		if (!view) throw new Error("没有视口");
		const keyboardTop = view.height - KEYBOARD;
		// 还没打字、保存条没出来时，框就已经滚上来了
		await expect
			.poll(async () => {
				const r = await box.boundingBox();
				return r ? r.y + r.height : 9999;
			})
			.toBeLessThan(keyboardTop);
		await page.keyboard.type("x");
		const save = page
			.getByTestId("save-bar")
			.getByRole("button", { name: "保存" });
		// 滚动是连着动的，量到停下为止。条可能吸在键盘上沿，也可能刚好落在卡底原位（高 10px 左右）
		await expect(async () => {
			const b = await save.boundingBox();
			const r = await box.boundingBox();
			if (!b || !r) throw new Error("保存条或脚本框不在页面上");
			expect(b.y + b.height).toBeLessThan(keyboardTop);
			expect(b.y + b.height).toBeGreaterThan(keyboardTop - 40);
			expect(r.y + r.height).toBeLessThanOrEqual(b.y);
			expect(r.y).toBeGreaterThan(0);
		}).toPass({ timeout: 5_000 });
	});

const AGENT = ENV.replace("environment", "agent");

test("手机点开文件铺满整屏，改了没存先问再退回，返回键也一样", async ({
	page,
	hasTouch,
}) => {
	test.skip(!hasTouch, "只有手机上整屏打开");
	await page.goto(AGENT);
	const row = page.getByText("mcp.json", { exact: true });
	await row.click();
	const layer = page.getByTestId("file-overlay");
	const editor = layer.locator(".cm-content");
	await expect(editor).toBeVisible();
	const view = page.viewportSize();
	if (!view) throw new Error("没有视口");
	await expect
		.poll(() => layer.boundingBox())
		.toEqual({ x: 0, y: 0, width: view.width, height: view.height });
	// 没改过：直接退回
	await layer.getByRole("button", { name: "返回" }).click();
	await expect(layer).toHaveCount(0);

	await row.click();
	await editor.click();
	await page.keyboard.type("x");
	await page.goBack();
	const ask = page.getByRole("dialog", { name: "放弃没保存的内容？" });
	await expect(ask).toBeVisible();
	await ask.getByRole("button", { name: "取消" }).click();
	await expect(ask).toHaveCount(0);
	await expect(editor).toContainText("x");
	await layer.getByRole("button", { name: "返回" }).click();
	await ask.getByRole("button", { name: "放弃并关闭" }).click();
	await expect(layer).toHaveCount(0);
	await expect(page).toHaveURL(/settings\/agent$/);

	// 放弃的字不会再冒出来；刷新后停在列表，不自己弹出上次的文件
	await row.click();
	await expect(editor).toBeVisible();
	await expect(layer.locator("[data-unsaved]")).toHaveCount(0);
	await page.reload();
	await expect(row).toBeVisible();
	await expect(layer).toHaveCount(0);
});

test("Agent 页跟着窗口高矮走：页面自己不滚，底下两项设置一直在", async ({
	page,
	hasTouch,
}) => {
	test.skip(hasTouch, "看电脑布局");
	await page.goto(AGENT);
	const box = page.getByRole("region", { name: "Agent 配置" });
	const resume = page.getByRole("combobox", { name: /^崩溃后自动续跑/ });
	await expect(box.getByText("mcp.json", { exact: true })).toBeVisible();
	const size = page.viewportSize();
	if (!size) throw new Error("没有视口");
	const heightAt = async (height: number) => {
		await page.setViewportSize({ width: size.width, height });
		await expect(resume).toBeInViewport({ ratio: 1 });
		return (await box.boundingBox())?.height ?? 0;
	};
	const short = await heightAt(720);
	const tall = await heightAt(960);
	expect(Math.round(tall - short)).toBe(240);
});
