/** 清理分支的结果页：PR 号位数不同（#12 与 #6）时，「谁做的」与 PR 号仍各成一列。 */
import { expect, type Page, test } from "@playwright/test";

const PROJECT = "/projects/prj_01JCZ0000000000000000ORYN";

/** 已删除的各行：PR 号的位数，与名字左边、PR 号右边的横坐标。 */
const columns = (page: Page) =>
	page
		.getByRole("region", { name: "已删除" })
		.getByTestId("clean-row")
		.evaluateAll((rows) =>
			rows.map((row) => {
				const box = (el?: Element | null) => el?.getBoundingClientRect();
				const pull = row.querySelector('a[href*="/pull/"]');
				return {
					digits: pull?.textContent?.replace(/\D/g, "").length,
					who: box(row.querySelector('[data-testid="clean-who"]'))?.left,
					pull: box(pull)?.right,
				};
			}),
		);

test("删完：PR 号有一位也有两位，名字仍然对齐", async ({ page, isMobile }) => {
	test.skip(isMobile, "窄屏不显示名字与 PR 号");
	await page.goto(`${PROJECT}/branches`);
	await page.getByTestId("clean-open").click();
	await page.getByTestId("clean-delete").click();
	await page.getByTestId("clean-confirm").click();
	await expect(page.getByRole("button", { name: "完成" })).toBeVisible();

	const rows = await columns(page);
	expect(new Set(rows.map((r) => r.digits))).toEqual(new Set([1, 2]));
	for (const r of rows) {
		expect(r.who).toBeCloseTo(rows[0]?.who ?? Number.NaN, 0);
		expect(r.pull).toBeCloseTo(rows[0]?.pull ?? Number.NaN, 0);
	}
});

for (const [pref, system] of [
	["reduce", "no-preference"],
	["full", "reduce"],
] as const)
	test(`动效听 Oryn 的设置，不看系统：设置 ${pref}，系统 ${system}`, async ({
		page,
	}) => {
		await page.emulateMedia({ reducedMotion: system });
		await page.addInitScript((motion) => {
			localStorage.setItem("oryn.theme", JSON.stringify({ motion }));
			const seen = { scrolls: [] as unknown[], animations: [] as string[] };
			Object.assign(window, { seen });
			const scroll = Element.prototype.scrollIntoView;
			Element.prototype.scrollIntoView = function (o) {
				if (this.matches("[data-testid=clean-row]"))
					seen.scrolls.push(typeof o === "object" ? o.behavior : o);
				scroll.call(this, o);
			};
			addEventListener("animationstart", (e) => {
				if (e.animationName.startsWith("clean-"))
					seen.animations.push(e.animationName);
			});
		}, pref);
		await page.goto(`${PROJECT}/branches`);
		await page.getByTestId("clean-open").click();
		await page.getByTestId("clean-delete").click();
		await page.getByTestId("clean-confirm").click();
		await expect(page.getByRole("button", { name: "完成" })).toBeVisible();

		const { scrolls, animations } = await page.evaluate(
			() =>
				(
					window as unknown as {
						seen: { scrolls: string[]; animations: string[] };
					}
				).seen,
		);
		const full = pref === "full";
		expect(new Set(scrolls)).toEqual(new Set([full ? "smooth" : "auto"]));
		expect(new Set(animations)).toEqual(
			new Set(full ? ["clean-in", "clean-pop"] : []),
		);
	});
