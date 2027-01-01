/** 连着读的文件叠成一堆：谁没读到、每张能做什么，和单独一张工具卡时一样。 */
import { expect, type Page, test } from "@playwright/test";
import { type Call, push, WORK } from "./fixtures/steps-stage";

const lines = (from: number, n: number, word: string) =>
	Array.from(
		{ length: n },
		(_, i) => `${from + i}:const ${word}${from + i} = ${i};`,
	).join("\n");
const read = (path: string, out: string, isError = false): Call => ({
	name: "read",
	args: { path, i: "看重连" },
	out,
	isError,
});

async function open(page: Page, calls: readonly Call[]) {
	await page.addInitScript(() => localStorage.setItem("oryn.debug", "1"));
	await page.goto(`/t/${WORK}`);
	await expect(page.getByTestId("transcript")).toBeVisible({ timeout: 30_000 });
	await push(page, calls);
	const pile = page.locator(".nt-read").last();
	await pile.scrollIntoViewIfNeeded();
	return pile;
}

const THREE = [
	read("src/a.ts:1-10", lines(1, 10, "a")),
	read("src/b.ts:1-10", lines(1, 10, "b")),
	read("src/a.ts:50-60", "Error: ENOENT: src/a.ts is gone", true),
];

test("同一个文件后来没读到：另是一张，写着为什么", async ({ page }) => {
	const pile = await open(page, THREE);
	await expect(pile.locator("button.rs-paper")).toHaveCount(3);
	await expect(pile.locator("button.rs-paper[data-error]")).toHaveCount(1);
	await expect(pile.locator(".rs-said")).toContainText("is gone");
	await expect(pile).toHaveAttribute("data-state", "part");
});

test("纸片和大纸的右键菜单跟工具卡一样", async ({ page, isMobile }) => {
	test.skip(isMobile, "右键只在电脑上");
	const pile = await open(page, THREE);
	const paper = pile.locator("button.rs-paper").nth(1);
	const menu = page.getByRole("menu");
	await paper.click({ button: "right" });
	for (const name of ["复制路径", "复制输出"])
		await expect(menu.getByRole("menuitem", { name })).toBeVisible();
	await page.keyboard.press("Escape");
	await expect(paper).toHaveAttribute("aria-expanded", "false");
	await paper.click();
	await expect(pile.locator(".rs-sheet")).toContainText("b10");
	await pile
		.locator(".rs-scroll .tv-cl-code")
		.first()
		.click({ button: "right" });
	await expect(menu.getByRole("menuitem", { name: "复制输出" })).toBeVisible();
});

test("两次读到的同一行不一样：各是一张", async ({ page }) => {
	const pile = await open(page, [
		read("src/a.ts:1-10", lines(1, 10, "old")),
		read("src/b.ts:1-10", lines(1, 10, "b")),
		read("src/a.ts:5-14", lines(5, 10, "new")),
		read("src/b.ts:20-29", lines(20, 10, "b")),
	]);
	await expect(pile.locator("button.rs-paper")).toHaveCount(3);
});
