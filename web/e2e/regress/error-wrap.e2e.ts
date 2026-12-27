/** 「出错」提示里没有空格的长英文（模型返回的 JSON 报错）在卡片里折行，不冲出右边：溢出只有真实布局才量得出来。 */
import { expect, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";
const ERROR = `{"error":{"type":"invalid_request_error","message":"${"unsupported_parameter_".repeat(12)}"}}`;

test("模型报错原文在卡片里折行", async ({ page }) => {
	await page.goto("/artifacts");
	await page.getByText("本周习惯打卡").first().waitFor();
	await page.evaluate(
		async ([id, errorMessage]) => {
			const url = "/src/mock/index.ts";
			const { mockServer } = await import(/* @vite-ignore */ url);
			const last = mockServer.entries
				.get(id)
				.findLast(
					(e: { payload?: { message?: { role?: string } } }) =>
						e.payload?.message?.role === "assistant",
				);
			Object.assign(last.payload.message, {
				stopReason: "error",
				errorMessage,
			});
			history.pushState({}, "", `/t/${id}`);
			dispatchEvent(new PopStateEvent("popstate"));
		},
		[THREAD, ERROR] as const,
	);
	// 卡片上写人话，原文在「详细信息」里照样能看到
	const text = page.getByText("unsupported_parameter_").last();
	await expect(text).toBeHidden();
	await page
		.locator("details:has-text('unsupported_parameter_') > summary")
		.last()
		.click();
	await expect(text).toBeVisible();
	expect(
		await text.evaluate((el) => {
			const range = document.createRange();
			range.selectNodeContents(el);
			const card = el.closest(".rounded-md")?.getBoundingClientRect();
			return range.getBoundingClientRect().right - (card?.right ?? 0);
		}),
	).toBeLessThan(0);
});
