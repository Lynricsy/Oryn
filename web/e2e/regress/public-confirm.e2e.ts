/**
 * 会公开出去的几处：从点第一下开始连点、连按回车，都不能公开。按钮换位置、弹窗滑进来以后手指底下是什么，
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

/** 慢机器上第二下可能晚于 450 毫秒，落在框外就算取消：框还在才去点「取消」 */
async function dismiss(page: Page) {
	const cancel = page.getByTestId("confirm-cancel");
	if (await cancel.isVisible()) await cancel.click();
	await expect(cancel).toHaveCount(0);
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
			await dismiss(page);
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
		const box = page.getByRole("dialog").last();
		await expect(box).toContainText("拿到链接的任何人都能下载");
		await expect(box).toContainText("不会检查里面有没有密钥");
		await ok.click();
		await expect
			.poll(async () => (await counts(page)).files)
			.toBe(before.files + 1);
	});

test("orb 文件：菜单里点「发布为公开链接」先确认，连点两下不公开", async ({
	page,
	hasTouch,
}) => {
	const press = (x: number, y: number) =>
		hasTouch ? page.touchscreen.tap(x, y) : page.mouse.click(x, y);
	await page.evaluate(async () => {
		const path = "/src/state/ui.ts";
		(await import(path)).uiStore.getState().openPanel("files");
	});
	const before = await counts(page);
	const ok = page.getByTestId("confirm-ok");
	const ask = async (gap: number) => {
		await page.getByRole("button", { name: "README.md 的操作" }).click();
		const item = page.getByRole("menuitem", { name: "发布为公开链接" });
		await item.waitFor();
		await page.waitForTimeout(400);
		const box = await item.boundingBox();
		if (!box) throw new Error("没有菜单项");
		const at = [box.x + box.width / 2, box.y + box.height / 2] as const;
		await press(...at);
		if (gap === 0) return;
		await page.waitForTimeout(gap);
		await press(...at);
	};
	for (const gap of [40, 200, 420]) {
		await ask(gap);
		await page.waitForTimeout(700);
		expect(await counts(page)).toEqual(before);
		await dismiss(page);
	}
	await ask(0);
	await expect(page.getByRole("dialog").last()).toContainText(
		"公开的是现在这一份",
	);
	await ok.click();
	await expect
		.poll(async () => (await counts(page)).files)
		.toBe(before.files + 1);
});

test("Artifact 改谁能打开：连点两下不生效，取消后选项没变，改回私有不用问", async ({
	page,
	hasTouch,
}) => {
	await page.goto("/artifacts/art_01JDNADOC0000000000000000B");
	await page.getByTestId("artifact-share").click();
	await page.getByTestId("share-url").first().waitFor();
	const access = () =>
		page.evaluate(async () => {
			const id = location.pathname.split("/").pop();
			const r = await fetch(`/api/v1/artifacts/${id}/publication`);
			return (await r.json()).publication.access as string;
		});
	const radio = (v: string) =>
		page.getByTestId(`share-access-${v}`).locator("input");
	const ok = page.getByTestId("confirm-ok");
	const pick = async (v: string) => {
		await page.getByTestId(`share-access-${v}`).click();
		if (v !== "private") await ok.click();
		await expect(radio(v)).toBeChecked();
		await expect.poll(access).toBe(v);
	};
	await pick("private");
	for (const [from, to] of [
		["private", "code"],
		["private", "public"],
		["code", "public"],
	] as const) {
		if ((await access()) !== from) await pick(from);
		for (const gap of [40, 200, 420]) {
			await page.waitForTimeout(400);
			const box = await page.getByTestId(`share-access-${to}`).boundingBox();
			if (!box) throw new Error(`没有 ${to}`);
			await twice(
				page,
				hasTouch,
				box.x + box.width / 2,
				box.y + box.height / 2,
				gap,
			);
			await page.waitForTimeout(700);
			expect(await access()).toBe(from);
			await dismiss(page);
			await expect(radio(from)).toBeChecked();
		}
	}
	await pick("public");
	await pick("private");
});
