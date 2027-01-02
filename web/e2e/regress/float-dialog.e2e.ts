/**
 * 手机上的弹窗都浮着：离屏幕边一样宽，键盘开着时停在键盘上面，横过来也放得下；内容滚到顶再往下拖才收，没保存的先问；
 * 再开一层时下面那层往后退，底下的对话不动。jsdom 量不出尺寸、也没有触摸滚动，所以在真实浏览器里跑。
 */
import { expect, type Page, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";

const top = (page: Page) =>
	page.locator("[role=dialog].float-box:not([data-ghost] *)").last();

test.beforeEach(async ({ page, hasTouch }) => {
	test.skip(!hasTouch, "只管手机");
	await page.goto(`/t/${THREAD}`);
	await expect(
		page.getByTestId("compact-thread-header").getByTestId("thread-title"),
	).toBeVisible();
	await expect(page.locator("main textarea").first()).toBeVisible();
});

async function pick(page: Page, name: RegExp) {
	await page
		.getByTestId("compact-thread-header")
		.getByTestId("thread-title")
		.click();
	await page.getByRole("menuitem", { name }).first().click();
	await expect(top(page)).toBeVisible();
	await still(page);
}

/** 等入场、退场和往后退的过渡都停下 */
const still = (page: Page) =>
	expect
		.poll(() =>
			page.evaluate(
				() =>
					document.querySelector("[data-ghost]") === null &&
					[...document.querySelectorAll(".float-box")].every(
						(e) => e.getAnimations().length === 0,
					),
			),
		)
		.toBe(true);

/** 左、上、右、下离窗口（减去键盘）多远 */
const gaps = (page: Page, keyboard = 0) =>
	top(page).evaluate((el, kb) => {
		const r = el.getBoundingClientRect();
		return [r.left, r.top, innerWidth - r.right, innerHeight - kb - r.bottom];
	}, keyboard);

const keyboard = (page: Page, height: number) =>
	page.evaluate((px) => {
		const view = window.visualViewport;
		if (!view) return;
		Object.defineProperty(view, "height", {
			configurable: true,
			get: () => innerHeight - px,
		});
		view.dispatchEvent(new Event("resize"));
	}, height);

/**
 * 一根手指。Chromium 走 CDP 的真触摸（会带动原生滚动）；WebKit 没有这样的接口，往落点派发同样的事件：
 * 弹窗自己接不接手、跟不跟着走、松手收不收，用的是同一套监听，只有原生滚动带不动。
 */
async function finger(page: Page, at: { x: number; y: number }) {
	if (native(page)) {
		const cdp = await page.context().newCDPSession(page);
		const send = (type: "touchStart" | "touchMove" | "touchEnd", y?: number) =>
			cdp.send("Input.dispatchTouchEvent", {
				type,
				touchPoints: y === undefined ? [] : [{ x: at.x, y }],
			});
		await send("touchStart", at.y);
		return {
			move: (y: number) => send("touchMove", y),
			up: () => send("touchEnd"),
			cancel: () =>
				cdp.send("Input.dispatchTouchEvent", {
					type: "touchCancel",
					touchPoints: [],
				}),
		};
	}
	const target = await page.evaluateHandle(
		({ x, y }) => document.elementFromPoint(x, y),
		at,
	);
	const send = (type: string, y?: number) =>
		target.evaluate(
			(el, [name, clientX, clientY]) => {
				const touches =
					clientY === null ? [] : [{ clientX, clientY, identifier: 1 }];
				el?.dispatchEvent(
					Object.assign(new Event(name, { bubbles: true, cancelable: true }), {
						touches,
						targetTouches: touches,
					}),
				);
			},
			[type, at.x, y ?? null] as const,
		);
	await send("touchstart", at.y);
	return {
		move: (y: number) => send("touchmove", y),
		up: () => send("touchend"),
		cancel: () => send("touchcancel"),
	};
}

const native = (page: Page) =>
	page.context().browser()?.browserType().name() === "chromium";

async function swipe(
	page: Page,
	at: { x: number; y: number },
	dy: number,
	hold = 0,
) {
	const touch = await finger(page, at);
	for (let i = 1; i <= 12; i++) {
		await touch.move(at.y + (dy * i) / 12);
		await new Promise((r) => setTimeout(r, 16));
	}
	if (hold) await new Promise((r) => setTimeout(r, hold));
	await touch.up();
}

const middle = async (page: Page, selector?: string) => {
	const box = await (selector
		? top(page).locator(selector).first()
		: top(page).locator("h2").first()
	).boundingBox();
	if (!box) throw new Error("量不到");
	return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
};

test("竖屏左右下都留 8，横过来居中、上下至少留 8", async ({ page }) => {
	await pick(page, /改名/);
	const [left, , right, bottom] = await gaps(page);
	expect([left, right, bottom]).toEqual([8, 8, 8]);
	await page.setViewportSize({ width: 844, height: 390 });
	await still(page);
	const land = await gaps(page);
	expect(Math.min(...land)).toBeGreaterThanOrEqual(8);
	expect(Math.abs((land[0] ?? 0) - (land[2] ?? 0))).toBeLessThan(1);
});

test("键盘弹出：弹窗停在键盘上面 8，输入框和保存都看得见；拼音选字的回车不保存；收起后回原位", async ({
	page,
}) => {
	await pick(page, /改名/);
	const before = await gaps(page);
	const input = top(page).getByRole("textbox");
	await input.focus();
	await keyboard(page, 336);
	await still(page);
	const up = await gaps(page, 336);
	expect([up[0], up[2], up[3]]).toEqual([8, 8, 8]);
	for (const el of [input, top(page).getByRole("button", { name: "保存" })]) {
		const r = await el.boundingBox();
		expect((r?.y ?? 999) + (r?.height ?? 0)).toBeLessThan(844 - 336);
	}
	// 模拟输入法只有 Chromium 的调试接口有
	if (native(page)) {
		const cdp = await page.context().newCDPSession(page);
		await cdp.send("Input.imeSetComposition", {
			text: "zhong",
			selectionStart: 5,
			selectionEnd: 5,
		});
		await cdp.send("Input.dispatchKeyEvent", {
			type: "rawKeyDown",
			key: "Process",
			code: "Enter",
			windowsVirtualKeyCode: 229,
		});
		await expect(top(page)).toBeVisible();
		expect(await gaps(page, 336)).toEqual(up);
		await cdp.send("Input.insertText", { text: "中" });
		await expect(input).toHaveValue(/中/);
	}

	// 正在打字时往下拖，第一下只收键盘
	await swipe(page, await middle(page), 200);
	await expect(input).not.toBeFocused();
	await keyboard(page, 0);
	await still(page);
	await expect(top(page)).toBeVisible();
	expect(await gaps(page)).toEqual(before);
});

test("往下拖：没拖够弹回去，拖够了才收；滚了一半的先滚内容", async ({
	page,
}) => {
	await pick(page, /改名/);
	const before = await gaps(page);
	await swipe(page, await middle(page), 18, 400);
	await still(page);
	expect(await gaps(page)).toEqual(before);
	await swipe(page, await middle(page), 190);
	await expect(top(page)).toHaveCount(0);

	// 矮窗口里附件列表要滚
	await page.setViewportSize({ width: 390, height: 420 });
	await pick(page, /附件/);
	const list = top(page).locator(":scope > div").nth(1);
	await expect(list.getByRole("listitem").first()).toBeVisible();
	await list.evaluate((el) => {
		el.scrollTop = 120;
	});
	const box = await list.boundingBox();
	if (!box) throw new Error("量不到");
	const at = { x: box.x + 60, y: box.y + 30 };
	await swipe(page, at, 200);
	await expect(top(page)).toBeVisible();
	// 派发的事件带不动原生滚动：WebKit 上只看弹窗没被拖走，再自己滚回顶上
	if (!native(page))
		await list.evaluate((el) => {
			el.scrollTop = 0;
		});
	await expect.poll(() => list.evaluate((el) => el.scrollTop)).toBe(0);
	await swipe(page, at, 200);
	await expect(top(page)).toHaveCount(0);
});

/** 手指按着往下拖 120，弹窗跟着走了多少；松手前量 */
async function pulled(page: Page, at: { x: number; y: number }) {
	const from = (await gaps(page))[1] as number;
	const touch = await finger(page, at);
	for (let i = 1; i <= 10; i++) await touch.move(at.y + i * 12);
	const moved = ((await gaps(page))[1] as number) - from;
	await touch.cancel();
	await still(page);
	return moved;
}

test("正在写的框里、选着字时、终端里往下拖，弹窗不动；确认框拖不走", async ({
	page,
}) => {
	await pick(page, /改名/);
	const input = top(page).getByRole("textbox");
	await expect(input).toBeFocused();
	expect(await pulled(page, await middle(page, "input"))).toBe(0);
	await expect(input).toBeFocused();
	expect(await pulled(page, await middle(page))).toBeGreaterThan(100);
	await page.keyboard.press("Escape");
	await expect(top(page)).toHaveCount(0);

	await pick(page, /附件/);
	await top(page)
		.getByRole("listitem")
		.first()
		.evaluate((el) => getSelection()?.selectAllChildren(el));
	expect(await pulled(page, await middle(page, "li"))).toBe(0);
	await page.evaluate(() => getSelection()?.removeAllRanges());
	expect(await pulled(page, await middle(page, "li"))).toBeGreaterThan(100);
	await page.keyboard.press("Escape");
	await expect(top(page)).toHaveCount(0);

	await pick(page, /^删除/);
	expect(await pulled(page, await middle(page))).toBe(0);

	await page.goto("/projects/prj_01JCZ0000000000000000ORYN/settings/ssh");
	await page.getByRole("button", { name: "staging-db 的操作" }).click();
	await page.getByRole("menuitem", { name: "终端" }).click();
	await expect(top(page).locator(".xterm-screen")).toBeVisible();
	await expect(top(page)).toContainText("已连接 staging-db");
	await page.evaluate(() => (document.activeElement as HTMLElement).blur());
	await still(page);
	expect(await pulled(page, await middle(page, ".xterm-screen"))).toBe(0);
	expect(await pulled(page, await middle(page))).toBeGreaterThan(100);
});

test("滚到底时，底栏上边的渐隐不盖住最后一行", async ({ page }) => {
	await pick(page, /^分享|^公开链接/);
	const room = await top(page).evaluate((el) => {
		const foot = el.querySelector(".float-foot") as HTMLElement;
		const body = foot.previousElementSibling as HTMLElement;
		body.scrollTop = body.scrollHeight;
		const last = Math.max(
			...[...body.querySelectorAll("*")].map(
				(e) => e.getBoundingClientRect().bottom,
			),
		);
		const fade = Number.parseFloat(getComputedStyle(foot, "::before").height);
		return foot.getBoundingClientRect().top - fade - last;
	});
	expect(room).toBeGreaterThan(-1);
});

test("收起那一下图片还在，不闪成裂图", async ({ page }) => {
	await page.goto("/settings/account");
	await page
		.locator("input[type=file]")
		.first()
		.setInputFiles({
			name: "a.png",
			mimeType: "image/png",
			buffer: await page.screenshot(),
		});
	await expect(top(page).locator("img").first()).toBeVisible();
	await still(page);
	const shown = page.evaluate(
		() =>
			new Promise<number[]>((done) => {
				new MutationObserver((_, o) => {
					const ghost = document.querySelector("[data-ghost]");
					if (!ghost) return;
					o.disconnect();
					requestAnimationFrame(() =>
						done([...ghost.querySelectorAll("img")].map((x) => x.naturalWidth)),
					);
				}).observe(document.body, { childList: true });
			}),
	);
	await top(page).getByRole("button", { name: "取消" }).click();
	const widths = await shown;
	expect(widths.length).toBeGreaterThan(0);
	expect(widths.every((w) => w > 0)).toBe(true);
});

test("写了没保存：拖到底先问，按「取消」还在、字没丢", async ({ page }) => {
	await page.evaluate(async () => {
		const m = await import("/src/state/ui.ts" as string);
		m.uiStore.getState().open({ kind: "goal" });
	});
	await expect(top(page)).toBeVisible();
	await still(page);
	const text = top(page).getByRole("textbox").first();
	await text.fill("把重连改到 15 秒封顶");
	await swipe(page, await middle(page), 260);
	await expect(page.getByTestId("confirm-ok")).toBeVisible();
	await page.getByTestId("confirm-cancel").click();
	await still(page);
	await expect(top(page).getByRole("textbox").first()).toHaveValue(
		"把重连改到 15 秒封顶",
	);
});

test("再开一层：下面那层往后退，关掉回原位；底下的对话不滚", async ({
	page,
}) => {
	const scroll = () =>
		page.evaluate(() =>
			[...document.querySelectorAll("main *")]
				.filter((e) => e.scrollHeight > e.clientHeight + 200 && e.scrollTop)
				.map((e) => Math.round(e.scrollTop)),
		);
	await expect.poll(scroll).not.toEqual([]);
	await pick(page, /附件/);
	await expect(
		top(page).getByRole("button", { name: "删除" }).first(),
	).toBeVisible();
	const at = await scroll();
	const first = await gaps(page);
	await top(page).getByRole("button", { name: "删除" }).first().click();
	await expect(page.getByTestId("confirm-ok")).toBeVisible();
	await still(page);
	const under = page.locator(".float-box").first();
	expect(
		await under.evaluate((el) => getComputedStyle(el).transform),
	).toContain("0.94");
	await page.getByTestId("confirm-cancel").click();
	await still(page);
	expect(await gaps(page)).toEqual(first);
	expect(await scroll()).toEqual(at);
});

test("减少动效：下面那层照样让开，但没有过渡", async ({ page }) => {
	await page.evaluate(() => {
		document.documentElement.dataset.motion = "reduce";
	});
	await pick(page, /改名/);
	await swipe(page, await middle(page), 190);
	await expect(page.locator("[data-ghost]")).toHaveCount(0);
	await expect(top(page)).toHaveCount(0);
});

/** 在页面里做一件事，紧接着把弹窗的动画停在 60 毫秒，量遮罩和垫底各露出多少 */
const dimAt60 = (page: Page, ghost: boolean) =>
	page.evaluate(async (closing) => {
		const act = closing
			? document.querySelector<HTMLElement>("[data-dialog] > button")
			: [...document.querySelectorAll<HTMLElement>("[role=menuitem]")].find(
					(e) => /改名/.test(e.textContent ?? ""),
				);
		const find = () =>
			document.querySelector<HTMLElement>(
				closing ? "[data-ghost]" : "[data-dialog]:has([role=dialog] input)",
			);
		// 收起的影子只在 180 毫秒：机器慢时一帧就过去了，按帧找会错过，要在插进来的那一刻抓住
		const host = await new Promise<HTMLElement>((found) => {
			const seen = new MutationObserver(() => {
				const el = find();
				if (!el) return;
				seen.disconnect();
				found(el);
			});
			seen.observe(document, { childList: true, subtree: true });
			act?.click();
		});
		for (const a of host.getAnimations({ subtree: true })) {
			a.pause();
			a.currentTime = 60;
		}
		const shown = (pseudo?: string) =>
			Number(
				getComputedStyle(
					pseudo ? host : (host.firstElementChild as Element),
					pseudo,
				).opacity,
			);
		return { scrim: shown(), base: shown("::before") };
	}, ghost);

test("垫底跟遮罩一起淡入淡出；减少动效时直接出", async ({ page }) => {
	const menu = () =>
		page
			.getByTestId("compact-thread-header")
			.getByTestId("thread-title")
			.click();
	await menu();
	await page.getByRole("menuitem", { name: /改名/ }).first().waitFor();
	await still(page);
	const open = await dimAt60(page, false);
	expect(open.scrim).toBeCloseTo(1 / 3, 1);
	expect(open.base).toBeCloseTo(open.scrim, 2);
	await page.evaluate(() => {
		for (const a of document.getAnimations())
			if (a.playState === "paused") a.play();
	});
	await still(page);
	const close = await dimAt60(page, true);
	expect(close.scrim).toBeCloseTo(2 / 3, 1);
	expect(close.base).toBeCloseTo(close.scrim, 2);
	await still(page);

	await page.evaluate(() => {
		document.documentElement.dataset.motion = "reduce";
	});
	await menu();
	await page.getByRole("menuitem", { name: /改名/ }).first().waitFor();
	expect(await dimAt60(page, false)).toEqual({ scrim: 1, base: 1 });
});

/** 之后这些写操作一律失败 */
const failWrites = (page: Page, path: string) =>
	page.evaluate((path) => {
		const real = globalThis.fetch;
		globalThis.fetch = async (input, init) => {
			const req = new Request(input, init);
			return req.method === "POST" && new URL(req.url).pathname.endsWith(path)
				? new Response('{"code":"internal","message":"boom"}', {
						status: 500,
						headers: { "content-type": "application/json" },
					})
				: real(req);
		};
	}, path);

/** 报错整条露在正文里，没被标题或底栏挡住 */
async function seesAlert(page: Page) {
	const alert = top(page).getByRole("alert").last();
	await expect(alert).toBeVisible();
	await expect
		.poll(async () => {
			const box = await alert.boundingBox();
			const foot = await top(page).locator(".float-foot").boundingBox();
			const head = await top(page).locator("h2").first().boundingBox();
			if (!box || !foot || !head) return false;
			return box.y >= head.y + head.height && box.y + box.height <= foot.y;
		})
		.toBe(true);
}

test("按钮在底栏，操作失败时报错滚到看得见的地方：目标、新建项目", async ({
	page,
}) => {
	await page.setViewportSize({ width: 390, height: 560 });
	await page.evaluate(async (file) => {
		const { uiStore } = await import(file);
		uiStore.getState().open({ kind: "goal" });
	}, "/src/state/ui.ts");
	await expect(top(page)).toBeVisible();
	await still(page);
	await top(page).locator("textarea").last().fill("把重连改成退避");
	await page.evaluate(async (file) => {
		const { realtime } = await import(file);
		const real = realtime.cmd.bind(realtime);
		realtime.cmd = (id: string, frame: { type: string }) =>
			frame.type === "set_goal"
				? Promise.reject(new Error("boom"))
				: real(id, frame);
	}, "/src/realtime/socket.ts");
	await top(page)
		.locator(".float-foot")
		.getByRole("button", { name: /^(设定|替换)目标$/ })
		.click();
	await seesAlert(page);

	await page.goto("/projects/prj_01JCZ00000000000000AGENT");
	for (const name of ["新建线程", /oryn-core/, "新建项目"])
		await page
			.getByRole("button", { name })
			.or(page.getByRole("option", { name }))
			.and(page.locator(":visible:not([inert] *)"))
			.last()
			.click();
	await expect(top(page)).toBeVisible();
	await still(page);
	await top(page).getByRole("textbox").first().fill("demo");
	await failWrites(page, "/projects");
	await top(page)
		.locator(".float-foot")
		.getByRole("button", { name: "创建" })
		.click();
	await seesAlert(page);
});
