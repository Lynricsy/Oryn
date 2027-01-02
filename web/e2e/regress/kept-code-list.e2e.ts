/** 「全部删除」的确认框：名单读完前后按钮不挪，不会读到一半点错。jsdom 量不出位置。 */
import { expect, test } from "@playwright/test";

const ENV = "/projects/prj_01JCZ0000000000000000ORYN/settings/environment";

for (const scene of ["many1", "many3", "many8", "many60", "list_failed"])
	test(`删除存着的代码（${scene}）：读完前后按钮在原处`, async ({ page }) => {
		await page.addInitScript(
			(s) => localStorage.setItem("oryn.mock.keptCode", s),
			scene,
		);
		await page.goto(ENV);
		await page
			.getByTestId("keep-unpushed")
			.getByRole("button", { name: "全部删除…" })
			.click();
		const list = page.getByTestId("kept-code-list");
		const go = page
			.getByRole("dialog")
			.getByRole("button", { name: "全部删除" });
		await expect(list.locator("[aria-busy=true]")).toBeVisible();
		// 等确认框自己进场走完
		await expect
			.poll(() =>
				go.evaluate(
					(e) =>
						e
							.closest("[role=dialog]")
							?.getAnimations({ subtree: false })
							.filter((a) => a.playState === "running").length,
				),
			)
			.toBe(0);
		const before = await go.boundingBox();
		await expect(
			scene === "list_failed"
				? list.getByText("没读到名单")
				: list.getByText("只剩这份", { exact: true }).first(),
		).toBeVisible();
		expect(await go.boundingBox()).toEqual(before);
	});
