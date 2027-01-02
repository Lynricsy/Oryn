/**
 * 提问卡里的图：点图只放大、不选也不交；灯箱里的键不漏给卡片和弹窗；宽图一行一张、竖图并排；
 * 载入不顶走选项，排法变了的那一下不接点击。
 */
import { expect, type Locator, type Page, test } from "@playwright/test";
import { wheelTo } from "./wheel-to";

const id = (s: string) => `T-0193a1b2-0000-7000-8000-00000000${s}`;
const WORK = id("a001");
const SPACE = id("b001");
/** 真实尺寸：电脑界面与手机整屏 */
const SIZE = { wide: [1584, 990], tall: [780, 1688] } as const;
type Kind = keyof typeof SIZE;

interface MockProbe {
	pendingUi: Map<string, object[]>;
	ownerQuestions: { open: object[] };
}

const picture = (kind: Kind, n: number) => {
	const [w, h] = SIZE[kind];
	return `<svg xmlns="http://www.w3.org/2000/svg" width="${w}" height="${h}"><rect width="100%" height="100%" fill="${n ? "teal" : "olive"}"/></svg>`;
};

/** 两个选项各带一张图；`hold` 给出时图要等它放行。 */
async function seed(
	page: Page,
	kind: Kind,
	from: "coordinator" | "worker",
	hold?: Promise<void>,
) {
	const files = [0, 1].map((n) => `afl_${String(n).repeat(26)}`);
	await page.route(/picture-\d\.png|files\/afl_/, async (route) => {
		await hold;
		const n = /picture-1|afl_1/.test(route.request().url()) ? 1 : 0;
		await route.fulfill({
			contentType: "image/svg+xml",
			body: picture(kind, n),
		});
	});
	const src = (n: number) =>
		from === "worker"
			? `https://pics.example/picture-${n}.png`
			: `~/library/threads/${SPACE}/${files[n]}/picture-${n}.png`;
	const question = {
		id: "q_pic",
		question: "工具卡收起后要什么样子？",
		options: [
			{ label: `收成一行 ![一行](${src(0)})` },
			{ label: "照旧展开", description: `和现在一样 ![展开](${src(1)})` },
		],
	};
	const req =
		from === "worker"
			? {
					type: "extension_ui_request",
					id: "ask-pic",
					method: "ask",
					questions: [question],
				}
			: {
					...question,
					threadId: SPACE,
					spaceId: "spc_1",
					multi: false,
					// 排在最前面
					createdAt: 1,
					expiresAt: Date.now() + 86_400_000,
				};
	await page.addInitScript(
		([thread, one, worker]) => {
			localStorage.setItem("oryn.debug", "1");
			let mock: MockProbe | undefined;
			Object.defineProperty(globalThis, "__orynMock", {
				configurable: true,
				get: () => mock,
				set: (m: MockProbe) => {
					mock = m;
					if (worker) m.pendingUi.set(thread, [one]);
					else m.ownerQuestions.open.splice(0, Number.POSITIVE_INFINITY, one);
				},
			});
		},
		[WORK, req, from === "worker"] as const,
	);
}

/** 协调者的提问还有几件没答。 */
const unanswered = (page: Page) =>
	page.evaluate(() => {
		// 模拟服务器挂在全局上，只在 mock 构建里有
		const probe = globalThis as unknown as { __orynMock: MockProbe };
		return probe.__orynMock.ownerQuestions.open.length;
	});

const view = (page: Page, name: string) =>
	page.getByRole("button", { name: `查看大图：${name}` });
const viewer = (page: Page, name: string) =>
	page.getByRole("dialog", { name, exact: true });

const inboxCard = (page: Page) =>
	page.locator("[data-ask-card]").filter({ hasText: "工具卡收起后" }).first();

test("收件箱：点图放大并能翻着比，不算作答；关掉后焦点与写到一半的都在", async ({
	page,
}) => {
	await seed(page, "wide", "coordinator");
	await page.goto("/inbox");
	const card = inboxCard(page);
	await card.getByRole("button", { name: "说别的" }).click();
	await card.getByRole("textbox").fill("写到一半");
	await expect(view(page, "照旧展开")).toBeAttached();
	await card.locator("img").first().click();
	await expect(viewer(page, "收成一行")).toBeVisible();
	await page.keyboard.press("ArrowRight");
	await expect(viewer(page, "照旧展开")).toBeVisible();
	await page.keyboard.press("Escape");
	await expect(viewer(page, "照旧展开")).toHaveCount(0);
	await expect(view(page, "收成一行")).toBeFocused();
	await expect(card.getByRole("textbox")).toHaveValue("写到一半");
	expect(await unanswered(page)).toBe(1);
	await expect(
		card.locator("[data-ask-option][aria-pressed=true]"),
	).toHaveCount(0);
});

test("宽图一行一张，竖图并排", async ({ page }) => {
	for (const kind of ["wide", "tall"] as const) {
		await seed(page, kind, "coordinator");
		await page.goto("/inbox");
		const card = inboxCard(page);
		await expect(view(page, "照旧展开")).toBeAttached();
		const [a, b] = await card
			.locator("img")
			.evaluateAll((all) => all.map((img) => img.getBoundingClientRect()));
		if (!a || !b) throw new Error("没有图");
		if (kind === "tall") {
			expect(b.top).toBeLessThan(a.bottom);
			// 一边有说明一边没有：图的上沿、标题都在一条线上
			expect(Math.abs(a.top - b.top)).toBeLessThan(0.5);
			const titles = await Promise.all(
				["收成一行", "照旧展开"].map((text) =>
					card.getByText(text, { exact: true }).boundingBox(),
				),
			);
			expect(Math.abs((titles[0]?.y ?? 0) - (titles[1]?.y ?? 99))).toBeLessThan(
				0.5,
			);
		} else {
			expect(b.top).toBeGreaterThan(a.bottom);
			const box = await card.boundingBox();
			expect(a.width).toBeGreaterThan((box?.width ?? 0) * 0.8);
		}
	}
});

test("宽图载入前后选项不动；竖图改成并排的那一下点了不算", async ({ page }) => {
	const wide = Promise.withResolvers<void>();
	await seed(page, "wide", "coordinator", wide.promise);
	await page.goto("/inbox");
	const second = inboxCard(page).locator('[data-ask-option="2"]');
	await expect(second).toBeVisible();
	// 离卡片顶边多远：卡片上面的列表可能还在长。选项区入场时从下面 8 像素处移上来，走完再量
	const offset = () =>
		second.evaluate(async (el) => {
			const card = el.closest("[data-ask-card]");
			const entering = el.closest(".ask-swap")?.getAnimations() ?? [];
			await Promise.all(entering.map((a) => a.finished));
			return (
				el.getBoundingClientRect().top -
				(card?.getBoundingClientRect().top ?? 0)
			);
		});
	const before = await offset();
	wide.resolve();
	await expect(view(page, "照旧展开")).toBeAttached();
	expect(Math.abs((await offset()) - before)).toBeLessThan(0.5);

	const tall = Promise.withResolvers<void>();
	await page.unrouteAll();
	await seed(page, "tall", "coordinator", tall.promise);
	await page.goto("/inbox");
	await expect(second).toBeVisible();
	// 图一到、排法一变，立刻在第二个选项上按下去
	await page.evaluate(() => {
		const card = [...document.querySelectorAll("[data-ask-card]")].find((c) =>
			c.textContent?.includes("工具卡收起后"),
		);
		new MutationObserver((_, seen) => {
			const option = card?.querySelector<HTMLElement>('[data-ask-option="2"]');
			if (!card?.querySelector('[data-shape="tall"]') || !option) return;
			seen.disconnect();
			option.dispatchEvent(
				new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1 }),
			);
			document.body.dataset.pressed = "";
		}).observe(document.body, {
			subtree: true,
			childList: true,
			attributes: true,
		});
	});
	tall.resolve();
	await expect(page.locator("body[data-pressed]")).toBeAttached();
	await page.waitForTimeout(600);
	expect(await unanswered(page)).toBe(1);
	// 过后照常能答
	await second.click();
	await expect.poll(() => unanswered(page)).toBe(0);
});

test("快速作答弹窗：Esc 只关灯箱，灯箱里的数字键不作答", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "键盘的事只在桌面上看");
	await seed(page, "wide", "coordinator");
	await page.goto("/inbox");
	await page.getByTestId("inbox-waiting").click();
	const overlay = page.locator("[data-quick-overlay]");
	const open = overlay.getByRole("button", { name: "查看大图：收成一行" });
	await expect(open).toBeAttached();
	await overlay.locator("img").first().click();
	await expect(viewer(page, "收成一行")).toBeVisible();
	await page.keyboard.press("2");
	await page.keyboard.press("Escape");
	await expect(viewer(page, "收成一行")).toHaveCount(0);
	await expect(overlay).toBeVisible();
	await expect(open).toBeFocused();
	expect(await unanswered(page)).toBe(1);
	// 焦点在图上时，数字键仍然选选项
	await page.keyboard.press("2");
	await expect.poll(() => unanswered(page)).toBe(0);
});

test("手机上按返回只关灯箱：人还在收件箱，没作答", async ({
	page,
	isMobile,
}) => {
	test.skip(!isMobile, "返回键只在手机上管灯箱");
	await seed(page, "tall", "coordinator");
	await page.goto("/projects");
	await page.goto("/inbox");
	await expect(view(page, "照旧展开")).toBeAttached();
	await inboxCard(page).locator("img").first().tap();
	await expect(viewer(page, "收成一行")).toBeVisible();
	await page.goBack();
	await expect(viewer(page, "收成一行")).toHaveCount(0);
	await expect(page).toHaveURL(/\/inbox$/);
	await expect(view(page, "收成一行")).toBeFocused();
	expect(await unanswered(page)).toBe(1);
});

/** 页面的日期走慢十倍：慢机器也来得及在三秒里点。 */
const slowDate = (page: Page) =>
	page.addInitScript(() => {
		const real = Date.now.bind(Date);
		const from = real();
		Date.now = () => Math.round(from + (real() - from) / 10);
	});

/** 露在外面、却被最底下那条压住一截的图和选项。 */
const cut = (card: Locator) =>
	card.evaluate((e) => {
		const bar = e.querySelector("[data-ask-settled]");
		const top = bar?.getBoundingClientRect().top ?? Number.NaN;
		return [...e.querySelectorAll("[data-ask-body] :is(.ask-pic, button)")]
			.filter((x) => getComputedStyle(x).visibility === "visible")
			.filter((x) => !(x.getBoundingClientRect().bottom <= top + 1))
			.map((x) => x.outerHTML.slice(0, 80));
	});

for (const kind of ["wide", "tall"] as const)
	test(`答完还能撤回时（${kind === "wide" ? "宽图" : "竖图，答完才载入"}）：图能点开，不算撤回也不算再答；撤回后照常`, async ({
		page,
		isMobile,
	}) => {
		const gate = Promise.withResolvers<void>();
		if (kind === "wide") gate.resolve();
		await slowDate(page);
		await seed(page, kind, "coordinator", gate.promise);
		await page.goto("/projects");
		await page.goto("/inbox");
		const card = inboxCard(page);
		if (kind === "wide") await expect(view(page, "照旧展开")).toBeAttached();
		await page.waitForTimeout(900);
		await card.locator("[data-ask-option]").first().click();
		const undo = card.locator("[data-ask-undo]");
		await expect(undo).toBeVisible();
		await expect(card.locator("[data-ask-settled] [role=status]")).toHaveText(
			/^你选了：收成一行(?!.*library)/,
		);
		gate.resolve();
		await expect(view(page, "照旧展开")).toBeAttached();
		// 卡片比屏幕高时先滚到底：停在半截的另有用例
		await card.evaluate((e) => e.scrollIntoView({ block: "end" }));
		await page.waitForTimeout(600);
		// 滚动事件跟着下一次画面更新才发，慢机器上 600 毫秒里可能一帧都没画
		await expect.poll(() => cut(card)).toEqual([]);

		await card.locator("img").first().click();
		await expect(viewer(page, "收成一行")).toBeVisible();
		if (isMobile) await page.goBack();
		else await page.keyboard.press("Escape");
		await expect(viewer(page, "收成一行")).toHaveCount(0);
		await expect(page).toHaveURL(/\/inbox$/);
		await expect(undo).toBeVisible();
		// 点选项不算再答
		await card
			.locator('[data-ask-option="2"]')
			.dispatchEvent("click", { detail: 1 });
		await expect(card.locator("[data-ask-picked]")).toHaveAttribute(
			"data-ask-option",
			"1",
		);

		await undo.click();
		await expect(undo).toHaveCount(0);
		await page.waitForTimeout(600);
		await card.locator("img").last().click();
		await expect(viewer(page, "照旧展开")).toBeVisible();
		if (isMobile) await page.goBack();
		else await page.keyboard.press("Escape");
		await expect(viewer(page, "照旧展开")).toHaveCount(0);
		await card.locator('[data-ask-option="2"]').click();
		await expect(undo).toBeVisible();
		await expect(card.locator("[data-ask-picked]")).toHaveAttribute(
			"data-ask-option",
			"2",
		);
	});

test("答完等撤回时：没选的那个选项不再有悬停的样子，撤回后照常", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "悬停只在电脑上有");
	await slowDate(page);
	await seed(page, "wide", "coordinator");
	await page.goto("/inbox");
	const card = inboxCard(page);
	await expect(view(page, "照旧展开")).toBeAttached();
	await page.waitForTimeout(900);
	const box = card.locator("[data-ask-block]").last();
	// 慢机器上几百毫秒里可能一帧没画，过渡停在起点：等放大镜亮了（移开是暗了）、这块没有在走的过渡，底色才算数
	const still = (lit: boolean) =>
		expect
			.poll(() =>
				box.evaluate((e) => {
					const lens = e.querySelector(".ask-pic-open > span");
					return {
						lens: lens && getComputedStyle(lens).opacity,
						moving: e
							.getAnimations({ subtree: true })
							.filter((a) => a.playState === "running").length,
					};
				}),
			)
			.toEqual({ lens: lit ? "1" : "0.7", moving: 0 });
	const look = async () => {
		await page.mouse.move(2, 2);
		await still(false);
		const style = () =>
			box.evaluate((e) => {
				const s = getComputedStyle(e);
				return [s.backgroundColor, s.borderTopColor];
			});
		const before = await style();
		await box.scrollIntoViewIfNeeded();
		await box.locator("img").hover();
		await still(true);
		return { before, over: await style() };
	};
	const live = await look();
	expect(live.over).not.toEqual(live.before);
	await card.locator("[data-ask-option]").first().click();
	await expect(card.locator("[data-ask-undo]")).toBeVisible();
	const rest = await look();
	expect(rest.over).toEqual(rest.before);
	await card.locator("[data-ask-undo]").click();
	await page.waitForTimeout(600);
	const again = await look();
	expect(again.over).not.toEqual(again.before);
});

/** 「撤回」整个在屏幕里、没压在手势条上、点得到。 */
const reachable = (undo: Locator, lift: number) =>
	undo.evaluate((e, lift) => {
		const r = e.getBoundingClientRect();
		const hit = document.elementFromPoint(
			r.left + r.width / 2,
			r.top + r.height / 2,
		);
		return r.top >= 0 && r.bottom <= innerHeight - lift && e.contains(hit);
	}, lift);

test("卡片比屏幕高：答完「撤回」就在屏幕里，滚到卡片底落回原位", async ({
	page,
	isMobile,
}) => {
	const lift = isMobile ? 34 : 0;
	await page.setViewportSize(
		isMobile ? { width: 390, height: 620 } : { width: 1280, height: 720 },
	);
	await slowDate(page);
	await seed(page, "wide", "coordinator");
	await page.goto("/inbox");
	await page.evaluate((lift) => {
		document.documentElement.style.setProperty(
			"--host-safe-bottom",
			`${lift}px`,
		);
	}, lift);
	const card = inboxCard(page);
	await expect(view(page, "照旧展开")).toBeAttached();
	await page.waitForTimeout(900);
	const option = card.locator("[data-ask-option]").first();
	await option.scrollIntoViewIfNeeded();
	const look = () =>
		card.evaluate((e) => {
			let pane = e.parentElement;
			while (pane && !/auto|scroll/.test(getComputedStyle(pane).overflowY))
				pane = pane.parentElement;
			const bar = e.querySelector("[data-ask-settled]");
			const r = e.getBoundingClientRect();
			return {
				height: r.height,
				over: r.bottom - innerHeight,
				top: pane?.scrollTop,
				rest: bar ? r.bottom - bar.getBoundingClientRect().bottom : null,
				fade: bar?.hasAttribute("data-fade"),
				hidden: [...e.querySelectorAll("[data-ask-body] *")].filter(
					(x) => getComputedStyle(x).visibility === "hidden",
				).length,
			};
		});
	const before = await look();
	// 卡片底真的在屏幕外
	expect(before.over).toBeGreaterThan(60);
	// 键盘答的：焦点过去时也不带着页面滚
	await option.focus();
	await page.keyboard.press("Enter");
	const undo = card.locator("[data-ask-undo]");
	await expect(undo).toBeFocused();
	await page.waitForTimeout(500);
	expect(await reachable(undo, lift)).toBe(true);
	const during = await look();
	expect(during).toMatchObject({
		height: before.height,
		top: before.top,
		fade: true,
		hidden: 0,
	});
	// 滚到卡片底：落回原位，不再淡出
	await card.evaluate((e) => {
		e.scrollIntoView({ block: "end" });
		// 手势条那一截也滚过去
		e.closest("[data-inbox-scroll]")?.scrollBy(0, 40);
	});
	await expect.poll(async () => (await look()).fade).toBe(false);
	const landed = await look();
	expect(landed.rest).toBeLessThanOrEqual(1.5);
	expect(landed.height).toBe(before.height);
	// 只露出卡片头一点：不硬留在屏幕上
	await card.evaluate((e) => {
		let pane = e.parentElement;
		while (pane && !/auto|scroll/.test(getComputedStyle(pane).overflowY))
			pane = pane.parentElement;
		const room = document.createElement("div");
		room.style.height = "1200px";
		pane?.prepend(room);
		if (pane)
			pane.scrollTop +=
				e.getBoundingClientRect().top -
				(pane.getBoundingClientRect().bottom - 90);
	});
	expect(
		await undo.evaluate((e) => e.getBoundingClientRect().bottom > innerHeight),
	).toBe(true);
	await card.evaluate((e) => e.scrollIntoView({ block: "start" }));
	await page.waitForTimeout(200);
	expect(await reachable(undo, lift)).toBe(true);
	// 软键盘弹着：让到键盘上面
	await page.evaluate(() =>
		document.documentElement.style.setProperty("--kb-inset", "240px"),
	);
	expect(await reachable(undo, 240)).toBe(true);
	await page.evaluate(() =>
		document.documentElement.style.setProperty("--kb-inset", "0px"),
	);
	await undo.click();
	await expect(undo).toHaveCount(0);
});

test("快速作答：答完正看着图，到了三秒也不换下一件、不抢焦点；关掉灯箱才换", async ({
	page,
	isMobile,
}) => {
	await seed(page, "wide", "coordinator");
	await page.goto("/inbox");
	if (isMobile)
		await page.getByRole("button", { name: "侧边栏", exact: true }).click();
	await page
		.locator("button", { hasText: "件等你" })
		.filter({ visible: true })
		.first()
		.click();
	const panel = page.locator("[data-quick-panel]");
	await expect(panel).toContainText("工具卡收起后");
	await expect(
		panel.getByRole("button", { name: /收成一行/ }).last(),
	).toBeAttached();
	await page.waitForTimeout(700);
	// 答完一会儿就换下一件，慢机器上来不及点：「撤回」一出来就打开图
	await page.evaluate(() => {
		const watch = new MutationObserver(() => {
			if (!document.querySelector("[data-quick-panel] [data-ask-undo]")) return;
			watch.disconnect();
			document
				.querySelector<HTMLElement>("[data-quick-panel] [data-ask-picture]")
				?.click();
		});
		watch.observe(document.body, { childList: true, subtree: true });
	});
	await panel.locator("[data-ask-option]").first().click();
	const open = viewer(page, "收成一行");
	await expect(open).toBeVisible();
	await page.waitForTimeout(4500);
	await expect(open).toBeVisible();
	await expect(panel).toContainText("工具卡收起后");
	expect(await open.evaluate((e) => e.contains(document.activeElement))).toBe(
		true,
	);
	if (isMobile) await page.goBack();
	else await page.keyboard.press("Escape");
	await expect(open).toHaveCount(0);
	await expect(panel).not.toContainText("工具卡收起后");
	// 键盘还在弹窗里
	expect(
		await page
			.locator("[data-quick-overlay]")
			.evaluate((e) => e.contains(document.activeElement)),
	).toBe(true);
});

test("工作线程的提问：键盘聚焦到图，回车打开；选项没选、没交", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "键盘的事只在桌面上看");
	await seed(page, "wide", "worker");
	await page.goto(`/t/${WORK}`);
	const card = page.getByTestId("dock-tray").getByRole("dialog");
	const open = card.getByRole("button", { name: "查看大图：收成一行" });
	await open.focus();
	await page.keyboard.press("Enter");
	await expect(viewer(page, "收成一行")).toBeVisible();
	await page.keyboard.press("Escape");
	await expect(open).toBeFocused();
	await expect(card.locator("input:checked")).toHaveCount(0);
	await page.keyboard.press("2");
	await expect(card.getByRole("radio").nth(1)).toBeChecked();
});

test("答完的记录里竖图并排：圆点、标题、图的上沿都对齐", async ({ page }) => {
	await page.route("**/files/afl_*/**", (route) =>
		route.fulfill({
			contentType: "image/svg+xml",
			body: picture("tall", 0),
		}),
	);
	await page.addInitScript((thread) => {
		localStorage.setItem("oryn.debug", "1");
		let mock: { entries: Map<string, unknown> } | undefined;
		const shot = (n: number) =>
			`![](~/library/threads/${thread}/afl_${String(n).repeat(26)}/p.png)`;
		Object.defineProperty(globalThis, "__orynMock", {
			configurable: true,
			get: () => mock,
			set: (m: { entries: Map<string, unknown> }) => {
				mock = m;
				// 演示数据里答过的那张：每个选项配一张图，只有第二个没有说明
				const text = JSON.stringify(m.entries.get(thread))
					.replaceAll("每天几点", `每天几点 ${shot(1)}`)
					.replaceAll("写 cron", `写 cron ${shot(2)}`)
					.replaceAll("两种一起", `两种一起 ${shot(3)}`)
					.replaceAll("什么都能写，手机上不好填", "");
				m.entries.set(thread, JSON.parse(text));
			},
		});
	}, SPACE);
	await page.goto(`/t/${SPACE}`);
	const record = page.getByText("你回答了提问").first();
	await wheelTo(page, record);
	await record.click();
	const options = page.locator('ul[data-ask-tiles="beside"] > li');
	await expect(options).toHaveCount(3);
	const [a, b] = await options.evaluateAll((all) =>
		all.slice(0, 2).map((li) => {
			const top = (sel: string) =>
				li.querySelector(sel)?.getBoundingClientRect().top ?? Number.NaN;
			return [top(".tv-ask-mark"), top(".tv-ask-opt-text > span"), top("img")];
		}),
	);
	for (const [i, part] of ["圆点", "标题", "图"].entries())
		expect(
			Math.abs((a?.[i] ?? Number.NaN) - (b?.[i] ?? Number.NaN)),
			part,
		).toBeLessThan(0.5);
});
