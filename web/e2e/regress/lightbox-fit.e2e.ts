/** 灯箱「适应窗口」：图完整地露在上下工具条之间；放大后仍能铺满，不被工具条的位置限制。 */
import { expect, test } from "@playwright/test";
import { wheelTo } from "./wheel-to";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";

for (const count of [1, 2])
	test(`${count} 张竖图：适应窗口时不被工具条压住，放大后铺满`, async ({
		page,
	}) => {
		await page.route("https://pics.example/**", (route) =>
			route.fulfill({
				contentType: "image/svg+xml",
				body: '<svg xmlns="http://www.w3.org/2000/svg" width="780" height="1688"><rect width="100%" height="100%" fill="teal"/></svg>',
			}),
		);
		await page.addInitScript(
			([thread, count]) => {
				localStorage.setItem("oryn.debug", "1");
				let mock: { entries: Map<string, unknown> } | undefined;
				const shots = Array.from(
					{ length: count },
					(_, i) => `\n\n![第 ${i + 1} 张](https://pics.example/${i}.png)`,
				).join("");
				Object.defineProperty(globalThis, "__orynMock", {
					configurable: true,
					get: () => mock,
					set: (m: { entries: Map<string, unknown> }) => {
						mock = m;
						const text = JSON.stringify(m.entries.get(thread)).replace(
							"，最坏情况下恢复时间为",
							JSON.stringify(shots).slice(1, -1),
						);
						m.entries.set(thread, JSON.parse(text));
					},
				});
			},
			[THREAD, count] as const,
		);
		await page.goto(`/t/${THREAD}`);
		const shot = page.getByAltText("第 1 张");
		await wheelTo(page, shot);
		await page.evaluate(() => {
			const places = new Set<string>();
			let first = 0;
			let span = 0;
			Object.assign(window, { places: () => [...places], span: () => span });
			const look = () => {
				const img = document.querySelector("[data-testid=lightbox-stage] img");
				if (img && getComputedStyle(img).opacity === "1") {
					const { top, height } = img.getBoundingClientRect();
					places.add(`${Math.round(top)} ${Math.round(height)}`);
					first ||= performance.now();
					span = performance.now() - first;
				}
				requestAnimationFrame(look);
			};
			look();
		});
		await shot.click();
		const stage = page.getByTestId("lightbox-stage");
		const image = stage.locator("img");
		await expect(image).toHaveCSS("opacity", "1");
		const room = () =>
			stage.evaluate((el) => {
				const img = el.querySelector("img")?.getBoundingClientRect();
				const edges = (sel: string) =>
					Array.from(
						el.parentElement?.querySelector(sel)?.children ?? [],
						(c) => c.getBoundingClientRect(),
					);
				if (!img) throw new Error("没有图");
				return {
					above: img.top - Math.max(...edges("header").map((r) => r.bottom)),
					below: Math.min(...edges("footer").map((r) => r.top)) - img.bottom,
					top: img.top,
					past: img.bottom - window.innerHeight,
				};
			});
		await expect.poll(async () => (await room()).below).toBeGreaterThan(0);
		const fit = await room();
		expect(fit.above).toBeGreaterThan(0);
		// 居中在两条工具条之间
		expect(Math.abs(fit.above - fit.below)).toBeLessThanOrEqual(1);
		// 一露出来就在这个位置、是这个大小，不滑也不缩
		// 按画出来的帧算够 300 毫秒：WebKit 慢的时候这么久可能一帧都没画
		await expect
			.poll(() => page.evaluate<number>("span()"))
			.toBeGreaterThan(300);
		expect(await page.evaluate("places()")).toHaveLength(1);
		for (let i = 0; i < 4; i++) await page.keyboard.press("+");
		await expect.poll(async () => (await room()).top).toBeLessThan(0);
		await expect.poll(async () => (await room()).past).toBeGreaterThan(0);
	});
