/**
 * 从最底下往上翻：翻多少走多少，不跳回底部；图片翻到才加载、agent 正在输出、机器忙到滚动事件晚到时也一样。
 * 有提问卡时翻开就收起，程序自己滚动时不收。两种内核都跑（playwright.regress.config.ts）。
 */
import { expect, type Page, test } from "@playwright/test";

const id = (tail: string) => `T-0193a1b2-0000-7000-8000-00000000${tail}`;
const WORK = id("a001");
/** 靠近底部有一张翻到才加载的图片 */
const SPACE = id("b001");
const BOT = id("b041");
const LINE = "一段还在往下写的回复，每一行都会把画面顶高一点。\n\n";
/** 比 Transcript.tsx 的 INTENT_MS（600ms）长 */
const STALL_MS = 700;

interface Mock {
	ownerQuestions: { open: object[] };
	delay: number;
	runTextReply(id: string, reply: string): Promise<void>;
}
type Probe = { __orynMock: Mock; tops: number[] };

const scroller = (page: Page) => page.getByTestId("transcript");
const tray = (page: Page) => page.getByTestId("dock-tray");
const place = (page: Page) =>
	scroller(page).evaluate((el) => ({
		top: el.scrollTop,
		left: el.scrollHeight - el.clientHeight - el.scrollTop,
	}));
const fromEnd = async (page: Page) => (await place(page)).left;

/** 打开对话，停在最底下，鼠标放在对话上；`card`：有一张提问卡在等 */
async function open(page: Page, thread: string, card: boolean) {
	await page.addInitScript(
		([threadId, card]) => {
			localStorage.setItem("oryn.debug", "1");
			let mock: Mock | undefined;
			Object.defineProperty(globalThis, "__orynMock", {
				configurable: true,
				get: () => mock,
				set: (m: Mock) => {
					mock = m;
					const one = {
						id: "oqs_up",
						threadId,
						question: "发版前还有几件事要定。",
						multi: true,
						options: [1, 2, 3, 4, 5, 6].map((n) => ({
							label: `第 ${n} 项`,
							description: "这一项的说明，要占上一两行。",
						})),
						createdAt: Date.now(),
						expiresAt: Date.now() + 1e8,
					};
					m.ownerQuestions.open.splice(
						0,
						Number.POSITIVE_INFINITY,
						...(card ? [one] : []),
					);
				},
			});
		},
		[thread, card] as const,
	);
	await page.goto(`/t/${thread}`);
	await expect(scroller(page).locator("[data-index]").first()).toBeAttached({
		timeout: 30_000,
	});
	if (card) await expect(tray(page).getByText("第 6 项")).toBeAttached();
	// 刚打开的 1.5 秒里一律直接贴底，等它过去
	await page.waitForTimeout(1800);
	await expect.poll(() => fromEnd(page)).toBeLessThanOrEqual(1);
	const box = await tray(page).boundingBox();
	if (!box) throw new Error("没有输入坞");
	await page.mouse.move(box.x + 40, box.y - 14);
}

/** 盯住正在看的一块内容，逐帧记它画在哪（取绘制前的最终位置，不额外触发排版） */
const watch = (page: Page) =>
	scroller(page).evaluate((el) => {
		const w = globalThis as unknown as Probe;
		const dock = document.querySelector("[data-testid=dock-tray]");
		const low = dock?.getBoundingClientRect().top ?? innerHeight;
		const high = el.getBoundingClientRect().top + 60;
		const block = [
			...el.querySelectorAll(":is(p, li, pre, button, span):not(:has(img))"),
		].findLast((x) => {
			const box = x.getBoundingClientRect();
			return box.height > 8 && box.top < low && box.bottom > high;
		});
		if (!block) throw new Error("没有看得见的内容");
		w.tops = [];
		const io = new IntersectionObserver((seen) => {
			const top = seen.at(-1)?.boundingClientRect.top;
			if (top !== undefined) w.tops.push(top);
		});
		const next = () => {
			io.unobserve(block);
			io.observe(block);
			requestAnimationFrame(next);
		};
		next();
		return new Promise((done) =>
			requestAnimationFrame(() => requestAnimationFrame(done)),
		);
	});

type Input = "滚轮" | "触控板" | "手指";
/** 慢慢往上翻 `far`；返回实际翻的距离 */
async function up(
	page: Page,
	input: Input,
	far: number,
	hold = 0,
	step = input === "触控板" ? 2 : 8,
) {
	const steps = Math.ceil(far / step);
	if (input === "手指")
		await scroller(page).evaluate(
			async (el, [steps, step, hold]) => {
				const touch = (type: string, clientY: number) => {
					const at = [{ identifier: 1, target: el, clientX: 180, clientY }];
					const e = new Event(type, { bubbles: true, cancelable: true });
					for (const [key, value] of Object.entries({
						touches: type === "touchend" ? [] : at,
						targetTouches: type === "touchend" ? [] : at,
						changedTouches: at,
					}))
						Object.defineProperty(e, key, { value });
					el.dispatchEvent(e);
				};
				touch("touchstart", 300);
				for (let i = 1; i <= steps; i++) {
					touch("touchmove", 300 + i * step);
					el.scrollTop -= step;
					await new Promise((done) => requestAnimationFrame(done));
				}
				await new Promise((done) => setTimeout(done, hold));
				touch("touchend", 300 + steps * step);
			},
			[steps, step, hold] as const,
		);
	else
		for (let i = 0; i < steps; i++) {
			await page.mouse.wheel(0, -step);
			await page.waitForTimeout(16);
		}
	return steps * step;
}

const stream = async (page: Page, thread: string, lines = 400) => {
	const from = await scroller(page).evaluate((el) => el.scrollHeight);
	await page.evaluate(
		([id, reply]) => {
			void (globalThis as unknown as Probe).__orynMock.runTextReply(id, reply);
		},
		[thread, LINE.repeat(lines)] as const,
	);
	await grows(page, 80, from);
};
/** 等内容再长高 `px` */
async function grows(page: Page, px: number, from?: number) {
	const height = () => scroller(page).evaluate((el) => el.scrollHeight);
	const start = from ?? (await height());
	await expect.poll(height, { timeout: 30_000 }).toBeGreaterThan(start + px);
}

/**
 * 正跟着输出走：越过了此刻的最底下，也没有「回到底部」。
 * 不看离底多远：跟随是平滑滑过去的，机器慢、一帧长出好几行时会落后一截
 */
async function following(page: Page) {
	const { top, left } = await place(page);
	await expect
		.poll(async () => (await place(page)).top, { timeout: 30_000 })
		.toBeGreaterThan(top + left + 60);
	await expect(page.getByRole("button", { name: "回到底部" })).toHaveCount(0);
}

/** 从现在盯起：往上走过之后，又往下退了多少。不挑起点，滚轮早到晚到都一样 */
const pullWatch = async (page: Page) => {
	await scroller(page).evaluate((el) => {
		const w = globalThis as unknown as { back: number };
		w.back = 0;
		let last = el.scrollTop;
		let turn: number | null = null;
		el.addEventListener("scroll", () => {
			const top = el.scrollTop;
			if (top < last) turn = top;
			else if (turn !== null) w.back = Math.max(w.back, top - turn);
			last = top;
		});
	});
	return () =>
		page.evaluate(() => (globalThis as unknown as { back: number }).back);
};

/** 滚轮处理完，页面又忙了 STALL_MS：滚动事件那时才到 */
const stall = (page: Page) =>
	scroller(page).evaluate((el, ms) => {
		el.addEventListener(
			"wheel",
			() => {
				const until = performance.now() + ms;
				while (performance.now() < until);
			},
			{ passive: true },
		);
	}, STALL_MS);

for (const input of ["滚轮", "触控板", "手指"] as const) {
	const skip = (isMobile: boolean) =>
		test.skip(isMobile !== (input === "手指"), "电脑和手机各走各的操作");

	test(`${input}往上翻：翻多少走多少，图片晚到也不跳`, async ({
		page,
		isMobile,
	}) => {
		skip(isMobile);
		await open(page, SPACE, true);
		await watch(page);
		const went = await up(page, input, 80);
		await page.waitForTimeout(800);
		const tops = await page.evaluate(
			() => (globalThis as unknown as Probe).tops,
		);
		const first = tops[0] ?? Number.NaN;
		let high = first;
		for (const top of tops) {
			expect(top, "往回跳了").toBeGreaterThan(high - 3);
			expect(top - first, "多走了").toBeLessThan(went + 3);
			high = Math.max(high, top);
		}
		// WebKit 里程序补位置时偶尔吃掉一格滚轮，不算跳
		expect(high - first).toBeGreaterThan(went - 12);
	});

	test(`${input}在输出中往上翻一点点：停在那里，点「回到底部」才接着跟`, async ({
		page,
		isMobile,
	}) => {
		skip(isMobile);
		test.setTimeout(120_000);
		await open(page, WORK, false);
		await stream(page, WORK);
		await following(page);
		const pulled = await pullWatch(page);
		await up(page, input, 24);
		// 按钮出来才说明这几格生效了
		await expect(page.getByRole("button", { name: "回到底部" })).toBeVisible();
		await grows(page, 200);
		expect(await pulled(), "被往下拉了").toBeLessThan(3);
		await page.getByRole("button", { name: "回到底部" }).click();
		await following(page);
	});

	if (input === "滚轮") continue;
	test(`${input}每下只翻 3 像素，内容每帧长 30 像素：照样停住，不被拉回`, async ({
		page,
		isMobile,
	}) => {
		skip(isMobile);
		await open(page, WORK, false);
		await scroller(page).evaluate((el) => {
			const box = document.createElement("div");
			[...el.querySelectorAll("[data-index]")].at(-1)?.append(box);
			let left = 240;
			const grow = () => {
				box.style.height = `${box.offsetHeight + 30}px`;
				if (--left > 0) requestAnimationFrame(grow);
			};
			grow();
		});
		await following(page);
		const pulled = await pullWatch(page);
		await up(page, input, 42, 0, 3);
		await expect(page.getByRole("button", { name: "回到底部" })).toBeVisible();
		const { top } = await place(page);
		await grows(page, 600);
		expect(await pulled(), "被往下拉了").toBeLessThan(3);
		expect((await place(page)).top).toBeCloseTo(top, -1);
	});
}

for (const [who, thread] of [
	["协调者", SPACE],
	["Bot 主对话", BOT],
] as const) {
	test(`${who}，机器忙、滚动晚到：翻一格就收起提问卡，不被拉回底部`, async ({
		page,
		isMobile,
	}) => {
		test.skip(isMobile, "滚轮只在电脑上");
		await open(page, thread, true);
		await stall(page);
		await page.mouse.wheel(0, -80);
		await expect(tray(page)).toHaveAttribute("data-cards", "folded");
		// 慢机器上 WebKit 一格不一定走满，只看有没有被往下拉。上面的图片晚到会改 scrollTop，离底不受影响
		const left = await fromEnd(page);
		await page.waitForTimeout(800);
		expect(await fromEnd(page)).toBeGreaterThan(left - 3);
		await expect(tray(page)).toHaveAttribute("data-cards", "folded");
	});
}

test("程序自己滚动时提问卡不收：翻开又回到底，接着输出", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, SPACE, true);
	await page.mouse.wheel(0, -120);
	await expect.poll(() => folded(page)).toBe(true);
	await page.mouse.wheel(0, 2000);
	await expect.poll(() => fromEnd(page)).toBeLessThanOrEqual(1);
	await unfolded(page);
	await page.evaluate(() => {
		const w = globalThis as unknown as { folds: number };
		w.folds = 0;
		const tray = document.querySelector("[data-testid=dock-tray]");
		if (tray)
			new MutationObserver(() => {
				if (tray.getAttribute("data-cards") === "folded") w.folds++;
			}).observe(tray, { attributeFilter: ["data-cards"] });
	});
	await stream(page, SPACE, 40);
	await grows(page, 400);
	expect(
		await page.evaluate(
			() => (globalThis as unknown as { folds: number }).folds,
		),
	).toBe(0);
	// 输出停下后正好到底
	await expect
		.poll(() => fromEnd(page), { timeout: 30_000 })
		.toBeLessThanOrEqual(1);
	await unfolded(page);
});
test("输出中、机器忙、滚动晚到：往上翻一格就停住", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, WORK, false);
	await stream(page, WORK);
	await stall(page);
	const pulled = await pullWatch(page);
	await page.mouse.wheel(0, -120);
	// 按钮出来才说明这一格生效了
	await expect(page.getByRole("button", { name: "回到底部" })).toBeVisible();
	await grows(page, 200);
	expect(await pulled(), "被往下拉了").toBeLessThan(3);
});

test("「回到底部」冒在鼠标底下：滚轮照样翻对话", async ({ page, isMobile }) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, WORK, false);
	await page.mouse.wheel(0, -200);
	const end = page.getByRole("button", { name: "回到底部" });
	await end.hover();
	const { top } = await place(page);
	await page.mouse.wheel(0, -120);
	await expect
		.poll(async () => Math.round(top - (await place(page)).top))
		.toBe(120);
	await page.mouse.wheel(0, 120);
	await expect
		.poll(async () => Math.round(top - (await place(page)).top))
		.toBe(0);
});

test("只翻开一点点就发消息：照样到最底下", async ({ page, isMobile }) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, WORK, false);
	await page.mouse.wheel(0, -24);
	await expect.poll(() => fromEnd(page)).toBeGreaterThan(20);
	await page.waitForTimeout(700);
	await page.getByRole("textbox", { name: "消息" }).fill("接着做");
	await page.keyboard.press("Enter");
	await expect(scroller(page).getByText("接着做").last()).toBeVisible();
	await expect.poll(() => fromEnd(page)).toBeLessThan(48);
});

const folded = (page: Page) =>
	tray(page).evaluate((el) =>
		// 电脑、手机各用一个标记
		[el.dataset.cards, el.dataset.dock].includes("folded"),
	);
/** 卡片收着，而且过一阵也没有自己弹回来 */
const staysFolded = async (page: Page) => {
	await expect.poll(() => folded(page)).toBe(true);
	for (let i = 0; i < 10; i++) {
		await page.waitForTimeout(100);
		expect(await folded(page), "又弹回来了").toBe(true);
	}
};
const unfolded = (page: Page, timeout = 10_000) =>
	expect.poll(() => folded(page), { timeout }).toBe(false);

test("只拨一格就停手，图片这时才撑高：卡片收起后不弹回来", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, SPACE, true);
	await page.mouse.wheel(0, -80);
	await staysFolded(page);
});

test("跟随刚往下补了一截就往上翻，两段并成一次滚动：卡片照样收起，不拉回底部", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, SPACE, true);
	const net = await scroller(page).evaluate(async (el) => {
		const from = el.scrollTop;
		const more = document.createElement("div");
		more.style.height = "400px";
		[...el.querySelectorAll("[data-index]")].at(-1)?.append(more);
		// 出完一帧再看：跟随这一帧写的位置，滚动事件要到下一帧才报
		for (let i = 0; i < 200 && el.scrollTop < from + 45; i++)
			await new Promise((ok) => requestAnimationFrame(() => setTimeout(ok, 0)));
		const top = el.scrollTop;
		el.querySelector("[data-index]")?.dispatchEvent(
			new WheelEvent("wheel", { deltaY: -40, bubbles: true }),
		);
		el.scrollTop -= 40;
		return top - 40 - from;
	});
	expect(net, "两段合起来应当仍是往下").toBeGreaterThan(0);
	await staysFolded(page);
	expect(await fromEnd(page)).toBeGreaterThan(30);
});

test("翻开停手，agent 接着输出：卡片不弹回来，画面不动", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, SPACE, true);
	await stream(page, SPACE);
	await following(page);
	await page.mouse.wheel(0, -80);
	await staysFolded(page);
	const { top } = await place(page);
	await grows(page, 300);
	expect(Math.abs((await place(page)).top - top)).toBeLessThan(3);
	await expect(tray(page)).toHaveAttribute("data-cards", "folded");
});

for (const where of ["卡片里", "自己能滚的代码块里", "已经在最顶上"] as const)
	test(`滚轮落在${where}：对话没翻动，卡片不收，之后照样跟着输出`, async ({
		page,
		isMobile,
	}) => {
		test.skip(isMobile, "滚轮只在电脑上");
		// 三千多像素高的窗口，慢机器上一帧要几秒
		test.setTimeout(180_000);
		// 窗口很高时内容不满一屏：在最顶上，也在最底下
		if (where === "已经在最顶上")
			await page.setViewportSize({ width: 1280, height: 5000 });
		await open(page, SPACE, true);
		if (where === "卡片里") {
			const box = await tray(page).locator("[data-card-scroll]").boundingBox();
			if (!box) throw new Error("没有卡片");
			await page.mouse.move(box.x + box.width / 2, box.y + 20);
			await page.mouse.wheel(0, 120);
			await page.waitForTimeout(300);
			for (let i = 0; i < 3; i++) await page.mouse.wheel(0, -20);
		} else if (where === "自己能滚的代码块里") {
			await scroller(page).evaluate((el) => {
				const box = document.createElement("div");
				box.dataset.testid = "nested";
				box.style.cssText = "height:120px;overflow:auto";
				const long = document.createElement("div");
				long.style.height = "2000px";
				box.append(long);
				[...el.querySelectorAll("[data-index]")].at(-1)?.append(box);
				box.scrollTop = 1500;
			});
			await expect.poll(() => fromEnd(page)).toBeLessThan(2);
			await page.waitForTimeout(400);
			await page.getByTestId("nested").hover();
			for (let i = 0; i < 3; i++) await page.mouse.wheel(0, -80);
			await expect
				.poll(() =>
					page.getByTestId("nested").evaluate((el) => el.scrollTop < 1400),
				)
				.toBe(true);
		} else {
			const { top, left } = await place(page);
			expect(top + left, "内容应当不满一屏").toBe(0);
			// 收到只差一点就满：等下输出几行就溢出
			const spare = await scroller(page).evaluate(
				(el) => el.clientHeight - (el.firstElementChild?.scrollHeight ?? 0),
			);
			await page.setViewportSize({ width: 1280, height: 5000 - spare + 40 });
			await page.waitForTimeout(400);
			expect(await scroller(page).evaluate((el) => el.scrollTop)).toBe(0);
			await scroller(page).hover({ position: { x: 300, y: 200 } });
			for (let i = 0; i < 3; i++) await page.mouse.wheel(0, -80);
		}
		await page.waitForTimeout(600);
		await unfolded(page);
		await stream(page, SPACE);
		await following(page);
		await unfolded(page);
	});

test("往上翻 24px 被拆成 1 和 23 两次报：卡片照样收起", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, SPACE, true);
	await scroller(page).evaluate(async (el) => {
		el.scrollTop = el.scrollHeight;
		await new Promise((done) => requestAnimationFrame(done));
		el.dispatchEvent(new WheelEvent("wheel", { deltaY: -24 }));
		for (const px of [1, 23]) {
			el.scrollTop -= px;
			for (let i = 0; i < 2; i++)
				await new Promise((done) => requestAnimationFrame(done));
		}
	});
	await staysFolded(page);
});

test("一像素一像素翻开，再一像素一像素滚回来：卡片收起，到底时放回来", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "滚轮只在电脑上");
	test.setTimeout(120_000);
	await open(page, SPACE, true);
	await scroller(page).evaluate(async (el) => {
		for (let i = 0; i < 30; i++) {
			el.dispatchEvent(new WheelEvent("wheel", { deltaY: -1 }));
			el.scrollTop -= 1;
			await new Promise((done) => requestAnimationFrame(done));
		}
	});
	await expect.poll(() => folded(page)).toBe(true);
	await page.waitForTimeout(700);
	await scroller(page).evaluate(async (el) => {
		for (let i = 0; i < 80; i++) {
			if (el.scrollHeight - el.clientHeight - el.scrollTop <= 0) return;
			el.dispatchEvent(new WheelEvent("wheel", { deltaY: 1 }));
			el.scrollTop += 1;
			await new Promise((done) => requestAnimationFrame(done));
		}
	});
	expect(await fromEnd(page)).toBeLessThanOrEqual(1);
	await unfolded(page);
});

for (const [who, px] of [
	["没在翻", 0],
	["只翻开一点点", 10],
] as const)
	test(`${who}，内容、图片、字号、窗口一像素一像素地变：不算翻，卡片不收`, async ({
		page,
		isMobile,
	}) => {
		test.skip(isMobile, "滚轮只在电脑上");
		test.setTimeout(180_000);
		await open(page, SPACE, true);
		// 先撑高，之后一点点缩回去：一直往一个方向挪，来回抖会互相抵掉
		await scroller(page).evaluate((el) => {
			const rows = [...el.querySelectorAll<HTMLElement>("[data-index]")];
			const image = document.createElement("div");
			image.dataset.testid = "late-image";
			rows[0]?.append(image);
			for (const box of [rows[0], image, rows.at(-1)])
				if (box) box.style.paddingBottom = "50px";
		});
		await expect.poll(() => fromEnd(page)).toBeLessThan(2);
		await page.waitForTimeout(700);
		if (px) {
			await page.mouse.wheel(0, -px);
			await expect.poll(() => fromEnd(page)).toBeGreaterThan(px - 3);
			await page.waitForTimeout(700);
		}
		await scroller(page).evaluate((el) => {
			const w = globalThis as unknown as { folds: number; ups: number };
			w.folds = 0;
			w.ups = 0;
			let last = el.scrollTop;
			el.addEventListener("scroll", () => {
				w.ups += Math.max(0, last - el.scrollTop);
				last = el.scrollTop;
			});
			const dock = document.querySelector("[data-testid=dock-tray]");
			if (dock)
				new MutationObserver(() => w.folds++).observe(dock, {
					attributeFilter: ["data-cards", "data-dock"],
				});
		});
		const view = page.viewportSize();
		if (!view) throw new Error("没有窗口");
		for (let i = 1; i <= 8; i++)
			await page.setViewportSize({ ...view, height: view.height + i });
		await scroller(page).evaluate(async (el) => {
			const rows = [...el.querySelectorAll<HTMLElement>("[data-index]")];
			const image = el.querySelector<HTMLElement>("[data-testid=late-image]");
			const root = document.documentElement;
			const size = Number.parseFloat(getComputedStyle(root).fontSize);
			// 一步一帧，慢机器上一帧要半秒。最底下缩掉的列表不补位置，最容易累计成在翻，走满 40 步
			for (const [box, steps] of [
				[rows[0], 6],
				[image, 6],
				[rows.at(-1), 40],
				[root, 6],
			] as const)
				for (let by = 1; by <= steps; by++) {
					if (box === root) root.style.fontSize = `${size - by * 0.05}px`;
					else if (box) box.style.paddingBottom = `${50 - by}px`;
					await new Promise((done) => requestAnimationFrame(done));
				}
			root.style.fontSize = "";
		});
		await page.waitForTimeout(300);
		const { folds, ups } = await page.evaluate(() => {
			const w = globalThis as unknown as { folds: number; ups: number };
			return { folds: w.folds, ups: w.ups };
		});
		expect(ups, "位置没往上挪够，等于没测").toBeGreaterThan(30);
		expect(folds, "卡片收过").toBe(0);
	});

test("PageUp、拖滚动条：都收起卡片", async ({ page, isMobile }) => {
	test.skip(isMobile, "电脑上的操作");
	await open(page, SPACE, true);
	// 点一下对话的空白处再按：焦点在页面上，浏览器照样滚对话
	const box = await tray(page).boundingBox();
	if (!box) throw new Error("没有输入坞");
	await page.mouse.click(box.x + 4, box.y - 14);
	await page.keyboard.press("PageUp");
	await staysFolded(page);
	// 图片正好撑高时翻页动画会提前停下，可能只走几十像素，还没有「回到底部」按钮
	await page.mouse.wheel(0, 3000);
	await expect.poll(() => fromEnd(page)).toBeLessThan(2);
	await unfolded(page);
	// 直接按在滚动容器上就是拖滚动条
	await scroller(page).evaluate(async (el) => {
		el.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true }));
		for (let i = 0; i < 8; i++) {
			el.scrollTop -= 20;
			await new Promise((done) => requestAnimationFrame(done));
		}
		window.dispatchEvent(new PointerEvent("pointerup"));
	});
	await staysFolded(page);
});

test("手指甩一下，松手后靠惯性走：卡片收起", async ({ page, isMobile }) => {
	test.skip(!isMobile, "只有触屏");
	await open(page, SPACE, true);
	await scroller(page).evaluate(async (el) => {
		const touch = (type: string, clientY: number) => {
			const at = [{ identifier: 1, target: el, clientX: 180, clientY }];
			const e = new Event(type, { bubbles: true, cancelable: true });
			Object.defineProperty(e, "touches", {
				value: type === "touchend" ? [] : at,
			});
			el.dispatchEvent(e);
		};
		const frame = () => new Promise((done) => requestAnimationFrame(done));
		touch("touchstart", 300);
		touch("touchmove", 308);
		el.scrollTop -= 8;
		await frame();
		touch("touchend", 308);
		// 松手后先卡住一阵，惯性才走
		await new Promise((done) => setTimeout(done, 800));
		for (let left = 24; left > 1; left *= 0.9) {
			el.scrollTop -= left;
			await frame();
		}
	});
	await staysFolded(page);
});

for (const how of ["点「回到底部」", "发新消息"] as const)
	test(`收起后${how}：到最底下，卡片回来`, async ({ page, isMobile }) => {
		test.skip(isMobile, "滚轮只在电脑上");
		test.setTimeout(120_000);
		await open(page, SPACE, true);
		await page.mouse.wheel(0, -160);
		await staysFolded(page);
		if (how === "发新消息") {
			await page.getByRole("textbox", { name: "消息" }).fill("接着做");
			await page.keyboard.press("Enter");
		} else await page.getByRole("button", { name: "回到底部" }).click();
		// 压得很慢时浏览器几秒才画一帧，10 秒里只追得了一两步
		await expect
			.poll(() => fromEnd(page), { timeout: 40_000 })
			.toBeLessThan(48);
		// 离底不到 48 时往往还在路上，后面的帧一样慢
		await unfolded(page, 40_000);
	});

/**
 * 收起后回到最底下，途中内容一直在长，到底后多出来的又收走（「正在输入」那一行）。机器卡时每次滚动事件送到，
 * 内容都已经又长了一截，没有一次是「往下滚到底」。在产品收到滚动事件之前改高度，每次都走到这一步。
 */
for (const [how, over, motion] of [
	["位置被往回收", 7, "no-preference"],
	["位置被往回收", 7, "reduce"],
	["位置正好不动", 0, "no-preference"],
] as const)
	test(`回到最底下的路上内容长了又缩，${how}（动效 ${motion}）：卡片照样回来`, async ({
		page,
		isMobile,
	}) => {
		test.skip(isMobile, "滚轮只在电脑上");
		await page.emulateMedia({ reducedMotion: motion });
		await open(page, SPACE, true);
		await page.mouse.wheel(0, -160);
		await staysFolded(page);
		await page.mouse.wheel(0, -23);
		await page.waitForTimeout(300);
		await scroller(page).evaluate((el, over) => {
			const more = document.createElement("div");
			el.append(more);
			const end = el.scrollHeight - el.clientHeight;
			const size = (px: number) => {
				more.style.height = `${px}px`;
			};
			let last = 0;
			let done = false;
			// 捕获阶段：赶在产品之前
			addEventListener(
				"scroll",
				() => {
					if (done) return;
					if (over > 0 && last > end + 60) {
						// 比产品上一次看到的位置还靠上：浏览器把位置往回收
						done = true;
						size(last - end - over);
						return;
					}
					last = el.scrollTop;
					size(last - end + 200);
				},
				true,
			);
			// 产品刚看过「离底还远」，随即缩到正好是眼下的位置：不会再有滚动事件
			if (over === 0)
				el.addEventListener("scroll", () => {
					if (done || last <= end + 60) return;
					done = true;
					size(el.scrollTop - end);
				});
		}, over);
		await page.getByRole("button", { name: "回到底部" }).click();
		await unfolded(page);
		expect(await fromEnd(page)).toBeLessThanOrEqual(1);
		// 往上翻的距离从头算：轻轻拨一点不再收起
		const box = await tray(page).boundingBox();
		if (!box) throw new Error("没有输入坞");
		await page.mouse.move(box.x + 40, box.y - 14);
		await page.mouse.wheel(0, -2);
		await expect.poll(() => fromEnd(page)).toBeGreaterThan(1);
		await page.waitForTimeout(400);
		expect(await folded(page), "旧的距离还记着").toBe(false);
	});

test("往上翻着时窗口变高、画面被收到最底下：接着跟随，卡片也回来", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, SPACE, true);
	await page.mouse.wheel(0, -100);
	await staysFolded(page);
	const size = page.viewportSize();
	if (!size) throw new Error("没有窗口");
	await page.setViewportSize({ ...size, height: size.height + 300 });
	await expect.poll(() => fromEnd(page)).toBeLessThanOrEqual(1);
	await unfolded(page);
});

test("往上翻的操作没让对话动：过后不等新内容也回到底", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "电脑上的操作");
	await open(page, WORK, false);
	// 同一个任务里：先有往上翻的操作（在别处滚、已经到顶），再来最后一段输出
	await scroller(page).evaluate((el) => {
		el.dispatchEvent(new WheelEvent("wheel", { deltaY: -80 }));
		const box = document.createElement("div");
		box.style.height = "200px";
		[...el.querySelectorAll("[data-index]")].at(-1)?.append(box);
	});
	await expect.poll(() => fromEnd(page)).toBeGreaterThan(100);
	await expect.poll(() => fromEnd(page)).toBeLessThanOrEqual(1);
});

test("正往底下滑时有往上翻的操作、对话没动：自己滑的那一步不算翻走", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "电脑上的操作");
	await open(page, WORK, false);
	await scroller(page).evaluate(async (el) => {
		const row = [...el.querySelectorAll("[data-index]")].at(-1);
		const grow = (px: number) => {
			const box = document.createElement("div");
			box.style.height = `${px}px`;
			row?.append(box);
		};
		// 两帧之间：这一帧滑行写过位置，它的滚动事件还没派发
		const between = () =>
			new Promise<void>((done) =>
				requestAnimationFrame(() => {
					const { port1, port2 } = new MessageChannel();
					port1.onmessage = () => done();
					port2.postMessage(0);
				}),
			);
		grow(300);
		const from = el.scrollTop;
		for (let i = 0; i < 120 && el.scrollTop <= from + 1; i++) await between();
		if (el.scrollTop <= from + 1) throw new Error("没有往底下滑");
		el.dispatchEvent(new WheelEvent("wheel", { deltaY: -80 }));
		grow(200);
	});
	await expect.poll(() => fromEnd(page)).toBeGreaterThan(100);
	await expect.poll(() => fromEnd(page)).toBeLessThanOrEqual(1);
});

test("页面正往底下滑时按下鼠标：先停住，松开还在原来的东西上，之后接着跟", async ({
	page,
}) => {
	await open(page, WORK, false);
	await scroller(page).evaluate(async (el) => {
		const box = document.createElement("div");
		[...el.querySelectorAll("[data-index]")].at(-1)?.append(box);
		const w = globalThis as unknown as {
			seen: [string, EventTarget, number][];
		};
		w.seen = [];
		for (const type of ["pointerdown", "pointerup", "click"])
			document.addEventListener(
				type,
				(e) => {
					w.seen.push([type, e.target as EventTarget, el.scrollTop]);
					// 只看落在谁身上：真点开了东西会停在那里，不再跟
					if (type === "click") e.stopPropagation();
				},
				true,
			);
		const from = el.scrollTop;
		// 一直长到松开鼠标：按帧数算的话，慢机器上松开后还要长十几秒
		const grow = () => {
			box.style.height = `${box.offsetHeight + 30}px`;
			if (!w.seen.some(([type]) => type === "pointerup"))
				requestAnimationFrame(grow);
		};
		grow();
		while (el.scrollTop < from + 60)
			await new Promise((done) => requestAnimationFrame(done));
	});
	const spot = await scroller(page).boundingBox();
	if (!spot) throw new Error("没有对话");
	await page.mouse.move(spot.x + spot.width / 2, spot.y + 300);
	await page.mouse.down();
	await page.waitForTimeout(250);
	await page.mouse.up();
	const got = await page.evaluate(() => {
		const { seen } = globalThis as unknown as {
			seen: [string, EventTarget, number][];
		};
		const [down, up, click] = seen;
		return {
			types: seen.map(([type]) => type),
			same: down?.[1] === up?.[1] && up?.[1] === click?.[1],
			slid: Math.abs((up?.[2] ?? 0) - (down?.[2] ?? 0)),
		};
	});
	expect(got.types).toEqual(["pointerdown", "pointerup", "click"]);
	expect(got.slid, "按着时还在滑").toBeLessThanOrEqual(1);
	expect(got.same, "按下和松开不在同一个东西上").toBe(true);
	await expect.poll(() => fromEnd(page)).toBeLessThanOrEqual(1);
});

test("按住链接拖一下再放开：之后来了新内容照常跟着", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "手机上没有鼠标拖动");
	await open(page, WORK, false);
	await scroller(page).evaluate((el) => {
		const link = document.createElement("a");
		link.href = "#";
		link.textContent = "拖我";
		link.id = "drag-me";
		// 固定在屏幕上：挂在行里的话，按下前页面挪一下就按不中了
		link.style.cssText = "position:fixed;left:50%;top:40%;z-index:99";
		el.append(link);
	});
	await expect.poll(() => fromEnd(page)).toBeLessThanOrEqual(1);
	const spot = await page.locator("#drag-me").boundingBox();
	if (!spot) throw new Error("没有链接");
	await page.evaluate(() => {
		const w = globalThis as unknown as { dragged?: boolean };
		window.addEventListener("dragend", () => {
			w.dragged = true;
		});
	});
	const x = spot.x + spot.width / 2;
	const y = spot.y + spot.height / 2;
	await page.mouse.move(x, y);
	await page.mouse.down();
	await page.mouse.move(x + 40, y - 120, { steps: 6 });
	await page.mouse.up();
	await page.waitForFunction(
		() => (globalThis as unknown as { dragged?: boolean }).dragged,
	);
	await scroller(page).evaluate(async (el) => {
		const was = el.scrollHeight;
		const box = document.createElement("div");
		box.style.height = "300px";
		[...el.querySelectorAll("[data-index]")].at(-1)?.append(box);
		// 等对话真的变高，不然量到的是还没长出来时的底
		while (el.scrollHeight < was + 300)
			await new Promise((done) => requestAnimationFrame(done));
	});
	await expect.poll(() => fromEnd(page)).toBeLessThanOrEqual(1);
});

test("快速往上翻过没量过的长行：每一步都接得上，不多走不少走", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, WORK, false);
	const jumps = await scroller(page).evaluate(async (el) => {
		const frame = () => new Promise((done) => requestAnimationFrame(done));
		const bad: string[] = [];
		for (let i = 0; i < 40 && el.scrollTop > 400; i++) {
			const low = el.getBoundingClientRect().top + 200;
			const row = [...el.querySelectorAll<HTMLElement>("[data-index]")].find(
				(r) => r.getBoundingClientRect().bottom > low,
			);
			if (!row) throw new Error("没有看得见的行");
			const was = row.getBoundingClientRect().bottom;
			el.dispatchEvent(new WheelEvent("wheel", { deltaY: -260 }));
			el.scrollTop -= 260;
			await frame();
			await frame();
			await frame();
			if (!row.isConnected) continue;
			const moved = row.getBoundingClientRect().bottom - was;
			if (Math.abs(moved - 260) > 2) bad.push(`第 ${i} 步走了 ${moved}`);
		}
		return bad;
	});
	expect(jumps).toEqual([]);
});

test.describe("iPhone", () => {
	test.use({
		userAgent:
			"Mozilla/5.0 (iPhone; CPU iPhone OS 26_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Mobile/15E148 Safari/604.1",
	});
	test("手指还按着时图片撑高：不写滚动位置，内容照样不跳", async ({
		page,
		isMobile,
	}) => {
		test.skip(!isMobile, "只有触屏");
		await open(page, SPACE, false);
		await watch(page);
		await scroller(page).evaluate((el) => {
			const w = globalThis as unknown as { writes: number; grew: boolean };
			w.writes = 0;
			w.grew = false;
			let down = false;
			el.addEventListener("touchstart", () => {
				down = true;
			});
			el.addEventListener("touchend", () => {
				down = false;
			});
			const heights = new Map<Element, number>();
			const ro = new ResizeObserver((seen) => {
				for (const { target } of seen) {
					const height = target.getBoundingClientRect().height;
					const was = heights.get(target);
					if (down && was !== undefined && height > was + 50) w.grew = true;
					heights.set(target, height);
				}
			});
			for (const row of el.querySelectorAll("[data-index]")) ro.observe(row);
			let moves = 0;
			el.addEventListener("touchmove", () => {
				if (++moves !== 8) return;
				const edge = el.getBoundingClientRect().top + 60;
				const row = [
					...el.querySelectorAll<HTMLElement>("[data-index]"),
				].findLast((r) => r.getBoundingClientRect().top < edge);
				const box = document.createElement("div");
				box.style.height = "160px";
				row?.prepend(box);
			});
			// 用例模拟的手指只会把数字改小；补位置是改大。两种写法都记
			const note = (to: number | undefined) => {
				if (down && to !== undefined && to > el.scrollTop) w.writes++;
			};
			const raw = Object.getOwnPropertyDescriptor(
				Element.prototype,
				"scrollTop",
			);
			if (!raw?.get || !raw.set) throw new Error("读不到 scrollTop");
			const { get, set } = raw;
			Object.defineProperty(el, "scrollTop", {
				configurable: true,
				get: () => get.call(el),
				set: (to: number) => {
					note(to);
					set.call(el, to);
				},
			});
			const to = el.scrollTo.bind(el) as (o?: ScrollToOptions) => void;
			el.scrollTo = ((o?: ScrollToOptions) => {
				note(o?.top);
				to(o);
			}) as typeof el.scrollTo;
		});
		const went = await up(page, "手指", 120, 1200);
		await page.waitForTimeout(1000);
		const { tops, writes, grew } = await page.evaluate(() => {
			const w = globalThis as unknown as Probe & {
				writes: number;
				grew: boolean;
			};
			return { tops: w.tops, writes: w.writes, grew: w.grew };
		});
		expect(grew, "按着的时候图片没有撑高").toBe(true);
		expect(writes).toBe(0);
		const first = tops[0] ?? Number.NaN;
		for (const top of tops) expect(top - first).toBeLessThan(went + 3);
		expect(Math.abs((tops.at(-1) ?? 0) - first - went)).toBeLessThan(3);
	});
});

test("同一条回复里，正在看的那段上下一起变高：那段不动", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, WORK, false);
	await page.evaluate(() => {
		(globalThis as unknown as Probe).__orynMock.delay = 1;
	});
	await stream(page, WORK);
	await grows(page, 1200);
	await page.mouse.wheel(0, -500);
	// 按钮出来才说明这一格真的生效了；离底远也可能只是跟随落后
	await expect(page.getByRole("button", { name: "回到底部" })).toBeVisible();
	// 上面的行这时都量过了
	await page.waitForTimeout(400);
	const moved = await scroller(page).evaluate(async (el) => {
		const row = [...el.querySelectorAll<HTMLElement>("[data-index]")].find(
			(r) =>
				r.getBoundingClientRect().top < el.getBoundingClientRect().top - 200 &&
				r.getBoundingClientRect().bottom > innerHeight,
		);
		const parts = [...(row?.querySelectorAll("p") ?? [])];
		const mid = el.getBoundingClientRect().top + 200;
		const at = parts.find((p) => p.getBoundingClientRect().top > mid);
		const [first, last] = [parts[0], parts.at(-1)];
		if (!at || !first || !last || first === at || last === at)
			throw new Error("没有一条占满整屏的回复");
		const out: number[] = [];
		for (const [above, below] of [
			[40, 160],
			[90, 0],
			[0, 120],
		]) {
			const was = at.getBoundingClientRect().top;
			first.style.paddingTop = `${(Number.parseFloat(first.style.paddingTop) || 0) + (above ?? 0)}px`;
			last.style.paddingBottom = `${(Number.parseFloat(last.style.paddingBottom) || 0) + (below ?? 0)}px`;
			for (let i = 0; i < 3; i++)
				await new Promise((done) => requestAnimationFrame(done));
			out.push(Math.round(at.getBoundingClientRect().top - was));
		}
		return out;
	});
	for (const px of moved) expect(Math.abs(px)).toBeLessThanOrEqual(2);
});

/** 开始输出后，从落后那一帧数起，隔几帧画面才动。数帧不数时间，机器快慢都一样 */
const framesToFollow = (page: Page) =>
	page.evaluate(async (id) => {
		const el = document.querySelector("[data-testid=transcript]");
		if (!el) throw new Error("没有对话");
		void (globalThis as unknown as Probe).__orynMock.runTextReply(
			id,
			"又写了一行。\n\n".repeat(60),
		);
		let waited = 0;
		let was = el.scrollTop;
		for (let i = 0; i < 600; i++) {
			await new Promise((done) => requestAnimationFrame(done));
			const top = el.scrollTop;
			if (waited > 0 && top > was) return waited;
			was = top;
			if (el.scrollHeight - el.clientHeight - top > 2) waited++;
		}
		return Number.POSITIVE_INFINITY;
	}, WORK);

/** 最后一行里放一个自己能滚的块，滚到中间 */
/** 对话里自己能滚的一块：代码、表格、长输出外面都是这样一层 */
const nest = async (page: Page) => {
	await scroller(page).evaluate((el) => {
		const box = document.createElement("div");
		box.dataset.testid = "nested";
		box.style.cssText = "height:160px;overflow:auto";
		const pre = document.createElement("pre");
		pre.textContent = Array.from(
			{ length: 80 },
			(_, i) => `第 ${i + 1} 行`,
		).join("\n");
		box.append(pre);
		[...el.querySelectorAll("[data-index]")].at(-1)?.append(box);
		box.scrollTop = 600;
	});
	await expect.poll(() => fromEnd(page)).toBeLessThan(2);
	await page.waitForTimeout(400);
	return page.getByTestId("nested");
};

test("在代码、表格、长输出里滚过，马上开始输出：立刻跟上", async ({
	page,
	isMobile,
}) => {
	await open(page, WORK, false);
	const box = await nest(page);
	const from = await box.evaluate((el) => el.scrollTop);
	if (isMobile)
		await box.evaluate((el) => {
			for (const [type, y] of [
				["touchstart", 300],
				["touchmove", 330],
				["touchmove", 360],
				["touchend", 360],
			] as const) {
				const e = new Event(type, { bubbles: true, cancelable: true });
				Object.defineProperty(e, "touches", {
					value: type === "touchend" ? [] : [{ clientX: 180, clientY: y }],
				});
				el.dispatchEvent(e);
			}
			el.scrollTop -= 60;
		});
	else {
		await box.hover();
		for (let i = 0; i < 3; i++) await page.mouse.wheel(0, -40);
	}
	await expect
		.poll(() => box.evaluate((el) => el.scrollTop))
		.toBeLessThan(from);
	expect(await framesToFollow(page)).toBeLessThan(4);
});

test("在代码里滚过，马上移到正文往上翻，滚动又晚到：卡片照样收起", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, SPACE, true);
	await nest(page);
	// 一个任务里做完，次序才固定：真滚轮隔得近时，有的浏览器仍算在原来的块上
	await scroller(page).evaluate((el, ms) => {
		const wheel = (at: Element | null | undefined) =>
			at?.dispatchEvent(
				new WheelEvent("wheel", { deltaY: -80, bubbles: true }),
			);
		wheel(el.querySelector("[data-testid=nested]"));
		wheel(el.querySelector("[data-index]"));
		const until = performance.now() + ms;
		while (performance.now() < until);
		el.scrollTop -= 80;
	}, STALL_MS);
	await staysFolded(page);
});

test("手指在代码里拖着时回复写完了：松手后补到最底下", async ({
	page,
	isMobile,
}) => {
	test.skip(!isMobile, "手指只在手机上");
	await open(page, WORK, false);
	const box = await nest(page);
	const touch = (type: string, y: number) =>
		box.evaluate(
			(el, [type, y]) => {
				const e = new Event(type, { bubbles: true, cancelable: true });
				Object.defineProperty(e, "touches", {
					value: type === "touchend" ? [] : [{ clientX: 180, clientY: y }],
				});
				el.dispatchEvent(e);
			},
			[type, y] as const,
		);
	await touch("touchstart", 300);
	await touch("touchmove", 330);
	await scroller(page).evaluate((el) => {
		const more = document.createElement("div");
		more.style.height = "120px";
		[...el.querySelectorAll("[data-index]")].at(-1)?.append(more);
	});
	await expect.poll(() => fromEnd(page)).toBeGreaterThan(100);
	await page.waitForTimeout(300);
	await touch("touchend", 330);
	await expect.poll(() => fromEnd(page)).toBeLessThan(2);
});

test("在代码里滚到头，惯性还在走、对话没动：不等一帧帧数完就跟上", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, WORK, false);
	const box = await nest(page);
	await box.evaluate((el) => {
		const wheel = () =>
			el.dispatchEvent(new WheelEvent("wheel", { deltaY: -40, bubbles: true }));
		el.scrollTop = 40;
		wheel();
		el.scrollTop = 0;
		wheel();
		wheel();
		// 慢机器：这之后每帧 200 毫秒，等惯性过去只要三四帧
		const jam = () => {
			const until = performance.now() + 200;
			while (performance.now() < until);
			requestAnimationFrame(jam);
		};
		requestAnimationFrame(jam);
	});
	expect(await framesToFollow(page)).toBeLessThan(7);
});

test("在代码里滚到头，接着滚带动了对话：算翻开，不被拉回", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "滚轮只在电脑上");
	await open(page, WORK, false);
	const box = await nest(page);
	await box.hover();
	await box.evaluate((el) => {
		el.scrollTop = 0;
	});
	await page.waitForTimeout(700);
	const pulled = await pullWatch(page);
	await page.mouse.wheel(0, -200);
	await expect.poll(() => fromEnd(page)).toBeGreaterThan(48);
	await stream(page, WORK);
	await grows(page, 200);
	expect(await pulled(), "被往下拉了").toBeLessThan(3);
});

test("每帧都要 0.4 秒：跟得上，不冲过头，停下后正好到底", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "和电脑同一段代码");
	test.setTimeout(120_000);
	await open(page, WORK, false);
	const { late, back, still } = await page.evaluate(async (id) => {
		const el = document.querySelector("[data-testid=transcript]");
		if (!el) throw new Error("没有对话");
		const mock = (globalThis as unknown as Probe).__orynMock;
		let busy = true;
		const jam = () => {
			const until = performance.now() + 400;
			while (performance.now() < until);
			if (busy) requestAnimationFrame(jam);
		};
		requestAnimationFrame(jam);
		let done = false;
		const over = mock
			.runTextReply(id, "又写了一行，把画面顶高一点。\n\n".repeat(20))
			.then(() => {
				done = true;
			});
		const seen: { left: number; top: number; all: number }[] = [];
		const look = () => {
			seen.push({
				left: el.scrollHeight - el.clientHeight - el.scrollTop,
				top: el.scrollTop,
				all: el.scrollHeight,
			});
		};
		const frame = () => new Promise((ok) => requestAnimationFrame(ok));
		while (!done && seen.length < 25) {
			// 上一帧长出来的，这一帧就该追上：跳过刚长出来的那一截，看隔一帧还剩多少
			const end = el.scrollHeight - el.clientHeight;
			await frame();
			await frame();
			look();
			const last = seen.at(-1);
			if (last) last.left = end - el.scrollTop;
		}
		await over;
		// 字出完后还会平滑地补几帧；到底了要停得住
		let still = 0;
		for (let i = 0; i < 8 && still < 3; i++) {
			await frame();
			look();
			still = (seen.at(-1)?.left ?? 9) <= 1 ? still + 1 : 0;
		}
		busy = false;
		return {
			// 刚开始长的那一截可能正好卡在两帧之间，读到一两次不算
			late: seen.filter((x) => x.left > 10).length,
			// 新一轮开始时上一轮会收起，总高变小，位置跟着小不算
			back: Math.max(
				...seen.map((x, i) => {
					const was = seen[i - 1] ?? x;
					return x.all < was.all ? 0 : was.top - x.top;
				}),
			),
			still,
		};
	}, WORK);
	expect(late, "隔两帧还没追上的次数").toBeLessThanOrEqual(2);
	expect(back, "往回弹了").toBeLessThanOrEqual(1);
	expect(still, "停下后 8 帧内没到底，或到了又离开").toBe(3);
});
