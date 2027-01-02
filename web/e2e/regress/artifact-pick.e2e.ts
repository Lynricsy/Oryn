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

test.describe("点中后原文还没取到就点进文字框写", () => {
	const SOURCE = "第三条\n    第二行";
	const BODY = html(false).replace("第三条", SOURCE);

	/** 第 3 条的原文分两行、带缩进；点中它、点进文字框，原文先扣着。光标放在第 `caret` 个字后面。 */
	async function early(page: Page, caret: number) {
		const doc = await open(page);
		await doc.agent(BODY);
		await doc.swapped();
		await drawn(page);
		const third = await pointOf(page, 2);
		await page.evaluate(() => {
			const real = window.fetch;
			let answer = Promise.withResolvers<boolean>();
			window.fetch = async (...args) => {
				const url = args[0] instanceof Request ? args[0].url : String(args[0]);
				// 面板按版本取原文
				if (url.includes("version=") && !(await answer.promise))
					return new Response(null, { status: 500 });
				return real(...args);
			};
			Object.assign(window, {
				letSource(ok: boolean) {
					answer.resolve(ok);
					if (!ok) answer = Promise.withResolvers<boolean>();
				},
			});
		});
		// WebKit 触屏点普通文字不补 click，选择模式收不到，先用鼠标选中；
		// 待办 ptd_01MB9S20PXQ9QW75KZTXEGACXA 修好后换回 `hit`
		if (test.info().project.name === "webkit-touch")
			await page.mouse.click(...third);
		else await hit(page, third);
		await expect(field(page)).toHaveValue("第三条 第二行");
		const box = await field(page).boundingBox();
		if (!box) throw new Error("没有文字框");
		await hit(page, [box.x + box.width / 2, box.y + 20]);
		await expect(field(page)).toBeFocused();
		await select(page, caret, caret);
		return {
			...doc,
			letSource: (ok = true) => page.evaluate(`letSource(${ok})`),
		};
	}

	const select = (page: Page, from: number, to: number) =>
		field(page).evaluate(
			(el, [from, to]) =>
				(el as HTMLTextAreaElement).setSelectionRange(from, to, "backward"),
			[from, to] as const,
		);

	/** 文字框里光标与选区的两端，用 `|` 标出来。 */
	const shown = (page: Page) =>
		field(page).evaluate((node) => {
			const el = node as HTMLTextAreaElement;
			const { value, selectionStart: a, selectionEnd: b } = el;
			return a === b
				? `${value.slice(0, a)}|${value.slice(a)}`
				: `${value.slice(0, a)}|${value.slice(a, b)}|${value.slice(b)}`;
		});

	test("在中间接着打：字都留下并存上，光标留在原来那个字后面，缩进照旧", async ({
		page,
	}) => {
		const doc = await early(page, 5);
		await page.keyboard.type("前");
		expect(await shown(page)).toBe("第三条 第前|二行");
		await doc.letSource();
		await expect.poll(() => shown(page)).toBe("第三条\n    第前|二行");
		await page.keyboard.type("后");
		expect(await shown(page)).toBe("第三条\n    第前后|二行");
		await expect(field(page)).toBeFocused();
		await expect
			.poll(doc.source)
			.toBe(BODY.replace(SOURCE, "第三条\n    第前后二行"));
		await expect(field(page)).toHaveValue("第三条\n    第前后二行");
	});

	for (const wrote of [true, false])
		test(`${wrote ? "写过字" : "还没写"}、选中了一段：原文到了还选着那一段`, async ({
			page,
		}) => {
			const doc = await early(page, 0);
			if (wrote) await page.keyboard.type("新");
			const at = wrote ? 1 : 0;
			await select(page, at + 1, at + 5);
			await doc.letSource();
			await expect
				.poll(() => shown(page))
				.toBe(`${wrote ? "新" : ""}第|三条\n    第|二行`);
			expect(
				await field(page).evaluate(
					(el) => (el as HTMLTextAreaElement).selectionDirection,
				),
			).toBe("backward");
			await page.keyboard.type("换");
			expect(await shown(page)).toBe(`${wrote ? "新" : ""}第换|二行`);
		});

	test("正在组字时原文到了：上屏之后才并进去，不丢字也不重字", async ({
		page,
		browserName,
	}) => {
		const doc = await early(page, 5);
		// 输入框的内容在组字期间不许被换掉
		await field(page).evaluate((el) => {
			const own = Object.getOwnPropertyDescriptor(
				HTMLTextAreaElement.prototype,
				"value",
			);
			const swaps: string[] = [];
			let composing = false;
			el.addEventListener("compositionstart", () => {
				composing = true;
			});
			el.addEventListener("compositionend", () => {
				composing = false;
			});
			const { get, set } = own as Required<PropertyDescriptor>;
			Object.defineProperty(el, "value", {
				configurable: true,
				get,
				set(this: HTMLTextAreaElement, v: string) {
					if (composing && v !== get.call(this)) swaps.push(v);
					set.call(this, v);
				},
			});
			Object.assign(window, { swaps });
		});
		const ime = await composer(page, browserName);
		await ime.compose("n");
		await ime.compose("ni");
		await expect(field(page)).toHaveValue("第三条 第ni二行");
		await doc.letSource();
		await drawn(page);
		await ime.compose("nih");
		await expect(field(page)).toHaveValue("第三条 第nih二行");
		await ime.commit("你好");
		await expect.poll(() => shown(page)).toBe("第三条\n    第你好|二行");
		expect(await page.evaluate("swaps")).toEqual([]);
		await ime.compose("a");
		await ime.commit("啊");
		await expect.poll(() => shown(page)).toBe("第三条\n    第你好啊|二行");
		await expect
			.poll(doc.source)
			.toBe(BODY.replace(SOURCE, "第三条\n    第你好啊二行"));
	});

	test("原文没取到：字留在框里也列出来，还能接着写，重试后存上", async ({
		page,
	}) => {
		const doc = await early(page, 5);
		await page.keyboard.type("前");
		await doc.letSource(false);
		const unsaved = page.getByTestId("edit-unsaved");
		await expect(unsaved).toContainText("第三条 第前二行");
		await expect(field(page)).toBeFocused();
		await page.keyboard.type("后");
		expect(await shown(page)).toBe("第三条 第前后|二行");
		await expect(unsaved).toContainText("第三条 第前后二行");
		await unsaved.getByRole("button", { name: "重试" }).click();
		await doc.letSource();
		await expect
			.poll(doc.source)
			.toBe(BODY.replace(SOURCE, "第三条\n    第前后二行"));
		await expect(unsaved).toHaveCount(0);
		await expect(field(page)).toHaveValue("第三条\n    第前后二行");
	});
});

/**
 * 在当前光标处组字。Chromium 走真的输入法通道；Playwright 的 WebKit 没有这个通道，
 * 按它实际的次序派发组字与输入事件，内容用 `setRangeText` 改。
 */
async function composer(page: Page, browserName: string) {
	if (browserName === "chromium") {
		const cdp = await page.context().newCDPSession(page);
		return {
			compose: (text: string) =>
				cdp.send("Input.imeSetComposition", {
					text,
					selectionStart: text.length,
					selectionEnd: text.length,
				}),
			commit: (text: string) => cdp.send("Input.insertText", { text }),
		};
	}
	const write = (text: string, end: boolean) =>
		field(page).evaluate(
			(node, [text, end]) => {
				const el = node as HTMLTextAreaElement & { imeFrom?: number };
				const fire = (type: string) =>
					el.dispatchEvent(
						new CompositionEvent(type, { data: text, bubbles: true }),
					);
				if (el.imeFrom === undefined) {
					el.imeFrom = el.selectionStart;
					fire("compositionstart");
				}
				fire("compositionupdate");
				el.setRangeText(text, el.imeFrom, el.selectionEnd, "end");
				el.dispatchEvent(
					new InputEvent("input", {
						data: text,
						inputType: end ? "insertFromComposition" : "insertCompositionText",
						isComposing: !end,
						bubbles: true,
					}),
				);
				if (!end) return;
				el.imeFrom = undefined;
				fire("compositionend");
			},
			[text, end] as const,
		);
	return {
		compose: (text: string) => write(text, false),
		commit: (text: string) => write(text, true),
	};
}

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
