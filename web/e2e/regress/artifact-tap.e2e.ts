/**
 * 选择模式下用手指点页面里的东西：点哪个选中哪个，一下只算一次。
 * WebKit 触屏只给本来就能点的元素补 `click`，段落、列表、图片没有；Chromium 都有。
 */
import { expect, type Page, test } from "@playwright/test";
import { frameClickable } from "./artifact-frame";

const PICTURE =
	"data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='120' height='40'%3E%3Crect width='120' height='40' fill='teal'/%3E%3C/svg%3E";
const html = (
	item: string,
) => `<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width"><style>body>*{margin:12px 24px}</style></head><body>
<p id="p">一段话</p><ul><li id="li">${item}</li></ul><img id="img" alt="图" src="${PICTURE}">
<p><button id="b">按钮</button></p><p><a id="a" href="#gone">链接</a></p><p id="n">0</p>
<div style="height:3000px">很长</div>
<script>let n=0;for(const id of ["b","a"])document.getElementById(id).addEventListener("click",()=>{document.getElementById("n").textContent=++n})</script>
</body></html>`;

const inner = (page: Page) => page.frameLocator("[data-testid=artifact-frame]");
const panel = (page: Page) => page.getByTestId("edit-panel");
/** 页面报来的点选次数 */
const picks = (page: Page) => page.evaluate<number>("picks");

async function open(page: Page) {
	await page.addInitScript(() => {
		let picks = 0;
		Object.defineProperty(window, "picks", { get: () => picks });
		window.addEventListener("message", (e) => {
			if (e.data?.kind === "select" && e.data.at) picks++;
		});
	});
	await page.goto("/artifacts");
	await page.getByText("本周习惯打卡").first().waitFor();
	const id = await page.evaluate(async (body) => {
		const url = "/src/mock/index.ts";
		const { mockServer } = await import(/* @vite-ignore */ url);
		const { artifacts } = (await (await fetch("/api/v1/artifacts")).json()) as {
			artifacts: { id: string; title: string }[];
		};
		const id = artifacts.find((a) => a.title === "本周习惯打卡")?.id;
		const write = (text: string) => mockServer.artifacts.write(id, text);
		Object.assign(window, { write });
		write(body);
		return id;
	}, html("一条"));
	await page.locator(`[data-artifact-id="${id}"]`).first().click();
	await expect(inner(page).locator("#li")).toHaveText("一条");
	await page.getByTestId("artifact-mode-select").click();
	await frameClickable(page);
}

async function pointOf(page: Page, selector: string) {
	const box = await inner(page).locator(selector).boundingBox();
	if (!box) throw new Error(`${selector} 不在页面上`);
	return [box.x + Math.min(box.width / 2, 20), box.y + box.height / 2] as const;
}

/** 点一下，等它和可能晚来的 `click` 都过去，再看选中了什么、算了几次。 */
async function tap(page: Page, selector: string, tag: string) {
	const before = await picks(page);
	await page.touchscreen.tap(...(await pointOf(page, selector)));
	await expect(panel(page)).toContainText(`<${tag}>`);
	await page.waitForTimeout(400);
	expect(await picks(page)).toBe(before + 1);
}

test.beforeEach(({ hasTouch }) => {
	test.skip(!hasTouch, "只有触屏能用手指点");
});

for (const [name, selector, tag] of [
	["段落", "#p", "p"],
	["列表", "#li", "li"],
	["图片", "#img", "img"],
	["按钮", "#b", "button"],
	["链接", "#a", "a"],
] as const)
	test(`点${name}：选中它，只算一次，页面自己的动作不触发`, async ({
		page,
	}) => {
		await open(page);
		await tap(page, selector, tag);
		await expect(inner(page).locator("#n")).toHaveText("0");
	});

test("页面换过版本后照样点得中，连着点几处都对", async ({ page }) => {
	await open(page);
	await tap(page, "#p", "p");
	await page.evaluate(
		(text) => (window as unknown as { write(s: string): void }).write(text),
		html("改过的一条"),
	);
	await expect(inner(page).locator("#li")).toHaveText("改过的一条");
	await frameClickable(page);
	await tap(page, "#li", "li");
	await expect(page.getByTestId("edit-text")).toHaveValue("改过的一条");
	await tap(page, "#b", "button");
	await tap(page, "#p", "p");
	await expect(page.getByTestId("edit-text")).toHaveValue("一段话");
	await expect(inner(page).locator("#n")).toHaveText("0");
});

test("页面里有东西一直自己滚着：点旁边的段落、按钮照样选中", async ({
	page,
}) => {
	await open(page);
	await inner(page)
		.locator("#p")
		.evaluate((p) => {
			const box = document.createElement("div");
			box.id = "log";
			box.style.cssText = "height:40px;overflow:auto";
			box.innerHTML = '<div style="height:4000px">滚动日志</div>';
			p.after(box);
			const roll = () => {
				box.scrollTop = (box.scrollTop + 3) % 3000;
				requestAnimationFrame(roll);
			};
			roll();
		});
	await expect
		.poll(() =>
			inner(page)
				.locator("#log")
				.evaluate((el) => el.scrollTop),
		)
		.toBeGreaterThan(0);
	await tap(page, "#p", "p");
	await tap(page, "#b", "button");
	await tap(page, "#li", "li");
});

test("滑动翻页、长按、双指：都不算点中", async ({ page, browserName }) => {
	test.skip(browserName !== "chromium", "只有 Chromium 能模拟按住与滑动的手指");
	await open(page);
	const cdp = await page.context().newCDPSession(page);
	const [x, y] = await pointOf(page, "#li");
	const touch = (type: string, ...at: [number, number][]) =>
		cdp.send("Input.dispatchTouchEvent", {
			type: type as "touchStart",
			touchPoints: at.map(([x, y], id) => ({ x, y, id })),
		});
	// 滑动翻页
	await touch("touchStart", [x, y]);
	for (let i = 1; i <= 10; i++) await touch("touchMove", [x, y - i * 8]);
	await touch("touchEnd");
	await expect
		.poll(() =>
			inner(page)
				.locator("html")
				.evaluate((el) => el.scrollTop),
		)
		.toBeGreaterThan(0);
	await inner(page)
		.locator("html")
		.evaluate((el) => el.scrollTo(0, 0));
	await page.waitForTimeout(300);
	// 长按
	await touch("touchStart", [x, y]);
	await page.waitForTimeout(900);
	await touch("touchEnd");
	await page.waitForTimeout(300);
	// 双指
	await touch("touchStart", [x, y]);
	await touch("touchStart", [x, y], [x + 80, y + 40]);
	await touch("touchEnd");
	await page.waitForTimeout(400);
	expect(await picks(page)).toBe(0);
	await expect(panel(page)).toHaveCount(0);
});
