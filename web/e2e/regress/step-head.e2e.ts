/** 点开后的标题、头像、读数：标题占几行灰底就多高，头像不被裁、和读数一个说法，结构化的输出按整行裁。 */
import { expect, type Locator, type Page, test } from "@playwright/test";
import { type Call, heredoc, pseudo, push, WORK } from "./fixtures/steps-stage";
import { wheelTo } from "./wheel-to";

const open = async (page: Page) => {
	await page.addInitScript(() => localStorage.setItem("oryn.debug", "1"));
	await page.goto(`/t/${WORK}`);
	await expect(page.getByTestId("transcript")).toBeVisible();
};
const card = (page: Page, id: string) => page.locator(`[data-call="${id}"]`);
const head = (c: Locator) => c.locator(".sp-head").first();

const CREW: Call = {
	name: "task",
	args: {
		tasks: [
			{ name: "BackoffTests", agent: "task", task: "写单元测试" },
			{ name: "E2eReconnect", agent: "task", task: "补端到端用例" },
			{ name: "DocSweep", agent: "scout", task: "找写死的间隔" },
		],
	},
	details: {
		results: [
			{
				index: 0,
				id: "BackoffTests",
				agent: "task",
				exitCode: 0,
				error: "merge conflict in backoff.test.ts",
				output: "写了 6 个用例",
			},
			{
				index: 1,
				id: "E2eReconnect",
				agent: "task",
				exitCode: 1,
				error: "browserType.launch: Executable doesn't exist",
				output: "",
			},
			{
				index: 2,
				id: "DocSweep",
				agent: "scout",
				exitCode: 0,
				output: "两处",
			},
		],
	},
};

test("标题占两行时，灰底盖住两行", async ({ page, isMobile }) => {
	test.skip(!isMobile, "电脑上标题只有一行");
	await open(page);
	const [id = ""] = await push(page, [
		{
			name: "web_search",
			args: { query: "websocket reconnect exponential backoff jitter" },
			out: "没有结果",
			details: {},
		},
	]);
	const c = card(page, id);
	await head(c).click();
	await expect(head(c)).toHaveAttribute("aria-expanded", "true");
	await head(c).hover();
	const read = () =>
		c.evaluate((el) => {
			const title = el.querySelector(".sp-head") as HTMLElement;
			const under = getComputedStyle(el, "::before");
			const own = getComputedStyle(title).boxShadow !== "none";
			return {
				title: title.offsetHeight,
				gray:
					under.display !== "none" && under.opacity === "1"
						? Number.parseFloat(under.height)
						: own
							? title.offsetHeight
							: 0,
			};
		});
	await expect.poll(async () => (await read()).gray).toBeGreaterThan(0);
	const { title, gray } = await read();
	expect(title).toBeGreaterThan(50);
	expect(gray).toBeGreaterThanOrEqual(title - 1);
});

const crew = async (page: Page) => {
	await open(page);
	const [id = ""] = await push(page, [CREW]);
	const c = card(page, id);
	const who = c.locator(".sp-head .ro-who");
	await expect(who).toHaveCount(3);
	return { c, who };
};

test("派子 agent：头像和角标完整", async ({ page }) => {
	const { who } = await crew(page);
	const cut = await who.evaluateAll((all) =>
		all.map((w) => {
			const face = w.firstElementChild as HTMLElement;
			// 角标伸在头像外面一点，连它一起量
			const low = Math.max(
				...[face, ...face.querySelectorAll("*")].map(
					(e) => e.getBoundingClientRect().bottom,
				),
			);
			let edge = Number.POSITIVE_INFINITY;
			for (let up = w.parentElement; up; up = up.parentElement) {
				if (getComputedStyle(up).overflowY === "visible") continue;
				edge = up.getBoundingClientRect().bottom;
				break;
			}
			return low - edge;
		}),
	);
	for (const over of cut) expect(over).toBeLessThanOrEqual(0.5);
});

test("派子 agent：头一个名字读得出来", async ({ page }) => {
	const { who } = await crew(page);
	const name = who.first().locator("span").last();
	await expect(name).toHaveText("BackoffTests");
	expect(
		await name.evaluate((el) => el.clientWidth / el.scrollWidth),
	).toBeGreaterThan(0.9);
});

test("派子 agent：没合进来的，头像和读数一样算没成", async ({ page }) => {
	const { c } = await crew(page);
	await expect(c.locator('.sp-head .ro-who[data-mood="failed"]')).toHaveCount(
		2,
	);
	await head(c).click();
	await expect(c.locator(".sp-read")).toContainText("2 个失败");
});

const PASSED = Array.from(
	{ length: 60 },
	(_, i) =>
		`ok  \tgithub.com/Lynricsy/Oryn/internal/module${i}\t${(i / 10).toFixed(3)}s`,
);

for (const failed of [false, true])
	test(`结构化的测试输出${failed ? "，有没过的露结尾" : ""}：裁在两条之间，按钮写还有几行`, async ({
		page,
	}) => {
		await open(page);
		const [id = ""] = await push(page, [
			{
				args: { command: "go test ./...", i: "跑全部 Go 测试" },
				isError: failed,
				out: [
					...PASSED,
					...(failed
						? [
								"--- FAIL: TestGate (1.42s)",
								"    gate_test.go:118: want 409, got 200",
								"FAIL\tgithub.com/Lynricsy/Oryn/internal/gate\t1.423s",
								"FAIL",
							]
						: []),
				].join("\n"),
			},
		]);
		const c = card(page, id);
		await head(c).click();
		const side = failed ? "above" : "below";
		const more = c.locator(`.tv-sec--out .cl-more[data-side="${side}"]`);
		await expect(more).toBeVisible();
		const seen = () =>
			c.locator(".tv-sec--out .cl-box").evaluate((el) => {
				const box = el.getBoundingClientRect();
				const rows = [
					...el.querySelectorAll(".tv-lens-row, .tv-lens-item"),
				].map((r) => r.getBoundingClientRect());
				const inside = rows.filter(
					(r) => r.top >= box.top - 1 && r.bottom <= box.bottom + 1,
				).length;
				const outside = rows.filter(
					(r) => r.bottom <= box.top + 1 || r.top >= box.bottom - 1,
				).length;
				return { inside, outside, half: rows.length - inside - outside };
			});
		await expect.poll(async () => (await seen()).half).toBe(0);
		const { inside, outside } = await seen();
		expect(inside).toBeGreaterThan(0);
		await expect(more).toHaveText(
			failed ? `前面 ${outside} 行` : `还有 ${outside} 行`,
		);
	});

test("上下键：键盘走到标题上才换步骤，鼠标点过的照常滚页面", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "手机没有方向键");
	await open(page);
	const ids = await push(
		page,
		Array.from({ length: 30 }, (_, i) => ({
			args: { command: `make part-${i + 1}`, i: `做第 ${i + 1} 份` },
			out: "ok",
		})),
	);
	const last = head(card(page, ids.at(-1) ?? ""));
	await last.click();
	await last.click();
	await expect(last).toBeFocused();
	await page.keyboard.press("ArrowUp");
	await expect(last).toBeFocused();

	// 从键盘走过来的：往上换一步，那一步滚进来，外壳不动
	// 先往后再回来：Safari 点过按钮后往回按，从按钮里被点的字算起，退回的还是它自己
	await page.keyboard.press("Tab");
	await page.keyboard.press("Shift+Tab");
	await expect(last).toBeFocused();
	for (let i = 0; i < 25; i++) await page.keyboard.press("ArrowUp");
	const target = head(card(page, ids[4] ?? ""));
	await expect(target).toBeFocused();
	const box = await page.getByTestId("transcript").boundingBox();
	const at = await target.boundingBox();
	expect(at?.y ?? -1).toBeGreaterThanOrEqual((box?.y ?? 0) - 1);
	// 再往下走：新的一步停在输入框上面，不在它后面
	const dock = page.locator("[data-status-line]").first();
	for (let i = 5; i < ids.length; i++) {
		await page.keyboard.press("ArrowDown");
		const next = head(card(page, ids[i] ?? ""));
		await expect(next).toBeFocused();
		const row = await next.boundingBox();
		const cover = await dock.boundingBox();
		if (!row || !cover) throw new Error("没有这一步或没有输入框");
		expect(row.y + row.height).toBeLessThanOrEqual(cover.y);
	}
	expect(await page.evaluate(() => document.scrollingElement?.scrollTop)).toBe(
		0,
	);
});

test("命令里喂了 100 行正文：点开的头一帧就是收好的", async ({ page }) => {
	await open(page);
	const body = heredoc(100).join("\n");
	const [id = ""] = await push(page, [
		{
			args: { command: `cat > a.ts <<'EOF'\n${body}\nEOF`, i: "写用例" },
			details: {
				exitCode: 0,
				orynPseudo: pseudo([
					{ text: "write a.ts", state: "ok" },
					{ text: "js · heredoc «EOF»", depth: 1, emb: true },
					...heredoc(100).map((text) => ({ text, depth: 1, emb: true })),
				]),
			},
		},
	]);
	const c = card(page, id);
	await expect(head(c)).toBeVisible();
	const tall = await c.evaluate((el) => {
		const { promise, resolve } = Promise.withResolvers<number[]>();
		const seen: number[] = [];
		(el.querySelector(".sp-head") as HTMLElement).click();
		const look = () => {
			const pre = el.querySelector<HTMLElement>(".tv-pseudo-body");
			if (pre) seen.push(pre.offsetHeight);
			if (seen.length < 30) requestAnimationFrame(look);
			else resolve(seen);
		};
		look();
		return promise;
	});
	expect(Math.max(...tall)).toBeLessThanOrEqual(1);
});

test("后台任务没成：瓷片上的角标不被卡边裁掉", async ({ page }) => {
	await open(page);
	await page.waitForFunction(() => "__orynMock" in globalThis);
	await page.evaluate((id) => {
		const mock = (
			globalThis as unknown as {
				__orynMock: { appendEntry(id: string, message: unknown): string };
			}
		).__orynMock;
		mock.appendEntry(id, {
			role: "custom",
			customType: "async-result",
			display: true,
			content:
				"<system-notice>\nBackground job e2e has failed.\n1 failed\n</system-notice>",
			details: {
				jobs: [
					{ jobId: "e2e", type: "bash", status: "failed", durationMs: 42_000 },
				],
			},
			timestamp: Date.now(),
		});
	}, WORK);
	const event = page.getByTestId("job-event").last();
	await expect(event.locator(".tl-mark")).toBeVisible();
	const spare = await event.evaluate((el) => {
		const mark = el.querySelector(".tl-mark");
		if (!mark) throw new Error("没有角标");
		const box = el.getBoundingClientRect();
		return box.bottom - el.clientTop - mark.getBoundingClientRect().bottom;
	});
	expect(spare).toBeGreaterThanOrEqual(0);
});

test("名册展开：裁在两个子 agent 之间，写还有几个", async ({ page }) => {
	await open(page);
	const [id = ""] = await push(page, [
		{
			name: "task",
			args: {
				tasks: ["A", "B", "C"].map((n) => ({ name: n, task: `查第 ${n} 处` })),
			},
			out: "三个都回来了",
			details: {
				results: ["A", "B", "C"].map((n, index) => ({
					index,
					id: n,
					agent: "scout",
					exitCode: 0,
					output: Array.from(
						{ length: 5 },
						(_, i) => `- ${n} 的第 ${i + 1} 条`,
					).join("\n"),
				})),
			},
		},
	]);
	const c = card(page, id);
	await head(c).click();
	const box = c.locator(".tv-sec--out .cl-box");
	await expect(c.locator('.cl-more[data-side="below"]')).toHaveText(
		/^还有 [12] 个$/,
	);
	const half = await box.evaluate((el) => {
		const end = el.getBoundingClientRect().bottom;
		return [...el.querySelectorAll(".tv-subagent")].filter((a) => {
			const r = a.getBoundingClientRect();
			return r.top < end - 1 && r.bottom > end + 1;
		}).length;
	});
	expect(half).toBe(0);
});

test("名册展开：任务正文和标题是同一句时不写两遍", async ({ page }) => {
	const { c } = await crew(page);
	await head(c).click();
	await expect(
		c.locator(".tv-sec--out").getByText("写单元测试", { exact: true }),
	).toHaveCount(1);
});

test("没过的测试点开是一张卡：用例名不在上面另写一格", async ({ page }) => {
	await open(page);
	const [id = ""] = await push(page, [
		{
			args: { command: "go test ./...", i: "跑 Go 测试" },
			isError: true,
			out: "--- FAIL: TestGate (1.42s)\n    gate_test.go:118: want 409, got 200\nFAIL\nFAIL\tgithub.com/Lynricsy/Oryn/internal/gate\t1.423s\nFAIL",
		},
	]);
	const c = card(page, id);
	await head(c).click();
	await expect(c.locator(".tv-lens-title")).toHaveText("TestGate");
	await expect(c.locator(".sp-face")).toHaveCount(0);
});

test("手机上一个包一行：用时靠右对齐，包名留住最后一段，点开看全名", async ({
	page,
	isMobile,
}) => {
	test.skip(!isMobile, "电脑上放得下");
	await open(page);
	const [id = ""] = await push(page, [
		{
			args: { command: "go test ./...", i: "跑全部 Go 测试" },
			out: [
				"ok  \tgithub.com/Lynricsy/Oryn/internal/coord/apipolicy/generated/schema\t0.100s",
				"ok  \tgithub.com/Lynricsy/Oryn/internal/gate\t12.345s",
			].join("\n"),
		},
	]);
	const c = card(page, id);
	await head(c).click();
	const rows = c.locator(".tv-lens-row");
	await expect(rows).toHaveCount(2);
	const at = () =>
		rows.evaluateAll((all) =>
			all.map((r) => {
				const leaf = r.querySelector(".tv-lens-leaf");
				return {
					high: r.getBoundingClientRect().height,
					end: r.lastElementChild?.getBoundingClientRect().right ?? 0,
					whole: !!leaf && leaf.scrollWidth <= leaf.clientWidth + 1,
				};
			}),
		);
	const [a, b] = await at();
	if (!a || !b) throw new Error("没有两行");
	expect(Math.max(a.high, b.high)).toBeLessThan(26);
	expect(Math.abs(a.end - b.end)).toBeLessThanOrEqual(1);
	expect(a.whole && b.whole).toBe(true);
	// 点开以后这一行可能在输入框底下
	const name = rows.first().locator(".tv-lens-name");
	await wheelTo(page, name);
	await name.click();
	await expect.poll(async () => (await at())[0]?.high).toBeGreaterThan(30);
});
