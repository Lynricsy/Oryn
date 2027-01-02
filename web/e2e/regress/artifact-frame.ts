/** artifact 帧的浏览器用例共用。 */
import { expect, type Page } from "@playwright/test";

/**
 * 等帧里当前的页面能收到点击：选择模式已经生效（`inert` 去掉），而且画出来了。
 * 首次绘制之前，Chromium 把落在帧上的点击交给父页面，帧收不到。
 */
export async function frameClickable(page: Page) {
	const frame = page.getByTestId("artifact-frame");
	await expect(frame).not.toHaveAttribute("inert");
	await painted(page);
}

/**
 * 等帧里当前的页面画出来，而且露在屏幕上。
 * 第一次加载完之前帧是透明的，盖着转圈：里面的页面画好了也看不见，点击归父页面。
 */
export async function painted(page: Page) {
	await expect(page.getByTestId("artifact-frame")).toHaveCSS("opacity", "1");
	const body = page
		.frameLocator("[data-testid=artifact-frame]")
		.locator("body");
	// 测试用的 WebKit 没有绘制记录，只等下面两帧
	await expect
		.poll(() =>
			body.evaluate(
				() =>
					!PerformanceObserver.supportedEntryTypes.includes("paint") ||
					performance.getEntriesByType("paint").length > 0,
			),
		)
		.toBe(true);
	await body.evaluate(twoFrames);
	// 帧露出来、去掉 `inert` 之后，浏览器要等下一次合成才更新命中区域
	await page.evaluate(twoFrames);
}

const twoFrames = () =>
	new Promise<void>((done) => {
		requestAnimationFrame(() => requestAnimationFrame(() => done()));
	});
