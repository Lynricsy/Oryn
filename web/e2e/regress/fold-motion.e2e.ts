/**
 * 工具卡与思考的开合，逐帧量：点的那一行在屏幕上不动，下面的只朝一个方向走，任何一帧都不压住上面的行。
 * 只比点之前和停稳之后看不出来：收起时整张卡往上跳、盖住上一行，都发生在中间那几帧。
 */
import { expect, type Page, test } from "@playwright/test";

const WORK = "T-0193a1b2-0000-7000-8000-00000000a001";
const HEADS = ".tv-head, .group\\/think";

interface Shot {
	title: string;
	/** 点的那一行离开原处最远多少 */
	moved: number;
	/** 后面那一行往反方向退了多少 */
	back: number;
	/** 后面那一行压进点的这一行多少 */
	squeeze: number;
}

/** 浏览器里用的量法：每帧排版完、绘制前记一次位置 */
async function installProbe(page: Page) {
	await page.evaluate((HEADS) => {
		const list = document.querySelector<HTMLElement>(
			"[data-testid=transcript]",
		);
		if (!list) throw new Error("没有转录");
		const wait = (ms: number) => new Promise((done) => setTimeout(done, ms));
		const record = async (
			read: () => number[],
			ms: number,
			act?: () => void,
		) => {
			const frames: number[][] = [];
			const box = document.createElement("i");
			box.style.cssText =
				"position:fixed;left:0;top:0;width:1px;height:1px;pointer-events:none";
			document.body.append(box);
			const ro = new ResizeObserver(() => frames.push(read()));
			ro.observe(box);
			let on = true;
			let n = 0;
			const loop = () => {
				if (!on) return;
				box.style.width = `${1 + (++n % 2)}px`;
				requestAnimationFrame(loop);
			};
			requestAnimationFrame(loop);
			// 慢机器上几百毫秒也画不出几帧：按录到的帧数等，不只看时间
			const until = async (count: number) => {
				while (frames.length < count) await wait(20);
			};
			await wait(60);
			await until(1);
			frames.splice(0, frames.length - 1);
			act?.();
			await wait(ms);
			await until(6);
			on = false;
			ro.disconnect();
			box.remove();
			return frames;
		};
		const heads = () =>
			[...list.querySelectorAll<HTMLElement>(HEADS)].filter(
				(el) => el.offsetHeight > 0,
			);
		/** 这一行之后、屏幕上挨着它的那块 */
		const after = (el: HTMLElement): Element | null => {
			for (let at: HTMLElement | null = el; at && at !== list; ) {
				const card: HTMLElement = at;
				for (
					let next = card.nextElementSibling;
					next;
					next = next.nextElementSibling
				)
					if (
						next.getBoundingClientRect().height > 1 &&
						!next.matches(".tv-body") &&
						!(at === el)
					)
						return next;
				at = card.parentElement;
			}
			return null;
		};
		const wheel = (dy: number) => {
			list.dispatchEvent(
				new WheelEvent("wheel", { deltaY: dy, bubbles: true }),
			);
			list.scrollTop += dy;
		};
		const place = async (el: HTMLElement, at: number | "end") => {
			for (let i = 0; i < 6; i++) {
				if (at === "end") wheel(list.scrollHeight);
				else wheel(el.getBoundingClientRect().top - at);
				await wait(60);
				await new Promise(requestAnimationFrame);
			}
			await wait(250);
			const top = el.getBoundingClientRect().top;
			return top > 50 && top < innerHeight - 200;
		};
		const toggle = async (el: HTMLElement): Promise<Shot> => {
			const next = after(el);
			const frames = await record(
				() => [
					el.getBoundingClientRect().top,
					next?.getBoundingClientRect().top ?? 0,
				],
				450,
				() => el.click(),
			);
			const y = frames.map((f) => f[0] as number);
			const n = frames.map((f) => f[1] as number);
			const way = Math.sign((n.at(-1) as number) - (n[0] as number));
			const round = (v: number) => Math.round(v * 10) / 10;
			return {
				title: (el.textContent ?? "").slice(0, 20),
				moved: round(Math.max(...y.map((v) => Math.abs(v - (y[0] as number))))),
				back: round(
					Math.max(
						0,
						...n.slice(1).map((v, i) => -way * (v - (n[i] as number))),
					),
				),
				squeeze: next
					? round(
							Math.max(
								0,
								...y.map((v, i) => v + el.offsetHeight - (n[i] as number)),
							),
						)
					: 0,
			};
		};
		Object.assign(window, {
			fold: { list, wait, record, heads, place, toggle },
		});
	}, HEADS);
}

interface Probe {
	list: HTMLElement;
	wait(ms: number): Promise<void>;
	record(
		read: () => number[],
		ms: number,
		act?: () => void,
	): Promise<number[][]>;
	heads(): HTMLElement[];
	place(el: HTMLElement, at: number | "end"): Promise<boolean>;
	toggle(el: HTMLElement): Promise<Shot>;
}
declare global {
	interface Window {
		fold: Probe;
	}
}

const bad = (shots: Shot[]) =>
	shots.filter((s) => s.moved > 1 || s.back > 1 || s.squeeze > 1);

const transcript = (page: Page) => page.getByTestId("transcript");
const say = async (page: Page, text: string) => {
	await page.getByRole("textbox").first().fill(text);
	await page.getByRole("button", { name: "发送" }).first().click();
};
const ended = (page: Page) =>
	expect(transcript(page)).toContainText("补了测试断言，检查通过", {
		timeout: 40_000,
	});

/** 跑一轮五步的工具，停下来，再把过程点开 */
async function steps(page: Page) {
	await say(page, "长回合");
	await ended(page);
	await expect(transcript(page).locator(HEADS)).toHaveCount(0);
	await transcript(page)
		.locator("[data-fold-key] button[aria-expanded=false]")
		.last()
		.click();
	await expect(transcript(page).locator(".tv-head")).toHaveCount(5);
	await installProbe(page);
}

test.beforeEach(async ({ page }) => {
	await page.goto(`/t/${WORK}`);
	await expect(transcript(page).locator("[data-index]").first()).toBeAttached();
});

for (const [name, at] of [
	["中段", 300],
	["贴着底", "end"],
] as const)
	for (const [what, kind] of [
		["工具卡", ".tv-head"],
		["思考", ".group\\/think"],
	] as const)
		test(`${name}点开、收起${what}：点的那一行不动，下面的不回头`, async ({
			page,
		}) => {
			await steps(page);
			const shots = await page.evaluate(
				async ([at, kind]) => {
					const { heads, place, toggle } = window.fold;
					const out: Shot[] = [];
					for (let i = 0; i < heads().length; i++) {
						const el = heads()[i] as HTMLElement;
						if (!el.matches(kind)) continue;
						if (!(await place(el, at))) continue;
						out.push(await toggle(el));
						if (!(await place(el, at))) continue;
						out.push(await toggle(el));
					}
					return out;
				},
				[at, kind] as const,
			);
			// 贴着底时只有落在屏幕里的那几张能量，至少各开合一次
			expect(shots.length).toBeGreaterThanOrEqual(2);
			expect(bad(shots)).toEqual([]);
		});

test("紧挨着的几张连着收：最上面那张不动，后面的只往上补", async ({ page }) => {
	await steps(page);
	const got = await page.evaluate(async () => {
		const { heads, place, record, wait } = window.fold;
		const four = heads().slice(0, 4);
		for (const el of four) {
			el.click();
			await wait(350);
		}
		await place(four[0] as HTMLElement, 200);
		const frames = await record(
			() => four.map((el) => el.getBoundingClientRect().top),
			1000,
			() => {
				four.forEach((el, i) => {
					setTimeout(() => el.click(), i * 90);
				});
			},
		);
		const tall = four.map((el) => el.offsetHeight);
		let down = 0;
		let squeeze = 0;
		for (const [n, f] of frames.entries())
			f.forEach((y, i) => {
				const before = frames[n - 1]?.[i] ?? y;
				down = Math.max(down, y - before);
				if (i > 0)
					squeeze = Math.max(
						squeeze,
						(f[i - 1] as number) + (tall[i - 1] as number) - y,
					);
			});
		const top = frames.map((f) => f[0] as number);
		return {
			moved: Math.max(...top) - Math.min(...top),
			down,
			squeeze,
			open: four.filter((el) => el.getAttribute("aria-expanded") === "true")
				.length,
		};
	});
	expect(got.open).toBe(0);
	expect(got.moved).toBeLessThanOrEqual(1);
	expect(got.down).toBeLessThanOrEqual(1);
	expect(got.squeeze).toBeLessThanOrEqual(1);
});

test("收到一半又点开：从当前的样子接着走，点的那一行不动", async ({ page }) => {
	await steps(page);
	const got = await page.evaluate(async () => {
		const { heads, place, record, wait } = window.fold;
		const el = heads().findLast((x) => x.matches(".tv-head")) as HTMLElement;
		el.click();
		await wait(400);
		await place(el, "end");
		const body = () => el.parentElement?.getBoundingClientRect().height ?? 0;
		const full = body();
		const frames = await record(
			() => [el.getBoundingClientRect().top],
			800,
			() => {
				el.click();
				setTimeout(() => el.click(), 90);
			},
		);
		const y = frames.map((f) => f[0] as number);
		return { moved: Math.max(...y) - Math.min(...y), left: full - body() };
	});
	expect(got.moved).toBeLessThanOrEqual(1);
	expect(Math.abs(got.left)).toBeLessThanOrEqual(1);
});

test("停下以后底下撤走一行：答复不动，接着往外写时照样贴着底", async ({
	page,
	isMobile,
}) => {
	test.skip(!isMobile, "电脑上状态行和常用语同一行高，输入坞不变");
	await say(page, "长回合");
	// 写着草稿时常用语不出来，状态行一撤输入坞就矮一行
	await page.getByRole("textbox").first().fill("写到一半的下一句");
	await ended(page);
	await expect(page.locator("[data-status-line]")).toBeVisible();
	await installProbe(page);
	const frames = await page.evaluate(() => {
		const answer = document.querySelector<HTMLElement>(
			"[data-testid=latest-copy]",
		);
		if (!answer) throw new Error("没有答复");
		return window.fold.record(
			() => [
				answer.getBoundingClientRect().top,
				document.querySelector("[data-status-line]") ? 1 : 0,
			],
			6000,
		);
	});
	// 停下那一刻的折叠与贴底先走完
	const calm = frames.slice(Math.floor(frames.length / 4));
	expect(calm[0]?.[1]).toBe(1);
	expect(calm.at(-1)?.[1]).toBe(0);
	const y = calm.map((f) => f[0] as number);
	expect(Math.max(...y) - Math.min(...y)).toBeLessThanOrEqual(1);

	await say(page, "长回合");
	await ended(page);
	await expect
		.poll(() =>
			transcript(page).evaluate((el) =>
				Math.abs(el.scrollHeight - el.scrollTop - el.clientHeight),
			),
		)
		.toBeLessThanOrEqual(1);
});

test("跑着时点开一段：后面的思考自己收起、再来几屏，点开的不被推走", async ({
	page,
}) => {
	await say(page, "长回合 18 步");
	const line = transcript(page).locator(
		"[data-fold-key][aria-expanded=false].group\\/seg, [data-fold-key] .group\\/seg[aria-expanded=false]",
	);
	await expect(line.last()).toBeVisible({ timeout: 20_000 });
	await installProbe(page);
	const got = await page.evaluate(async () => {
		const { list, record } = window.fold;
		const el = [
			...list.querySelectorAll<HTMLElement>(
				".group\\/seg[aria-expanded=false]",
			),
		].at(-1) as HTMLElement;
		const from = list.scrollHeight;
		const frames = await record(
			() => [el.getBoundingClientRect().top],
			12_000,
			() => el.click(),
		);
		const y = frames.map((f) => f[0] as number);
		return {
			rest: from - list.clientHeight - list.scrollTop,
			moved: Math.max(...y.map((v) => Math.abs(v - (y[0] as number)))),
			screens: (list.scrollHeight - from) / list.clientHeight,
		};
	});
	// 点的时候贴底滑行可能还差最后几像素
	expect(got.moved).toBeLessThanOrEqual(6);
	expect(got.screens).toBeGreaterThan(1);
});

test("收起要留白的监听只挂一份", async ({ page }) => {
	await page.addInitScript(() => {
		const counts = new Map<EventTarget, number>();
		const bump = (at: EventTarget, by: number) =>
			counts.set(at, (counts.get(at) ?? 0) + by);
		const add = EventTarget.prototype.addEventListener;
		EventTarget.prototype.addEventListener = function (type, fn, options) {
			if (type === "oryn:fold-room") {
				bump(this, 1);
				if (typeof options === "object")
					options?.signal?.addEventListener("abort", () => bump(this, -1));
			}
			add.call(this, type, fn, options);
		};
		Object.assign(window, {
			roomListeners: () => [...counts].map(([, n]) => n),
		});
	});
	await page.reload();
	await steps(page);
	expect(
		await page.evaluate(() =>
			(window as unknown as { roomListeners(): number[] }).roomListeners(),
		),
	).toEqual([1]);
});

test("手机上一行行删草稿：对话照常贴着输入框，不一行行留白", async ({
	page,
	isMobile,
}) => {
	test.skip(!isMobile, "电脑上输入框的高度另算");
	const lines = ["一", "二", "三", "四", "五", "六"];
	const box = page.getByRole("textbox").first();
	await box.click();
	/** 最后一条底下到输入框托盘顶边还空多少 */
	const gap = async () => {
		await page.waitForTimeout(500);
		return page.evaluate(() => {
			const row = [
				...document.querySelectorAll("[data-testid=transcript] [data-index]"),
			].at(-1);
			const dock = document.querySelector("[data-composer]");
			if (!row || !dock) throw new Error("页面不全");
			return Math.round(
				dock.getBoundingClientRect().top - row.getBoundingClientRect().bottom,
			);
		});
	};
	await box.fill(lines.join("\n"));
	const full = await gap();
	const left: number[] = [];
	for (let n = lines.length - 1; n > 0; n--) {
		await box.fill(lines.slice(0, n).join("\n"));
		left.push((await gap()) - full);
	}
	expect(left).toEqual([0, 0, 0, 0, 0]);
});

test("减少动态效果时直接切换，贴着底的每一行（含思考）都不动", async ({
	page,
}) => {
	await page.emulateMedia({ reducedMotion: "reduce" });
	await steps(page);
	const shots = await page.evaluate(async () => {
		const { heads, place, toggle } = window.fold;
		const out: Shot[] = [];
		for (const el of heads())
			for (let i = 0; i < 2; i++)
				if (await place(el, "end")) out.push(await toggle(el));
		return out;
	});
	expect(shots.some((s) => s.title.startsWith("思考"))).toBe(true);
	expect(shots.length).toBeGreaterThanOrEqual(6);
	expect(shots.filter((s) => s.moved > 1)).toEqual([]);
});

test("右栏收着时，里面开着的那一层不会自己露出来", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "只看样式，量一次就够");
	const seen = await page.evaluate(async () => {
		const host = document.createElement("div");
		host.innerHTML =
			'<section class="rail"><div class="invisible" id="plain"></div></section><section class="rail"><div class="rail-under"><div data-rail-cover><p></p><div class="rail-layer" id="inner"></div></div></div><div class="rail-layer" id="outer"></div></section>';
		document.body.append(host);
		const at = (id: string) =>
			getComputedStyle(document.getElementById(id) as HTMLElement);
		for (let i = 0; at("outer").position !== "absolute"; i++) {
			if (i > 100) throw new Error("右栏的样式没加载");
			await new Promise((done) => setTimeout(done, 100));
		}
		const read = () =>
			["outer", "inner", "plain"].map((id) => at(id).visibility);
		const open = read();
		host.style.visibility = "hidden";
		const shut = read();
		host.remove();
		return { open, shut };
	});
	expect(seen).toEqual({
		open: ["visible", "hidden", "hidden"],
		shut: ["hidden", "hidden", "hidden"],
	});
});
