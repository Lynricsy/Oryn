/**
 * 选择模式下页面换成新版本：帧还没重新进入选择模式时，点击、轻触与键盘都不能触发页面自己的按钮和链接。
 * 页面里一张不返回的图片拖住 `load`，父页在它之后才能重发选择模式。
 */
import { expect, type Page, test } from "@playwright/test";
import { frameClickable, painted } from "./artifact-frame";

const GATE = "/__gate.png";

const html = (text: string) =>
	`<!doctype html><html><head><meta charset="utf-8"></head><body><button id="b" style="font-size:24px;margin:16px">${text}</button><p><a id="a" href="#gone" style="font-size:24px;margin:16px">链接</a></p><p id="n">0</p><img alt="" src="http://127.0.0.1:5296${GATE}"><script>let n=0;const hit=()=>{document.getElementById("n").textContent=String(++n)};const b=document.getElementById("b");b.onclick=hit;document.getElementById("a").onclick=hit;b.focus()</script></body></html>`;

const frame = (page: Page) => page.frameLocator("[data-testid=artifact-frame]");
const artifact = (page: Page) => page.getByTestId("artifact-frame");
const count = (page: Page) => frame(page).locator("#n");
const mode = (page: Page) => page.getByTestId("artifact-mode-select");

const source = (page: Page) =>
	page.evaluate(async () => {
		const list = (await (await fetch("/api/v1/artifacts")).json()) as {
			artifacts: { id: string; title: string }[];
		};
		const id = list.artifacts.find((a) => a.title === "本周习惯打卡")?.id;
		return (await fetch(`/api/v1/artifacts/${id}/file?path=index.html`)).text();
	});

/** 直接在坐标上点按：不等元素可点。 */
async function hit(page: Page, selector: string) {
	const box = await frame(page).locator(selector).boundingBox();
	if (!box) throw new Error(`${selector} 不在页面上`);
	const [x, y] = [box.x + box.width / 2, box.y + box.height / 2];
	if (test.info().project.use.hasTouch) await page.touchscreen.tap(x, y);
	else await page.mouse.click(x, y);
}

async function click(page: Page, selector: string) {
	await frameClickable(page);
	await hit(page, selector);
}

/** 打开页面。`next` 存一个新版本，它的图片等到 `release` 才返回。 */
async function open(page: Page) {
	let gate: Promise<void> | undefined;
	let release = () => {};
	await page.route(`**${GATE}`, async (route) => {
		await gate;
		await route.fulfill({ status: 404 }).catch(() => {});
	});
	await page.goto("/artifacts");
	await page.getByText("本周习惯打卡").first().waitFor();
	const write = (text: string) =>
		page.evaluate(async (body) => {
			const url = "/src/mock/index.ts";
			const { mockServer } = await import(/* @vite-ignore */ url);
			const res = await fetch("/api/v1/artifacts");
			const list = (await res.json()) as {
				artifacts: { id: string; title: string }[];
			};
			const id = list.artifacts.find((a) => a.title === "本周习惯打卡")?.id;
			mockServer.artifacts.write(id, body);
			return id as string;
		}, html(text));
	const id = await write("第一版");
	await page.locator(`[data-artifact-id="${id}"]`).first().click();
	await expect(frame(page).locator("#b")).toHaveText("第一版");
	return {
		async next(text: string) {
			({ promise: gate, resolve: release } = Promise.withResolvers<void>());
			await write(text);
			await expect(frame(page).locator("#b")).toHaveText(text);
			// 没画出来的页面收不到点击，点了也证明不了什么
			await painted(page);
		},
		release: () => release(),
	};
}

/** 换版本之后、放行之前，把按钮和链接都点一遍，再按回车与空格。 */
async function poke(page: Page) {
	await hit(page, "#b");
	await hit(page, "#a");
	await page.keyboard.press("Enter");
	await page.keyboard.press("Space");
	await page.waitForTimeout(200);
}

test("选择模式：新版本就绪之前的点按与键盘不触发页面，就绪后照常点选", async ({
	page,
}) => {
	const { next, release } = await open(page);
	await mode(page).click();
	await click(page, "#b");
	await expect(page.getByTestId("edit-text")).toHaveValue("第一版");
	await next("第二版");
	await poke(page);
	await expect(count(page)).toHaveText("0");
	release();
	await click(page, "#a");
	await expect(page.getByTestId("edit-text")).toHaveValue("链接");
	await expect(count(page)).toHaveText("0");
	await mode(page).click();
	await click(page, "#b");
	await expect(count(page)).toHaveText("1");
});

test("选择模式：页面一直没就绪时能退出，退出后按钮可点", async ({ page }) => {
	const { next } = await open(page);
	await mode(page).click();
	await next("第二版");
	await poke(page);
	await expect(count(page)).toHaveText("0");
	// 键盘退出：焦点回到页面，不落到空处
	await page.getByTestId("artifact-select-exit").focus();
	await page.keyboard.press("Enter");
	await expect(artifact(page)).toBeFocused();
	await click(page, "#b");
	await expect(count(page)).toHaveText("1");
});

test("选择模式：换版本前焦点在页面里，就绪后还给页面，键盘能走出去", async ({
	page,
}) => {
	const { next, release } = await open(page);
	await mode(page).click();
	await artifact(page).focus();
	await next("第二版");
	await expect(artifact(page)).not.toBeFocused();
	release();
	await expect(artifact(page)).toBeFocused();
	await frameClickable(page);
	await expect
		.poll(async () => {
			await page.keyboard.press("Tab");
			return artifact(page).evaluate((el) => document.activeElement === el);
		})
		.toBe(false);
	await expect(count(page)).toHaveText("0");
});

test("选择模式：编辑面板里正在组字时换版本，字、焦点和组字都不断", async ({
	page,
}) => {
	const { next, release } = await open(page);
	await mode(page).click();
	await click(page, "#a");
	const field = page.getByTestId("edit-text");
	await expect(field).toHaveValue("链接");
	await field.press("End");
	const cdp = await page.context().newCDPSession(page);
	const compose = (text: string) =>
		cdp.send("Input.imeSetComposition", {
			text,
			selectionStart: text.length,
			selectionEnd: text.length,
		});
	await compose("n");
	await compose("ni");
	await next("第二版");
	await expect(artifact(page)).toHaveAttribute("inert");
	await compose("ni hao");
	await expect(field).toHaveValue("链接ni hao");
	await expect(field).toBeFocused();
	release();
	await frameClickable(page);
	await cdp.send("Input.insertText", { text: "你好" });
	await expect(field).toHaveValue("链接你好");
	await expect(field).toBeFocused();
	// 外部来了新版本，不自动覆盖：文字留着，重新选中后填回去、存上
	await click(page, "#a");
	await page.getByRole("button", { name: "填到当前元素" }).click();
	await expect.poll(() => source(page)).toContain(">链接你好</a>");
	expect(await source(page)).toContain(">第二版</button>");
});

test("没开选择模式：新版本没加载完也能点页面", async ({ page }) => {
	const { next } = await open(page);
	await next("第二版");
	await hit(page, "#b");
	await expect(count(page)).toHaveText("1");
	await frame(page).locator("#b").press("Enter");
	await expect(count(page)).toHaveText("2");
});
