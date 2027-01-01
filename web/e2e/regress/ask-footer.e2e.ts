/**
 * 待答卡片的提交按钮一直看得见、点得到：选项再多、问题再长、窗口再矮，都只有中间的内容滚动。
 * WebKit 与 Chromium 都跑（playwright.regress.config.ts）：`fieldset` 作弹性容器时限高的行为两边不同。
 */
import { readFileSync } from "node:fs";
import { expect, type Locator, type Page, test } from "@playwright/test";

const id = (tail: string) => `T-0193a1b2-0000-7000-8000-00000000${tail}`;
const WORK = id("a001");
const SPACE = id("b001");
const QUESTION = "这一轮先做哪几件？请按影响排序，拿不准的先说明。".repeat(42);
const OPTIONS = Array.from({ length: 8 }, (_, i) => ({
	label: `第 ${i + 1} 项：${"把选项的文字写得很长很长".repeat(3)}`,
	description: "这一项的说明也不短，要占上两三行才写得完。".repeat(3),
}));
const LINES = Array.from({ length: 60 }, (_, i) => `第 ${i + 1} 行说明`);
const HTML = `<form><fieldset><legend>${QUESTION}</legend>${OPTIONS.map(
	(o, i) =>
		`<label><input type="checkbox" name="pick" value="${i}"> ${o.label}</label>`,
).join("")}</fieldset></form>`;

interface MockProbe {
	pendingUi: Map<string, object[]>;
	ownerQuestions: { open: object[] };
	languageSettings: { language: string | null };
}

/** 页内 mock 一建好就只留下这几条待答；不给就不改 mock 自带的。 */
const seed = (page: Page, threadId: string, ...reqs: object[]) =>
	page.addInitScript(
		([to, pending, space]) => {
			localStorage.setItem("oryn.debug", "1");
			localStorage.setItem("oryn.mock.resize", "swap");
			let mock: MockProbe | undefined;
			Object.defineProperty(globalThis, "__orynMock", {
				configurable: true,
				get: () => mock,
				set: (m: MockProbe) => {
					mock = m;
					// 演示数据里全局语言是中文，会盖掉用例写进浏览器的
					const language = localStorage.getItem("oryn.language");
					if (language) m.languageSettings = { language };
					if (pending.length === 0) return;
					if (to === space || "threadId" in (pending[0] ?? {}))
						m.ownerQuestions.open.splice(
							0,
							Number.POSITIVE_INFINITY,
							...pending,
						);
					else m.pendingUi.set(to, pending);
				},
			});
		},
		[threadId, reqs, SPACE] as const,
	);

/** 弹出或收起软键盘：视觉视口变矮，页面自己算出让位高度（lib/viewport.ts） */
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

const ui = (method: string, rest: object) => ({
	type: "extension_ui_request",
	id: `${method}-1`,
	method,
	...rest,
});
const ask = (questions: object[]) => ui("ask", { questions });
const LONG_ASK = { question: QUESTION, options: OPTIONS, multi: true };

/** 每种卡：挂在哪条线程、请求（不写就用 mock 自带的）、底栏里要够得着的按钮。 */
const CARDS: Record<
	string,
	{
		thread?: string;
		req?: object /** 先点它，按钮才出现 */;
		first?: string;
		button: string;
		pick?: boolean;
	}
> = {
	协调者的提问: {
		thread: SPACE,
		req: {
			id: "oqs_long",
			threadId: SPACE,
			spaceId: "spc_1",
			...LONG_ASK,
			createdAt: Date.now(),
			expiresAt: Date.now() + 86_400_000,
		},
		button: "提交",
		pick: true,
	},
	单题: { req: ask([{ id: "q1", ...LONG_ASK }]), button: "提交", pick: true },
	分步: {
		req: ask([
			{ id: "q1", ...LONG_ASK },
			{ id: "q2", ...LONG_ASK },
		]),
		button: "下一步",
		pick: true,
	},
	表单: { req: ui("form", { html: HTML }), button: "提交", pick: true },
	确认: {
		req: ui("confirm", { title: "继续吗？", message: LINES.join("\n") }),
		button: "是",
	},
	多行输入: {
		req: ui("editor", { title: LINES.join("\n"), prefill: "写好了" }),
		button: "提交",
	},
	单行输入: {
		req: ui("input", { title: LINES.join("\n"), allowEmpty: true }),
		button: "提交",
	},
	桌面请求: {
		req: ui("select", {
			title: `需要你操作桌面（登录）：${LINES.join("\n")}`,
			options: ["完成", "跳过"],
		}),
		button: "完成",
	},
	守门人: { thread: id("b011"), button: "拒绝" },
	工具审批: {
		req: ui("select", {
			title: `Allow tool: launch\n${LINES.join("\n")}`,
			options: ["Approve", "Approve launch for this session", "Deny"],
			approval: true,
		}),
		first: "看全文",
		button: "允许",
	},
	换配置: { button: "批准" },
};

/**
 * 按钮整个在卡片与可见区域里、中心那一点就是它，卡片标题也没被页头盖住；不满足时返回原因。
 * 不用 `click` 判断：它会先把按钮滚进来，看不出原来被裁掉。
 * 手机横屏又弹出键盘时放不下整张卡，标题跟着内容滚走（`titled` 为 false），按钮仍要一直看得见。
 */
const reachable = (button: Locator, titled = true) =>
	button.evaluate((el, titled) => {
		const kb = Number.parseFloat(
			getComputedStyle(document.documentElement).getPropertyValue("--kb-inset"),
		);
		const shown = (node: Element) => {
			const r = node.getBoundingClientRect();
			return node.contains(
				document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2),
			);
		};
		const card = el.closest("[role=dialog]");
		const title = card?.querySelector("h3");
		if (!card || !title) return "没有卡片";
		const r = el.getBoundingClientRect();
		const frame = card.getBoundingClientRect();
		if (
			r.top < frame.top ||
			r.bottom > Math.min(innerHeight - (kb || 0), frame.bottom) + 0.5 ||
			!shown(el)
		)
			return "按钮被裁掉或盖住";
		return !titled || shown(title) ? "" : "标题被盖住";
	}, titled);

for (const [
	name,
	{ thread = WORK, req, first, button, pick },
] of Object.entries(CARDS))
	test(`${name}：按钮一直看得见，内容自己滚`, async ({ page, isMobile }) => {
		await seed(page, thread, ...(req ? [req] : []));
		await page.goto(`/t/${thread}`);
		const card = page.getByTestId("dock-tray").getByRole("dialog");
		const go = card.getByRole("button", { name: button, exact: true });
		if (first) {
			const open = card.getByRole("button", { name: first, exact: true });
			await expect(open).toBeAttached();
			expect(await reachable(open), first).toBe("");
			await open.click();
		}
		await expect(go).toBeAttached();
		for (const height of isMobile ? [844] : [800, 500]) {
			await page.setViewportSize({ width: isMobile ? 390 : 1280, height });
			// 手机上再看键盘弹出时
			for (const kb of isMobile ? [0, 336] : [0]) {
				await keyboard(page, kb);
				await expect
					.poll(() => reachable(go), { message: `高 ${height}，键盘 ${kb}` })
					.toBe("");
			}
		}
		if (pick) await card.getByText("第 8 项：").click();
		expect(await reachable(go), "滚到底之后").toBe("");
		await go.click();
	});

test("守门人：窗口只有 340 高，拒绝、看全文和批准不用滚就够得着", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "视口由用例自己定");
	await page.setViewportSize({ width: 1280, height: 340 });
	await page.goto(`/t/${id("b011")}`);
	const card = page.getByTestId("dock-tray").getByRole("dialog");
	const check = (name: string) =>
		expect
			.poll(() => reachable(card.getByRole("button", { name, exact: true })))
			.toBe("");
	// 参数长，看过全文才出现「批准」
	await check("看全文");
	await card.getByRole("button", { name: "看全文" }).click();
	await check("拒绝");
	await check("批准");
});

/** 滚轮一格格往下滚，直到这一处整个露出来、点得到；滚不到就一直是 false */
const rollTo = async (page: Page, target: Locator, step = 40) => {
	let last = Number.NaN;
	for (let i = 0; i < 2400 / step; i++) {
		const [seen, y] = await target.evaluate((el) => {
			const r = el.getBoundingClientRect();
			const kb = Number.parseFloat(
				getComputedStyle(document.documentElement).getPropertyValue(
					"--kb-inset",
				),
			);
			const at = document.elementFromPoint(
				r.x + r.width / 2,
				r.y + r.height / 2,
			);
			// 折成两行时正中可能落在行距上，算在选项里
			const hit = (el.closest("label") ?? el).contains(at);
			return [r.bottom <= innerHeight - (kb || 0) + 1 && hit, r.y] as const;
		});
		if (seen) return true;
		// 里层滚到头了：浏览器要停一下才接着滚外层
		if (y === last) await page.waitForTimeout(600);
		last = y;
		await page.mouse.wheel(0, step);
		await page.waitForTimeout(30);
	}
	return false;
};

const EIGHT = {
	question:
		"下面这些改动里，哪几项要放进这一版？每一项都可以单独合、单独退，选中的会按顺序做完，没选的先记进待办。",
	options: Array.from({ length: 8 }, (_, i) => ({
		label: `第 ${i + 1} 项：把对话页的状态行和提问卡一起改`,
		description: "这一项前后端都要动，估计半天；不选就先记进待办。",
	})),
	multi: true,
};

/** 三段问题、六个带说明的选项 */
const SIX = {
	question: [
		"发版前还有几件事要定。它们互不影响，可以一起选，也可以只选一部分，没选的放到下一版。",
		"前三项已经写完并且测过，合进来当天就能用；后三项还差收尾，选了大约会晚半天到一天。",
		"拿不准的可以直接写想法，按你写的来安排，做完把结果和截图一起发来。",
	].join("\n\n"),
	options: Array.from({ length: 6 }, (_, i) => ({
		label: `第 ${i + 1} 项：改动连成一页`,
		description:
			"把一轮里改过的文件连成一页，从头滚到尾，不用一个个点开；大文件默认收起，点一下再展开。",
	})),
};
/** 协调者或 Bot 挂的提问卡 */
const owned = (threadId: string, q: object) => ({
	id: "oqs_six",
	threadId,
	...q,
	createdAt: Date.now(),
	expiresAt: Date.now() + 86_400_000,
});
/** 640×480 的纯色图 */
const PIXEL = readFileSync(new URL("./fixtures/tile.png", import.meta.url));

/** 视口（浏览器放大 150% 时按比例变小）、文字大小、软键盘高度 */
const ROOMS: Record<string, [number, number, number?, number?]> = {
	"窗口高 500": [1280, 500],
	"窗口高 600": [1280, 600],
	"窗口高 900": [1280, 900],
	"窗口高 600，文字 150%": [1280, 600, 1.5],
	"窗口高 500，放大 150%": [853, 333],
	手机竖屏: [390, 844],
	"手机竖屏，键盘弹出": [390, 844, 1, 336],
	手机横屏: [844, 390],
	"手机横屏，键盘弹出": [844, 390, 1, 190],
};

for (const [room, [width, height, scale = 1, kb = 0]] of Object.entries(ROOMS))
	test(`八个长选项（${room}）：每一项、自己写的输入框与提交都够得着`, async ({
		page,
		isMobile,
	}) => {
		test.skip(isMobile, "视口由用例自己定；手机 WebKit 不支持模拟滚轮");
		await page.setViewportSize({ width, height });
		await seed(
			page,
			SPACE,
			...[1, 2, 3].map((n) => ({
				id: `oqs_${n}`,
				threadId: SPACE,
				spaceId: "spc_1",
				...EIGHT,
				createdAt: Date.now(),
				expiresAt: Date.now() + 86_400_000,
			})),
		);
		await page.goto(`/t/${SPACE}`);
		const card = page.getByTestId("dock-tray").getByRole("dialog");
		await expect(card.getByText("第 8 项：")).toBeAttached();
		await page.evaluate(
			(k) =>
				document.documentElement.style.setProperty("--text-scale", String(k)),
			scale,
		);
		await keyboard(page, kb);
		const submit = card.getByRole("button", { name: "提交", exact: true });
		const flat = kb > 0 && height < 500;
		await expect.poll(() => reachable(submit, !flat)).toBe("");
		const box = await card.locator("[data-card-scroll]").boundingBox();
		if (!box) throw new Error("没有卡片");
		await page.mouse.move(box.x + box.width / 2, box.y + 12);
		for (let n = 1; n <= 8; n++) {
			expect(
				await rollTo(page, card.getByText(`第 ${n} 项：`), flat ? 12 : 40),
				`第 ${n} 项`,
			).toBe(true);
			expect(await reachable(submit, !flat), `滚到第 ${n} 项时的提交`).toBe("");
		}
		await card.getByText("第 8 项：").click();
		expect(
			await rollTo(page, card.getByRole("textbox"), flat ? 12 : 40),
			"输入框",
		).toBe(true);
		expect(await reachable(submit, !flat)).toBe("");
		// 滚到头不带着后面的对话走。对话停在最底下，只有往上才看得出来：带走了就不再贴底，也不会自己回来。
		// 量离底多远，不比两次的 scrollTop：正文晚一点量好高度时总高会变，贴着底 scrollTop 也跟着变
		if (!flat) {
			const talk = page.locator("[data-ask-keys]").first();
			const fromBottom = () =>
				talk.evaluate((el) =>
					Math.abs(el.scrollHeight - el.clientHeight - el.scrollTop),
				);
			expect(await talk.evaluate((el) => el.scrollTop)).toBeGreaterThan(400);
			await expect.poll(fromBottom, "滚之前贴着底").toBeLessThanOrEqual(1);
			for (let i = 0; i < 4; i++) {
				await page.mouse.wheel(0, -2000);
				await page.waitForTimeout(150);
			}
			await expect.poll(fromBottom, "滚之后还贴着底").toBeLessThanOrEqual(1);
		}
		await submit.click();
		await expect(card.getByText("第 8 项：")).toBeAttached();
		await expect(card.getByRole("checkbox", { checked: true })).toHaveCount(0);
	});

const approvals = Array.from({ length: 8 }, (_, i) =>
	ui("select", {
		id: `appr-${i + 1}`,
		title: `Allow tool: bash\nCommand: ${LINES.slice(0, 7).join("；")}；echo ${i + 1}`,
		options: ["Approve", "Approve bash for this session", "Deny"],
		approval: true,
	}),
);
for (const [room, [width, height, scale = 1, kb = 0]] of Object.entries(ROOMS))
	test(`八件审批一起等（${room}）：每一件都选得到，拒绝和批准都够得着`, async ({
		page,
		isMobile,
	}) => {
		test.skip(isMobile, "视口由用例自己定");
		await page.setViewportSize({ width, height });
		await seed(page, WORK, ...approvals);
		await page.goto(`/t/${WORK}`);
		if (scale !== 1)
			await page.evaluate((s) => {
				document.documentElement.style.setProperty("--text-scale", String(s));
			}, scale);
		await keyboard(page, kb);
		const queue = page.locator("[data-request-queue]");
		await expect(queue).toHaveAttribute("data-request-queue", "8");
		const bar = queue.getByRole("button", { name: /第 \d 件，共 8 件/ });
		const flat = kb > 0 && height < 500;
		for (const n of [8, 1]) {
			if (await bar.isVisible()) await bar.click();
			await queue.locator(`[data-queue-item="appr-${n}"]`).click();
			const card = queue.getByRole("dialog");
			await expect(card.getByText(`echo ${n}`)).toBeAttached();
			for (const name of ["拒绝", "运行"]) {
				const button = card.getByRole("button", { name, exact: true });
				if (flat) {
					// 队列条和标题占满了，按钮滚一格才出来；`trial`：中心点得到就行，不真的点
					await button.click({ trial: true });
					continue;
				}
				await expect
					.poll(() => reachable(button), {
						message: `第 ${n} 件：${name}`,
					})
					.toBe("");
			}
		}
	});

for (const [room, [width, height, scale = 1, kb = 0]] of Object.entries(ROOMS))
	test(`图片晚到，内容不变高（${room}）：提交不被顶出去，每一项仍够得着`, async ({
		page,
		isMobile,
	}) => {
		test.skip(isMobile, "视口由用例自己定；手机 WebKit 不支持模拟滚轮");
		let release = () => {};
		const held = new Promise<void>((done) => {
			release = done;
		});
		await page.route("https://img.test/**", async (route) => {
			await held;
			await route.fulfill({
				contentType: "image/svg+xml",
				body: '<svg xmlns="http://www.w3.org/2000/svg" width="640" height="480"><rect width="640" height="480" fill="teal"/></svg>',
			});
		});
		const shot = (name: string) => `![${name}](https://img.test/${name}.svg)`;
		await page.setViewportSize({ width, height });
		await seed(
			page,
			WORK,
			ask([
				{
					id: "q1",
					...EIGHT,
					question: `${EIGHT.question}\n\n${shot("题图")}`,
					options: EIGHT.options.map((o, i) =>
						i === 0 || i === 7
							? { ...o, label: `${o.label} ${shot(`图${i + 1}`)}` }
							: o,
					),
				},
			]),
		);
		await page.goto(`/t/${WORK}`);
		const card = page.getByTestId("dock-tray").getByRole("dialog");
		await expect(card.getByText("第 8 项：")).toBeAttached();
		await page.evaluate(
			(k) =>
				document.documentElement.style.setProperty("--text-scale", String(k)),
			scale,
		);
		await keyboard(page, kb);
		const submit = card.getByRole("button", { name: "提交", exact: true });
		const flat = kb > 0 && height < 500;
		await expect.poll(() => reachable(submit, !flat)).toBe("");
		const scroll = card.locator("[data-card-scroll]");
		const tall = () => scroll.evaluate((el) => el.scrollHeight);
		const before = await tall();
		release();
		await expect
			.poll(() =>
				card
					.locator("img[src^='https://img.test/']")
					.evaluateAll((all) =>
						all.map((el) => (el as HTMLImageElement).naturalWidth),
					),
			)
			.toEqual([640, 640, 640]);
		// 载入前留好了位置：选项不挪，手指下面不会换成别的
		expect(await tall()).toBe(before);
		expect(await reachable(submit, !flat)).toBe("");
		const box = await scroll.boundingBox();
		if (!box) throw new Error("没有卡片");
		await page.mouse.move(box.x + box.width / 2, box.y + 12);
		for (const n of [1, 4, 8]) {
			expect(
				await rollTo(page, card.getByText(`第 ${n} 项：`), flat ? 12 : 40),
				`第 ${n} 项`,
			).toBe(true);
			expect(await reachable(submit, !flat), `滚到第 ${n} 项时的提交`).toBe("");
		}
		await card.getByText("第 8 项：").click();
		await expect(card.getByRole("checkbox", { checked: true })).toHaveCount(1);
		expect(
			await rollTo(page, card.getByRole("textbox"), flat ? 12 : 40),
			"输入框",
		).toBe(true);
		expect(await reachable(submit, !flat)).toBe("");
	});

test("数字键选中露在外面的选项时，它自己滚进来", async ({ page, isMobile }) => {
	test.skip(isMobile, "触屏没有数字键");
	await page.setViewportSize({ width: 1280, height: 500 });
	await seed(page, WORK, ask([{ id: "q1", ...EIGHT }]));
	await page.goto(`/t/${WORK}`);
	const card = page.getByTestId("dock-tray").getByRole("dialog");
	const last = card.getByText("第 8 项：");
	await expect(last).toBeAttached();
	await page.getByTestId("dock-tray").locator("textarea").last().click();
	// 卡片刚出现的一小会儿不接数字
	await page.waitForTimeout(600);
	await page.keyboard.press("8");
	await expect(card.getByRole("checkbox", { checked: true })).toHaveCount(1);
	await expect(last).toBeInViewport({ ratio: 1 });
});

test("收件箱：指针停在长选项上，整页照常往下滚", async ({ page, isMobile }) => {
	test.skip(isMobile, "手机 WebKit 不支持模拟滚轮");
	await page.setViewportSize({ width: 1280, height: 600 });
	await seed(
		page,
		id("b010"),
		ui("select", {
			title: EIGHT.question,
			options: Array.from({ length: 14 }, (_, i) => `第 ${i + 1} 项`),
		}),
	);
	await page.goto("/inbox");
	const card = page.locator("[data-ask-card]", {
		has: page.getByText("第 14 项", { exact: true }),
	});
	const first = card.getByText("第 1 项", { exact: true });
	await first.hover();
	expect(await rollTo(page, card.getByText("第 14 项", { exact: true }))).toBe(
		true,
	);
});

test("地方很小时：命令菜单不被裁；写长的草稿清掉后卡片放回来", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "视口由用例自己定");
	await page.setViewportSize({ width: 1280, height: 440 });
	await seed(page, WORK, ask([{ id: "q1", ...EIGHT }]));
	await page.goto(`/t/${WORK}`);
	const tray = page.getByTestId("dock-tray");
	const submit = tray
		.getByRole("dialog")
		.getByRole("button", { name: "提交", exact: true });
	await expect.poll(() => reachable(submit)).toBe("");
	const input = tray.locator("textarea").last();
	await input.fill(Array.from({ length: 12 }, () => "一行").join("\n"));
	await expect(tray).toHaveAttribute("data-cramped", "");
	await input.fill("");
	await expect(tray).not.toHaveAttribute("data-cramped", "");
	await expect.poll(() => reachable(submit)).toBe("");

	await page.setViewportSize({ width: 1280, height: 330 });
	await expect(tray).toHaveAttribute("data-cramped", "");
	await input.fill("/");
	const option = tray
		.locator("[data-dock-menu]")
		.getByRole("option", { name: "/queue" });
	await expect
		.poll(() =>
			option.evaluate((el) => {
				const r = el.getBoundingClientRect();
				const at = document.elementFromPoint(r.x + r.width / 2, r.y + 4);
				return r.bottom <= innerHeight && el.contains(at);
			}),
		)
		.toBe(true);
});

/** 选项全带图时并排成格：图片晚到，格子一起变高 */
for (const [who, thread] of [
	["工作线程", WORK],
	["Bot 的提问", id("b041")],
] as const)
	for (const [room, [width, height, scale = 1, kb = 0]] of Object.entries(
		ROOMS,
	))
		test(`${who}，选项带图并排（${room}）：最后一项、自己写的输入框与提交都够得着`, async ({
			page,
			isMobile,
		}) => {
			test.skip(isMobile, "视口由用例自己定；手机 WebKit 不支持模拟滚轮");
			let release = () => {};
			const held = new Promise<void>((done) => {
				release = done;
			});
			await page.route(/img\.test|\/assistant\/files\/afl_/, async (route) => {
				await held;
				await route.fulfill({
					contentType: "image/png",
					body: PIXEL,
				});
			});
			const own = thread !== WORK;
			// Bot 与协调者的卡只显示文件库里的图片
			const src = (n: number) =>
				own
					? `<~/library/threads/${thread}/afl_${String(n).padStart(26, "0")}/p.png>`
					: `https://img.test/${n}.png`;
			const q = {
				question: SIX.question,
				options: SIX.options.map((o, i) => ({
					...o,
					label: `${o.label} ![图 ${i + 1}](${src(i + 1)})`,
				})),
				multi: false,
			};
			await page.setViewportSize({ width, height });
			await seed(
				page,
				thread,
				own ? owned(thread, q) : ask([{ id: "q1", ...q }]),
			);
			await page.goto(`/t/${thread}`);
			const card = page.getByTestId("dock-tray").getByRole("dialog");
			await expect(card.locator("[data-ask-tiles]")).toBeAttached();
			await page.evaluate(
				(k) =>
					document.documentElement.style.setProperty("--text-scale", String(k)),
				scale,
			);
			await keyboard(page, kb);
			const submit = card.getByRole("button", { name: "提交", exact: true });
			const flat = kb > 0 && height < 500;
			await expect.poll(() => reachable(submit, !flat)).toBe("");
			release();
			const box = await card.locator("[data-card-scroll]").boundingBox();
			if (!box) throw new Error("没有卡片");
			await page.mouse.move(box.x + box.width / 2, box.y + 12);
			for (let n = 1; n <= 6; n++) {
				expect(
					await rollTo(page, card.getByText(`第 ${n} 项：`), flat ? 12 : 40),
					`第 ${n} 项`,
				).toBe(true);
				expect(await reachable(submit, !flat), `滚到第 ${n} 项时的提交`).toBe(
					"",
				);
			}
			await card.getByText("第 6 项：").click();
			await expect(card.getByRole("radio", { checked: true })).toHaveCount(1);
			// 图片懒加载，滚到了才取，取到了又把后面的往下推
			await expect
				.poll(async () => {
					await page.mouse.wheel(0, 40);
					return card
						.getByRole("img", { name: "图 6" })
						.evaluate((el) => (el as HTMLImageElement).naturalWidth);
				})
				.toBeGreaterThan(0);
			expect(
				await rollTo(page, card.getByRole("textbox"), flat ? 12 : 40),
				"输入框",
			).toBe(true);
			expect(await reachable(submit, !flat)).toBe("");
		});

for (const [who, thread] of [
	["工作线程", WORK],
	["表单", WORK],
	["协调者", SPACE],
	["Bot 的提问", id("b041")],
] as const)
	for (const room of ["窗口高 500，放大 150%", "窗口高 400，文字 150%"])
		test(`${who}（${room}）：卡片滚到头接着滚，标题和提交都还在，输入框露出来`, async ({
			page,
			isMobile,
		}) => {
			test.skip(isMobile, "视口由用例自己定；手机 WebKit 不支持模拟滚轮");
			const [width, height, scale] = room.startsWith("窗口高 500")
				? [853, 333, 1]
				: [1280, 400, 1.5];
			await page.setViewportSize({ width, height });
			await seed(
				page,
				thread,
				who === "表单"
					? ui("form", { html: HTML })
					: thread === WORK
						? ask([{ id: "q1", ...SIX, multi: false }])
						: owned(thread, { ...SIX, multi: false }),
			);
			await page.goto(`/t/${thread}`);
			const tray = page.getByTestId("dock-tray");
			const card = tray.getByRole("dialog");
			await expect(card.getByText("第 6 项：")).toBeAttached();
			await page.evaluate(
				(k) =>
					document.documentElement.style.setProperty("--text-scale", String(k)),
				scale,
			);
			// 只有整块能滚的时候才有这回事
			await expect(tray).toHaveAttribute("data-cramped", "");
			await expect(tray).not.toHaveAttribute("data-flat", "");
			const submit = card.getByRole("button", { name: "提交", exact: true });
			await expect.poll(() => reachable(submit)).toBe("");
			const box = await card.locator("[data-card-scroll]").boundingBox();
			if (!box) throw new Error("没有卡片");
			await page.mouse.move(box.x + box.width / 2, box.y + 12);
			const left = () =>
				tray
					.locator("> .dock-body")
					.evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop);
			expect(await left(), "外面没有可滚的").toBeGreaterThan(40);
			await expect
				.poll(
					async () => {
						await page.mouse.wheel(0, 120);
						return left();
					},
					{ timeout: 30_000 },
				)
				.toBeLessThanOrEqual(1);
			await expect.poll(() => reachable(submit)).toBe("");
			await expect(page.getByRole("textbox", { name: "消息" })).toBeInViewport({
				ratio: 0.9,
			});
			// 底下的选项不能从标题栏透上来
			const head = card.locator("[data-card-head]");
			// 标题栏和卡片其余部分是同一张纸
			const paper = await tray.evaluate((el) => {
				const face = getComputedStyle(el, "::before");
				return `${face.backgroundColor} ${face.backdropFilter || "none"}`;
			});
			expect(paper).toBe(
				`${await head.evaluate((el) => getComputedStyle(el).backgroundColor)} none`,
			);
			// 贴住的标题栏垫在鼠标底下时，接着拨照样滚选项
			const list = card.locator("[data-card-scroll]");
			await list.evaluate((el) => {
				el.scrollTop = 0;
			});
			const at = await head.boundingBox();
			if (!at) throw new Error("没有标题栏");
			await page.mouse.move(at.x + at.width / 2, at.y + at.height / 2);
			await page.mouse.wheel(0, 40);
			await expect
				.poll(() => list.evaluate((el) => el.scrollTop))
				.toBeGreaterThan(20);
			expect(
				await head.evaluate((el) => getComputedStyle(el).backgroundColor),
			).toMatch(/^(?!.*(\/|rgba|transparent))/);
			if (who === "工作线程")
				await head.getByRole("button", { name: "忽略" }).click({ trial: true });
		});

/** 整块从头滚到底，每 4px 看一次：露在外面的按钮有没有被标题栏盖住 */
const coveredByHead = (tray: Locator) =>
	tray.locator("> .dock-body").evaluate(async (el) => {
		const bad: string[] = [];
		let seen = 0;
		const view = el.getBoundingClientRect();
		for (let y = 0; y <= el.scrollHeight - el.clientHeight; y += 4) {
			el.scrollTop = y;
			await new Promise((done) => requestAnimationFrame(done));
			for (const b of el.querySelectorAll("[role=dialog] button")) {
				if (b.closest("[data-card-scroll], [data-card-head]")) continue;
				const r = b.getBoundingClientRect();
				if (r.height < 20 || r.top < view.top || r.bottom > view.bottom)
					continue;
				seen++;
				const at = document.elementFromPoint(
					r.x + r.width / 2,
					r.y + r.height / 2,
				);
				if (at?.closest("[data-card-head]")) bad.push(`${y} ${b.textContent}`);
				// 叠上时按钮那一栏要有底，标题不从下面透上来；没叠上时不垫
				const card = b.closest("[role=dialog]");
				const head = card?.querySelector("[data-card-head]");
				const foot = card?.querySelector("[data-card-scroll] ~ *");
				if (!head || !foot) continue;
				const gap =
					foot.getBoundingClientRect().top -
					head.getBoundingClientRect().bottom;
				const clear =
					getComputedStyle(foot).backgroundColor === "rgba(0, 0, 0, 0)";
				if (Math.abs(gap) > 1 && gap < 0 === clear)
					bad.push(`${y} ${b.textContent}：${clear ? "没" : "多"}垫底`);
			}
		}
		if (seen === 0 || el.scrollTop < 40) throw new Error("没滚起来，等于没测");
		return bad;
	});

test("几张卡一起整块滚：标题栏不盖住要滚出去的按钮", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "视口由用例自己定；手机 WebKit 不支持模拟滚轮");
	await page.setViewportSize({ width: 853, height: 333 });
	const thread = id("b011");
	await seed(page, thread, owned(thread, SIX));
	await page.goto(`/t/${thread}`);
	const tray = page.getByTestId("dock-tray");
	await expect(tray.getByRole("dialog")).toHaveCount(2);
	await expect(tray).toHaveAttribute("data-cramped", "");
	await expect(tray).not.toHaveAttribute("data-flat", "");
	expect(await coveredByHead(tray)).toEqual([]);
});

test("审批的按钮排成几行、草稿又长：整块滚时标题栏一行都不盖", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "视口由用例自己定；手机 WebKit 不支持模拟滚轮");
	await page.setViewportSize({ width: 853, height: 333 });
	await seed(
		page,
		WORK,
		ui("select", {
			title: `Allow tool: read\nTarget: src\n${LINES.slice(0, 4).join("\n")}`,
			options: ["Approve", "Always Approve", "Approve Once", "Deny"],
		}),
	);
	await page.goto(`/t/${WORK}`);
	const tray = page.getByTestId("dock-tray");
	const card = tray.getByRole("dialog");
	const more = card.getByRole("button", { name: "更多", exact: true });
	/** 展开或收起「更多」，不滚动；卡片刚出现的一小会儿不接点击，防误触 */
	const list = (open: boolean) =>
		expect(async () => {
			if ((await more.getAttribute("aria-expanded")) !== String(open))
				await more.evaluate((el) => (el as HTMLElement).click());
			await expect(more).toHaveAttribute("aria-expanded", String(open), {
				timeout: 300,
			});
		}).toPass();
	await list(true);
	await page
		.getByRole("textbox", { name: "消息" })
		.fill(LINES.slice(0, 12).join("\n"));
	await expect(tray).toHaveAttribute("data-cramped", "");
	expect(await coveredByHead(tray)).toEqual([]);

	// 停在原处展开、收起，没有滚动：一行按钮刚好没碰到标题，点「更多」长高叠上去就垫底，收起再撤掉
	const foot = card.locator("[data-card-scroll] ~ *").first();
	const padded = () =>
		foot.evaluate(
			(el) => getComputedStyle(el).backgroundColor !== "rgba(0, 0, 0, 0)",
		);
	await list(false);
	await tray.locator("> .dock-body").evaluate((el) => {
		el.scrollTop = 0;
		const top = el.querySelector("[data-card-scroll] ~ *");
		const head = el.querySelector("[data-card-head]");
		if (!top || !head) throw new Error("没有卡片");
		el.scrollTop =
			top.getBoundingClientRect().top - head.getBoundingClientRect().bottom - 8;
	});
	await expect.poll(padded).toBe(false);
	await list(true);
	await expect.poll(padded).toBe(true);
	await list(false);
	await expect.poll(padded).toBe(false);
	// 窗口矮一点，卡片跟着矮，按钮也会叠上去；同样没有滚动
	await page.setViewportSize({ width: 853, height: 313 });
	await expect.poll(padded).toBe(true);
	await page.setViewportSize({ width: 853, height: 333 });
	await expect.poll(padded).toBe(false);
});

/** 整块滚下去着：标题栏贴在上沿就有底；没滚就没有 */
const headBacked = (tray: Locator) =>
	tray.evaluate((el) => {
		const body = el.querySelector(":scope > .dock-body");
		const head = el.querySelector("[data-card-head]");
		if (!body || !head) return "没有卡片";
		const clear = getComputedStyle(head).backgroundColor === "rgba(0, 0, 0, 0)";
		return `${body.scrollTop > 0 ? "滚着" : "没滚"}，${clear ? "没底" : "有底"}`;
	});

test("几张卡整块滚下去着，答掉一张：留下的标题栏照样有底", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "视口由用例自己定；手机 WebKit 不支持模拟滚轮");
	await page.setViewportSize({ width: 853, height: 333 });
	const thread = id("b011");
	await seed(page, thread, owned(thread, SIX));
	await page.goto(`/t/${thread}`);
	const tray = page.getByTestId("dock-tray");
	await expect(tray.getByRole("dialog")).toHaveCount(2);
	// 草稿撑着，答掉一张后还得整块滚
	await page
		.getByRole("textbox", { name: "消息" })
		.fill(LINES.slice(0, 12).join("\n"));
	await expect(tray).toHaveAttribute("data-cramped", "");
	await tray.locator("> .dock-body").evaluate((el) => {
		el.scrollTop = 60;
	});
	await expect.poll(() => headBacked(tray)).toBe("滚着，有底");
	await tray
		.getByRole("dialog")
		.filter({ hasText: "第 6 项：" })
		.getByRole("button", { name: "不用答了" })
		.evaluate((el) => (el as HTMLElement).click());
	await expect(tray.getByRole("dialog")).toHaveCount(1);
	await page.waitForTimeout(300);
	expect(await headBacked(tray)).toBe("滚着，有底");
});

/** 卡片上面露出的对话有多高 */
const talkShown = (page: Page) =>
	page.evaluate(() => {
		const talk = document.querySelector("[data-ask-keys]");
		const tray = document.querySelector("[data-testid=dock-tray]");
		if (!talk || !tray) return 0;
		return (
			tray.getBoundingClientRect().top -
			talk.getBoundingClientRect().top -
			Number.parseFloat(getComputedStyle(talk).scrollPaddingTop)
		);
	});

/** 四种对话；最后一个还有一件审批一起等着（mock 自带） */
const TALKS: Record<
	string,
	{ thread: string; multi: boolean; gate?: boolean }
> = {
	协调者: { thread: SPACE, multi: true },
	"Bot 主对话": { thread: id("b041"), multi: false },
	"Bot 旁支对话": { thread: id("b042"), multi: true },
	工作线程: { thread: WORK, multi: false },
	"Bot 主对话，还有一件审批": { thread: id("b011"), multi: true, gate: true },
};
/** 审批卡和提问卡同时在，它的按钮也点得到 */
const gateReachable = async (tray: Locator) => {
	await expect(tray.getByRole("dialog")).toHaveCount(2);
	const gate = tray.getByRole("dialog", { name: "要你批准" });
	for (const name of ["拒绝", "看全文"])
		await expect
			.poll(() => reachable(gate.getByRole("button", { name, exact: true })), {
				message: `审批：${name}`,
			})
			.toBe("");
};
for (const [who, { thread, multi, gate }] of Object.entries(TALKS))
	for (const height of [500, 600, 800])
		test(`${who}（窗口高 ${height}）：卡片上面露着对话，往上翻时让开，点「去回答」放回来`, async ({
			page,
			isMobile,
		}) => {
			test.skip(isMobile, "触屏另有用例");
			await page.setViewportSize({ width: 1280, height });
			const q = { ...SIX, multi };
			await seed(
				page,
				thread,
				thread === WORK ? ask([{ id: "q1", ...q }]) : owned(thread, q),
			);
			await page.goto(`/t/${thread}`);
			const tray = page.getByTestId("dock-tray");
			const card = tray.getByRole("dialog").filter({ hasText: "第 6 项：" });
			await expect(card).toBeAttached();
			await expect.poll(() => talkShown(page)).toBeGreaterThan(30);
			if (gate) await gateReachable(tray);
			// 上面还有一张时，这张至少露着标题；窗口矮就滚过去
			const title = card.getByRole("heading").first();
			expect(await reachable(title)).toBe("");
			const dock = await tray.boundingBox();
			if (!dock) throw new Error("没有输入坞");
			await page.mouse.move(dock.x + dock.width / 2, dock.y + 12);
			expect(
				await rollTo(page, card.getByRole("button", { name: "提交" })),
				"提交",
			).toBe(true);
			const box = await card.locator("[data-card-scroll]").boundingBox();
			if (!box) throw new Error("没有卡片");
			await page.mouse.move(box.x + box.width / 2, box.y + 12);
			expect(await rollTo(page, card.getByText("第 6 项：")), "第 6 项").toBe(
				true,
			);
			await card.getByText("第 6 项：").click();
			// 焦点在卡里时不收，先点回对话
			const talk = page.locator("[data-ask-keys]").first();
			const top = await tray.boundingBox();
			if (!top) throw new Error("没有输入坞");
			await page.mouse.click(top.x + 4, top.y - 14);
			await page.mouse.move(top.x + top.width / 2, top.y - 14);
			// 看画面本身走了多少：上面的图片这时才加载，scrollTop 会跟着补，数字不一定变小
			const look = () =>
				talk.evaluate((el) => {
					const rows = [...el.querySelectorAll<HTMLElement>("[data-index]")];
					const last = rows.reduce((a, b) =>
						Number(b.dataset.index) > Number(a.dataset.index) ? b : a,
					);
					return {
						last: last.getBoundingClientRect().top,
						atTop: el.scrollTop <= 1,
					};
				});
			const before = (await look()).last;
			let turned = 0;
			// 像人一样接着拨，收起为止：机器忙时单独一格可能迟到，不算在翻
			await expect
				.poll(async () => {
					await page.mouse.wheel(0, -80);
					turned += 80;
					return tray.getAttribute("data-cards");
				})
				.toBe("folded");
			await expect(card).toBeHidden();
			// 翻多少走多少；对话短，翻到最顶上就没得走了
			await expect
				.poll(async () => {
					const { last, atTop } = await look();
					const moved = last - before;
					if (moved > turned + 2) return `多走了 ${moved - turned}`;
					if (moved >= turned - 2 || (atTop && moved > 0)) return "";
					return `拨了 ${turned}，只走了 ${moved}`;
				})
				.toBe("");
			await expect.poll(() => talkShown(page)).toBeGreaterThan(height * 0.4);
			await tray.getByRole("button", { name: "去回答" }).click();
			await expect(card).toBeVisible();
			await expect(
				card.getByRole(multi ? "checkbox" : "radio", { checked: true }),
			).toHaveCount(1);
		});

for (const [who, { thread, multi, gate }] of Object.entries(TALKS))
	test(`触屏，${who}：手指在卡里滑到最后一项，对话不跟着走；在对话上滑，卡片让开`, async ({
		page,
		isMobile,
		browserName,
	}) => {
		test.skip(!isMobile || browserName !== "chromium", "只有它能模拟手指");
		const q = { ...SIX, multi };
		await seed(
			page,
			thread,
			thread === WORK ? ask([{ id: "q1", ...q }]) : owned(thread, q),
		);
		await page.goto(`/t/${thread}`);
		const tray = page.getByTestId("dock-tray");
		const card = tray.getByRole("dialog").filter({ hasText: "第 6 项：" });
		await expect(card).toBeAttached();
		await expect.poll(() => talkShown(page)).toBeGreaterThan(60);
		if (gate) await gateReachable(tray);
		const cdp = await page.context().newCDPSession(page);
		const swipe = async (x: number, y: number, dy: number) => {
			const at = (to: number) => [{ x, y: to }];
			await cdp.send("Input.dispatchTouchEvent", {
				type: "touchStart",
				touchPoints: at(y),
			});
			for (let i = 1; i <= 10; i++) {
				await cdp.send("Input.dispatchTouchEvent", {
					type: "touchMove",
					touchPoints: at(y + (dy * i) / 10),
				});
				await page.waitForTimeout(16);
			}
			await cdp.send("Input.dispatchTouchEvent", {
				type: "touchEnd",
				touchPoints: [],
			});
		};
		const talk = page.locator("[data-ask-keys]").first();
		const fromBottom = () =>
			talk.evaluate((el) =>
				Math.abs(el.scrollHeight - el.clientHeight - el.scrollTop),
			);
		await expect.poll(fromBottom).toBeLessThanOrEqual(1);
		const box = await card.locator("[data-card-scroll]").boundingBox();
		if (!box) throw new Error("没有卡片");
		const x = box.x + box.width / 2;
		for (let i = 0; i < 12; i++) {
			await swipe(x, box.y + box.height - 20, 40 - box.height);
			await page.waitForTimeout(120);
		}
		expect(await rollTo(page, card.getByText("第 6 项：")), "第 6 项").toBe(
			true,
		);
		await expect.poll(fromBottom, "卡里滑到头").toBeLessThanOrEqual(1);
		await expect
			.poll(() => reachable(card.getByRole("button", { name: "提交" })))
			.toBe("");
		const top = (await tray.boundingBox())?.y ?? 0;
		await swipe(x, top - 45, 240);
		await expect(card).toBeHidden();
		await expect.poll(fromBottom).toBeGreaterThan(60);
		// 等惯性停下，否则一放回来又被当成往上翻
		let still = Number.NaN;
		await expect
			.poll(async () => {
				const was = still;
				still = await talk.evaluate((el) => el.scrollTop);
				return still === was;
			})
			.toBe(true);
		await tray.getByRole("button", { name: "去回答" }).click();
		await expect(card).toBeVisible();
	});

for (const [room, [width, height, scale = 1, kb = 0]] of Object.entries({
	...ROOMS,
	// 刚好凑得出两张卡和凑不出的两边
	"窗口高 640": [1280, 640],
	"窗口高 680": [1280, 680],
	"手机竖屏，文字 150%，键盘弹出": [390, 844, 1.5, 336],
}))
	test(`审批和提问一起等（${room}）：两张卡的按钮都够得着，对话没被挤没`, async ({
		page,
		isMobile,
	}) => {
		test.skip(isMobile, "视口由用例自己定；手机 WebKit 不支持模拟滚轮");
		const thread = id("b011");
		await page.setViewportSize({ width, height });
		await seed(page, thread, owned(thread, { ...SIX, multi: true }));
		await page.goto(`/t/${thread}`);
		const tray = page.getByTestId("dock-tray");
		const card = tray.getByRole("dialog").filter({ hasText: "第 6 项：" });
		await expect(card).toBeAttached();
		await page.evaluate(
			(k) =>
				document.documentElement.style.setProperty("--text-scale", String(k)),
			scale,
		);
		await keyboard(page, kb);
		await expect(tray.getByRole("dialog")).toHaveCount(2);
		// 手机横屏、键盘弹出、字大时本来就不剩多少，先给卡片
		if ((height - kb) / scale >= 400)
			await expect.poll(() => talkShown(page)).toBeGreaterThan(40 * scale);
		const dock = await tray.boundingBox();
		if (!dock) throw new Error("没有输入坞");
		await page.mouse.move(dock.x + dock.width / 2, dock.y + 12);
		const gate = tray.getByRole("dialog", { name: "要你批准" });
		for (const name of ["拒绝", "看全文"])
			expect(
				await rollTo(page, gate.getByRole("button", { name, exact: true })),
				`审批：${name}`,
			).toBe(true);
		expect(
			await rollTo(page, card.getByRole("button", { name: "提交" })),
			"提交",
		).toBe(true);
	});

test("手机横屏弹出键盘时往上翻：卡片收起后不留空白，输入框看得见", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "视口由用例自己定");
	await page.setViewportSize({ width: 844, height: 390 });
	await seed(page, WORK, ask([{ id: "q1", ...SIX, multi: true }]));
	await page.goto(`/t/${WORK}`);
	const tray = page.getByTestId("dock-tray");
	const card = tray.getByRole("dialog");
	await expect(card.getByText("第 6 项：")).toBeAttached();
	const field = tray.locator("[data-composer] textarea");
	await field.focus();
	await keyboard(page, 190);
	await expect(tray).toHaveAttribute("data-flat", "");
	const body = tray.locator(".dock-body");
	await body.evaluate((el) => el.scrollTo(0, el.scrollHeight));
	const box = await tray.boundingBox();
	if (!box) throw new Error("没有输入坞");
	await page.mouse.move(box.x + box.width / 2, box.y - 12);
	await expect
		.poll(async () => {
			await page.mouse.wheel(0, -80);
			return tray.getAttribute("data-cards");
		})
		.toBe("folded");
	await expect
		.poll(() =>
			tray.evaluate((el) => {
				const text = el.querySelector("[data-composer] textarea");
				const inner = el.querySelector(".dock-body");
				if (!text || !inner) return "没有输入框";
				const r = text.getBoundingClientRect();
				const at = document.elementFromPoint(
					r.x + r.width / 2,
					r.y + r.height / 2,
				);
				if (at !== text) return "输入框不在可见区";
				return inner.scrollHeight - inner.clientHeight > 80
					? "下面留着大段空白"
					: "";
			}),
		)
		.toBe("");
});

const STILL = {
	"高风险，旁边有「本会话都允许」": {
		title:
			"Allow tool: write\nReason: Restricted folder: ~/keys\nPath: ~/keys/deploy.env\nContent:\nTOKEN=1",
		options: ["Approve", "Approve write for this session", "Deny"],
	},
	命中危险命令规则: {
		title:
			"Allow tool: bash\nReason: Critical pattern detected\nCommand: rm -rf ~/build",
		options: ["Approve", "Deny"],
	},
	几种范围: {
		title: "Allow tool: bash\nCommand: bun run test",
		options: [
			"Approve Once",
			"Approve bash for this session",
			"Always Approve",
			"Deny",
		],
	},
};
for (const [what, rest] of Object.entries(STILL))
	for (const [language, scale] of [
		["zh-CN", 1],
		["zh-CN", 1.5],
		["en", 1],
		["en", 1.5],
	] as const)
		test(`审批点第一下，按钮都不挪（${what}，${language}，文字 ${scale * 100}%）`, async ({
			page,
		}) => {
			await seed(page, WORK, { ...ui("select", rest), approval: true });
			// 字号要在页面排版之前就定下，跟主人在设置里调大的一样
			await page.addInitScript(
				([l, k]) => {
					localStorage.setItem("oryn.language", l);
					// 只留这一件：排着别的时卡头会多一截，和这里量的无关
					localStorage.removeItem("oryn.mock.resize");
					const sheet = new CSSStyleSheet();
					sheet.replaceSync(`html { --text-scale: ${k} !important }`);
					document.adoptedStyleSheets = [sheet];
				},
				[language, scale] as const,
			);
			await page.goto(`/t/${WORK}`);
			const card = page.getByTestId("dock-tray").getByRole("dialog");
			const row = card.locator(
				"[data-approval-step] button:not([data-approval-scope] button)",
			);
			// 按下去所有按钮都会缩到 98% 再弹回：等这段放完再量，只看位置
			const boxes = () =>
				row.evaluateAll(async (all) => {
					for (;;) {
						const moving = all.flatMap((b) => b.getAnimations());
						if (moving.length === 0) break;
						await Promise.allSettled(moving.map((a) => a.finished));
					}
					return all.map((b) => {
						const r = b.getBoundingClientRect();
						return [r.x, r.y, r.width, r.height].map(
							(n) => Math.round(n * 2) / 2,
						);
					});
				});
			const inside = () =>
				row.evaluateAll((all) =>
					all.every((b) => {
						const r = b.getBoundingClientRect();
						const c = b.closest("[role=dialog]")?.getBoundingClientRect();
						// 字有没有伸出按钮
						const range = document.createRange();
						range.selectNodeContents(b);
						const text = range.getBoundingClientRect();
						return (
							c !== undefined &&
							r.left >= c.left &&
							r.right <= c.right &&
							text.left >= r.left &&
							text.right <= r.right &&
							text.top >= r.top - 1 &&
							text.bottom <= r.bottom + 1
						);
					}),
				);
			await expect(row.first()).toHaveText(language === "en" ? "Deny" : "拒绝");
			await expect(row.first()).toHaveCSS("font-size", `${13 * scale}px`);
			// 刚打开时页面还在排，卡片也不接点击：等按钮停稳、整行都在屏幕里再量
			let before: number[][] = [];
			await expect
				.poll(
					async () => {
						const last = before;
						before = await boxes();
						return (
							JSON.stringify(last) === JSON.stringify(before) &&
							before.every(
								([, y = 0, , h = 0]) =>
									y + h <= (page.viewportSize()?.height ?? 0),
							)
						);
					},
					{ intervals: [500], timeout: 8000 },
				)
				.toBe(true);
			expect(await inside()).toBe(true);
			const count = await row.count();
			let tried = 0;
			// 除了「拒绝」「说明原因」，每个都点第一下看一遍
			for (let i = 2; i < count; i++) {
				const wide = (await row.nth(i).getAttribute("aria-expanded")) !== null;
				if (!wide && !(await row.nth(i).locator("[aria-hidden=true]").count()))
					continue; // 点一次就批的
				await row.nth(i).click();
				tried++;
				expect(await boxes()).toEqual(before);
				if (wide) {
					const first = card.locator("[data-approval-scope] button").first();
					const was = await first.boundingBox();
					await first.click();
					await expect(first).toHaveAccessibleName(
						language === "en" ? /^Tap again to / : /^再点一次，/,
					);
					expect(await first.boundingBox()).toEqual(was);
					expect(await boxes()).toEqual(before);
				}
				await page.waitForTimeout(250);
				expect(await boxes()).toEqual(before);
				expect(await inside()).toBe(true);
			}
			expect(tried).toBe(
				what === "命中危险命令规则" || what === "几种范围" ? 1 : 2,
			);
			await expect(card).toBeVisible();
		});
