/**
 * 选择模式下页面正在换成新版本时点选别的元素：点了哪条，编辑框就在哪条，接着打的字只写进这一条。
 * 换页面的各个阶段都用不返回的请求卡住，不靠掐时间。
 */
import { expect, type Page, test } from "@playwright/test";

const IMAGE = "/__gate.png";
const RUNTIME = "/sandbox/runtime/main.ts";

const html = (tall: boolean) =>
	`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><style>body{padding:${tall ? "1500px" : 0} 0}li{line-height:32px}</style></head><body><ul><li>第一条</li><li>第二条</li><li>第三条</li></ul><img alt="" src="http://127.0.0.1:5296${IMAGE}"></body></html>`;

const items = (page: Page) =>
	page.frameLocator("[data-testid=artifact-frame]").locator("li");
const field = (page: Page) => page.getByTestId("edit-text");

/** 第 `n` 条在窗口里的位置。 */
async function pointOf(page: Page, n: number) {
	const box = await items(page).nth(n).boundingBox();
	if (!box) throw new Error(`第 ${n + 1} 条不在页面上`);
	return [box.x + 20, box.y + box.height / 2] as const;
}

/** 直接在坐标上点按：不等元素可点。 */
async function hit(page: Page, [x, y]: readonly [number, number]) {
	if (test.info().project.use.hasTouch) await page.touchscreen.tap(x, y);
	else await page.mouse.click(x, y);
}

/** 打开页面，进选择模式，选中第一条。 */
async function open(page: Page, tall = false) {
	let gate: Promise<void> | undefined;
	let held = "";
	let release = () => {};
	for (const path of [IMAGE, RUNTIME])
		await page.route(`**${path}`, async (route) => {
			if (held === path) await gate;
			await (path === IMAGE
				? route.fulfill({ status: 404 })
				: route.continue()
			).catch(() => {});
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
	}, html(tall));
	const source = () =>
		page.evaluate(
			async (id) =>
				(await fetch(`/api/v1/artifacts/${id}/file?path=index.html`)).text(),
			id,
		);
	await page.locator(`[data-artifact-id="${id}"]`).first().click();
	await expect(items(page)).toHaveText(["第一条", "第二条", "第三条"]);
	await items(page).first().scrollIntoViewIfNeeded();
	await page.getByTestId("artifact-mode-select").click();
	await items(page).first().click();
	await expect(field(page)).toHaveValue("第一条");
	await items(page)
		.first()
		.evaluate((li) => li.setAttribute("data-old", ""));
	return {
		source,
		/** 之后换上的页面加载到 `path` 就停住，等 `release`。 */
		hold(path: string) {
			held = path;
			({ promise: gate, resolve: release } = Promise.withResolvers<void>());
		},
		release: () => release(),
		/** 对面（agent）存了一个新版本。 */
		agent: (text: string) =>
			page.evaluate(
				(text) => (window as unknown as { write(s: string): void }).write(text),
				text,
			),
		/** 在第一条后面接着打字，停手后自动保存。 */
		async edit(text: string) {
			await field(page).press("End");
			await page.keyboard.type(text);
		},
		/** 等新页面换上来。 */
		async swapped() {
			await expect(items(page).first()).toBeVisible();
			await expect(items(page).first()).not.toHaveAttribute("data-old");
		},
	};
}

/** 等帧里的页面画出来。 */
const drawn = (page: Page) =>
	items(page)
		.first()
		.evaluate(
			() =>
				new Promise<void>((done) => {
					requestAnimationFrame(() => requestAnimationFrame(() => done()));
				}),
		);

for (const cause of ["自己改的存上了", "对面改了内容"])
	test(`${cause}，新页面还没加载完就连点第 2、第 3 条：当场停在第 3 条，加载完也不换回`, async ({
		page,
	}) => {
		const doc = await open(page);
		doc.hold(IMAGE);
		let want = html(false);
		if (cause === "对面改了内容") {
			want = want.replace("第二条", "第二条，对面加长了");
			await doc.agent(want);
		} else {
			want = want.replace("第一条", "第一条改");
			await doc.edit("改");
		}
		await doc.swapped();
		await drawn(page);
		const [second, third] = [await pointOf(page, 1), await pointOf(page, 2)];
		await hit(page, second);
		await hit(page, third);
		await expect(field(page)).toHaveValue("第三条");
		await field(page).press("End");
		await page.keyboard.type("前");
		doc.release();
		await expect(page.getByTestId("artifact-frame")).not.toHaveAttribute(
			"inert",
		);
		await expect(field(page)).toBeFocused();
		await page.keyboard.type("后");
		await expect(field(page)).toHaveValue("第三条前后");
		await expect.poll(doc.source).toBe(want.replace("第三条", "第三条前后"));
		await expect(field(page)).toHaveValue("第三条前后");
	});

test("点中第 3 条后原文还没取到就点进文字框接着打：字都留下并存上", async ({
	page,
}) => {
	const doc = await open(page);
	const third = await pointOf(page, 2);
	await page.evaluate(() => {
		const real = window.fetch;
		const gate = Promise.withResolvers<void>();
		window.fetch = async (...args) => {
			const url = args[0] instanceof Request ? args[0].url : String(args[0]);
			// 面板按版本取原文
			if (url.includes("version=")) await gate.promise;
			return real(...args);
		};
		Object.assign(window, { letSource: gate.resolve });
	});
	await hit(page, third);
	await expect(field(page)).toHaveValue("第三条");
	const box = await field(page).boundingBox();
	if (!box) throw new Error("没有文字框");
	await hit(page, [box.x + box.width / 2, box.y + 20]);
	await expect(field(page)).toBeFocused();
	await page.keyboard.press("End");
	await page.keyboard.type("前");
	await page.evaluate("letSource()");
	await page.keyboard.type("后");
	await expect(field(page)).toHaveValue("第三条前后");
	await expect(field(page)).toBeFocused();
	await expect
		.poll(doc.source)
		.toBe(html(false).replace("第三条", "第三条前后"));
	await expect(field(page)).toHaveValue("第三条前后");
});

test("滚动过的页面，新页面还收不到消息时点第 3 条：滚回原处后选中第 3 条", async ({
	page,
}) => {
	const doc = await open(page, true);
	// 手机上编辑抽屉打开后，页面只剩上半截
	await items(page).nth(2).scrollIntoViewIfNeeded();
	const third = await pointOf(page, 2);
	doc.hold(RUNTIME);
	await doc.edit("改");
	await doc.swapped();
	await hit(page, third);
	doc.release();
	await expect(field(page)).toHaveValue("第三条");
});

test.describe("鼠标按住期间", () => {
	test.skip(({ hasTouch }) => hasTouch, "手指点按没有可拆开的按下与松手");

	test("在旧页面按下第 3 条，换了页面才松手：选中第 3 条", async ({ page }) => {
		const doc = await open(page);
		await page.mouse.move(...(await pointOf(page, 2)));
		await page.mouse.down();
		await doc.agent(html(false).replace("第二条", "第二条，对面加长了"));
		await doc.swapped();
		await page.mouse.up();
		await expect(field(page)).toHaveValue("第三条");
	});

	test("新页面没加载完时按下第 3 条，加载完才松手：选中第 3 条", async ({
		page,
	}) => {
		const doc = await open(page);
		doc.hold(IMAGE);
		await doc.edit("改");
		await doc.swapped();
		await page.mouse.move(...(await pointOf(page, 2)));
		await page.mouse.down();
		doc.release();
		await expect(page.getByTestId("artifact-frame")).not.toHaveAttribute(
			"inert",
		);
		await drawn(page);
		await page.mouse.up();
		await expect(field(page)).toHaveValue("第三条");
	});
});

test("拼音打到一半、页面正在换时点第 3 条：拼音留在第 1 条，第 3 条不沾", async ({
	page,
	browserName,
}) => {
	test.skip(browserName !== "chromium", "只有 Chromium 能模拟组字");
	const doc = await open(page);
	doc.hold(IMAGE);
	await doc.edit("改");
	await doc.swapped();
	await drawn(page);
	const cdp = await page.context().newCDPSession(page);
	for (const text of ["n", "ni"])
		await cdp.send("Input.imeSetComposition", {
			text,
			selectionStart: text.length,
			selectionEnd: text.length,
		});
	await expect(field(page)).toHaveValue("第一条改ni");
	await hit(page, await pointOf(page, 2));
	await expect(field(page)).toHaveValue("第三条");
	doc.release();
	await expect
		.poll(doc.source)
		.toBe(html(false).replace("第一条", "第一条改ni"));
	await expect(field(page)).toHaveValue("第三条");
});
