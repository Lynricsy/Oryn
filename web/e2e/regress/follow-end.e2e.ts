/**
 * 停在最底下时，上方与下方的行一起变高（代码高亮、图片、公式晚到），仍要贴着底。
 * 虚拟列表给上方那行补偿位置，写得比贴底晚就会停在离底几像素到几十像素处，最后一两行被输入坞盖住。
 */
import { expect, type Page, test } from "@playwright/test";

const WORK = "T-0193a1b2-0000-7000-8000-00000000a001";
const scroller = (page: Page) => page.getByTestId("transcript");
const fromEnd = (page: Page) =>
	scroller(page).evaluate((el) =>
		Math.abs(el.scrollHeight - el.scrollTop - el.clientHeight),
	);

/** 视口上方挨着的那行长 `above`、最后一行长 `below`：同一个任务里改，量高也在同一批。返回总高长了多少 */
const grow = (page: Page, above: number, below: number) =>
	scroller(page).evaluate(
		async (el, [above, below]) => {
			const rows = [...el.querySelectorAll<HTMLElement>("[data-index]")];
			const top = el.getBoundingClientRect().top;
			const over = rows.findLast((r) => r.getBoundingClientRect().bottom < top);
			const last = rows.at(-1);
			if (!over || !last || over === last) throw new Error("上方没有挂着的行");
			const before = el.scrollHeight;
			const pad = (row: HTMLElement, px: number) => {
				const box = document.createElement("div");
				box.style.height = `${px}px`;
				row.append(box);
			};
			pad(over, above);
			pad(last, below);
			// 量高在第一帧绘制前，第二帧里已经写完
			for (let i = 0; i < 2; i++)
				await new Promise((done) => requestAnimationFrame(done));
			return el.scrollHeight - before;
		},
		[above, below] as const,
	);

/** 总高与位置连着 300ms 不变：行都量过了，滚动也停了（停下 150ms 后虚拟列表才重新补偿上方的行） */
const settled = (page: Page) =>
	scroller(page).evaluate(async (el) => {
		for (
			let since = performance.now(), seen = "";
			performance.now() - since < 300;
		) {
			await new Promise((done) => requestAnimationFrame(done));
			const now = `${el.scrollHeight} ${el.scrollTop}`;
			if (now !== seen) since = performance.now();
			seen = now;
		}
	});

test.beforeEach(async ({ page }) => {
	// 不用动画：跟随一步到位，之后没有别的写入来补，差多少就停在多少
	await page.emulateMedia({ reducedMotion: "reduce" });
	await page.goto(`/t/${WORK}`);
	await expect(scroller(page).locator("[data-index]").first()).toBeAttached();
	await settled(page);
	expect(await fromEnd(page)).toBeLessThanOrEqual(1);
});

test("上方和最后一行一起变高：仍贴着底", async ({ page }) => {
	expect(await grow(page, 22, 25)).toBe(47);
	expect(await fromEnd(page)).toBeLessThanOrEqual(1);
});

test("往上翻过之后一起变高：正在看的那行不动，也不拉回底部", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "手机 WebKit 不支持模拟滚轮；触屏往上翻见 touch-stall");
	await scroller(page).hover();
	await page.mouse.wheel(0, -300);
	await expect.poll(() => fromEnd(page)).toBeGreaterThan(200);
	await settled(page);
	const before = await fromEnd(page);
	expect(await grow(page, 22, 25)).toBe(47);
	// 上方长的 22 由补偿抵掉，只剩下方长的 25
	expect(Math.abs((await fromEnd(page)) - before - 25)).toBeLessThanOrEqual(1);
});
