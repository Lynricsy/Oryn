/**
 * 工具卡与思考的开合，逐帧量：点的那一行在屏幕上不动，下面的只朝一个方向走，任何一帧都不压住上面的行。
 * 只比点之前和停稳之后看不出来：收起时整张卡往上跳、盖住上一行，都发生在中间那几帧。
 */
import { expect, type Page, test } from "@playwright/test";

const WORK = "T-0193a1b2-0000-7000-8000-00000000a001";
const HEADS = ".sp-head";
const TOOL = ".sp-head:not([data-kind=think])";
const THINK = ".sp-head[data-kind=think]";

// WebKit 在 CI 上全靠软件绘制，2 倍屏一帧要两三百毫秒，开合途中只量得到一两帧
test.use({ deviceScaleFactor: 1 });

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
		const frame = () => new Promise(requestAnimationFrame);
		const record = async (
			read: () => number[],
			ms: number,
			act?: () => void,
			/** 给了就等到它成立，最多等 `ms` */
			enough?: () => boolean,
		) => {
			// 要量的东西不在时当场报错：在下面的回调里报，只会一帧都记不下来，一直等
			read();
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
			if (enough) {
				const end = performance.now() + ms;
				while (!enough() && performance.now() < end) await wait(50);
			} else await wait(ms);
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
			// 上一次开合还在动就先等它走完
			while (
				list
					.getAnimations({ subtree: true })
					.some(
						(a) =>
							a.playState === "running" &&
							Number.isFinite(a.effect?.getComputedTiming().endTime),
					)
			)
				await frame();
			// 摆到位、连着几帧不动就够了
			let was = Number.NaN;
			for (let i = 0, still = 0; i < 20 && still < 3; i++) {
				if (at === "end") wheel(list.scrollHeight);
				else wheel(el.getBoundingClientRect().top - at);
				await frame();
				const now = el.getBoundingClientRect().top;
				still = Math.abs(now - was) < 0.5 ? still + 1 : 0;
				was = now;
			}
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

interface Mock {
	threads: Map<string, Record<string, unknown>>;
	upsertThread(thread: Record<string, unknown>): void;
	appendEntry(id: string, message: unknown): string;
	frame(id: string, event: unknown): void;
}

interface Probe {
	list: HTMLElement;
	wait(ms: number): Promise<void>;
	record(
		read: () => number[],
		ms: number,
		act?: () => void,
		enough?: () => boolean,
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
/** 模拟回合默认按真人看得清的节奏走，这里只要它的结果 */
const say = async (page: Page, text: string, delay = 1) => {
	await page.waitForFunction(() => "__orynMock" in globalThis);
	await page.evaluate((ms) => {
		(
			globalThis as unknown as { __orynMock: { delay: number } }
		).__orynMock.delay = ms;
	}, delay);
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
	await expect(transcript(page).locator(TOOL)).toHaveCount(5);
	await installProbe(page);
}

test.beforeEach(async ({ page }) => {
	await page.addInitScript(() => localStorage.setItem("oryn.debug", "1"));
	await page.goto(`/t/${WORK}`);
	await expect(transcript(page).locator("[data-index]").first()).toBeAttached();
});

for (const [name, at, from, to] of [
	["中段", 300, 0, 3],
	["中段（第四张起）", 300, 3, 99],
	["贴着底", "end", 0, 99],
] as const)
	for (const [what, kind] of [
		["工具卡", TOOL],
		["思考", THINK],
	] as const)
		test(`${name}点开、收起${what}：点的那一行不动，下面的不回头`, async ({
			page,
		}) => {
			await steps(page);
			const shots = await page.evaluate(
				async ([at, kind, from, to]) => {
					const { heads, place, toggle } = window.fold;
					const out: Shot[] = [];
					for (let i = from; i < to; i++) {
						const el = heads().filter((x) => x.matches(kind))[i];
						if (!el) break;
						for (let twice = 0; twice < 2; twice++)
							if (await place(el, at)) out.push(await toggle(el));
							else break;
					}
					return out;
				},
				[at, kind, from, to] as const,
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
			// 改文件的默认就开着
			if (el.getAttribute("aria-expanded") === "true") continue;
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
		const el = heads().findLast((x) => x.matches(".sp-head")) as HTMLElement;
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
		// 撤走以后再看一会儿
		let gone = 0;
		return window.fold.record(
			() => [
				answer.getBoundingClientRect().top,
				document.querySelector("[data-status-line]") ? 1 : 0,
			],
			20_000,
			undefined,
			() => {
				gone ||= document.querySelector("[data-status-line]")
					? 0
					: performance.now();
				return gone > 0 && performance.now() - gone > 600;
			},
		);
	});
	// 停下那一刻的折叠与贴底先走完
	const calm = frames.slice(Math.floor(frames.length / 4));
	expect(calm[0]?.[1]).toBe(1);
	expect(calm.at(-1)?.[1]).toBe(0);
	const y = calm.map((f) => f[0] as number);
	expect(Math.max(...y) - Math.min(...y)).toBeLessThanOrEqual(1);

	// 两轮的答复一字不差，等文字会认成上一轮的：给上一轮末尾的「复制」做个记号，等这一轮自己的出来
	const copy = page.getByTestId("latest-copy");
	await copy.evaluate((el) => el.setAttribute("data-last-turn", ""));
	await say(page, "长回合");
	await expect(copy.and(page.locator(":not([data-last-turn])"))).toBeVisible({
		timeout: 40_000,
	});
	await expect
		.poll(() =>
			transcript(page).evaluate((el) =>
				Math.abs(el.scrollHeight - el.scrollTop - el.clientHeight),
			),
		)
		.toBeLessThanOrEqual(1);
});

/** 状态行停几秒才撤：截住它的计时，用例说撤（`dropStatus`）才撤 */
const holdStatus = (page: Page) =>
	page.addInitScript(() => {
		const later: (() => void)[] = [];
		const real = window.setTimeout.bind(window);
		Object.assign(window, {
			setTimeout: (fn: () => void, ms?: number, ...rest: unknown[]) => {
				if (ms !== undefined && ms >= 3000 && ms < 8000) {
					later.push(fn);
					return 0;
				}
				return real(fn, ms, ...rest);
			},
			dropStatus: () => {
				for (const fn of later.splice(0)) fn();
			},
		});
	});

test("收起途中状态行正好撤走：点的那一行也不动", async ({ page, isMobile }) => {
	test.skip(!isMobile, "电脑上状态行和常用语同一行高，输入坞不变");
	await holdStatus(page);
	await page.reload();
	await steps(page);
	// 写着草稿时常用语不出来，状态行一撤输入坞就矮一行
	await page.getByRole("textbox").first().fill("写到一半的下一句");
	const got = await page.evaluate(async () => {
		const { heads, place, record } = window.fold;
		const el = heads().findLast((x) =>
			x.matches(".sp-head[data-kind=think]"),
		) as HTMLElement;
		const line = () => document.querySelector("[data-status-line]");
		el.click();
		await place(el, "end");
		const before = line() !== null;
		const frames = await record(
			() => [el.getBoundingClientRect().top],
			900,
			() => {
				el.click();
				requestAnimationFrame(() =>
					(window as unknown as { dropStatus(): void }).dropStatus(),
				);
			},
		);
		const y = frames.map((f) => f[0] as number);
		return {
			before,
			after: line() !== null,
			moved: Math.max(...y) - Math.min(...y),
		};
	});
	expect(got.before).toBe(true);
	expect(got.after).toBe(false);
	expect(got.moved).toBeLessThanOrEqual(1);
});

test("自己点着收起思考，收完以后状态行才撤走：底下还有没看到的，点的那一行也不动", async ({
	page,
}) => {
	await holdStatus(page);
	await page.reload();
	await page.waitForFunction(() => "__orynMock" in globalThis);
	await expect(transcript(page).locator("[data-index]").first()).toBeAttached();
	await installProbe(page);
	await page.getByRole("textbox").first().fill("写到一半的下一句");
	// 一轮只有思考和答复：没有工具调用，停下后思考那一行还在
	const answer = (text: string) => ({
		role: "assistant",
		content: [
			{ type: "thinking", thinking: "先看退避，再看补拉。".repeat(12) },
			{ type: "text", text },
		],
		stopReason: "stop",
		api: "anthropic-messages",
		provider: "anthropic",
		model: "claude-sonnet-5",
	});
	const turn = (state: "working" | "idle", message: object) =>
		page.evaluate(
			({ id, state, message }) => {
				const mock = (globalThis as unknown as { __orynMock: Mock }).__orynMock;
				if (state === "working") mock.frame(id, { type: "agent_start" });
				mock.appendEntry(id, { ...message, timestamp: Date.now() });
				if (state === "idle") mock.frame(id, { type: "agent_end" });
				mock.upsertThread({
					...mock.threads.get(id),
					state,
					lastMessageAt: Date.now(),
				});
			},
			{ id: WORK, state, message },
		);
	await turn("working", {
		role: "user",
		content: [{ type: "text", text: "看看" }],
	});
	// 推送按下一帧合批：帧来得晚时，开始和结束会落进同一批，页面就没有过「工作中」，也就没有「已完成」
	await expect(page.locator('[data-status="working"]')).toBeVisible();
	await turn("idle", answer("两处都已调整。"));
	await expect(page.locator('[data-status="done"]')).toBeVisible();
	const head = transcript(page).locator(THINK).last();
	await expect(head).toHaveAttribute("aria-expanded", "false");
	await page.waitForTimeout(600);
	await head.click();
	await expect(head).toHaveAttribute("aria-expanded", "true");
	// 点开着的时候又来了一段
	await page.evaluate(
		({ id, message }) =>
			(globalThis as unknown as { __orynMock: Mock }).__orynMock.appendEntry(
				id,
				{ ...message, timestamp: Date.now() },
			),
		{
			id: WORK,
			message: {
				...answer(""),
				content: [
					{
						type: "text",
						text: [1, 2, 3, 4, 5, 6, 7, 8]
							.map((n) => `补充第 ${n} 段。`)
							.join("\n\n"),
					},
				],
			},
		},
	);
	await expect(transcript(page)).toContainText("补充第 8 段");
	const got = await page.evaluate(async () => {
		const { heads, list, record, wait } = window.fold;
		const el = heads().findLast((x) =>
			x.matches(".sp-head[data-kind=think]"),
		) as HTMLElement;
		const top = () => [el.getBoundingClientRect().top];
		const line = () => document.querySelector("[data-status-line]") !== null;
		const shut = await record(top, 700, () => el.click());
		await wait(300);
		const below = list.scrollHeight - list.scrollTop - list.clientHeight;
		const before = line();
		const gone = await record(top, 900, () =>
			(window as unknown as { dropStatus(): void }).dropStatus(),
		);
		const y = [...shut, ...gone].map((f) => f[0] as number);
		return {
			open: el.getAttribute("aria-expanded"),
			below,
			line: [before, line()],
			moved: Math.max(...y) - Math.min(...y),
		};
	});
	expect(got.open).toBe("false");
	expect(got.below).toBeGreaterThan(48);
	expect(got.line).toEqual([true, false]);
	expect(got.moved).toBeLessThanOrEqual(1);
});

test("思考还没收完，这一轮就停下了：答复照样贴着底，「已完成」按时撤走", async ({
	page,
}) => {
	// 慢的机器上收起要走好几秒：回合停下、过程收成一行时，前面的思考还在收
	await page.evaluate(() => {
		const animate = Element.prototype.animate;
		Element.prototype.animate = function (...args) {
			const run = animate.apply(this, args);
			run.playbackRate = 0.03;
			return run;
		};
	});
	await page.waitForFunction(() => "__orynMock" in globalThis);
	await page.evaluate(() => {
		interface Mock {
			runLongTurn(id: string): Promise<void>;
			runToolSteps(id: string, steps: unknown[], ask: boolean): Promise<void>;
			runTextReply(id: string, text: string): Promise<void>;
		}
		const mock = (globalThis as unknown as { __orynMock: Mock }).__orynMock;
		const step = (thinking: string, lines: number) => ({
			thinking,
			name: "bash",
			args: {
				command: Array.from({ length: lines }, (_, i) => `echo ${i}`).join(
					"\n",
				),
				i: "跑检查",
			},
			result: {
				content: [{ type: "text", text: "ok" }],
				details: { exitCode: 0 },
			},
		});
		mock.runLongTurn = async (id) => {
			await mock.runToolSteps(
				id,
				[step("先看退避。", 4), step("再看补拉。", 1), step("最后看测试。", 1)],
				false,
			);
			await mock.runTextReply(
				id,
				[1, 2, 3, 4].map((n) => `答复第 ${n} 段：两处都已调整。`).join("\n\n"),
			);
		};
	});
	await say(page, "长回合", 10);
	await expect(transcript(page)).toContainText("答复第 4 段", {
		timeout: 20_000,
	});
	await expect
		.poll(
			() =>
				transcript(page).evaluate((el) =>
					Math.abs(el.scrollHeight - el.scrollTop - el.clientHeight),
				),
			{ timeout: 15_000 },
		)
		.toBeLessThanOrEqual(1);
	await expect(page.locator('[data-status="done"]')).toHaveCount(0, {
		timeout: 10_000,
	});
});

/** 每一帧记：离底多远、滚到哪、有没有「回到底部」，加上 `watch` 那一行在屏幕上的位置。记到 `text` 出现或满 `ms` */
const follow = (page: Page, ms: number, text: string, watch?: string) =>
	page.evaluate(
		async ({ ms, text, watch }) => {
			const list = document.querySelector<HTMLElement>(
				"[data-testid=transcript]",
			);
			if (!list) throw new Error("没有转录");
			const at = watch
				? list.querySelector(`[data-fold-key="${watch}"]`)
				: undefined;
			const frames: { left: number; top: number; jump: boolean; y: number }[] =
				[];
			const end = performance.now() + ms;
			while (performance.now() < end) {
				await new Promise(requestAnimationFrame);
				// 说完、过程收成一行以后不在这里量
				if (list.textContent?.includes(text) || !list.querySelector(".sp-head"))
					break;
				frames.push({
					left: list.scrollHeight - list.scrollTop - list.clientHeight,
					top: list.scrollTop,
					jump: !!document.querySelector('[aria-label="回到底部"]'),
					y: at?.getBoundingClientRect().top ?? 0,
				});
			}
			return frames;
		},
		{ ms, text, watch },
	);

test("跟着底时思考、命令自己收起：一路跟着，不停住、不往回退、不闪「回到底部」", async ({
	page,
}) => {
	await say(page, "长回合 18 步", 45);
	await expect(transcript(page).locator(HEADS).first()).toBeVisible();
	const frames = await follow(page, 40_000, "补了测试断言，检查通过");
	expect(frames.length).toBeGreaterThan(20);
	expect(frames.filter((f) => f.jump)).toHaveLength(0);
	let back = 0;
	let still = 0;
	let longest = 0;
	for (const [i, f] of frames.entries()) {
		const was = frames[i - 1];
		if (!was) continue;
		back = Math.max(back, was.top - f.top);
		// 正在收的那截（思考两行、命令三行）还占着排版，离底不到这么多不算落下
		still = f.left > 90 && f.top === was.top ? still + 1 : 0;
		longest = Math.max(longest, still);
	}
	expect(back).toBeLessThanOrEqual(1);
	expect(longest).toBeLessThan(4);
});

test("往上翻着看时，底下的思考、命令自己收起：正在看的那一行不动", async ({
	page,
}) => {
	await say(page, "长回合 18 步", 45);
	await expect(transcript(page).locator(TOOL).nth(3)).toBeVisible();
	// 翻离底部，停住不跟了再挑一行看着
	await expect(async () => {
		await transcript(page).evaluate((el) => {
			el.dispatchEvent(
				new WheelEvent("wheel", { deltaY: -200, bubbles: true }),
			);
			el.scrollTop -= 200;
		});
		await expect(page.getByLabel("回到底部")).toBeVisible({ timeout: 300 });
	}).toPass();
	const key = await transcript(page).evaluate((el) => {
		const mid = el.getBoundingClientRect().top + el.clientHeight / 3;
		const far = (x: Element) => Math.abs(x.getBoundingClientRect().top - mid);
		return [
			...el.querySelectorAll<HTMLElement>(".sp-head:not([data-kind=think])"),
		].sort((a, b) => far(a) - far(b))[0]?.dataset.foldKey;
	});
	const height = () => transcript(page).evaluate((el) => el.scrollHeight);
	const before = await height();
	const frames = await follow(page, 9000, "补了测试断言，检查通过", key ?? "");
	// 底下确实又来了几步
	expect((await height()) - before).toBeGreaterThan(200);
	const y = frames.map((f) => f.y);
	expect(Math.max(...y) - Math.min(...y)).toBeLessThanOrEqual(1);
});

test("跑着时点开一步：后面的思考自己收起、再来几屏，点开的不被推走", async ({
	page,
}) => {
	await installProbe(page);
	await say(page, "长回合 18 步", 45);
	const got = await page.evaluate(async () => {
		const { list, record } = window.fold;
		const line = () =>
			[
				...list.querySelectorAll<HTMLElement>(
					".sp-head:not([data-kind=think])[aria-expanded=false]",
				),
			].at(-1);
		// 正跟着底、有一段思考开着时点：它随后自己收起，跟随就在那时错误地接上。
		// 慢机器上一直在往底下滑、难得正好到底，滑到半路点也一样不该动。
		// 在页面里等、等到就点：隔一趟再来取，这一行可能已经换掉了
		const ready = () =>
			list.scrollHeight - list.scrollTop - list.clientHeight <
				list.clientHeight / 2 &&
			list.querySelector(".sp-head[data-kind=think][data-state=run]");
		const end = performance.now() + 20_000;
		while (!(line() && ready()) && performance.now() < end)
			await new Promise(requestAnimationFrame);
		const at = line();
		if (!at || !ready()) throw new Error("没等到跟着底、思考开着");
		const from = list.scrollHeight;
		const frames = await record(
			() => [at.getBoundingClientRect().top],
			12_000,
			() => at.click(),
			() => list.scrollHeight - from > list.clientHeight * 1.05,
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
	const gap = () =>
		page.evaluate(() => {
			const row = [
				...document.querySelectorAll("[data-testid=transcript] [data-index]"),
			].at(-1);
			const dock = document.querySelector("[data-composer]");
			if (!row || !dock) throw new Error("页面不全");
			return Math.round(
				dock.getBoundingClientRect().top - row.getBoundingClientRect().bottom,
			);
		});
	await box.fill(lines.join("\n"));
	// 慢机器上对话要好一会儿才从输入框底下让出来：让开了、连着两次一样才算停稳
	let full = Number.NaN;
	await expect
		.poll(
			async () => {
				const was = full;
				full = await gap();
				return full > 0 && full === was;
			},
			{ intervals: [300] },
		)
		.toBe(true);
	for (let n = lines.length - 1; n > 0; n--) {
		await box.fill(lines.slice(0, n).join("\n"));
		await expect.poll(gap, { message: `删到 ${n} 行` }).toBe(full);
	}
});

for (const [what, kind] of [
	["工具卡", TOOL],
	["思考", THINK],
] as const)
	test(`减少动态效果时直接切换，贴着底的每一行${what}都不动`, async ({
		page,
	}) => {
		await page.emulateMedia({ reducedMotion: "reduce" });
		await steps(page);
		const shots = await page.evaluate(async (kind) => {
			const { heads, place, toggle, wait } = window.fold;
			// 改文件的默认开着，很高：先合上，贴着底时才看得到好几行
			for (const el of heads())
				if (el.getAttribute("aria-expanded") === "true") el.click();
			await wait(100);
			const out: Shot[] = [];
			for (const el of heads().filter((x) => x.matches(kind)))
				for (let i = 0; i < 2; i++)
					if (await place(el, "end")) out.push(await toggle(el));
			return out;
		}, kind);
		expect(shots.length).toBeGreaterThanOrEqual(3);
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
