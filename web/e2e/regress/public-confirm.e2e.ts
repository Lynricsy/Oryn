/**
 * 会公开出去的两处：从点第一下开始连点、连按回车，都不能公开。按钮换位置、弹窗滑进来以后手指底下是什么，
 * 只有真实浏览器量得出来。
 */
import { expect, type Page, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";

interface Probe {
	shares: Map<string, { threadId: string }>;
	published: Map<string, unknown>;
}
const counts = (page: Page) =>
	page.evaluate((id) => {
		const { __orynMock: mock } = globalThis as unknown as { __orynMock: Probe };
		return {
			shares: [...mock.shares.values()].filter((s) => s.threadId === id).length,
			files: mock.published.size,
		};
	}, THREAD);

test.beforeEach(async ({ page }) => {
	await page.addInitScript(() => localStorage.setItem("oryn.debug", "1"));
	await page.goto(`/t/${THREAD}`);
	await expect(page.locator("main textarea").first()).toBeVisible();
});

/** 同一个位置隔 `gap` 毫秒按两下 */
async function twice(
	page: Page,
	touch: boolean,
	x: number,
	y: number,
	gap: number,
) {
	const press = () =>
		touch ? page.touchscreen.tap(x, y) : page.mouse.click(x, y);
	await press();
	await page.waitForTimeout(gap);
	await press();
}

const open = (page: Page, kind: "share" | "attachments") =>
	page.evaluate(async (kind) => {
		const path = "/src/state/ui.ts";
		const { uiStore } = await import(path);
		uiStore.getState().open({ kind });
	}, kind);

async function centre(page: Page, name: string) {
	const button = page
		.getByRole("dialog")
		.getByRole("button", { name, exact: true });
	await button.first().scrollIntoViewIfNeeded();
	await page.waitForTimeout(500);
	const box = await button.first().boundingBox();
	if (!box) throw new Error(`没有「${name}」`);
	return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
}

async function askPlain(page: Page) {
	const input = page.locator("main textarea").first();
	await input.fill("原样输出这一行：sk-test-abcdefghijklmnopqrstuvwx0123");
	await page.getByRole("button", { name: /^发送/ }).last().click();
	await expect(
		page.locator("[data-role=user]").filter({ hasText: "sk-test-" }).last(),
	).toBeVisible();
	await open(page, "share");
	await page.getByRole("dialog").getByText("仍要公开原文").click();
}

for (const gap of [40, 200, 420])
	test(`分享发现密钥：隔 ${gap} 毫秒连点两下，只列出名单`, async ({
		page,
		hasTouch,
	}) => {
		await askPlain(page);
		const before = await counts(page);
		// 已经翻到最底下：名单得自己滚进来
		await page
			.getByRole("dialog")
			.locator("fieldset")
			.first()
			.evaluate((el) => {
				let box = el.parentElement;
				while (box && !/auto|scroll/.test(getComputedStyle(box).overflowY))
					box = box.parentElement;
				box?.scrollTo(0, box.scrollHeight);
			});
		const at = await centre(page, "创建链接");
		await twice(page, hasTouch, at.x, at.y, gap);
		const list = page
			.getByTestId("share-findings")
			.getByRole("listitem")
			.first();
		await expect(list).toBeInViewport({ ratio: 0.9 });
		const reveal = page.getByRole("button", {
			name: /^公开这 \d+ 处密钥的原文$/,
		});
		await expect(reveal).toBeInViewport({ ratio: 1 });
		await page.waitForTimeout(800);
		expect(await counts(page)).toEqual(before);
		// 换了选项，看过的名单作废
		await page.getByRole("dialog").getByText("之后的新内容也会公开").click();
		await expect(reveal).toHaveCount(0);
		await page
			.getByRole("dialog")
			.getByRole("button", { name: "创建链接", exact: true })
			.click();
		await reveal.click();
		await expect
			.poll(async () => (await counts(page)).shares)
			.toBe(before.shares + 1);
	});

test("分享发现密钥：连按回车公开不了", async ({ page }) => {
	await askPlain(page);
	const before = await counts(page);
	await page
		.getByRole("dialog")
		.getByRole("button", { name: "创建链接", exact: true })
		.focus();
	await page.keyboard.press("Enter");
	await page.keyboard.press("Enter");
	await expect(page.getByTestId("share-findings")).toBeVisible();
	await page.waitForTimeout(700);
	await page.keyboard.press("Enter");
	await page.waitForTimeout(300);
	expect(await counts(page)).toEqual(before);
	await expect(page.getByTestId("share-findings")).toBeVisible();
});

for (const gap of [40, 200, 420])
	test(`附件发布：隔 ${gap} 毫秒连点两下不公开，确认了才公开`, async ({
		page,
		hasTouch,
	}) => {
		await open(page, "attachments");
		const before = await counts(page);
		// 每一行都试：确认框的按钮正好落在某一行的「发布」下面
		const rows = page
			.getByRole("dialog")
			.getByRole("button", { name: "发布", exact: true });
		await expect(rows.first()).toBeVisible();
		await page.waitForTimeout(500);
		for (let i = 0; i < (await rows.count()); i++) {
			const box = await rows.nth(i).boundingBox();
			if (!box) throw new Error("没有「发布」");
			await twice(
				page,
				hasTouch,
				box.x + box.width / 2,
				box.y + box.height / 2,
				gap,
			);
			await page.waitForTimeout(600);
			expect(await counts(page)).toEqual(before);
			const cancel = page.getByTestId("confirm-cancel");
			if (await cancel.isVisible()) await cancel.click();
			await expect(cancel).toHaveCount(0);
		}
		// 手指正好落在刚弹出的「发布」上，也不算
		await rows.first().click();
		const ok = page.getByTestId("confirm-ok");
		await page.waitForTimeout(600);
		const spot = await ok.boundingBox();
		if (!spot) throw new Error("没有确认按钮");
		await page.getByTestId("confirm-cancel").click();
		await expect(ok).toHaveCount(0);
		await page.waitForTimeout(400);
		await rows.first().click();
		await ok.waitFor();
		const x = spot.x + spot.width / 2;
		const y = spot.y + spot.height / 2;
		await (hasTouch ? page.touchscreen.tap(x, y) : page.mouse.click(x, y));
		await page.waitForTimeout(700);
		expect(await counts(page)).toEqual(before);
		if (!(await ok.isVisible())) await rows.first().click();
		const box = page.getByRole("dialog").last();
		await expect(box).toContainText("拿到链接的任何人都能下载");
		await expect(box).toContainText("不会检查里面有没有密钥");
		await ok.click();
		await expect
			.poll(async () => (await counts(page)).files)
			.toBe(before.files + 1);
	});
