/** 收件箱「做完了」：点开、收起、换一条、看完，页面都不跳。 */
import { expect, type Page, test } from "@playwright/test";

const top = (page: Page) =>
	page.locator("[data-inbox-scroll]").evaluate((el) => el.scrollTop);
const scrollTo = (page: Page, y: number) =>
	page.locator("[data-inbox-scroll]").evaluate((el, v) => {
		el.scrollTop = v;
	}, y);
const rowTop = (page: Page, id: string) =>
	page
		.locator(`[data-done-row="${id}"]`)
		.evaluate((el) => el.getBoundingClientRect().top);
const toggle = (page: Page, id: string) =>
	page.locator(
		`[data-done-row="${id}"] [data-inbox-row] button[aria-expanded]`,
	);

/** 把第一条滚到屏幕中间，返回前两条的 id。 */
async function open(page: Page, scene = "many"): Promise<[string, string]> {
	await page.addInitScript(
		(s) => localStorage.setItem("oryn.mock.done", s),
		scene,
	);
	await page.goto("/inbox");
	await page.locator("[data-inbox-filter=ready]").click();
	const rows = page.locator("[data-done-row]");
	await expect(rows.nth(1)).toBeVisible();
	const [a, b] = await rows.evaluateAll((els) =>
		els.map((e) => e.getAttribute("data-done-row") ?? ""),
	);
	if (!a || !b) throw new Error("没有做完的线程");
	// 首次进入的依次出场放完再量
	await page.waitForTimeout(900);
	await scrollTo(page, 120);
	return [a, b];
}

test("点开读到底再收起，回到点开前的位置", async ({ page }) => {
	const [id] = await open(page);
	const before = await top(page);
	const at = await rowTop(page, id);
	expect(before).toBeGreaterThan(0);
	await toggle(page, id).click();
	await expect(page.locator("[data-done-reply]")).toBeVisible();
	expect(Math.abs((await rowTop(page, id)) - at)).toBeLessThanOrEqual(1);
	await scrollTo(page, before + 420);
	expect(await top(page)).toBeGreaterThan(before + 200);
	await toggle(page, id).click();
	await expect(page.locator("[data-done-reply]")).toHaveCount(0);
	expect(Math.abs((await top(page)) - before)).toBeLessThanOrEqual(1);
	expect(Math.abs((await rowTop(page, id)) - at)).toBeLessThanOrEqual(1);
});

test("读着一条时点开下一条：点的那条留在手指底下", async ({ page }) => {
	const [a, b] = await open(page);
	await toggle(page, a).click();
	await expect(page.locator("[data-done-seen]")).toBeVisible();
	// 正文的部件是点开才取的，换上之前先写着摘要：等它画好再量
	await expect(page.locator("[data-done-reply] .md")).toBeVisible();
	// 留够余量：离页首太近时，上面收起后没有可滚的了，对不齐是正常的
	await scrollTo(page, (await top(page)) + (await rowTop(page, b)) - 200);
	const at = await rowTop(page, b);
	await toggle(page, b).click();
	await expect(toggle(page, b)).toHaveAttribute("aria-expanded", "true");
	await expect(toggle(page, a)).toHaveAttribute("aria-expanded", "false");
	expect(Math.abs((await rowTop(page, b)) - at)).toBeLessThanOrEqual(1);
});

test("读到底点「看完了」：回到点开前的位置，下一条补上来；能放回去", async ({
	page,
}) => {
	const [a, b] = await open(page);
	const before = await top(page);
	const at = await rowTop(page, a);
	await toggle(page, a).click();
	await expect(page.locator("[data-done-reply]")).toBeVisible();
	await page.locator("[data-done-seen]").scrollIntoViewIfNeeded();
	await page.locator("[data-done-seen]").click();
	await expect(page.locator(`[data-done-row="${a}"]`)).toHaveCount(0);
	expect(Math.abs((await top(page)) - before)).toBeLessThanOrEqual(1);
	expect(Math.abs((await rowTop(page, b)) - at)).toBeLessThanOrEqual(2);
	await page.getByRole("button", { name: "放回去" }).click();
	await expect(page.locator(`[data-done-row="${a}"]`)).toBeVisible();
});

test("标看完时那一行原地收起，中间没有一帧先消失再冒出来", async ({ page }) => {
	const [a] = await open(page);
	await page.evaluate((id) => {
		const seen: boolean[] = [];
		Object.assign(window, { __seen: seen });
		const tick = () => {
			seen.push(document.querySelector(`[data-done-row="${id}"]`) !== null);
			requestAnimationFrame(tick);
		};
		requestAnimationFrame(tick);
	}, a);
	await page
		.locator(`[data-done-row="${a}"]`)
		.getByRole("button", { name: "看完了" })
		.click();
	await expect(page.locator(`[data-done-row="${a}"]`)).toHaveCount(0);
	await page.waitForTimeout(300);
	const seen = await page.evaluate(
		() => (window as unknown as { __seen: boolean[] }).__seen,
	);
	expect(seen.slice(seen.indexOf(false))).not.toContain(true);
});

/** 从现在起逐帧记下每一行（和天的标题、下一节）在屏幕上的高度。 */
const watch = (page: Page) =>
	page.evaluate(() => {
		const frames: Record<string, number>[] = [];
		Object.assign(window, { __tops: frames });
		const tick = () => {
			const now: Record<string, number> = {};
			for (const el of document.querySelectorAll(
				"[data-done-row]:not([inert]), [data-done-day], [data-done-group], [data-inbox-section]",
			)) {
				const d = (el as HTMLElement).dataset;
				const key =
					d.doneRow ?? d.doneDay ?? d.doneGroup ?? `section:${d.inboxSection}`;
				now[key] = el.getBoundingClientRect().top;
			}
			frames.push(now);
			requestAnimationFrame(tick);
		};
		requestAnimationFrame(tick);
	});

/** 各行往下挪过的最大距离：和它自己到过的最高处比。 */
const pushedDown = (page: Page) =>
	page.evaluate(() => {
		const best: Record<string, number> = {};
		let worst = 0;
		for (const f of (window as unknown as { __tops: Record<string, number>[] })
			.__tops)
			for (const [k, y] of Object.entries(f)) {
				best[k] = Math.min(best[k] ?? y, y);
				worst = Math.max(worst, y - best[k]);
			}
		return worst;
	});

/** 点第几行的钩；不等它稳定，和手指连着点一样。 */
const check = (page: Page, id: string) =>
	page
		.locator(`[data-done-row="${id}"] [data-done-check]`)
		.evaluate((el) => (el as HTMLElement).click());

for (const [scene, by] of [
	["many", "state"],
	["long", "state"],
	["many", "project"],
	["long", "project"],
] as const)
	test(`标看完时下面的行只往上走，连着点几条也一样（${scene}，按${by === "state" ? "状态" : "项目"}）`, async ({
		page,
	}) => {
		await page.addInitScript(
			(v) => localStorage.setItem("oryn.inbox.groupBy", v),
			by,
		);
		await open(page, scene);
		const group =
			by === "state"
				? page.locator("[data-done-group]").nth(1)
				: page
						.locator("[data-inbox-section]")
						.filter({ has: page.locator("[data-done-row]") })
						.first();
		// 写完整的最后三件，和紧接着缩成一行的三件
		const ids = await group.locator("[data-done-row]").evaluateAll((els) => {
			const at = els.findIndex((e) => e.hasAttribute("data-brief"));
			return els
				.slice(at - 3, at + 3)
				.map((e) => e.getAttribute("data-done-row"));
		});
		await expect(page.locator("[data-done-group]")).toHaveCount(
			by === "state" ? 4 : 0,
		);
		const [a, b, c, d, e, f] = ids as string[];
		if (!a || !b || !c || !d || !e || !f) throw new Error("这一块不够长");
		const row = (id: string) => page.locator(`[data-done-row="${id}"]`);
		await group.evaluate((el) => el.scrollIntoView());
		await expect(row(d)).toHaveAttribute("data-brief", "true");
		const at = await top(page);
		await watch(page);

		await check(page, a);
		await expect(row(a)).toHaveCount(0);
		await expect(row(d)).not.toHaveAttribute("data-brief", "true");
		await page.waitForTimeout(300);
		expect(await pushedDown(page)).toBeLessThanOrEqual(1);

		// 上一条还没收完就点下一条，最后点到正在长高的那条
		for (const id of [b, c, d, e]) {
			await check(page, id);
			await page.waitForTimeout(60);
		}
		await expect(row(e)).toHaveCount(0);
		await page.waitForTimeout(300);
		await expect(row(f)).not.toHaveAttribute("data-brief", "true");
		expect(await pushedDown(page)).toBeLessThanOrEqual(1);
		// 浏览器没有为了按住下面的行去改滚动位置
		expect(await top(page)).toBe(at);
	});

test("手机上选哪个筛选，两头都看得出还有没有", async ({ page, isMobile }) => {
	test.skip(!isMobile, "宽屏放得下，不横滑");
	await open(page);
	const strip = page.locator("[data-inbox-filters]");
	const chips = strip.locator("button");
	for (const width of [320, 360, 375, 390, 402, 430])
		for (let i = 0; i < (await chips.count()); i++) {
			await page.setViewportSize({ width, height: 844 });
			await chips.nth(i).evaluate((el) => (el as HTMLElement).click());
			await page.waitForTimeout(400);
			const cut = await strip.evaluate((el) => {
				const box = el.getBoundingClientRect();
				const all = [...el.children].map((x) => x.getBoundingClientRect());
				const shown = (r: DOMRect) =>
					Math.min(r.right, box.right) - Math.max(r.left, box.left);
				// 有藏起来的，紧挨着的那个就得露出一截
				const left = all.filter((r) => r.left < box.left - 1);
				const right = all.filter((r) => r.right > box.right + 1);
				return {
					left: left.length ? shown(left.at(-1) as DOMRect) : null,
					right: right.length ? shown(right[0] as DOMRect) : null,
				};
			});
			const at = `${width} 宽，第 ${i + 1} 个`;
			if (cut.left !== null)
				expect.soft(cut.left, `${at}，左边`).toBeGreaterThanOrEqual(20);
			if (cut.right !== null)
				expect.soft(cut.right, `${at}，右边`).toBeGreaterThanOrEqual(20);
		}
});

test("320 宽、字放到最大：不横向撑破，钩和底部按钮都点得到", async ({
	page,
	isMobile,
}) => {
	test.skip(!isMobile, "手机的事");
	await page.addInitScript(() =>
		localStorage.setItem("oryn.theme", JSON.stringify({ textScale: 150 })),
	);
	await page.setViewportSize({ width: 320, height: 640 });
	const [, b] = await open(page);
	const pane = page.locator("[data-inbox-scroll]");
	const fits = () =>
		pane.evaluate((el) => {
			const box = el.getBoundingClientRect();
			const out = [
				...el.querySelectorAll("[data-done-group] button, [data-done-group] a"),
			].filter((x) => {
				const r = x.getBoundingClientRect();
				return r.width > 0 && (r.left < box.left || r.right > box.right + 0.5);
			});
			return { over: el.scrollWidth - el.clientWidth, out: out.length };
		});
	expect(await fits()).toEqual({ over: 0, out: 0 });
	await toggle(page, b).click();
	await expect(page.locator("[data-done-files]")).toBeVisible();
	expect(await fits()).toEqual({ over: 0, out: 0 });
	for (const k of [
		page.locator("[data-done-check]").first(),
		page.locator("[data-done-seen]"),
		page.getByRole("button", { name: "归档", exact: true }),
	]) {
		const r = await k.boundingBox();
		expect(r?.height).toBeGreaterThanOrEqual(44);
		expect(r?.width).toBeGreaterThanOrEqual(44);
	}
});

test("只用键盘：回车点开和收起，标完焦点落到下一条，一路标下去", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "键盘的事");
	const [a, b] = await open(page);
	await toggle(page, a).focus();
	await page.keyboard.press("Enter");
	await expect(toggle(page, a)).toHaveAttribute("aria-expanded", "true");
	await expect(toggle(page, a)).toBeFocused();
	await page.keyboard.press("Enter");
	await expect(toggle(page, a)).toHaveAttribute("aria-expanded", "false");
	await page.keyboard.press("Tab");
	const key = (id: string) =>
		page.locator(`[data-done-row="${id}"] [data-done-check]`);
	await expect(key(a)).toBeFocused();
	await page.keyboard.press("Enter");
	await expect(key(b)).toBeFocused();
	await expect(page.locator(`[data-done-row="${a}"]`)).toHaveCount(0);
	await expect(key(b)).toBeFocused();
	await page.keyboard.press("Enter");
	await expect(page.locator(`[data-done-row="${b}"]`)).toHaveCount(0);
	await expect(page.locator("[data-done-check]:focus")).toHaveCount(1);
});

for (const by of ["state", "project"] as const)
	test(`结论晚到：画出来以后哪一行都不再挪（按${by === "state" ? "状态" : "项目"}）`, async ({
		page,
	}) => {
		await page.addInitScript((v) => {
			localStorage.setItem("oryn.inbox.groupBy", v);
			localStorage.setItem("oryn.mock.done", "many");
			// 模拟接口在页面里应答，不经过网络，所以在这里压住，等用例放行
			const gate = Promise.withResolvers<void>();
			Object.assign(globalThis, { __releaseResults: gate.resolve });
			let mock: { handleFetch(r: Request): Promise<Response | null> };
			Object.defineProperty(globalThis, "__orynMock", {
				configurable: true,
				get: () => mock,
				set: (m: typeof mock) => {
					mock = m;
					const ask = m.handleFetch.bind(m);
					m.handleFetch = async (r) => {
						if (r.url.endsWith("/thread-results")) await gate.promise;
						return ask(r);
					};
				},
			});
		}, by);
		await page.addInitScript(() => localStorage.setItem("oryn.debug", "1"));
		await page.goto("/inbox");
		await expect(page.locator("[data-inbox-summary]")).toBeVisible();
		await expect(page.locator("[data-done-row]")).toHaveCount(0);
		// 上面「等你」的卡自己也会变高矮：题目里的引用取到标题、重复的卡离场。等它们都完了再放行，下面量到的就只有结论
		const asks = page.locator("[data-inbox-section=you]");
		await expect(
			asks.locator("a[data-embed-ref=oryn-thread]").first(),
		).toBeVisible();
		await expect(asks.locator("span[data-embed-ref]")).toHaveCount(0);
		await expect(page.locator(".inbox-leave")).toHaveCount(0);
		await page.evaluate(() =>
			(
				globalThis as unknown as { __releaseResults: () => void }
			).__releaseResults(),
		);
		await expect(page.locator("[data-done-row]").first()).toBeVisible();
		const tops = () =>
			page.evaluate(() =>
				[
					...document.querySelectorAll<HTMLElement>(
						"[data-inbox-section], [data-done-row]",
					),
				].map((el) => el.offsetTop + el.offsetHeight),
			);
		const first = await tops();
		await page.waitForTimeout(1500);
		expect(await tops()).toEqual(first);
	});

test("没有结论的照常列出；结论晚几秒到，行不长高，下面的不挪", async ({
	page,
}) => {
	await page.addInitScript(() => {
		localStorage.setItem("oryn.mock.done", "late");
		localStorage.setItem("oryn.debug", "1");
	});
	await page.goto("/inbox");
	const rows = page.locator("[data-done-row]");
	await expect(rows).toHaveCount(8);
	const row = (title: string) => rows.filter({ hasText: title });
	// 认不出归属的用通知的正文；没有正文的、通知还是上一轮的，只留标题和谁做的
	await expect(row("三条偶发失败").locator("[data-inbox-preview]")).toHaveText(
		/各跑 200 次没有再红/,
	);
	for (const bare of ["升级编辑器组件", "每小时看一眼构建"]) {
		await expect(row(bare).locator("[data-inbox-preview]")).toHaveCount(0);
		await expect(row(bare).locator("[data-done-changes]")).toHaveCount(0);
	}
	await page.waitForTimeout(900);
	// 每一帧都量：全部行的上下边，和有没有哪一帧把字清空过
	await page.evaluate(() => {
		const seen: string[] = [];
		const w = window as unknown as { __seen: string[]; __blank: number };
		w.__seen = seen;
		w.__blank = 0;
		const tick = () => {
			const now = [...document.querySelectorAll<HTMLElement>("[data-done-row]")]
				.map((el) => {
					const r = el.getBoundingClientRect();
					return `${Math.round(r.top)}-${Math.round(r.bottom)}`;
				})
				.join(" ");
			if (seen.at(-1) !== now) seen.push(now);
			const menu = [...document.querySelectorAll("[data-done-row]")].find((x) =>
				x.textContent?.includes("手机长按菜单收短"),
			);
			if (!menu?.querySelector("[data-inbox-preview]")?.textContent)
				w.__blank++;
			requestAnimationFrame(tick);
		};
		tick();
		(
			globalThis as unknown as {
				__orynMock: { threadResults: { release(): void } };
			}
		).__orynMock.threadResults.release();
	});
	await expect(row("接口加缓存").locator("[data-inbox-preview]")).toHaveText(
		/命中时 4 毫秒返回/,
	);
	await expect(
		row("手机长按菜单").locator("[data-done-changes]"),
	).toBeVisible();
	// 当时一个字都没有的，写进「谁做的」那行；中途停下的标签也不撑高
	await expect(row("旧链接都转到").locator("[data-inbox-preview]")).toHaveText(
		/查过 46 个入口/,
	);
	await expect(
		row("旧链接都转到").locator("[data-inbox-preview]"),
	).toBeVisible();
	await expect(row("多跑一遍冒烟").getByText("中途停下")).toBeVisible();
	await page.waitForTimeout(500);
	const { seen, blank } = await page.evaluate(() => {
		const w = window as unknown as { __seen: string[]; __blank: number };
		return { seen: w.__seen, blank: w.__blank };
	});
	expect(seen).toHaveLength(1);
	expect(blank).toBe(0);
	// 什么都没留下的，点开也能去对话
	await row("升级编辑器组件").locator("button[aria-expanded]").first().click();
	await expect(
		row("升级编辑器组件").getByRole("link", { name: "打开对话" }),
	).toBeVisible();
	await expect(row("升级编辑器组件").getByRole("alert")).toHaveCount(0);
});

for (const [scene, what] of [
	["many", "有记录的"],
	["late", "从对话里现取的"],
] as const)
	test(`对话重发时结论暂时取不到：行不变样，点开看着的字也还在（${what}）`, async ({
		page,
	}) => {
		await page.addInitScript(() => localStorage.setItem("oryn.debug", "1"));
		const [first] = await open(page, scene);
		const a =
			scene === "many"
				? first
				: ((await page
						.locator("[data-done-row]")
						.filter({ hasText: "三条偶发失败" })
						.getAttribute("data-done-row")) ?? "");
		await toggle(page, a).click();
		const reply = page.locator("[data-done-reply] .md");
		await expect(reply).toBeVisible();
		const resend = (on: boolean) =>
			page.evaluate((on) => {
				const { threadResults } = (
					globalThis as unknown as {
						__orynMock: {
							threadResults: { withdraw(): void; release(): void };
						};
					}
				).__orynMock;
				if (on) threadResults.withdraw();
				else threadResults.release();
			}, on);
		const look = () =>
			page
				.locator("[data-done-row]")
				.evaluateAll((els) =>
					els.map(
						(e) =>
							`${Math.round(e.getBoundingClientRect().top)} ${e.textContent}`,
					),
				);
		// 这个场景里别的行还在等结论，先让它们到齐
		await resend(false);
		await page.waitForTimeout(1800);
		const before = await look();
		await resend(true);
		// 一秒后合并着重取
		for (let i = 0; i < 8; i++) {
			await page.waitForTimeout(250);
			expect(await look()).toEqual(before);
		}
		await resend(false);
		for (let i = 0; i < 8; i++) {
			await page.waitForTimeout(250);
			expect(await look()).toEqual(before);
		}
		await expect(reply).toBeVisible();
	});

test.describe("长按一条", () => {
	const sheet = (page: Page) => page.locator(".float-sheet");
	const item = (page: Page, name: string) =>
		sheet(page).getByRole("button", { name, exact: true });
	const line = (page: Page, id: string) =>
		page.locator(`[data-done-row="${id}"]`);
	const count = async (page: Page) =>
		Number(
			await page
				.locator("[data-inbox-filter=ready]")
				.textContent()
				.then((s) => s?.replace(/\D/g, "")),
		);

	async function hold(page: Page, id: string) {
		const r = await line(page, id).locator("[data-inbox-row]").boundingBox();
		if (!r) throw new Error("没有位置");
		const at = { x: r.x + 120, y: r.y + 14 };
		const cdp = await page.context().newCDPSession(page);
		await cdp.send("Input.dispatchTouchEvent", {
			type: "touchStart",
			touchPoints: [at],
		});
		await sheet(page).waitFor();
		await cdp.send("Input.dispatchTouchEvent", {
			type: "touchEnd",
			touchPoints: [],
		});
		await cdp.detach();
		await page.waitForTimeout(350);
	}

	const close = async (page: Page) => {
		await page.keyboard.press("Escape");
		await expect(sheet(page)).toHaveCount(0);
	};

	/** 第二块里：写完整的第一件和缩成一行的第一件 */
	async function start(page: Page) {
		await open(page);
		const group = page.locator("[data-done-group]").nth(1);
		await group.evaluate((el) => el.scrollIntoView());
		await page.waitForTimeout(100);
		const id = async (sel: string) =>
			(await group.locator(sel).first().getAttribute("data-done-row")) ?? "";
		return {
			full: await id("[data-done-row]:not([data-brief])"),
			brief: await id("[data-done-row][data-brief]"),
		};
	}

	test.beforeEach(({ isMobile }) => {
		test.skip(!isMobile, "电脑上是右键菜单");
	});

	for (const kind of ["full", "brief", "opened"] as const)
		for (const act of ["标为已读", "归档"])
			test(`${{ full: "三行的", brief: "一行的", opened: "点开着的" }[kind]}：面板出来时列表不动，点「${act}」收走这一条`, async ({
				page,
			}) => {
				const ids = await start(page);
				const id = kind === "brief" ? ids.brief : ids.full;
				if (kind === "opened") {
					await toggle(page, id).click();
					await expect(page.locator("[data-done-reply] .md")).toBeVisible();
				}
				const n = await count(page);
				const places = () =>
					page
						.locator("[data-done-row]")
						.evaluateAll((els) =>
							els.map((e) => Math.round(e.getBoundingClientRect().top)),
						);
				const before = await places();
				await hold(page, id);
				expect(await places()).toEqual(before);
				if (kind !== "opened") await watch(page);
				// 关掉再开一次：焦点还给顶上的筛选时，列表也不回顶
				await close(page);
				expect(await places()).toEqual(before);
				await hold(page, id);
				await item(page, act).click();
				await expect(line(page, id)).toHaveCount(0);
				await expect.poll(() => count(page)).toBe(n - 1);
				await expect(sheet(page)).toHaveCount(0);
				await page.waitForTimeout(300);
				if (kind !== "opened")
					expect(await pushedDown(page)).toBeLessThanOrEqual(1);
			});

	test("留在原处的：又开始跑、在等回答时面板和底下都不给「归档」，在别处看过的照旧给", async ({
		page,
	}) => {
		await page.addInitScript(() => localStorage.setItem("oryn.debug", "1"));
		const { full: id } = await start(page);
		await toggle(page, id).click();
		await expect(page.locator("[data-done-seen]")).toBeVisible();
		for (const [change, why, given] of [
			[{ state: "working" }, "又开始跑了", 0],
			[{ state: "awaiting_input" }, "在等你回答", 0],
			[{ state: "idle", unread: false }, "已标为看过", 1],
		] as const) {
			await page.evaluate(
				([id, change]) => {
					const { __orynMock: m } = globalThis as unknown as {
						__orynMock: {
							threads: Map<string, object>;
							broadcast(m: object): void;
							rev: number;
						};
					};
					const t = { ...m.threads.get(id), ...change };
					m.threads.set(id, t);
					m.broadcast({
						type: "index.patch",
						rev: ++m.rev,
						upsert: [t],
						remove: [],
					});
				},
				[id, change] as const,
			);
			await expect(line(page, id).getByText(why)).toBeVisible();
			await expect(
				line(page, id).getByRole("button", { name: "归档", exact: true }),
			).toHaveCount(given);
			await hold(page, id);
			await expect(item(page, "归档")).toHaveCount(given);
			await close(page);
		}
	});
});
