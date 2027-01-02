/**
 * diff 里的长行：横向滚到底能看到整行末尾（溢出是否计入滚动范围只有真实布局才知道），触屏上能用手指拖过去；
 * 并排时左右两栏与 hunk 头都折行，各自能看全。四处用到 `PatchView` 的界面都走一遍。
 */
import { expect, type Locator, type Page, test } from "@playwright/test";

const THREAD = "/t/T-0193a1b2-0000-7000-8000-00000000a001";
const ZOO = "/t/T-0193a1b2-0000-7000-8000-00000000a0aa";

const long = (tag: string) =>
	`export const ${tag} = "${"可以折行的字 and words ".repeat(12)}${"x".repeat(120)}"; // ${tag}末尾`;
const HUNK = `@@ -1,3 +1,4 @@ ${"很长的函数签名 ".repeat(30)}函数末尾`;
const BODY = [
	` ${long("上下文")}`,
	`-${long("旧行")}`,
	`+${long("新行")}`,
	"+短行",
];
const PATCH = `${["--- a/a.ts", "+++ b/a.ts", HUNK, ...BODY, " 末行"].join("\n")}\n`;
const LINES = ["上下文末尾", "旧行末尾", "新行末尾"];

/** 打开线程；之后 mock 给出的每一份 diff（git、快照对比、工具结果、视图）都换成带长行的补丁。 */
async function open(page: Page, path: string, patch = PATCH) {
	await page.goto("/artifacts");
	await page.getByText("本周习惯打卡").first().waitFor();
	await page.evaluate(
		async ([to, patch]) => {
			const url = "/src/mock/index.ts";
			const { mockServer } = await import(/* @vite-ignore */ url);
			/** 工具结果的 `diff`、视图 diff 块的 `patch` 就地换掉。 */
			const swap = (x: unknown): void => {
				if (typeof x !== "object" || x === null) return;
				for (const [k, v] of Object.entries(x))
					if ((k === "diff" || k === "patch") && typeof v === "string" && v)
						Object.assign(x, { [k]: patch });
					else swap(v);
			};
			for (const entries of mockServer.entries.values()) swap(entries);
			const run = mockServer.runToolSteps.bind(mockServer);
			mockServer.runToolSteps = (id: string, steps: unknown, end: boolean) => {
				swap(steps);
				return run(id, steps, end);
			};
			const handle = mockServer.handleFetch.bind(mockServer);
			mockServer.handleFetch = async (req: Request) => {
				const res: Response | null = await handle(req);
				if (!res || !/\/git\/(snapshot-)?diff\?/.test(req.url)) return res;
				const body = await res.json();
				swap(body);
				return Response.json(body, { status: res.status });
			};
			history.pushState({}, "", to);
			dispatchEvent(new PopStateEvent("popstate"));
		},
		[path, patch] as const,
	);
	await page.getByTestId("transcript").waitFor();
}

const ui = (page: Page, patch: Record<string, unknown>) =>
	page.evaluate(async (p) => {
		const url = "/src/state/ui.ts";
		const { uiStore } = await import(/* @vite-ignore */ url);
		uiStore.setState(p);
	}, patch);

async function openChanges(page: Page, patch?: string): Promise<Locator> {
	await open(page, THREAD, patch);
	const menu = page.getByTestId("thread-view-menu").first();
	if (await menu.isVisible()) {
		await menu.click();
		await page.locator("[data-view=changes]").click();
	} else {
		await ui(page, { panelOpen: true, panelWidth: 760 });
		await page.locator("[data-panel-tab=changes]").click();
	}
	const panel = page.getByRole("complementary", { name: "右侧面板" });
	await panel.getByRole("button", { name: /^M main\.ts/ }).click();
	return panel.getByTestId("diff-rows");
}

async function openRunReview(page: Page): Promise<Locator> {
	await open(page, THREAD);
	if (!test.info().project.use.isMobile) await ui(page, { panelMax: true });
	const box = page.locator("[data-composer] textarea, textarea").first();
	await box.fill("回看");
	await page.getByRole("button", { name: "发送", exact: true }).click();
	await page
		.getByText("命令生成了 build.txt")
		.first()
		.waitFor({ timeout: 40_000 });
	await page
		.locator('[data-turn-changes="card"]')
		.last()
		.getByRole("button", { name: "看改动" })
		.click();
	const review = page.locator("[data-run-review]");
	await review.waitFor();
	return review;
}

const SURFACES: Record<string, (page: Page) => Promise<Locator>> = {
	改动面板: (page) => openChanges(page),
	本轮改动: async (page) => {
		const review = await openRunReview(page);
		// 有完整对比时默认就是它：等它出来，再换成只看编辑记录
		await review.locator('[data-stack-head$="/a.ts"]').waitFor();
		await page
			.getByRole("button", { name: "更多", exact: true })
			.last()
			.click();
		await page.getByRole("menuitem", { name: "只看编辑记录" }).click();
		await review.locator('[data-run-file$="/a.ts"] button').first().click();
		return review.getByTestId("diff-rows").first();
	},
	完整对比: async (page) => {
		const review = await openRunReview(page);
		// 每个文件自己一层横向滚动
		return review.locator('[data-stack-lane$="/a.ts"] > div');
	},
	"render_ui 的 diff": async (page) => {
		await open(page, ZOO);
		const rows = page
			.locator("[data-view-call=toolu_zoo_view_code]")
			.getByTestId("diff-rows");
		// 对话是虚拟列表：从末尾往上翻，翻到视图挂上为止
		await page.getByTestId("transcript").hover();
		await expect(async () => {
			await page.mouse.wheel(0, -500);
			await expect(rows).toBeAttached({ timeout: 200 });
		}).toPass({ timeout: 40_000 });
		await rows.evaluate((el) => el.scrollIntoView({ block: "center" }));
		return rows;
	},
};

/** 选过单栏的人：电脑上默认是并排。 */
const oneColumn = (page: Page) =>
	page.addInitScript(() => localStorage.setItem("oryn.diff.split", "0"));

/** 连成一页的完整对比不显示 hunk 头。 */
const tails = (name: string) =>
	name === "完整对比" ? LINES : [...LINES, "函数末尾"];

/** 这段文字最后几个字是否真的露在滚动容器的可视区里、没有被别的东西盖住；否则给出差在哪。 */
const seen = (rows: Locator, tail: string) =>
	rows.evaluate((root, tail) => {
		const row = [...root.querySelectorAll("[data-row], .tv-diff-row")].filter(
			(x) => x.textContent?.trimEnd().endsWith(tail),
		);
		if (row.length === 0) return `没有渲染「${tail}」`;
		let box = root.parentElement;
		while (box && !/auto|scroll/.test(getComputedStyle(box).overflowX))
			box = box.parentElement;
		if (!box) return "没有滚动容器";
		const view = box.getBoundingClientRect();
		for (const el of row) {
			const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
			let last: Text | null = null;
			while (walk.nextNode()) last = walk.currentNode as Text;
			if (!last) return "没有文字";
			const range = document.createRange();
			range.setStart(last, Math.max(0, last.data.trimEnd().length - 4));
			range.setEnd(last, last.data.trimEnd().length);
			for (const r of range.getClientRects()) {
				if (r.left < view.left || r.right > Math.min(view.right, innerWidth))
					return `在横向视野外：${Math.round(r.left)}–${Math.round(r.right)}，可视区到 ${Math.round(view.right)}`;
				if (r.top < view.top || r.bottom > Math.min(view.bottom, innerHeight))
					return "在纵向视野外";
				const top = document.elementFromPoint(
					(r.left + r.right) / 2,
					(r.top + r.bottom) / 2,
				);
				if (!el.contains(top)) return "被盖住";
			}
		}
		return "看得到";
	}, tail);

/** 在 diff 上横向滚到底才停：桌面用滚轮，触屏用手指从右往左拖。 */
async function scrollRight(page: Page, rows: Locator) {
	const cdp = await page.context().newCDPSession(page);
	for (let i = 0; i < 40; i++) {
		// 每次重新露出来再量：对话里的内容还在按实际高度校正，会把 diff 推到输入区下面
		const { x, y, atEnd } = await rows.evaluate((el) => {
			let box = el;
			while (
				box.parentElement &&
				!/auto|scroll/.test(getComputedStyle(box).overflowX)
			)
				box = box.parentElement;
			const atEnd = box.scrollLeft + box.clientWidth >= box.scrollWidth - 1;
			let r = box.getBoundingClientRect();
			const x = Math.min(r.right, innerWidth) - 40;
			if (!box.contains(document.elementFromPoint(x, r.top + 70))) {
				box.scrollIntoView({ block: "center" });
				r = box.getBoundingClientRect();
			}
			return { x, y: r.top + 70, atEnd };
		});
		if (atEnd) return;
		if (!test.info().project.use.isMobile) {
			await page.mouse.move(x, y);
			await page.mouse.wheel(1000, 0);
			await page.waitForTimeout(50);
			continue;
		}
		const touch = (
			type: "touchStart" | "touchMove" | "touchEnd",
			at?: number,
		) =>
			cdp.send("Input.dispatchTouchEvent", {
				type,
				touchPoints: at === undefined ? [] : [{ x: at, y }],
			});
		await touch("touchStart", x);
		for (let to = x - 30; to > 20; to -= 30) await touch("touchMove", to);
		await touch("touchEnd");
	}
}

for (const [name, enter] of Object.entries(SURFACES)) {
	test(`${name}：单栏的长行滚到底能看到整行末尾`, async ({ page }) => {
		await oneColumn(page);
		const rows = await enter(page);
		await expect(rows.locator("[data-row]").nth(4)).toBeVisible();
		for (const tail of LINES)
			expect(await seen(rows, tail)).toContain("在横向视野外");
		await scrollRight(page, rows);
		for (const tail of tails(name))
			await expect
				.poll(async () => {
					const got = await seen(rows, tail);
					if (/纵向视野外|被盖住/.test(got))
						await rows.evaluate((el) => el.scrollIntoView({ block: "center" }));
					return got;
				})
				.toBe("看得到");
	});
}

for (const name of ["改动面板", "本轮改动", "完整对比"]) {
	test(`${name}：并排时两栏与 hunk 头折行，各自看得全`, async ({
		page,
		isMobile,
	}) => {
		test.skip(isMobile, "手机宽度不足以并排，固定单栏");
		// 电脑上没选过时就是并排
		const rows = await SURFACES[name]?.(page);
		if (!rows) throw new Error(name);
		await expect(rows.locator("[data-side=old]").first()).toBeVisible();
		for (const tail of tails(name)) {
			await rows.getByText(tail).first().scrollIntoViewIfNeeded();
			await expect.poll(() => seen(rows, tail)).toBe("看得到");
		}
	});
}

test("完整对比：一个文件滑到右边，别的文件还在最左，上下翻也不变", async ({
	page,
}) => {
	await oneColumn(page);
	const rows = await SURFACES.完整对比?.(page);
	if (!rows) throw new Error("没有完整对比");
	await expect(rows.locator("[data-row]").nth(4)).toBeVisible();
	await scrollRight(page, rows);
	const lefts = () =>
		page
			.locator("[data-stack-lane]")
			.evaluateAll((all) =>
				all.map((el) => [
					el.getAttribute("data-stack-lane")?.endsWith("/a.ts"),
					el.scrollLeft > 0,
				]),
			);
	const check = async () => {
		const got = await lefts();
		expect(got.length).toBeGreaterThan(1);
		for (const [mine, slid] of got) expect(slid).toBe(mine);
	};
	await check();
	const pane = page.locator("[data-diff-scroll]");
	await pane.evaluate((el) => {
		el.scrollTop = 120;
	});
	await page.waitForTimeout(300);
	await check();
	expect(await pane.evaluate((el) => el.scrollLeft)).toBe(0);
});

test("几千行的 diff：横向滚过去再往下翻，横向位置不跳回，仍只挂载视口附近的行", async ({
	page,
}) => {
	await oneColumn(page);
	const rows = await openChanges(
		page,
		`${[
			"--- a/a.ts",
			"+++ b/a.ts",
			"@@ -1,3001 +1,3001 @@",
			` ${long("上下文")}`,
			...Array.from({ length: 3000 }, (_, i) => ` 第 ${i} 行`),
		].join("\n")}\n`,
	);
	await expect(rows.locator("[data-row]").nth(5)).toBeVisible();
	await scrollRight(page, rows);
	const state = () =>
		rows.evaluate((el) => {
			const box = el.closest(".overflow-auto");
			return {
				left: box?.scrollLeft,
				top: box?.scrollTop,
				mounted: el.querySelectorAll("[data-row]").length,
			};
		});
	const before = await state();
	expect(before.left).toBeGreaterThan(1000);
	await rows.evaluate((el) => {
		const box = el.closest(".overflow-auto");
		if (box) box.scrollTop = 20_000;
	});
	await expect(rows.getByText("第 1120 行")).toBeAttached();
	const after = await state();
	expect(after.top).toBe(20_000);
	expect(after.left).toBe(before.left);
	expect(after.mounted).toBeLessThan(200);
});
