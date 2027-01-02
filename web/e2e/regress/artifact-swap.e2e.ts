/**
 * 普通浏览时页面换成新版本：新页面露出来的头一小段不收点击和触摸，宁可丢这一下，不点到新版同一处的另一个东西。
 * 那一小段只有几十毫秒，用例把它的计时按住，等 `settle` 才放开，不靠掐时间。
 */
import { expect, type Page, test } from "@playwright/test";
import { painted } from "./artifact-frame";

declare global {
	interface Window {
		__settle?: () => void;
	}
}

const frame = (page: Page) => page.frameLocator("[data-testid=artifact-frame]");
const hits = (page: Page) => frame(page).locator("#n");

/** 第二版在前面多插一个按钮：「甲」原来的地方换成了「插」。 */
const html = (names: string) =>
	`<!doctype html><html><head><meta charset="utf-8"><style>body{margin:0;height:4000px}button,a,input{display:block;box-sizing:border-box;width:200px;height:60px;margin:0;font-size:20px}</style></head><body>${[
		...names,
	]
		.map((n) => `<button id="${n}">${n}</button>`)
		.join(
			"",
		)}<a id="link" href="#gone">链接</a><input id="field"><p id="n"></p><script>addEventListener("click",(e)=>{document.getElementById("n").textContent+=e.target.id+" "})</script></body></html>`;

async function open(page: Page) {
	await page.addInitScript(() => {
		if (window === window.top) return;
		const real = window.setTimeout;
		const held: (() => void)[] = [];
		let holding = true;
		window.__settle = () => {
			holding = false;
			for (const run of held.splice(0)) run();
		};
		// 只按住这几十毫秒的计时，页面别的计时照走
		window.setTimeout = ((fn: () => void, ms?: number, ...rest: unknown[]) =>
			holding && ms !== undefined && ms <= 50
				? held.push(fn)
				: real(fn, ms, ...rest)) as typeof window.setTimeout;
	});
	await page.goto("/artifacts");
	await page.getByText("本周习惯打卡").first().waitFor();
	const write = (body: string) =>
		page.evaluate(async (body) => {
			const url = "/src/mock/index.ts";
			const { mockServer } = await import(/* @vite-ignore */ url);
			const { artifacts } = (await (
				await fetch("/api/v1/artifacts")
			).json()) as { artifacts: { id: string; title: string }[] };
			const id = artifacts.find((a) => a.title === "本周习惯打卡")?.id;
			mockServer.artifacts.write(id, body);
			return id;
		}, body);
	const id = await write(html("甲乙"));
	await page.locator(`[data-artifact-id="${id}"]`).first().click();
	await expect(frame(page).locator("button")).toHaveText(["甲", "乙"]);
	await painted(page);
	return {
		/** 换成第二版，停在它刚露出来的那一小段。 */
		async swap() {
			await write(html("插甲乙"));
			await expect(frame(page).locator("button")).toHaveText([
				"插",
				"甲",
				"乙",
			]);
			await painted(page);
		},
		settle: () =>
			frame(page)
				.locator("body")
				.evaluate(() => window.__settle?.()),
	};
}

async function at(page: Page, selector: string) {
	const box = await frame(page).locator(selector).boundingBox();
	if (!box) throw new Error(`${selector} 不在页面上`);
	return [box.x + box.width / 2, box.y + box.height / 2] as const;
}

async function press(page: Page, [x, y]: readonly [number, number]) {
	if (test.info().project.use.hasTouch) await page.touchscreen.tap(x, y);
	else await page.mouse.click(x, y);
}

test("第一次打开：露出来就能点", async ({ page }) => {
	await open(page);
	await press(page, await at(page, "#甲"));
	await expect(hits(page)).toHaveText("甲");
});

test("换了新版本，按老地方点下去：不点到新插的按钮，链接也不跳；接着再点就算数", async ({
	page,
}) => {
	const { swap, settle } = await open(page);
	const old = await at(page, "#甲");
	await swap();
	await press(page, old);
	await press(page, await at(page, "#link"));
	await settle();
	// 第二下紧接着来，不能被当成前一下的余波
	await press(page, old);
	await expect(hits(page)).toHaveText("插");
	expect(
		await frame(page)
			.locator("body")
			.evaluate(() => location.hash),
	).toBe("");
});

test.describe("按着鼠标跨过那一小段", () => {
	test.skip(({ hasTouch }) => hasTouch, "手指点按没有可拆开的按下与松手");

	test("整下都不算：不点中、不拖选，下一次点击照常", async ({ page }) => {
		const { swap, settle } = await open(page);
		const [x, y] = await at(page, "#甲");
		await swap();
		await page.mouse.move(x, y);
		await page.mouse.down();
		await settle();
		await page.mouse.move(x + 40, y + 200, { steps: 4 });
		await page.mouse.move(x, y, { steps: 4 });
		await page.mouse.up();
		expect(
			await frame(page)
				.locator("body")
				.evaluate(() => getSelection()?.toString()),
		).toBe("");
		await page.mouse.click(x, y);
		await expect(hits(page)).toHaveText("插");
	});

	test("键盘、滚动、页面脚本自己触发的点击不受影响", async ({ page }) => {
		const { swap } = await open(page);
		await swap();
		await frame(page).locator("#乙").focus();
		await page.keyboard.press("Enter");
		await expect(hits(page)).toHaveText("乙");
		await frame(page)
			.locator("#甲")
			.evaluate((el: HTMLElement) => el.click());
		await expect(hits(page)).toHaveText("乙 甲");
		await frame(page).locator("#field").focus();
		await page.keyboard.type("照常打字");
		await expect(frame(page).locator("#field")).toHaveValue("照常打字");
		await page.mouse.move(...(await at(page, "#甲")));
		await page.mouse.wheel(0, 300);
		await expect
			.poll(() =>
				frame(page)
					.locator("body")
					.evaluate(() => scrollY),
			)
			.toBeGreaterThan(0);
	});
});
