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

/** 页内 mock 一建好就只留下这一条待答；`null` 不改 mock 自带的。 */
const seed = (page: Page, threadId: string, req: object | null) =>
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
					if (!pending) return;
					if (to === space)
						m.ownerQuestions.open.splice(0, Number.POSITIVE_INFINITY, pending);
					else m.pendingUi.set(to, [pending]);
				},
			});
		},
		[threadId, req, SPACE] as const,
	);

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
	{ thread?: string; req?: object; button: string; pick?: boolean }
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
	{ thread = WORK, req = null, button, pick },
] of Object.entries(CARDS))
	test(`${name}：按钮一直看得见，内容自己滚`, async ({ page, isMobile }) => {
		await seed(page, thread, req);
		await page.goto(`/t/${thread}`);
		const card = page.getByTestId("dock-tray").getByRole("dialog");
		const go = card.getByRole("button", { name: button, exact: true });
		await expect(go).toBeAttached();
		for (const height of isMobile ? [844] : [800, 500]) {
			await page.setViewportSize({ width: isMobile ? 390 : 1280, height });
			// 手机上再看键盘弹出时：同 lib/viewport.ts 写的让位高度
			for (const kb of isMobile ? [0, 336] : [0]) {
				await page.evaluate(
					(px) =>
						document.documentElement.style.setProperty("--kb-inset", `${px}px`),
					kb,
				);
				await expect
					.poll(() => reachable(go), { message: `高 ${height}，键盘 ${kb}` })
					.toBe("");
			}
		}
		if (pick) await card.getByText("第 8 项：").click();
		expect(await reachable(go), "滚到底之后").toBe("");
		await go.click();
	});

test("守门人：窗口矮到放不下三个选项时，滚动能够到最后一个", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "手机 WebKit 不支持模拟滚轮");
	await page.setViewportSize({ width: 1280, height: 430 });
	await page.goto(`/t/${id("b011")}`);
	const card = page.getByTestId("dock-tray").getByRole("dialog");
	const deny = card.getByRole("button", { name: "拒绝", exact: true });
	await expect(deny).toBeAttached();
	expect(await reachable(deny)).toBe("按钮被裁掉或盖住");
	await card.locator("[data-gate-options]").hover();
	await page.mouse.wheel(0, 600);
	await expect.poll(() => reachable(deny)).toBe("");
});
