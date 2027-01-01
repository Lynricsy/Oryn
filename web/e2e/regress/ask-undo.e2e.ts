/** 答完 3 秒内能撤回：卡片不长高、下面不动；撤回、没送成、不确定、停下；快速作答里上一件浮在弹窗外沿。 */
import { expect, type Locator, type Page, test } from "@playwright/test";

/** `held` 是 mock 送出时的情况，见 `src/mock/held-answers.ts`。 */
async function inbox(page: Page, held = "") {
	await page.addInitScript(
		(s) => localStorage.setItem("oryn.mock.held", s),
		held,
	);
	await page.goto("/inbox");
	await expect(cards(page).nth(2)).toBeVisible();
	// 首次进入的依次出场放完再量
	await page.waitForTimeout(900);
}

const cards = (page: Page) => page.locator('[data-inbox-section="you"] li');
const options = (at: Locator) => at.locator("[data-ask-option]");
const undo = (at: Locator) => at.locator("[data-ask-undo]");
/** 盖在按钮上的「撤回」刚出现时不接点击（连点） */
const ripe = (page: Page) => page.waitForTimeout(500);

/** 前三张卡各在哪、多高。 */
const places = (page: Page) =>
	cards(page).evaluateAll((els) =>
		els.slice(0, 3).map((e) => {
			const r = e.getBoundingClientRect();
			return [Math.round(r.top), Math.round(r.height)];
		}),
	);

test("答完不长高、下面不动；撤回后选过的还亮着，再点同一个又送出去", async ({
	page,
}) => {
	await inbox(page);
	const first = cards(page).first();
	const before = await places(page);
	const next = await cards(page)
		.nth(1)
		.locator("[data-ask-body]")
		.textContent();
	await options(first).first().click();
	await expect(undo(first)).toBeVisible();
	expect(await places(page)).toEqual(before);
	// 盖住的那几行整行不见，不露半截
	const cut = await first.evaluate((li) => {
		const bar = li.querySelector("[data-ask-settled]");
		const top = bar?.getBoundingClientRect().top ?? 0;
		return [...li.querySelectorAll("[data-ask-body] *")]
			.filter((e) => e.childElementCount === 0 && e.textContent)
			.filter((e) => {
				const r = e.getBoundingClientRect();
				const seen = getComputedStyle(e).visibility === "visible";
				return seen && r.height > 0 && r.bottom > top + 1;
			})
			.map((e) => e.textContent);
	});
	expect(cut).toEqual([]);

	await ripe(page);
	await undo(first).click();
	await expect(undo(first)).toHaveCount(0);
	expect(await places(page)).toEqual(before);
	await expect(options(first).first()).toHaveAttribute("data-ask-picked", "");

	await options(first).first().click();
	await expect(undo(first)).toBeVisible();
	// 到点送到了才收走
	await expect(first.locator("[data-ask-body]")).toHaveText(next ?? "", {
		timeout: 6000,
	});
});

for (const [scene, name] of [
	["", "送得快"],
	["slow", "送得慢、缩成一行"],
] as const)
	test(`送到后带着答的那一行收走，不先换回按钮（${name}）`, async ({
		page,
	}) => {
		await inbox(page, scene);
		const first = cards(page).first();
		const total = await cards(page).count();
		await options(first).first().click();
		await expect(undo(first)).toBeVisible();
		// 从答完起逐帧看这一张：一直写着答了什么，直到它被拿掉
		const bare = await first.evaluate(
			(li) =>
				new Promise<number>((done) => {
					let n = 0;
					const tick = () => {
						if (!li.isConnected) return done(n);
						if (!li.querySelector("[data-ask-settled], [data-held-row]")) n++;
						requestAnimationFrame(tick);
					};
					tick();
				}),
		);
		expect(bare).toBe(0);
		await expect(cards(page)).toHaveCount(total - 1);
	});

test("连点选项：第二下不算撤回", async ({ page }) => {
	await inbox(page);
	const first = cards(page).first();
	const at = await options(first).last().boundingBox();
	if (!at) throw new Error("没有选项");
	const [x, y] = [at.x + at.width - 40, at.y + at.height / 2];
	await page.mouse.click(x, y);
	await expect(undo(first)).toBeVisible();
	await page.mouse.click(x, y);
	await page.waitForTimeout(300);
	await expect(undo(first)).toBeVisible();
});

test("没送成：用写过期时间的那一行说，卡片不长高，能再送一次", async ({
	page,
}) => {
	await inbox(page, "undelivered");
	const card = cards(page).nth(1);
	const height = async () => (await card.boundingBox())?.height;
	const before = await height();
	await expect(card).toContainText("过期");
	await options(card).first().click();
	await expect(card.getByRole("button", { name: "再送一次" })).toBeVisible({
		timeout: 6000,
	});
	expect(await height()).toBe(before);
	await expect(card).not.toContainText("过期");
	await card.getByRole("button", { name: "再送一次" }).click();
	await expect(undo(card)).toBeVisible();
});

for (const [scene, name] of [
	["unconfirmed", "提问不在了"],
	["unasked", "提问还在等"],
] as const)
	test(`不确定送到没有（${name}）：缩成一行；再答一次时写明上次的可能已经送到`, async ({
		page,
	}) => {
		await inbox(page, scene);
		await options(cards(page).first()).first().click();
		const row = page.locator('[data-held-row="unconfirmed"]');
		await expect(row).toContainText("不确定送到没有", { timeout: 6000 });
		await expect(row.getByRole("link", { name: "打开对话" })).toBeVisible();
		await row.getByRole("button", { name: "再答一次" }).click();
		await expect(row).toHaveCount(0);
		const first = cards(page).first();
		await expect(first).toContainText("上次的可能已经送到");
		await expect(options(first).first()).toHaveAttribute("data-ask-picked", "");
	});

test("对方停下了：说没有送出，收得掉", async ({ page }) => {
	await inbox(page, "stopped");
	await options(cards(page).first()).first().click();
	const row = page.locator('[data-held-row="stopped"]');
	await expect(row).toContainText("停下了，没有送出", { timeout: 6000 });
	await row.getByRole("button").click();
	await expect(row).toHaveCount(0);
});

test("旧服务端：直接送，从头到尾没有「撤回」", async ({ page }) => {
	await page.addInitScript(() => {
		new MutationObserver(() => {
			if (document.querySelector("[data-ask-undo]"))
				document.documentElement.dataset.sawUndo = "";
		}).observe(document, { childList: true, subtree: true });
	});
	await inbox(page, "old");
	const total = await cards(page).count();
	await options(cards(page).first()).first().click();
	await expect(cards(page)).toHaveCount(total - 1, { timeout: 4000 });
	await expect(page.locator("html")).not.toHaveAttribute("data-saw-undo");
});

/** 让某条通知先没有选项（「打开对话」），再由服务端补上同一条；返回补上的那一下。 */
async function lateAsk(page: Page, thread: string) {
	const url = "/src/state/notifications.ts";
	await page.evaluate(
		async ([url, thread]) => {
			const { notificationsStore } = await import(/* @vite-ignore */ url);
			const { items } = notificationsStore.getState();
			const full = items.find(
				(n: { threadId?: string; resolvedAt?: number }) =>
					n.threadId === thread && n.resolvedAt === undefined,
			);
			const { quickAnswer: _q, request: _r, ...bare } = full;
			notificationsStore.setState({
				items: items.map((n: unknown) => (n === full ? bare : n)),
			});
			addEventListener(
				"late-ask",
				() => notificationsStore.getState().onNotification(full),
				{ once: true },
			);
		},
		[url, thread] as const,
	);
	return () =>
		page.evaluate(() => {
			dispatchEvent(new Event("late-ask"));
		});
}

test("上面那张在原处换成选项：下面正写着的卡不被顶走，字和焦点都在", async ({
	page,
}) => {
	await inbox(page);
	// 一张工作线程的提问，和它后面一张能写字的
	const all = await page.locator("[data-ask-card]").evaluateAll((els) =>
		els.map((e) => ({
			key: e.getAttribute("data-ask-card") ?? "",
			write: [...e.querySelectorAll("button")].some(
				(b) => b.textContent === "说别的",
			),
			pick: !!e.querySelector("[data-ask-option]"),
		})),
	);
	const at = all.findIndex((c) => c.key.startsWith("thread:") && c.pick);
	const next = all.findIndex((c, i) => i > at && c.write);
	expect(at).toBeGreaterThanOrEqual(0);
	expect(next).toBeGreaterThan(at);
	const upper = page.locator(`[data-ask-card="${all[at]?.key}"]`);
	const lower = page.locator(`[data-ask-card="${all[next]?.key}"]`);
	const fill = await lateAsk(page, all[at]?.key.slice("thread:".length) ?? "");
	await expect(
		upper
			.getByRole("button", { name: "打开对话" })
			.or(upper.getByRole("link", { name: "打开对话" })),
	).toBeVisible();
	await lower.getByRole("button", { name: "说别的" }).click();
	const box = lower.getByRole("textbox");
	await box.fill("写到一半");
	await box.evaluate((e) => e.scrollIntoView({ block: "center" }));
	await page.waitForTimeout(600);
	const top = async () => Math.round((await box.boundingBox())?.y ?? -1);
	const [before, tall] = [
		await top(),
		(await upper.boundingBox())?.height ?? 0,
	];
	await fill();
	await expect(options(upper).first()).toBeAttached();
	expect((await upper.boundingBox())?.height ?? 0).toBeGreaterThan(tall);
	expect(Math.abs((await top()) - before)).toBeLessThanOrEqual(1);
	await expect(box).toBeFocused();
	await expect(box).toHaveValue("写到一半");
});

const panel = (page: Page) => page.locator("[data-quick-panel]");
const strip = (page: Page) => page.locator("[data-quick-prev]");

async function quick(page: Page) {
	await inbox(page, "slow");
	if ((page.viewportSize()?.width ?? 0) < 768)
		await page.getByRole("button", { name: "侧边栏", exact: true }).click();
	await page
		.locator("button", { hasText: "件等你" })
		.filter({ visible: true })
		.first()
		.click();
	await expect(options(panel(page)).first()).toBeVisible();
	await page.waitForTimeout(400);
}

/** 答掉眼前这件，等换成下一件。 */
async function answer(page: Page) {
	await options(panel(page)).first().click();
	await expect(strip(page)).toBeVisible();
}

test("快速作答：上一件浮在弹窗外沿，撤回就回到那件，正在写的留着", async ({
	page,
}) => {
	await quick(page);
	const count = page.locator("[data-quick-count]");
	await answer(page);
	await expect(strip(page)).toHaveAttribute("data-quick-prev", "outside");
	// 弹窗可能还在长高：两个要同一刻量
	const gap = await panel(page).evaluate((e) => {
		const above = document.querySelector("[data-quick-prev]");
		return (
			e.getBoundingClientRect().top -
			(above?.getBoundingClientRect().bottom ?? Number.NaN)
		);
	});
	expect(gap).toBeGreaterThan(0);
	await expect(count).toContainText("第 2 ");

	await panel(page).getByRole("button", { name: "说别的" }).click();
	await panel(page).getByRole("textbox").fill("写到一半");
	// 点那条上的字不算点外面
	await strip(page).click({ position: { x: 40, y: 20 } });
	await expect(panel(page)).toBeVisible();
	await undo(strip(page)).click();
	await expect(count).toContainText("第 1 ");
	await expect(strip(page)).toHaveCount(0);
	await expect(options(panel(page)).first()).toHaveAttribute(
		"data-ask-picked",
		"",
	);
	await page.locator("[data-quick-skip]").click();
	await expect(panel(page).getByRole("textbox")).toHaveValue("写到一半");
});

test("快速作答：键盘走得到外沿那条，回车撤回，弹窗不关", async ({ page }) => {
	test.skip(test.info().project.name !== "desktop", "键盘");
	await quick(page);
	await answer(page);
	await page.keyboard.press("Tab");
	await expect(undo(strip(page))).toBeFocused();
	await page.keyboard.press("Enter");
	await expect(page.locator("[data-quick-count]")).toContainText("第 1 ");
	await expect(panel(page)).toBeVisible();
});

test("快速作答：3 秒内关掉弹窗，外沿那条一起走，答案照常送出", async ({
	page,
}) => {
	await quick(page);
	await answer(page);
	await page.keyboard.press("Escape");
	await expect(panel(page)).toHaveCount(0);
	await expect(strip(page)).toHaveCount(0);
	// 收件箱里那张还在原处，能接着撤回
	await expect(undo(cards(page).first())).toBeVisible();
});

test("快速作答：3 秒内按手机返回，只关弹窗，外沿那条一起走，答的照常送出", async ({
	page,
}) => {
	test.skip(test.info().project.name !== "touch", "手机");
	await quick(page);
	const total = await cards(page).count();
	await answer(page);
	await page.goBack();
	await expect(panel(page)).toHaveCount(0);
	await expect(strip(page)).toHaveCount(0);
	await expect(page).toHaveURL(/\/inbox$/);
	await expect(undo(cards(page).first())).toBeVisible();
	await expect(cards(page)).toHaveCount(total - 1, { timeout: 15_000 });
});

test("快速作答：从卡上去那段对话，再按返回就回到收件箱", async ({ page }) => {
	test.skip(test.info().project.name !== "touch", "手机");
	await quick(page);
	await panel(page).locator("header button").first().click();
	await expect(page).not.toHaveURL(/\/inbox$/);
	await expect(panel(page)).toHaveCount(0);
	await page.goBack();
	await expect(page).toHaveURL(/\/inbox$/);
});

for (const [name, width, height, font] of [
	["横屏", 844, 390, ""],
	["键盘弹起那么矮", 390, 460, ""],
	["320 宽大字号", 320, 568, "22px"],
] as const)
	test(`快速作答放不下时收进弹窗（${name}）：不出屏，不盖「先跳过」和关闭`, async ({
		page,
	}) => {
		test.skip(test.info().project.name !== "touch", "手机");
		await quick(page);
		await page.setViewportSize({ width, height });
		if (font)
			await page.evaluate((f) => {
				document.documentElement.style.fontSize = f;
			}, font);
		await page.waitForTimeout(400);
		await answer(page);
		await expect(strip(page)).toHaveAttribute("data-quick-prev", "inside");
		// 弹窗长到位再量
		await page.waitForTimeout(300);
		for (const at of [
			undo(strip(page)),
			page.locator("[data-quick-skip]"),
			panel(page).getByRole("button", { name: "关闭" }),
		]) {
			const hit = await at.evaluate((e) => {
				const r = e.getBoundingClientRect();
				const to = document.elementFromPoint(
					r.left + r.width / 2,
					r.top + r.height / 2,
				);
				return (
					e.contains(to) &&
					r.left >= 0 &&
					r.top >= 0 &&
					r.right <= innerWidth &&
					r.bottom <= innerHeight
				);
			});
			expect(hit).toBe(true);
		}
		await undo(strip(page)).click();
		await expect(page.locator("[data-quick-count]")).toContainText("第 1 ");
	});

test("减少动效：圈换成数字，往下数", async ({ page }) => {
	await page.emulateMedia({ reducedMotion: "reduce" });
	await inbox(page);
	const first = cards(page).first();
	await options(first).first().click();
	const left = first.locator("[data-undo-left]");
	await expect(left).toHaveText(/^[32]$/);
	await expect(left).toHaveText("1");
});

/** 把排在最前的线程提问换成 agent 真发来的那种表单。 */
async function asForm(page: Page) {
	const url = "/src/state/notifications.ts";
	await page.evaluate(async (url) => {
		const { notificationsStore } = await import(url);
		const option = (v: string) =>
			`<label><input type="radio" name="pick" value="${v}"> ${v}</label>`;
		const html = `<form><fieldset><legend>图片缓存放本机，还是放对象存储？</legend>${["放本机", "放对象存储", "两边都放"].map(option).join("")}</fieldset></form>`;
		notificationsStore.setState({
			items: notificationsStore
				.getState()
				.items.map((n: { id: string; kind: string; resolvedAt?: number }) =>
					n.kind === "input" && n.resolvedAt === undefined
						? {
								...n,
								quickAnswer: undefined,
								request: {
									type: "extension_ui_request",
									id: `form-${n.id}`,
									method: "form",
									askTool: true,
									html,
								},
							}
						: n,
				),
		});
	}, url);
}

for (const [name, width, height, font] of [
	["横屏", 844, 390, ""],
	["键盘弹起那么矮", 390, 460, ""],
	["320 宽大字号", 320, 568, "22px"],
] as const)
	test(`快速作答里的表单（${name}）：只滚中间，「提交」一直露着，右边不切`, async ({
		page,
	}) => {
		test.skip(test.info().project.name !== "touch", "手机");
		await inbox(page);
		await asForm(page);
		await page.getByRole("button", { name: "侧边栏", exact: true }).click();
		await page
			.locator("button", { hasText: "件等你" })
			.filter({ visible: true })
			.first()
			.click();
		await page.setViewportSize({ width, height });
		if (font)
			await page.evaluate((f) => {
				document.documentElement.style.fontSize = f;
			}, font);
		// 弹窗里第一件不一定是线程提问：跳到表单那件
		const form = panel(page).getByTestId("ask-form");
		for (let i = 0; i < 20 && !(await form.isVisible()); i++) {
			await page.locator("[data-quick-skip]").click({ timeout: 3000 });
			await page.waitForTimeout(600);
		}
		await expect(form).toBeVisible();
		await page.waitForTimeout(500);
		const at = (l: Locator) =>
			l.evaluate((e) => {
				const r = e.getBoundingClientRect();
				const box = (
					e.closest("[data-quick-panel]") as Element
				).getBoundingClientRect();
				return {
					below: Math.round(r.bottom - Math.min(box.bottom, innerHeight)),
					right: Math.round(box.right - r.right),
				};
			});
		expect(
			(await at(form.getByRole("button", { name: /^提交/ }))).below,
		).toBeLessThanOrEqual(0);
		expect(
			(await at(form.locator("label").first())).right,
		).toBeGreaterThanOrEqual(16);
	});
