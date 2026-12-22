/**
 * 打开文件并跳到某一行：目标行要真的滚到视野里（jsdom 没有布局，测不出来）。
 *
 *   npx playwright test e2e/editor-jump.e2e.ts --project=d1366-light --project=m390-light
 */
import { expect, type Page, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";
const ORB = "orb-01jcz8m3w4x5y6z7a8b9c0d1e2";
const DIR = "/home/user/workspace/repo";

const FILES = {
	"jump.txt": Array.from({ length: 1000 }, (_, i) => `第 ${i + 1} 行`),
	// 换行后高度不一的长行，加上按需加载的语言包
	"jump.ts": Array.from(
		{ length: 1000 },
		(_, i) =>
			`export const v${i + 1} = "${"字".repeat(i % 7 === 0 ? 200 : 5)}";`,
	),
	"jump.csv": ["id,name", ...Array.from({ length: 999 }, (_, i) => `${i},甲`)],
	"jump.jsonl": Array.from({ length: 1000 }, (_, i) => `{"n":${i + 1}}`),
};
type Name = keyof typeof FILES;

async function open(page: Page) {
	await page.goto(`/t/${THREAD}`);
	await page.locator("[data-composer], textarea").first().waitFor();
	await page.evaluate(
		async ([orb, dir, files]) => {
			for (const [name, lines] of Object.entries(files)) {
				const path = encodeURIComponent(`${dir}/${name}`);
				const res = await fetch(`/api/v1/orbs/${orb}/fs/file?path=${path}`, {
					method: "PUT",
					body: lines.join("\n"),
				});
				if (!res.ok) throw new Error(await res.text());
			}
		},
		[ORB, DIR, FILES] as const,
	);
}

/** 快速打开、内容搜索、终端路径链接共用的入口。 */
const openAt = (page: Page, name: Name, line: number) =>
	page.evaluate(
		async ([thread, path, n]) => {
			const url = "/src/state/ui.ts";
			const { uiStore } = await import(/* @vite-ignore */ url);
			uiStore.getState().openFile(thread, path, n);
		},
		[THREAD, `${DIR}/${name}`, line] as const,
	);

const setTheme = (page: Page, patch: Record<string, string>) =>
	page.evaluate(async (p) => {
		const url = "/src/state/theme.ts";
		const { themeStore } = await import(/* @vite-ignore */ url);
		themeStore.setState(p);
	}, patch);

const setLanguage = (page: Page, lng: string) =>
	page.evaluate(async (l) => {
		const url = "/src/i18n/index.ts";
		await (await import(/* @vite-ignore */ url)).default.changeLanguage(l);
	}, lng);

const scrollTop = (page: Page) =>
	page.locator(".cm-scroller").evaluate((el) => el.scrollTop);

const lineOf = (page: Page, name: Name, line: number) =>
	page
		.locator(".cm-line")
		.filter({ hasText: FILES[name][line - 1] })
		.first();

/** 目标行整行在编辑器可见区里，且确实滚动过。 */
async function expectShown(page: Page, name: Name, line: number) {
	await expect
		.poll(() =>
			page.evaluate(
				(text) => {
					const box = document.querySelector(".cm-scroller");
					const el = [...document.querySelectorAll(".cm-line")].find(
						(x) => x.textContent === text,
					);
					if (!box || !el) return "没有渲染这一行";
					const a = box.getBoundingClientRect();
					const b = el.getBoundingClientRect();
					if (box.scrollTop === 0) return "没有滚动";
					return b.top >= a.top && b.bottom <= Math.min(a.bottom, innerHeight)
						? "可见"
						: "在视野外";
				},
				FILES[name][line - 1],
			),
		)
		.toBe("可见");
	await expect(lineOf(page, name, line)).toHaveClass(/cm-activeLine/);
}

for (const name of ["jump.txt", "jump.ts", "jump.csv"] as const) {
	test(`首次打开 ${name} 就滚到第 500 行，滚走后再点同一行仍滚回来`, async ({
		page,
	}) => {
		await open(page);
		await openAt(page, name, 500);
		await expectShown(page, name, 500);
		// 语言包、字体等晚到的东西不能把位置带走
		await page.waitForTimeout(1000);
		await expectShown(page, name, 500);
		await page.locator(".cm-scroller").evaluate((el) => {
			el.scrollTop = 0;
		});
		await page.waitForTimeout(300);
		expect(await scrollTop(page)).toBe(0);
		await openAt(page, name, 500);
		await expectShown(page, name, 500);
	});
}

test("JSONL：首次打开到某行、从列表跳到原文行，都滚到那一行", async ({
	page,
}) => {
	await open(page);
	await openAt(page, "jump.jsonl", 700);
	await expectShown(page, "jump.jsonl", 700);
	await page.getByRole("button", { name: "预览", exact: true }).click();
	const tree = page.getByRole("tree");
	await tree.press("End");
	await page.getByRole("button", { name: /跳到第 1000 行/ }).click();
	await expectShown(page, "jump.jsonl", 1000);
});

test("切换语言、主题、文字大小，不丢当前滚动位置", async ({ page }) => {
	await open(page);
	await openAt(page, "jump.ts", 500);
	await expectShown(page, "jump.ts", 500);
	await setLanguage(page, "en");
	await page.waitForTimeout(300);
	await expectShown(page, "jump.ts", 500);
	await setTheme(page, { mode: "dark" });
	await page.waitForTimeout(300);
	await expectShown(page, "jump.ts", 500);
	for (const textScale of ["l", "s"]) {
		await setTheme(page, { textScale });
		await page.waitForTimeout(500);
		await expectShown(page, "jump.ts", 500);
	}
	// 主人自己滚到别处之后也一样
	const first = () =>
		page.evaluate(() => {
			const top =
				document.querySelector(".cm-scroller")?.getBoundingClientRect().top ??
				0;
			return [...document.querySelectorAll(".cm-line")].find(
				(x) => x.getBoundingClientRect().bottom > top + 2,
			)?.textContent;
		});
	await page.locator(".cm-scroller").evaluate((el) => {
		el.scrollTop = 6000;
	});
	await page.waitForTimeout(300);
	const before = await first();
	await setLanguage(page, "zh-CN");
	await page.waitForTimeout(300);
	expect(await first()).toBe(before);
	await setTheme(page, { textScale: "l" });
	await page.waitForTimeout(500);
	expect(await first()).toBe(before);
});
