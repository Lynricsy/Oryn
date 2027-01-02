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
/** 刚换上来的按钮（「撤回」、撤回后换回来的、「再答一次」）450 毫秒内不接点击 */
const ripe = (page: Page) => page.waitForTimeout(500);

/** 页面的日期走慢十倍：三秒变三十秒，慢机器也来得及撤回。要看到点送出的，做完再 `skipAhead`。 */
const slowDate = (page: Page) =>
	page.addInitScript(() => {
		const real = Date.now.bind(Date);
		const from = real();
		let extra = 0;
		Date.now = () => Math.round(from + (real() - from) / 10 + extra);
		Object.assign(window, {
			skipAhead: (ms: number) => {
				extra += ms;
			},
		});
	});
const skipAhead = (page: Page, ms: number) =>
	page.evaluate((ms) => {
		(window as unknown as { skipAhead: (ms: number) => void }).skipAhead(ms);
	}, ms);

/**
 * 「撤回」一出现（一没了）就把页面的计时停住，返回让它接着走的办法：连点的第二下总落在刚换上来那一刻，
 * 不看这台机器快慢（慢机器上点一下就要几百毫秒）。
 */
async function stopClock(page: Page, when: "shown" | "gone") {
	await page.evaluate((when) => {
		const watch = new MutationObserver(() => {
			const shown = document.querySelector("[data-ask-undo]") !== null;
			if (shown !== (when === "shown")) return;
			watch.disconnect();
			const at = performance.now();
			performance.now = () => at;
		});
		watch.observe(document.body, { childList: true, subtree: true });
	}, when);
	return () =>
		page.evaluate(() => {
			Reflect.deleteProperty(performance, "now");
		});
}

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
	await slowDate(page);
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

	await ripe(page);
	await options(first).first().click();
	await expect(undo(first)).toBeVisible();
	// 到点送到了才收走
	await skipAhead(page, 3000);
	await expect(first.locator("[data-ask-body]")).toHaveText(next ?? "");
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
	await slowDate(page);
	await inbox(page);
	const first = cards(page).first();
	const at = await options(first).last().boundingBox();
	if (!at) throw new Error("没有选项");
	const [x, y] = [at.x + at.width - 40, at.y + at.height / 2];
	await stopClock(page, "shown");
	await page.mouse.click(x, y);
	await expect(undo(first)).toBeVisible();
	// 第二下真的点在「撤回」上
	const box = await undo(first).boundingBox();
	expect(box && x > box.x && x < box.x + box.width).toBe(true);
	await page.mouse.click(x, y);
	await page.waitForTimeout(300);
	await expect(undo(first)).toBeVisible();
});

test("盖上去的那条不压到选项：选项的框要么完整，要么整个不见", async ({
	page,
}) => {
	await slowDate(page);
	await inbox(page, "slow");
	// 一题没有底栏的、一题带「不用答了」的、一题选项多的
	for (const text of ["定价对比", "已归档的运行", "历次运行"]) {
		const card = cards(page).filter({ hasText: text }).first();
		const tall = await card.evaluate((e) => e.offsetHeight);
		await options(card).first().click();
		await expect(undo(card)).toBeVisible();
		// 卡片底露出来、出场动画放完再量：停在半截的另有用例
		await card.evaluate((e) => e.scrollIntoView({ block: "end" }));
		await ripe(page);
		const cut = () =>
			card.evaluate((e) => {
				const bar = e.querySelector("[data-ask-settled]");
				const top = bar?.getBoundingClientRect().top ?? 0;
				return [...e.querySelectorAll("[data-ask-option]")]
					.filter((x) => getComputedStyle(x).visibility === "visible")
					.map((x) => x.getBoundingClientRect().bottom - top)
					.filter((over) => over > 0.5);
			});
		// 滚动事件跟着下一次画面更新才发，慢机器上要多等几帧
		await expect.poll(cut).toEqual([]);
		expect(await card.evaluate((e) => e.offsetHeight)).toBe(tall);
		await undo(card).click();
		await expect(undo(card)).toHaveCount(0);
		await ripe(page);
	}
});

test("键盘：答完焦点到「撤回」，回车撤回后回到选过的那个；按住回车不会自己撤", async ({
	page,
}) => {
	test.skip(!!test.info().project.use.hasTouch, "键盘");
	await slowDate(page);
	await inbox(page, "slow");
	const card = cards(page).filter({ hasText: "已归档的运行" }).first();
	await options(card).last().focus();
	await page.keyboard.down("Enter");
	await expect(undo(card)).toBeFocused();
	await ripe(page);
	for (let i = 0; i < 3; i++) await page.keyboard.down("Enter");
	await page.waitForTimeout(300);
	await expect(undo(card)).toBeFocused();
	await page.keyboard.up("Enter");
	await page.keyboard.press("Enter");
	await expect(undo(card)).toHaveCount(0);
	await expect(options(card).last()).toBeFocused();
});

/**
 * 从此刻起这张卡有几次变成「已作答」。那个样子停不到一秒就收走，慢机器上点一下可能比它还久：出现的那一刻就记下，
 * 不等事后去看。
 */
async function countSettled(card: Locator) {
	const seen = await card.evaluateHandle((e) => {
		const seen = { times: 0 };
		let on = false;
		const look = () => {
			const now = e.querySelector("[data-ask-settled]") !== null;
			if (now && !on) seen.times++;
			on = now;
		};
		look();
		new MutationObserver(look).observe(e, { childList: true, subtree: true });
		return seen;
	});
	return () => seen.evaluate((s) => s.times);
}

/** 撤回后紧接着的第二下：落在换回来的「不用答了」上也不算。 */
async function undoTwice(page: Page, card: Locator, by: "pointer" | "enter") {
	const decline = card.getByRole("button", { name: "不用答了" });
	const box = await decline.boundingBox();
	if (!box) throw new Error("没有「不用答了」");
	const at = { x: box.x + box.width / 2, y: box.y + box.height / 2 };
	await options(card).first().click();
	await expect(undo(card)).toBeVisible();
	await ripe(page);
	const go = await stopClock(page, "gone");
	await undo(card).click();
	await expect(undo(card)).toHaveCount(0);
	const settled = await countSettled(card);
	if (by === "enter") {
		await decline.focus();
		await page.keyboard.press("Enter");
	} else if (test.info().project.use.hasTouch)
		await page.touchscreen.tap(at.x, at.y);
	else await page.mouse.click(at.x, at.y);
	await page.waitForTimeout(600);
	// 没送出去：还是原来那张，能接着答
	expect(await settled()).toBe(0);
	await expect(options(card).first()).toHaveAttribute("data-ask-picked", "");
	// 缓过来以后照常能点：答成了一次，卡也收走
	await go();
	await ripe(page);
	await decline.click();
	await expect(card).toHaveCount(0);
	expect(await settled()).toBe(1);
}

for (const by of ["pointer", "enter"] as const) {
	const name = by === "enter" ? "回车" : "点按";
	test(`连点撤回（${name}）：收件箱里第二下不算「不用答了」`, async ({
		page,
	}) => {
		await slowDate(page);
		await inbox(page, "slow");
		const card = cards(page)
			.filter({ has: page.getByRole("button", { name: "不用答了" }) })
			.filter({ has: page.locator("[data-ask-option]") })
			.first();
		const key = await card
			.locator("[data-ask-card]")
			.getAttribute("data-ask-card");
		await undoTwice(
			page,
			page.locator(`[data-inbox-section="you"] [data-ask-card="${key}"]`),
			by,
		);
	});
}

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
	await ripe(page);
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
		await ripe(page);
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
	await ripe(page);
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

test("手机首页：卡片底在屏幕外时答，「撤回」也在屏幕里、手势条上面", async ({
	page,
}) => {
	test.skip(!test.info().project.use.hasTouch, "电脑首页没有这一块");
	await slowDate(page);
	await inbox(page, "slow");
	await page.goto("/");
	const card = page
		.locator("[data-home-waiting] [data-ask-card]")
		.filter({ has: page.locator("[data-ask-option]") })
		.first();
	await expect(card).toBeVisible();
	await page.waitForTimeout(900);
	await page.evaluate(() => {
		document.documentElement.style.setProperty("--host-safe-bottom", "34px");
	});
	// 让第一个选项刚好露全，卡片底在外面
	const box = await options(card).first().boundingBox();
	if (!box) throw new Error("没有选项");
	await page.setViewportSize({
		width: 390,
		height: Math.round(box.y + box.height + 20),
	});
	await page.waitForTimeout(300);
	const seen = () =>
		card.evaluate((e) => e.getBoundingClientRect().bottom - innerHeight);
	expect(await seen()).toBeGreaterThan(20);
	await options(card).first().click();
	await expect(undo(card)).toBeVisible();
	await ripe(page);
	expect(
		await undo(card).evaluate((e) => {
			const r = e.getBoundingClientRect();
			const hit = document.elementFromPoint(
				r.left + r.width / 2,
				r.top + r.height / 2,
			);
			return r.bottom <= innerHeight - 34 && e.contains(hit);
		}),
	).toBe(true);
	await undo(card).click();
	await expect(undo(card)).toHaveCount(0);
});

test("连点撤回：手机首页也一样", async ({ page }) => {
	test.skip(!test.info().project.use.hasTouch, "电脑首页没有这一块");
	await slowDate(page);
	await inbox(page, "slow");
	await page.goto("/");
	const card = page
		.locator("[data-home-waiting] li")
		.filter({ has: page.locator("[data-ask-option]") })
		.first();
	await expect(card).toBeVisible();
	const key = await card
		.locator("[data-ask-card]")
		.getAttribute("data-ask-card");
	const at = page.locator(`[data-home-waiting] [data-ask-card="${key}"]`);
	await page.waitForTimeout(900);
	await options(at).first().click();
	await expect(undo(at)).toBeVisible();
	await ripe(page);
	await stopClock(page, "gone");
	await undo(at).click();
	await expect(undo(at)).toHaveCount(0);
	const last = await options(at).last().boundingBox();
	if (!last) throw new Error("没有选项");
	await page.touchscreen.tap(last.x + 40, last.y + last.height / 2);
	await page.waitForTimeout(600);
	await expect(at.locator("[data-ask-settled]")).toHaveCount(0);
	await expect(options(at).first()).toHaveAttribute("data-ask-picked", "");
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
	await slowDate(page);
	await quick(page);
	const count = page.locator("[data-quick-count]");
	await answer(page);
	await expect(strip(page)).toHaveAttribute("data-quick-prev", "outside");
	// 弹窗可能还在长高：两个要同一刻量
	const gap = await panel(page).evaluate(async (e) => {
		const above = document.querySelector("[data-quick-prev]");
		// 出场动画放完再量，它是从下面移上来的
		const moving = above?.parentElement?.getAnimations({ subtree: true }) ?? [];
		await Promise.all(
			moving
				.filter((a) => a.effect?.getComputedTiming().endTime !== Infinity)
				.map((a) => a.finished),
		);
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
	await ripe(page);
	await page.locator("[data-quick-skip]").click();
	await expect(panel(page).getByRole("textbox")).toHaveValue("写到一半");
});

for (const by of ["pointer", "enter"] as const)
	test(`快速作答：连点撤回（${by === "enter" ? "回车" : "点按"}），第二下不落在换回来的那张上`, async ({
		page,
	}) => {
		await slowDate(page);
		await quick(page);
		const count = page.locator("[data-quick-count]");
		const first = await options(panel(page)).last().boundingBox();
		if (!first) throw new Error("没有选项");
		await answer(page);
		await expect(count).toContainText("第 2 ");
		await ripe(page);
		const go = await stopClock(page, "gone");
		if (by === "enter") {
			await undo(strip(page)).focus();
			await page.keyboard.press("Enter");
			await expect(count).toContainText("第 1 ");
			await options(panel(page)).last().focus();
			await page.keyboard.press("Enter");
		} else {
			await undo(strip(page)).click();
			await expect(count).toContainText("第 1 ");
			const { x, y } = { x: first.x + 40, y: first.y + first.height / 2 };
			if (test.info().project.use.hasTouch) await page.touchscreen.tap(x, y);
			else await page.mouse.click(x, y);
		}
		await page.waitForTimeout(600);
		await expect(count).toContainText("第 1 ");
		await expect(strip(page)).toHaveCount(0);
		await expect(options(panel(page)).first()).toHaveAttribute(
			"data-ask-picked",
			"",
		);
		await go();
		await ripe(page);
		await options(panel(page)).last().click();
		await expect(strip(page)).toBeVisible();
		// 撤回过的那件再答，仍只算一件
		await expect(count).toContainText("第 2 ");
	});

test("快速作答：手机上下一件高很多，外沿那条放哪一开始就定好，不出屏、不中途跳进弹窗", async ({
	page,
}) => {
	test.skip(!test.info().project.use.hasTouch, "只有手机贴着底边往上长");
	await slowDate(page);
	for (const [height, at] of [
		[480, "inside"],
		[520, "inside"],
		[560, "outside"],
		[844, "outside"],
	] as const) {
		await page.setViewportSize({ width: 390, height });
		await quick(page);
		const before = await panel(page).evaluate((e) => e.offsetHeight);
		await page.evaluate(() => {
			const seen: string[] = [];
			Object.assign(window, { seen });
			const look = () => {
				const e = document.querySelector<HTMLElement>("[data-quick-prev]");
				if (e) {
					const off = e.getBoundingClientRect().top < 0 ? " 出屏" : "";
					seen.push(`${e.dataset.quickPrev}${off}`);
				}
				requestAnimationFrame(look);
			};
			look();
		});
		await answer(page);
		// 下一件真的高很多，这条才测得到东西
		await expect
			.poll(() => panel(page).evaluate((e) => e.offsetHeight))
			.toBeGreaterThan(before + 60);
		// 长到位再收
		await page.waitForTimeout(500);
		const seen = await page.evaluate(
			() => (window as unknown as { seen: string[] }).seen,
		);
		expect([...new Set(seen)], `屏高 ${height}`).toEqual([at]);
	}
});

test("快速作答：键盘走得到外沿那条，回车撤回，弹窗不关", async ({ page }) => {
	test.skip(test.info().project.name !== "desktop", "键盘");
	await slowDate(page);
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
	await slowDate(page);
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
	await slowDate(page);
	await quick(page);
	const total = await cards(page).count();
	await answer(page);
	await page.goBack();
	await expect(panel(page)).toHaveCount(0);
	await expect(strip(page)).toHaveCount(0);
	await expect(page).toHaveURL(/\/inbox$/);
	await expect(undo(cards(page).first())).toBeVisible();
	await skipAhead(page, 3000);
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
		await slowDate(page);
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
	await slowDate(page);
	await inbox(page);
	const first = cards(page).first();
	await options(first).first().click();
	const left = first.locator("[data-undo-left]");
	await expect(left).toHaveText("3");
	await skipAhead(page, 2300);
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
