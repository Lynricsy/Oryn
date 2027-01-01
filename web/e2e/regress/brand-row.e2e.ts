/**
 * 侧栏顶上那一行：标志、铃铛、收起、新建互不相压，也都在侧栏里（macOS 的红绿灯占掉左边一截）；
 * 收件箱那一行的入口与「N 件等你」也一样。位置 jsdom 量不出来。
 */
import { expect, type Page, test } from "@playwright/test";
import { chromeShell } from "../../scripts/fake-host";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";

/** 依次是标志与各按钮的左右边，最后是侧栏的左右边。 */
const measure = (page: Page) =>
	page.evaluate(() => {
		const nav = document.querySelector("nav");
		const mark = nav?.querySelector("[data-wordmark]")?.previousElementSibling;
		const row = mark?.closest("[data-window-drag]");
		if (!nav || !mark || !row) return null;
		const span = (el: Element): [number, number] => {
			const r = el.getBoundingClientRect();
			return [r.left, r.right];
		};
		return {
			nav: span(nav),
			items: [mark, ...row.querySelectorAll("button")].map(span),
			inbox: [
				...nav.querySelectorAll(
					'[data-testid="inbox-entry"], [data-testid="inbox-waiting"]',
				),
			].map(span),
		};
	});

const SHELLS = [
	["macOS", chromeShell("macos")],
	["Windows", chromeShell("windows")],
	["浏览器", null],
] as const;

for (const [name, shell] of SHELLS)
	for (const lang of ["zh-CN", "en"])
		test(`${name}（${lang}）：侧栏顶上一行不互相压住`, async ({
			page,
			isMobile,
		}) => {
			test.skip(isMobile, "窗口控件只在桌面有");
			if (shell) await page.addInitScript({ content: shell });
			// 演示数据里全局语言是中文，会盖掉浏览器语言：在它挂出来时就换掉
			await page.addInitScript((language) => {
				localStorage.setItem("oryn.debug", "1");
				localStorage.setItem("oryn.language", language);
				let mock: { languageSettings: unknown } | undefined;
				Object.defineProperty(window, "__orynMock", {
					get: () => mock,
					set: (m) => {
						m.languageSettings = { language };
						mock = m;
					},
				});
			}, lang);
			// 侧栏两档宽度：288 与 256
			for (const width of [1366, 900]) {
				await page.setViewportSize({ width, height: 768 });
				await page.goto(`/t/${THREAD}`);
				const pill = page.getByTestId("inbox-waiting");
				await expect(pill).toBeVisible();
				await page.evaluate(() => document.fonts.ready);
				await expect(async () => {
					const m = await measure(page);
					expect(m?.items).toHaveLength(4);
					expect(m?.inbox).toHaveLength(2);
					for (const line of [m?.items ?? [], m?.inbox ?? []])
						for (const [i, [left, right]] of line.entries()) {
							const before = line[i - 1]?.[1] ?? m?.nav[0] ?? 0;
							expect(left, `第 ${i} 个的左边，${width}`).toBeGreaterThanOrEqual(
								before,
							);
							expect(right - left, `第 ${i} 个的宽，${width}`).toBeGreaterThan(
								23.5,
							);
							expect(right).toBeLessThanOrEqual(m?.nav[1] ?? 0);
						}
				}).toPass({ timeout: 5000 });
				await expect(pill).toHaveAccessibleName(
					lang === "en" ? /^Answer \d+/ : /^答 \d+ 件等你的$/,
				);
				await pill.click();
				await expect(page.getByRole("dialog")).toBeVisible();
			}
		});
