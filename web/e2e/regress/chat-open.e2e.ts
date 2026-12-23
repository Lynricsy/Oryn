/**
 * 打开长对话：先看到最新一条并停在底部，看不到从旧到新逐段刷出来；往上翻再接上更早的，阅读位置不跳。
 * 补发分批到达的时间差、虚拟列表的实际位置 jsdom 测不出来。
 */
import { expect, type Page, test } from "@playwright/test";

const LAST = 2400;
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

interface Probe {
	/** 逐帧看到的「视口内最大消息编号」，相邻去重 */
	seen: number[];
	/** 已请求更早的一页（应答扣着，`release` 之后才给） */
	asked: boolean;
	release(): void;
}
type Win = typeof globalThis & { __probe: Probe };

/** 把线程换成 `LAST` 条的长对话，补发的每一批隔 120ms 到达（真实网络上各批分开到）；同时逐帧记录看到了哪条。 */
async function seed(page: Page, id: string) {
	await page.addInitScript(
		({ id, last }) => {
			interface Socket {
				deliver(msg: { type: string; threadId?: string }): void;
			}
			interface Mock {
				entries: Map<string, object[]>;
				onClient(socket: Socket, msg: object): void;
				handleFetch(req: Request): Promise<Response | null>;
			}
			localStorage.setItem("oryn.debug", "1");
			let release = () => {};
			const gate = new Promise<void>((resolve) => {
				release = resolve;
			});
			const probe: Probe = { seen: [], asked: false, release };
			(globalThis as Win).__probe = probe;
			let mock: Mock | undefined;
			const slowed = new WeakSet<Socket>();
			Object.defineProperty(globalThis, "__orynMock", {
				configurable: true,
				get: () => mock,
				set(m: Mock) {
					mock = m;
					m.entries.set(
						id,
						Array.from({ length: last }, (_, i) => {
							const seq = i + 1;
							const role = seq % 2 ? "user" : "assistant";
							const text = `#${seq}# ${"内容 ".repeat((seq % 7) * 12 + 4)}`;
							return {
								seq,
								file: "s.jsonl",
								entryId: `e${seq}`,
								...(i ? { parentId: `e${i}` } : {}),
								type: "message",
								ts: 1_700_000_000_000 + seq * 1000,
								payload: {
									type: "message",
									id: `e${seq}`,
									parentId: i ? `e${i}` : null,
									message: {
										role,
										content: [{ type: "text", text }],
										timestamp: 1_700_000_000_000 + seq * 1000,
									},
								},
							};
						}),
					);
					// 「更早一页」的应答扣到用例放行：先量好阅读位置，再看并入之后动没动
					const handleFetch = m.handleFetch.bind(m);
					m.handleFetch = async (req) => {
						if (/\/entries\?.*before=/.test(req.url)) {
							probe.asked = true;
							await gate;
						}
						return handleFetch(req);
					};
					const onClient = m.onClient.bind(m);
					m.onClient = (socket, msg) => {
						if (!slowed.has(socket)) {
							slowed.add(socket);
							const deliver = socket.deliver.bind(socket);
							let at = 0;
							socket.deliver = (out) => {
								const now = performance.now();
								at = Math.max(at, now);
								if (out.type === "entries" && out.threadId === id) at += 120;
								if (at > now) setTimeout(() => deliver(out), at - now);
								else deliver(out);
							};
						}
						onClient(socket, msg);
					};
				},
			});
			const tick = () => {
				let max = 0;
				for (const row of document.querySelectorAll(
					'[data-testid="transcript"] [data-index]',
				)) {
					const r = row.getBoundingClientRect();
					if (!r.height || r.bottom < 0 || r.top > innerHeight) continue;
					for (const m of (row.textContent ?? "").matchAll(/#(\d+)#/g))
						max = Math.max(max, Number(m[1]));
				}
				if (max && probe.seen.at(-1) !== max) probe.seen.push(max);
				requestAnimationFrame(tick);
			};
			requestAnimationFrame(tick);
		},
		{ id, last: LAST },
	);
}

const seen = (page: Page) =>
	page.evaluate(() => (globalThis as Win).__probe.seen);
const box = (page: Page) => page.getByTestId("transcript");
const fromBottom = (page: Page) =>
	box(page).evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight);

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
