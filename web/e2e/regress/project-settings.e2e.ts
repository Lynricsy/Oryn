/**
 * 项目设置的保存条：卡比窗口长时，在上面改一项，条贴着窗口底边就看得到；还原后收起、不留空档。
 * 在窗口底边的框里打字时，条浮出来不盖住它。位置、贴边与收放过程 jsdom 测不出来。
 */
import { expect, type Page, test } from "@playwright/test";
import { notify } from "./notify";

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

/** 收放途中一段段量到的卡高，和卸下那一刻的 */
interface Steps {
	steps: { in: number[]; out: number[] };
	last?: number;
}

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
		const w = window as unknown as Steps;
		w.steps = { in: [], out: [] };
		// 过渡一开始就停住，从头到尾一段段量：不靠逐帧采样，机器忙、后台节流时也量得到
		const walk = (into: number[]) => {
			const moving = bar()?.getAnimations() ?? [];
			if (into.length > 0 || moving.length === 0) return;
			for (const a of moving) a.pause();
			for (const at of [0, 30, 60, 90, 120, 150, 180]) {
				for (const a of moving) a.currentTime = at;
				into.push(height());
			}
			// 量完从头照常播：没收完就卸下的话，下面那一刻的高度对不上
			for (const a of moving) {
				a.currentTime = 0;
				a.play();
			}
		};
		new MutationObserver(() => {
			const el = bar();
			if (el) walk((el as HTMLElement).inert ? w.steps.out : w.steps.in);
		}).observe(card, { childList: true, subtree: true, attributes: true });
		const remove = Node.prototype.removeChild;
		Node.prototype.removeChild = function <T extends Node>(child: T): T {
			if (child === (bar() as Node | null)) w.last = height();
			return remove.call(this, child) as T;
		};
		return height();
	});
	const bar = page.getByTestId("save-bar");
	await branch.fill("develop");
	await expect(bar).toContainText("基线分支");
	await expect(bar).toHaveCSS("opacity", "1");
	await branch.fill("main");
	await expect(bar).toHaveCount(0);
	const { steps, last } = await page.evaluate(() => {
		const { steps, last } = window as unknown as Steps;
		return { steps, last };
	});
	// 刚挂上、收完、卸下的那一刻都和没有条时一样高
	for (const h of [steps.in[0], steps.out.at(-1), last])
		expect(Math.abs((h ?? 0) - plain)).toBeLessThan(1);
	expect(steps.in.at(-1)).toBeGreaterThan(plain + 40);
	// 出现一路长高，收起一路变矮
	const grows = (a: number[]) => a.every((h, i) => h + 0.5 >= (a[i - 1] ?? 0));
	expect(grows(steps.in)).toBe(true);
	expect(grows([...steps.out].reverse())).toBe(true);
});

test("保存条让开屏幕底部的横条；弹出键盘时贴着键盘，两份不叠加", async ({
	page,
}) => {
	await page.goto(ENV);
	await expect(page.getByTestId("env-snapshots")).toContainText("份");
	await page
		.getByLabel("节点", { exact: true })
		.evaluate((e) => e.scrollIntoView({ block: "start" }));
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

test("用 Tab 走到靠下的开关：页头留在原处", async ({
	page,
	browserName,
	hasTouch,
}) => {
	test.skip(hasTouch, "手机没有 Tab");
	await page.setViewportSize({ width: 1280, height: 560 });
	await page.goto(ENV);
	await expect(page.getByTestId("env-snapshots")).toContainText("份");
	const crumb = page.getByRole("heading", { level: 1 });
	const top = (await crumb.boundingBox())?.y;
	await page.getByLabel("节点", { exact: true }).focus();
	const last = page.getByRole("switch", { name: "保存没推送的代码" });
	// Safari 里 Tab 只走输入框，Alt+Tab 才走到每个控件
	const tab = browserName === "webkit" ? "Alt+Tab" : "Tab";
	for (let i = 0; i < 20; i++) {
		if (await last.evaluate((e) => e === document.activeElement)) break;
		await page.keyboard.press(tab);
	}
	await expect(last).toBeFocused();
	expect((await crumb.boundingBox())?.y).toBe(top);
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

/** 浏览器里没有软键盘：换上高度可以改的视觉视口，走和真机一样的 resize */
function fakeKeyboard() {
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
}

for (const [where, url, name] of [
	["环境页的脚本", ENV, "初始化脚本"],
	["GitHub 页的检查命令", ENV.replace("environment", "github"), "检查"],
] as const)
	test(`软键盘弹出：${where}和保存条都整个露在键盘上面，框在条的上面`, async ({
		page,
		hasTouch,
	}) => {
		test.skip(!hasTouch, "只有触屏弹软键盘");
		await page.addInitScript(fakeKeyboard);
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

test("新建项目页：靠下的输入框在键盘弹出后滚上来，不被键盘的工具条压住", async ({
	page,
	hasTouch,
}) => {
	test.skip(!hasTouch, "只有触屏弹软键盘");
	await page.addInitScript(fakeKeyboard);
	await page.goto("/projects/new");
	const box = page.getByLabel("基线分支");
	await expect(box).toBeVisible();
	await box.focus();
	// 键盘上沿正好压在框的下沿：差一点点就会被盖住的那种
	const before = await box.boundingBox();
	if (!before) throw new Error("没有输入框");
	const keyboardTop = Math.round(before.y + before.height - 1);
	await page.evaluate((top) => {
		const vv = window.visualViewport as unknown as { height: number };
		vv.height = top;
		window.visualViewport?.dispatchEvent(new Event("resize"));
	}, keyboardTop);
	await expect
		.poll(async () => {
			const b = await box.boundingBox();
			return b ? keyboardTop - b.y - b.height : 0;
		})
		.toBeGreaterThanOrEqual(10);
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

test("Agent 页：键盘弹出后文件列表整块露在键盘上面，滚到底看得到最后一个", async ({
	page,
	hasTouch,
}) => {
	test.skip(!hasTouch, "只有触屏弹软键盘");
	await page.addInitScript(fakeKeyboard);
	await page.goto(AGENT);
	const box = page.getByRole("region", { name: "Agent 配置" });
	await expect(box.getByText("mcp.json", { exact: true })).toBeVisible();
	await box.getByPlaceholder("搜文件").focus();
	const keyboardTop = await page.evaluate(() => {
		const vv = window.visualViewport as unknown as { height: number };
		vv.height = innerHeight - 330;
		window.visualViewport?.dispatchEvent(new Event("resize"));
		return vv.height;
	});
	await expect
		.poll(async () => {
			const b = await box.boundingBox();
			return b ? b.y + b.height : Number.POSITIVE_INFINITY;
		})
		.toBeLessThanOrEqual(keyboardTop);
	// 看得到的高度都给文件列表，底下的设置让到后面
	const b = await box.boundingBox();
	expect(keyboardTop - (b ? b.y + b.height : 0)).toBeLessThan(40);
});

test("手机整屏编辑时来了通知：竖着横着都不盖住返回和保存", async ({
	page,
	hasTouch,
}) => {
	test.skip(!hasTouch, "只有手机上整屏打开");
	const upright = page.viewportSize();
	if (!upright) throw new Error("没有视口");
	await page.goto(AGENT);
	await page.getByText("mcp.json", { exact: true }).click();
	const layer = page.getByTestId("file-overlay");
	await layer.locator(".cm-content").click();
	await page.keyboard.type("x");
	await notify(page, "ntf_file");
	const toast = page.locator("#toast-layer-notify [role=status]").first();
	await expect(toast).toBeVisible();
	for (const size of [
		upright,
		{ width: upright.height, height: upright.width },
	]) {
		await page.setViewportSize(size);
		await expect(layer).toBeVisible();
		for (const name of ["返回", "保存"])
			await layer.getByRole("button", { name, exact: false }).first().click({
				trial: true,
			});
	}
});

test("电脑和平板窄一点：点文件在原处打开，不盖住整个窗口", async ({
	page,
	hasTouch,
}) => {
	test.skip(hasTouch, "手机另有整屏编辑");
	for (const width of [1100, 900, 640]) {
		await page.setViewportSize({ width, height: 800 });
		await page.goto(AGENT);
		await page.getByText("mcp.json", { exact: true }).first().click();
		await expect(page.locator(".cm-content")).toBeVisible();
		await expect(page.getByTestId("file-overlay")).toHaveCount(0);
		await expect(
			page.getByRole("combobox", { name: /^崩溃后自动续跑/ }),
		).toBeVisible();
	}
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
