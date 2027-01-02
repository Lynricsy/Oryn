import { expect, type Locator, type Page } from "@playwright/test";

/**
 * 像人一样把对话翻到 `target`，停稳为止，之后才能点。
 * 对话贴着底时，Playwright 点击前自己滚的那一下不算人在翻，会被拉回底部；WebKit 上常常赶不及点。
 * 手机版 WebKit 不支持 `page.mouse.wheel`，所以自己派发滚轮事件再滚。
 */
export async function wheelTo(page: Page, target: Locator): Promise<void> {
	const list = page.getByTestId("transcript");
	/** 目标中心在对话中心下面多远；是不是整个露在对话里，中心没被输入框这些盖住 */
	const place = async () => {
		const box = await target.boundingBox();
		const view = await list.boundingBox();
		if (!box || !view) throw new Error("对话或要点的东西还没画出来");
		const off = box.y + box.height / 2 - view.y - view.height / 2;
		const spare = (view.height - box.height) / 2;
		// 比对话还高的露不全，中心在正中就行
		const inside = Math.abs(off) <= Math.max(spare, 1);
		const open = await target.evaluate((el) => {
			const r = el.getBoundingClientRect();
			const at = document.elementFromPoint(
				r.x + r.width / 2,
				r.y + r.height / 2,
			);
			return at !== null && (el.contains(at) || at.contains(el));
		});
		return {
			off,
			shown: inside && open,
		};
	};
	await expect(async () => {
		const { off, shown } = await place();
		if (!shown)
			await list.evaluate((el, deltaY) => {
				el.dispatchEvent(new WheelEvent("wheel", { deltaY, bubbles: true }));
				el.scrollTop += deltaY;
			}, off);
		// 没有被拉回去，也没有还在动
		await page.waitForTimeout(300);
		const then = await place();
		await page.waitForTimeout(300);
		const now = await place();
		expect(now.shown).toBe(true);
		expect(Math.abs(now.off - then.off)).toBeLessThan(0.5);
	}).toPass();
}
