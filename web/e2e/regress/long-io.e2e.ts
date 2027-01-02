/**
 * 长命令、长输出：点开一张卡不占满屏幕；看全部在原处铺开、标题吸顶，铺开和收起时正在看的那几行不动。
 * 伪代码的窗口跟着正在执行的那一步走，或停在没成的那一步；合着时只露最新几行，高度固定。
 */
import { expect, type Locator, type Page, test } from "@playwright/test";
import {
	type Call,
	finish,
	heredoc,
	pseudo,
	push,
	sixty,
	update,
	WORK,
} from "./fixtures/steps-stage";

test.use({ deviceScaleFactor: 1 });

const HEAD = 52;

const script = `cat > web/src/realtime/backoff.test.ts <<'EOF'\n${heredoc(100).join("\n")}\nEOF\nbun test web/src/realtime/backoff.test.ts`;
const logLines = Array.from(
	{ length: 2000 },
	(_, i) => `step ${i} 2026-12-31T08:12:00Z GET /api/v1/threads/${i} 200`,
);
const sixtyCommand = sixty(1, "ok")
	.map((s) => s.text)
	.join("\n");

const LONG: Record<string, Call> = {
	"100 行 heredoc": {
		args: { command: script, i: "写重连用例并跑一遍" },
		out: "done",
	},
	"2000 行输出": {
		args: { command: "./scripts/replay.sh", i: "重放一遍访问日志" },
		out: logLines.join("\n"),
	},
	一行两万字: {
		args: { command: "curl -s http://127.0.0.1:8080/app.js", i: "取脚本" },
		out: "function a(b){return b+1};".repeat(800).slice(0, 20_000),
	},
	"60 步停在第 45 步": {
		args: { command: sixtyCommand, i: "逐个模块跑一遍" },
		out: logLines.slice(0, 300).join("\n"),
		details: { exitCode: 1, orynPseudo: pseudo(sixty(45, "fail")) },
		isError: true,
	},
};

const open = async (page: Page) => {
	await page.addInitScript(() => localStorage.setItem("oryn.debug", "1"));
	await page.goto(`/t/${WORK}`);
	await expect(page.getByTestId("transcript")).toBeVisible();
};
const card = (page: Page, id: string) => page.locator(`[data-call="${id}"]`);
const toggle = async (c: Locator) => {
	await c.locator(".sp-head").first().click();
	// 展开动画完了再量
	await expect
		.poll(() =>
			c.evaluate(
				(el) =>
					el
						.getAnimations({ subtree: true })
						.filter(
							(a) => a.effect?.getComputedTiming().iterations !== Infinity,
						).length,
			),
		)
		.toBe(0);
};
const wheelTo = async (page: Page, to: Locator) => {
	const box = await page.getByTestId("transcript").boundingBox();
	if (!box) throw new Error("没有转录");
	await page.mouse.move(box.x + box.width / 2, box.y + 200);
	await expect
		.poll(async () => {
			const top = await to.evaluate((el) => el.getBoundingClientRect().top);
			if (top < 420) return true;
			await page.mouse.wheel(0, Math.min(300, top - 340));
			return false;
		})
		.toBe(true);
	await page.waitForTimeout(200);
};
const heightOf = (c: Locator) =>
	c.evaluate((el) => el.getBoundingClientRect().height);
const topOf = (l: Locator) =>
	l.evaluate((el) => el.getBoundingClientRect().top);

for (const [name, call] of Object.entries(LONG))
	test(`${name}：点开不超过半屏，铺开才看得到全部`, async ({ page }) => {
		await open(page);
		const [id = ""] = await push(page, [call]);
		const c = card(page, id);
		await toggle(c);
		const view = page.viewportSize()?.height ?? 0;
		expect(await heightOf(c)).toBeLessThan(view / 2 + HEAD);
		// 横着的长内容在卡里滚，不撑宽对话
		expect(
			await page
				.getByTestId("transcript")
				.evaluate((el) => el.scrollWidth - el.clientWidth),
		).toBeLessThanOrEqual(0);
	});

test("看全部在原处铺开：露着的那几行不动，标题吸顶，随时能收回", async ({
	page,
}) => {
	await open(page);
	const [id = ""] = await push(page, [
		LONG["2000 行输出"] as Call,
		{ args: { command: "git status --short", i: "看工作区" }, out: "" },
	]);
	const c = card(page, id);
	await toggle(c);
	const more = c.locator('.cl-more[data-side="above"]');
	await expect(more).toHaveText(/前面 19\d\d 行/);
	// 按钮压在输入框底下时点击会自己先滚：滚好了再量
	await wheelTo(page, more);
	const lastRow = () =>
		c.evaluate((el) => {
			const pre = el.querySelector(".tv-sec--out .tv-pre");
			const box = el.querySelector(".tv-sec--out .cl-box");
			return [pre, box].map((x) => x?.getBoundingClientRect().bottom ?? 0);
		});
	const [before = 0] = await lastRow();
	await more.click();
	await expect(c).toHaveAttribute("data-whole", "1");
	await expect.poll(async () => heightOf(c)).toBeGreaterThan(20_000);
	// 输出的末尾原来在哪，现在还在哪
	await expect
		.poll(async () => Math.abs(((await lastRow())[0] ?? 0) - before))
		.toBeLessThanOrEqual(2);

	// 往上翻一段，标题还贴在上面、点得到
	await page.getByTestId("transcript").evaluate((el) => {
		el.scrollTop -= 3000;
	});
	const head = c.locator(".sp-head").first();
	await expect.poll(async () => topOf(head)).toBeGreaterThanOrEqual(0);
	expect(await topOf(head)).toBeLessThan(120);
	await head.click();
	await expect.poll(async () => heightOf(c)).toBeLessThan(60);
	// 收起后那一行仍在屏幕里
	expect(await topOf(head)).toBeGreaterThanOrEqual(0);
	expect(await topOf(head)).toBeLessThan(page.viewportSize()?.height ?? 0);
});

test("露结尾：几千行之后，顶上也正好从一整行开始", async ({ page }) => {
	await open(page);
	const [id = ""] = await push(page, [LONG["2000 行输出"] as Call]);
	const c = card(page, id);
	await toggle(c);
	await expect(c.locator('.cl-more[data-side="above"]')).toBeVisible();
	// 露出来的头一行，上半截被裁掉多少
	const cut = await c.evaluate((el) => {
		const pre = el.querySelector(".tv-sec--out .tv-pre");
		const box = el.querySelector(".tv-sec--out .cl-box");
		if (!pre || !box) throw new Error("没有输出");
		const top = box.getBoundingClientRect().top;
		const range = document.createRange();
		const walk = document.createTreeWalker(pre, NodeFilter.SHOW_TEXT);
		for (let n = walk.nextNode(); n; n = walk.nextNode()) {
			range.selectNodeContents(n);
			for (const r of range.getClientRects())
				if (r.height > 0 && r.bottom > top + 1) return top - r.top;
		}
		throw new Error("没有露出来的行");
	});
	expect(cut).toBeLessThanOrEqual(1);
});

test("页内查找滚到没露出来的那一行：自动铺开，停在那里", async ({ page }) => {
	await open(page);
	const [id = ""] = await push(page, [LONG["2000 行输出"] as Call]);
	const c = card(page, id);
	await toggle(c);
	// 浏览器的页内查找会把命中的那一段滚进眼前，用例里没法打开查找条，就照它滚的那一下来
	const line = c.locator(".tv-chunk", { hasText: "step 1200 2026" });
	await line.evaluate((el) => el.scrollIntoView({ block: "start" }));
	await expect(c.locator('.cl-more[data-side="shut"]')).toBeAttached();
	await expect
		.poll(() =>
			line.evaluate((el) => {
				const at = el.getBoundingClientRect().top;
				return at > 0 && at < innerHeight - 100;
			}),
		)
		.toBe(true);
});

test("收回一屏：按钮停在原处", async ({ page }) => {
	await open(page);
	const [id = ""] = await push(page, [
		LONG["100 行 heredoc"] as Call,
		...Array.from({ length: 12 }, (_, i) => ({
			args: { command: `echo ${i}`, i: `后面的第 ${i} 步` },
			out: String(i),
		})),
	]);
	const c = card(page, id);
	await toggle(c);
	const first = c.locator(".tv-cmd");
	const before = await topOf(first);
	await c.locator('.cl-more[data-side="below"]').click();
	await expect.poll(async () => heightOf(c)).toBeGreaterThan(1500);
	expect(Math.abs((await topOf(first)) - before)).toBeLessThanOrEqual(2);
	const shut = c.locator('.cl-more[data-side="shut"]');
	// 像真人那样滚过去：脚本直接改滚动位置不算主人接手，会被按住的那一行拉回来
	await wheelTo(page, shut);
	const at = await topOf(shut);
	await shut.click();
	const more = c.locator('.cl-more[data-side="below"]');
	await expect(more).toBeVisible();
	await expect
		.poll(async () => Math.abs((await topOf(more)) - at))
		.toBeLessThanOrEqual(2);
});

test("伪代码：没成的停在那一步，正文只占一行，切到原始命令按钮不动", async ({
	page,
}) => {
	await open(page);
	const [fail = "", doc = ""] = await push(page, [
		LONG["60 步停在第 45 步"] as Call,
		{
			args: { command: script, i: "写重连用例并跑一遍" },
			out: "done",
			details: {
				exitCode: 0,
				orynPseudo: pseudo([
					{ text: "cat >backoff.test.ts ⟵ js ↓", state: "ok", effects: ["✎"] },
					{ text: "js · heredoc «EOF»", depth: 1, emb: true },
					...heredoc(100).map((text) => ({ text, depth: 1, emb: true })),
					{ text: "bun test backoff.test.ts", state: "ok", meta: "84ms" },
				]),
			},
		},
	]);
	const c = card(page, fail);
	await toggle(c);
	const step = c.locator("[data-focus]");
	await expect(step).toContainText("Case45$");
	const inside = await c.evaluate((el) => {
		const box = el.querySelector(".cl-box")?.getBoundingClientRect();
		const row = el.querySelector("[data-focus]")?.getBoundingClientRect();
		return box && row ? row.top >= box.top && row.bottom <= box.bottom : false;
	});
	expect(inside).toBe(true);
	await expect(c.locator(".cl-bar")).toContainText(/前面 \d+ 步.*后面 \d+ 步/s);
	await toggle(c);

	const d = card(page, doc);
	await toggle(d);
	await expect(d.locator(".tv-pseudo-more")).toHaveText("100 行");
	await expect(d.locator(".tv-pseudo-body")).toBeHidden();
	const raw = d.getByRole("button", { name: "原始" });
	const at = await topOf(raw);
	await raw.click();
	await expect(d.locator(".tv-cmd")).toBeVisible();
	expect(Math.abs((await topOf(raw)) - at)).toBeLessThanOrEqual(1);
});

test("跑着：合着只露三行、高度不变；点开窗口跟着步骤走", async ({ page }) => {
	await open(page);
	const [id = ""] = await push(
		page,
		[{ args: { command: sixtyCommand, i: "逐个模块跑一遍" } }],
		{ live: true },
	);
	const c = card(page, id);
	const run = (at: number) =>
		update(page, id, logLines.slice(0, at * 3).join("\n"), {
			orynPseudo: pseudo(sixty(at, "running")),
		});
	await run(4);
	await expect(c.locator(".sp-tail > span")).toHaveCount(3);
	await expect(c.locator(".sp-now")).toContainText("Case4$");
	const shut = await heightOf(c);
	await run(30);
	await expect(c.locator(".sp-now")).toContainText("Case30$");
	expect(await heightOf(c)).toBe(shut);

	await toggle(c);
	const tall = await heightOf(c);
	for (const at of [31, 34, 38]) {
		await run(at);
		await expect(c.locator("[data-focus]")).toContainText(`Case${at}$`);
		await expect
			.poll(() =>
				c.evaluate((el) => {
					const box = el.querySelector(".cl-box")?.getBoundingClientRect();
					const row = el.querySelector("[data-focus]")?.getBoundingClientRect();
					return box && row
						? row.top >= box.top - 1 && row.bottom <= box.bottom + 1
						: false;
				}),
			)
			.toBe(true);
		expect(Math.abs((await heightOf(c)) - tall)).toBeLessThanOrEqual(2);
	}
	// 自己铺开过就不再挪
	await c.locator('.cl-more[data-side="below"]').first().click();
	await run(50);
	await expect(c.locator('.cl-more[data-side="shut"]').first()).toBeVisible();
	await finish(page, id, "done", {
		exitCode: 0,
		orynPseudo: pseudo(sixty(60, "ok")),
	});
	// 手动点开过的，跑完还开着
	await expect(c.locator(".sp-head").first()).toHaveAttribute(
		"aria-expanded",
		"true",
	);
});

test("只有一步的命令不重复写：三行都给输出", async ({ page }) => {
	await open(page);
	const [id = ""] = await push(
		page,
		[{ args: { command: "bun run check", i: "跑类型检查" } }],
		{ live: true },
	);
	await update(page, id, "一\n二\n三\n四", {
		orynPseudo: pseudo([{ text: "bun run check", state: "running" }]),
	});
	const c = card(page, id);
	await expect(c.locator(".sp-tail > span")).toHaveText(["二", "三", "四"]);
	await expect(c.locator(".sp-now")).toHaveCount(0);
});

test("几个一起跑：只有一个露着输出，跑完一个换下一个", async ({ page }) => {
	await open(page);
	const ids = await push(
		page,
		[1, 2, 3].map((n) => ({
			args: { command: `./job${n}.sh`, i: `第 ${n} 件` },
		})),
		{ live: true },
	);
	for (let k = 0; k < 3; k++)
		for (const id of ids) await update(page, id, `${id} 输出 ${k}\n`);
	await expect(page.locator(".sp-tail")).toHaveCount(1);
	await expect(card(page, ids[0] ?? "").locator(".sp-tail")).toHaveCount(1);
	await finish(page, ids[0] ?? "", "done");
	await expect(card(page, ids[0] ?? "").locator(".sp-tail")).toHaveCount(0);
	await expect(page.locator(".sp-tail")).toHaveCount(1);
});

test("跑完撤掉那三行：正在看的位置不动", async ({ page }) => {
	await open(page);
	const say = Array.from({ length: 40 }, (_, i) => `第 ${i + 1} 段说明。`);
	const [id = ""] = await push(
		page,
		[{ args: { command: "./job.sh", i: "跑一件" } }],
		{ live: true, say: say.join("\n\n") },
	);
	await update(page, id, "一\n二\n三\n");
	const c = card(page, id);
	await expect(c.locator(".sp-tail")).toBeVisible();
	const head = c.locator(".sp-head").first();
	// 滑到底、不再动了再量
	let last = -1;
	await expect
		.poll(async () => {
			const at = await topOf(head);
			const still = at === last;
			last = at;
			const left = await page
				.getByTestId("transcript")
				.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight);
			return still && left <= 1;
		})
		.toBe(true);
	await finish(page, id, "done");
	await expect(c.locator(".sp-tail")).toHaveCount(0);
	expect(Math.abs((await topOf(head)) - last)).toBeLessThanOrEqual(1);
});

const rowsOf = (n: number) =>
	Array.from({ length: n }, (_, i) => `echo 第 ${i + 1} 行`).join("\n");
const SIZED: Record<string, (n: number) => Call> = {
	命令: (n) => ({ args: { command: rowsOf(n), i: "命令" }, out: "" }),
	输出: (n) => ({ args: { command: "ls", i: "输出" }, out: rowsOf(n) }),
	伪代码: (n) => ({
		args: { command: rowsOf(n), i: "伪代码" },
		out: "",
		details: {
			exitCode: 0,
			orynPseudo: pseudo(
				Array.from({ length: n }, (_, i) => ({
					text: `echo ${i}`,
					state: "ok" as const,
				})),
			),
		},
	}),
};

for (const [name, sized] of Object.entries(SIZED))
	test(`只藏着一两行就不收，${name}：要么全露，要么至少藏三行`, async ({
		page,
	}) => {
		await open(page);
		let hid = 0;
		// 从一定放得下的行数往上加，加到收起来为止
		for (let n = 7; n <= 24 && hid === 0; n++) {
			const [id = ""] = await push(page, [sized(n)]);
			const c = card(page, id);
			await c.locator(".sp-head").first().click();
			await expect(c.locator(".cl-box").first()).toBeAttached();
			for (const word of await c.locator(".cl-more").allTextContents())
				hid = Number(/\d+/.exec(word)?.[0]);
		}
		expect(hid).toBeGreaterThanOrEqual(3);
	});

test("伪代码的用时：露出来的几步里对齐成一列；没有用时的一步右边淡出", async ({
	page,
}) => {
	await open(page);
	const [id = ""] = await push(page, [
		{
			args: { command: "make all", i: "挨个跑" },
			out: "",
			details: {
				exitCode: 0,
				orynPseudo: pseudo([
					{ text: "make a", state: "ok", meta: "12ms" },
					{ text: "make build-everything", state: "ok", meta: "3.4s" },
					{ text: "make b", state: "ok", meta: "120ms" },
					{ text: `echo ${"很长的一步 ".repeat(30)}`, state: "ok" },
					...Array.from({ length: 6 }, (_, i) => ({
						text: `make c${i}`,
						state: "ok" as const,
						meta: "1ms",
					})),
					...Array.from({ length: 12 }, (_, i) => ({
						text: `make 露不出来的第 ${i} 步，写得特别特别特别特别长`,
						state: "ok" as const,
						meta: "1ms",
					})),
				]),
			},
		},
	]);
	const c = card(page, id);
	await toggle(c);
	const got = await c.evaluate((el) => {
		const rows = [...el.querySelectorAll(".tv-pseudo-row")].slice(0, 4);
		const edge = el.querySelector(".tv-pseudo")?.getBoundingClientRect();
		const end = document.createRange();
		// 最长那条的字到哪里为止
		const words = document.createTreeWalker(
			rows[1] as Node,
			NodeFilter.SHOW_TEXT,
		);
		for (let n = words.nextNode(); n; n = words.nextNode())
			if (n.textContent?.includes("everything")) end.selectNodeContents(n);
		return {
			times: rows
				.slice(0, 3)
				.map(
					(r) =>
						r.querySelector(".tv-pseudo-meta")?.getBoundingClientRect().left ??
						0,
				),
			longest: end.getBoundingClientRect().right,
			fade:
				(rows[3]?.querySelector(".tv-pseudo-fade")?.getBoundingClientRect()
					.right ?? 0) - (edge?.right ?? 0),
		};
	});
	expect(Math.max(...got.times) - Math.min(...got.times)).toBeLessThanOrEqual(
		1,
	);
	expect(Math.abs((got.times[0] ?? 0) - got.longest)).toBeLessThanOrEqual(1);
	expect(Math.abs(got.fade)).toBeLessThanOrEqual(1);
});
