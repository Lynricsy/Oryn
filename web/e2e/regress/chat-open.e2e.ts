/**
 * 打开长对话：先看到最新一条并停在底部，看不到从旧到新逐段刷出来；往上翻再接上更早的，阅读位置不跳。
 * 补发分批到达的时间差、虚拟列表的实际位置 jsdom 测不出来。
 */
import { expect, test } from "@playwright/test";
import { box, fromBottom, LAST, seed, seen, type Win } from "./long-chat";

const CHATS = [
	{
		name: "Space 聊天",
		path: "/space/spc_01JD0000000000000000SPC001",
		id: "T-0193a1b2-0000-7000-8000-00000000b001",
	},
	{
		name: "普通助手对话",
		path: "/assistant/T-0193a1b2-0000-7000-8000-00000000b010",
		id: "T-0193a1b2-0000-7000-8000-00000000b010",
	},
	{
		name: "工作线程",
		path: "/t/T-0193a1b2-0000-7000-8000-00000000a002",
		id: "T-0193a1b2-0000-7000-8000-00000000a002",
	},
];

for (const chat of CHATS)
	test(`${chat.name}：打开与刷新都直接看到最新一条并停在底部`, async ({
		page,
	}) => {
		await seed(page, chat.id);
		await page.goto(chat.path);
		await expect.poll(() => seen(page), { timeout: 30_000 }).toContain(LAST);
		expect(await seen(page)).toEqual([LAST]);
		await expect.poll(() => fromBottom(page)).toBeLessThan(2);

		await page.reload();
		await expect.poll(() => seen(page)).toContain(LAST);
		expect(await seen(page)).toEqual([LAST]);
	});

test("Space 聊天：往上翻到窗口顶，更早的从上方接上，正在看的那条不动", async ({
	page,
}) => {
	const [space] = CHATS;
	if (!space) throw new Error("缺 Space");
	await seed(page, space.id);
	await page.goto(space.path);
	await expect.poll(() => seen(page), { timeout: 30_000 }).toContain(LAST);
	// 指针落在转录中上部：页面中部可能盖着输入坞里的提问卡
	const area = await box(page).boundingBox();
	if (!area) throw new Error("转录不在屏上");
	await page.mouse.move(area.x + area.width / 2, area.y + 160);
	await expect
		.poll(
			async () => {
				await page.mouse.wheel(0, -20_000);
				return page.evaluate(() => (globalThis as Win).__probe.asked);
			},
			{ intervals: [100], timeout: 20_000 },
		)
		.toBe(true);
	// 滚动停稳后取视口中部那条
	const anchor = () =>
		box(page).evaluate((el) => {
			const b = el.getBoundingClientRect();
			for (const row of el.querySelectorAll("[data-index]")) {
				const r = row.getBoundingClientRect();
				const n = /#(\d+)#/.exec(row.textContent ?? "")?.[1];
				if (
					n &&
					r.top <= b.top + b.height / 2 &&
					r.bottom > b.top + b.height / 2
				)
					return { n, top: Math.round(r.top) };
			}
			return null;
		});
	let prev = JSON.stringify(await anchor());
	await expect
		.poll(async () => {
			await page.waitForTimeout(150);
			const now = JSON.stringify(await anchor());
			const still = now === prev && now !== "null";
			prev = now;
			return still;
		})
		.toBe(true);
	const before = await anchor();
	const height = await box(page).evaluate((el) => el.scrollHeight);
	await page.evaluate(() => (globalThis as Win).__probe.release());
	await expect
		.poll(() => box(page).evaluate((el) => el.scrollHeight))
		.toBeGreaterThan(height + 5000);
	await page.waitForTimeout(300);
	const after = await anchor();
	expect(after?.n).toBe(before?.n);
	// 上方刚挂上的行随后重测会差几个像素（虚拟列表往回滚时不补偿重测）；整行地跳才是回归
	expect(Math.abs((after?.top ?? 0) - (before?.top ?? 0))).toBeLessThan(8);
});
