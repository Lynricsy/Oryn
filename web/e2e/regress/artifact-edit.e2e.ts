/**
 * 元素直接编辑：保存在途时换到别的元素继续打字，没存上之后回来续写，打字后马上旋转屏幕（真实 Chromium 的帧重载、
 * 焦点、布局与输入法，jsdom 测不出来）。
 */
import { expect, type Page, test } from "@playwright/test";
import { frameClickable } from "./artifact-frame";

const HTML = `<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"></head><body>
<ul>
<li>第一条</li>
<li>第二条</li>
<li>第三条</li>
</ul>
</body></html>
`;

/**
 * 打开一个三条列表的页面并进选择模式；之后每个保存请求往返 `rtt` 毫秒；页面里置了 `failNextSave`
 * 的那次到不了服务端，设了 `replyAfter` 时写进去之后等它才应答。
 */
async function open(page: Page, rtt: number) {
	await page.goto("/artifacts");
	// 列表出来了，mock 才算装好
	await page.getByText("本周习惯打卡").first().waitFor();
	const id = await page.evaluate(
		async ([html, ms]) => {
			const url = "/src/mock/index.ts";
			const { mockServer } = await import(/* @vite-ignore */ url);
			const res = await fetch("/api/v1/artifacts");
			const list = (await res.json()) as {
				artifacts: { id: string; kind: string; title: string }[];
			};
			const id = list.artifacts.find((a) => a.title === "本周习惯打卡")?.id;
			mockServer.artifacts.write(id, html);
			const next = window.fetch;
			const wait = (n: number) => new Promise((r) => setTimeout(r, n));
			window.fetch = async (input, init) => {
				const req = input instanceof Request ? input : new Request(input, init);
				if (!req.url.endsWith("/element")) return next(req);
				await wait(ms / 2);
				const w = window as unknown as {
					failNextSave?: boolean;
					replyAfter?: Promise<void>;
				};
				if (w.failNextSave) {
					w.failNextSave = false;
					throw new TypeError("Failed to fetch");
				}
				const r = await next(req);
				await w.replyAfter;
				await wait(ms / 2);
				return r;
			};
			Object.assign(window, {
				readSource: async () =>
					(await fetch(`/api/v1/artifacts/${id}/file?path=index.html`)).text(),
			});
			return id;
		},
		[HTML, rtt] as const,
	);
	expect(id).toBeTruthy();
	// 站内跳转，保住上面的改动
	await page.locator(`[data-artifact-id="${id}"]`).first().click();
	await expect(items(page)).toHaveText(["第一条", "第二条", "第三条"]);
	await page.getByTestId("artifact-mode-select").click();
	// 帧里的运行时装好之前点选没有反应
	await expect(async () => {
		await hit(page, 1);
		await expect(field(page)).toBeVisible({ timeout: 500 });
	}).toPass();
}

const items = (page: Page) =>
	page.frameLocator("[data-testid=artifact-frame]").locator("li");
const field = (page: Page) => page.getByTestId("edit-text");
const source = (page: Page) =>
	page.evaluate(() =>
		(window as unknown as { readSource(): Promise<string> }).readSource(),
	);

/** 点第 `n` 条；触屏视口下轻触。先等帧能收到点击。 */
async function hit(page: Page, n: number) {
	await frameClickable(page);
	const item = items(page).nth(n);
	if (test.info().project.use.hasTouch) await item.tap();
	else await item.click();
}

async function pick(page: Page, n: number, text: string) {
	await hit(page, n);
	await expect(field(page)).toBeEnabled();
	await expect(field(page)).toHaveValue(text);
}

for (const rtt of [0, 150, 400, 1500]) {
	test(`往返 ${rtt} 毫秒：改完第 1 条 200 毫秒内改第 3 条，一字不丢、各写各的`, async ({
		page,
	}) => {
		await open(page, rtt);
		await pick(page, 0, "第一条");
		await field(page).press("End");
		await field(page).pressSequentially("，改得长一些");
		await page.waitForTimeout(100);
		await pick(page, 2, "第三条");
		const el = await field(page).elementHandle();
		await field(page).press("End");
		// 一直打字，跨过第一次保存返回与页面重载
		await field(page).pressSequentially(
			"abcdefghijklmnopqrstuvwxyz0123456789",
			{
				delay: 60,
			},
		);
		const typed = "第三条abcdefghijklmnopqrstuvwxyz0123456789";
		await expect(field(page)).toHaveValue(typed);
		await expect(field(page)).toBeFocused();
		expect(
			await field(page).evaluate((now, before) => now === before, el),
		).toBe(true);
		const want = HTML.replace("第一条", "第一条，改得长一些").replace(
			"第三条",
			typed,
		);
		await expect.poll(() => source(page), { timeout: 10_000 }).toBe(want);
		await expect(items(page)).toHaveText([
			"第一条，改得长一些",
			"第二条",
			typed,
		]);
		await expect(field(page)).toHaveValue(typed);
		await expect(field(page)).toBeFocused();
	});
}

test("输入法组字中保存返回：组字不断，拼音不落盘", async ({ page }) => {
	await open(page, 400);
	await pick(page, 0, "第一条");
	await field(page).fill("短");
	await pick(page, 1, "第二条");
	await field(page).press("End");
	const cdp = await page.context().newCDPSession(page);
	for (const s of ["n", "ni", "ni h", "ni ha", "ni hao"]) {
		await cdp.send("Input.imeSetComposition", {
			text: s,
			selectionStart: s.length,
			selectionEnd: s.length,
		});
		await page.waitForTimeout(400);
	}
	await expect(field(page)).toHaveValue("第二条ni hao");
	await expect.poll(() => source(page)).toBe(HTML.replace("第一条", "短"));
	await expect(field(page)).toHaveValue("第二条ni hao");
	await cdp.send("Input.insertText", { text: "你好" });
	await expect(field(page)).toHaveValue("第二条你好");
	await expect
		.poll(() => source(page))
		.toBe(HTML.replace("第一条", "短").replace("第二条", "第二条你好"));
	await expect(field(page)).toHaveValue("第二条你好");
});

test("应答很慢：页面已是新版本时换走再回来续写，接着最后写的内容改，都存上", async ({
	page,
}) => {
	await open(page, 3000);
	await pick(page, 0, "第一条");
	await field(page).press("End");
	await field(page).pressSequentially("甲");
	await page.waitForTimeout(1000);
	await field(page).pressSequentially("乙");
	// 第一次保存已经写进去、页面换成了新版本，应答还在路上
	await expect
		.poll(() => source(page))
		.toBe(HTML.replace("第一条", "第一条甲"));
	await pick(page, 1, "第二条");
	await hit(page, 0);
	await expect(field(page)).toHaveValue("第一条甲乙");
	await field(page).press("End");
	await field(page).pressSequentially("丙");
	const want = HTML.replace("第一条", "第一条甲乙丙");
	await expect.poll(() => source(page), { timeout: 20_000 }).toBe(want);
	await expect(field(page)).toHaveValue("第一条甲乙丙");
	await expect(page.getByTestId("edit-unsaved")).toHaveCount(0);
});

test("没存上的元素：别的元素保存在途时回来续写，前一段不丢", async ({
	page,
}) => {
	await open(page, 0);
	await page.evaluate(() => Object.assign(window, { failNextSave: true }));
	await pick(page, 0, "第一条");
	await field(page).press("End");
	await field(page).pressSequentially("前一段");
	await expect(page.getByTestId("edit-unsaved")).toContainText("第一条前一段");
	await page.evaluate(() => {
		const { promise, resolve } = Promise.withResolvers<void>();
		Object.assign(window, { replyAfter: promise, reply: resolve });
	});
	await items(page)
		.first()
		.evaluate((li) => li.setAttribute("data-old", ""));
	await pick(page, 1, "第二条");
	await field(page).press("End");
	await field(page).pressSequentially("乙");
	// 第二条已经写进去、页面换成了新版本，应答还没回来
	await expect(items(page).first()).not.toHaveAttribute("data-old");
	await expect(items(page).nth(1)).toHaveText("第二条乙");
	await hit(page, 0);
	await page.waitForTimeout(300);
	await page.evaluate(() => (window as unknown as { reply(): void }).reply());
	await expect(field(page)).toHaveValue("第一条前一段");
	await field(page).press("End");
	await field(page).pressSequentially("后一段");
	await expect
		.poll(() => source(page))
		.toBe(
			HTML.replace("第二条", "第二条乙").replace(
				"第一条",
				"第一条前一段后一段",
			),
		);
	await expect(page.getByTestId("edit-unsaved")).toHaveCount(0);
});

for (const [name, from, to] of [
	["桌面转手机宽度", [1280, 800], [390, 844]],
	["手机竖转横", [390, 844], [844, 390]],
] as const)
	test(`打字后马上${name}：字、焦点与光标都在，续写后都存上`, async ({
		page,
	}) => {
		const [width, height] = from;
		await page.setViewportSize({ width, height });
		await open(page, 400);
		await pick(page, 0, "第一条");
		await field(page).press("End");
		await field(page).pressSequentially("刚写的");
		await field(page).press("ArrowLeft");
		await page.setViewportSize({ width: to[0], height: to[1] });
		await page.waitForFunction((w) => innerWidth === w, to[0]);
		await page.waitForTimeout(200);
		await expect(field(page)).toHaveValue("第一条刚写的");
		await expect(field(page)).toBeFocused();
		await expect(field(page)).toBeInViewport();
		await page.keyboard.type("再");
		await expect(field(page)).toHaveValue("第一条刚写再的");
		await expect
			.poll(() => source(page))
			.toBe(HTML.replace("第一条", "第一条刚写再的"));
	});
