/**
 * 待答卡片的提交按钮一直看得见、点得到：选项再多、问题再长、窗口再矮，都只有中间的内容滚动。
 * WebKit 与 Chromium 都跑（playwright.regress.config.ts）：`fieldset` 作弹性容器时限高的行为两边不同。
 */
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
					if (pending.length === 0) return;
					if (to === space)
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
 */
const reachable = (button: Locator) =>
	button.evaluate((el) => {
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
		return shown(title) ? "" : "标题被盖住";
	});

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
	await check("批准…");
});

/** 滚轮一格格往下滚，直到这一处整个露出来、点得到；滚不到就一直是 false */
const rollTo = async (page: Page, target: Locator) => {
	for (let i = 0; i < 60; i++) {
		const seen = await target.evaluate((el) => {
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
			return r.bottom <= innerHeight - (kb || 0) + 1 && hit;
		});
		if (seen) return true;
		await page.mouse.wheel(0, 40);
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
		// 横屏又弹出键盘时放不下整张卡，提交跟着内容滚
		if (!flat) await expect.poll(() => reachable(submit)).toBe("");
		const box = await card.locator("[data-card-scroll]").boundingBox();
		if (!box) throw new Error("没有卡片");
		await page.mouse.move(box.x + box.width / 2, box.y + 12);
		for (let n = 1; n <= 8; n++)
			expect(
				await rollTo(page, card.getByText(`第 ${n} 项：`)),
				`第 ${n} 项`,
			).toBe(true);
		await card.getByText("第 8 项：").click();
		expect(await rollTo(page, card.getByRole("textbox")), "输入框").toBe(true);
		if (flat) expect(await rollTo(page, submit), "提交").toBe(true);
		else expect(await reachable(submit)).toBe("");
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
		// 横屏又弹出键盘时放不下整张卡，跟着整块滚
		const flat = kb > 0 && height < 500;
		for (const n of [8, 1]) {
			if (await bar.isVisible()) await bar.click();
			await queue.locator(`[data-queue-item="appr-${n}"]`).click();
			const card = queue.getByRole("dialog");
			await expect(card.getByText(`echo ${n}`)).toBeAttached();
			for (const name of ["拒绝", "运行"]) {
				const button = card.getByRole("button", { name, exact: true });
				if (flat) {
					// `trial`：滚到之后中心点得到就行，不真的点
					await button.click({ trial: true });
					continue;
				}
				await expect
					.poll(() => reachable(button), { message: `第 ${n} 件：${name}` })
					.toBe("");
			}
		}
	});

for (const [room, [width, height, scale = 1, kb = 0]] of Object.entries(ROOMS))
	test(`图片晚到把内容撑高（${room}）：提交不被顶出去，每一项仍够得着`, async ({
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
		if (!flat) await expect.poll(() => reachable(submit)).toBe("");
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
		expect(await tall()).toBeGreaterThan(before);
		if (!flat) expect(await reachable(submit)).toBe("");
		const box = await scroll.boundingBox();
		if (!box) throw new Error("没有卡片");
		await page.mouse.move(box.x + box.width / 2, box.y + 12);
		for (const n of [1, 4, 8])
			expect(
				await rollTo(page, card.getByText(`第 ${n} 项：`)),
				`第 ${n} 项`,
			).toBe(true);
		await card.getByText("第 8 项：").click();
		await expect(card.getByRole("checkbox", { checked: true })).toHaveCount(1);
		expect(await rollTo(page, card.getByRole("textbox")), "输入框").toBe(true);
		if (flat) expect(await rollTo(page, submit), "提交").toBe(true);
		else expect(await reachable(submit)).toBe("");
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
	const card = page.locator("[data-attention-card]", {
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
