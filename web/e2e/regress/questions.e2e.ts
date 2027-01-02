/** 手机「我的提问」：行数后到、只数看得见的；补上时每一行的高度和位置都不动。jsdom 量不出尺寸，也没有可见性。 */
import { expect, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";
const ASKS = 60;

test("行数后补：行高和位置不变；只问看得见的，往下翻再问后面的", async ({
	page,
	isMobile,
}) => {
	test.skip(!isMobile, "只管手机");
	await page.goto(`/t/${THREAD}`);
	const title = page
		.getByTestId("compact-thread-header")
		.getByTestId("thread-title");
	await expect(title).toBeVisible();
	await page.evaluate((n) => {
		const ids = Array.from({ length: n }, (_, i) => `q${i}`);
		const box = { asked: [] as string[][], open: () => undefined as unknown };
		const gate = new Promise((done) => {
			box.open = () => done(undefined);
		});
		Object.assign(globalThis, { __lines: box });
		const json = (body: unknown) =>
			new Response(JSON.stringify(body), {
				headers: { "content-type": "application/json" },
			});
		const real = globalThis.fetch;
		globalThis.fetch = async (input, init) => {
			const req = new Request(input, init);
			const url = new URL(req.url);
			if (url.pathname.endsWith("/outline"))
				return json({
					turns: ids.map((entryId, i) => ({
						entryId,
						seq: i + 1,
						at: Date.now() - (n - i) * 60_000,
						text: `第 ${i + 1} 件：把重连改成退避，顺便补上测试`,
						chars: 100,
						edited: true,
						files: 2,
						paths: ["/r/src/socket.ts", "/r/src/backoff.ts"],
						tookMs: 90_000,
						...(i % 3 ? {} : { stopped: "error" }),
					})),
				});
			if (!url.pathname.endsWith("/git/turns")) return real(req);
			const lines = url.searchParams.getAll("lines");
			if (lines.length) {
				box.asked.push(lines);
				await gate;
			}
			return json({
				undos: [],
				turns: ids.map((turn) => ({
					turn,
					repos: [
						lines.includes(turn)
							? {
									files: 12,
									additions: 12_345,
									deletions: 678,
									paths: ["a.go", "b.css", "c.md"],
								}
							: { files: 12 },
					],
				})),
			});
		};
	}, ASKS);
	const asked = () =>
		page.evaluate(() =>
			(
				globalThis as unknown as { __lines: { asked: string[][] } }
			).__lines.asked.flat(),
		);
	// 进页面时取过的逐轮清单还算新，过了期才会重取
	await page.waitForTimeout(10_500);
	await title.click();
	await page
		.getByRole("menuitem", { name: /我的提问/ })
		.first()
		.click();
	const rows = page.getByRole("dialog").last().getByRole("listitem");
	await expect(rows).toHaveCount(ASKS);
	await expect.poll(async () => (await asked()).length).toBeGreaterThan(3);
	const boxes = () =>
		rows.evaluateAll((all) =>
			all.slice(0, 12).map((e) => {
				const r = e.getBoundingClientRect();
				return [Math.round(r.top * 10) / 10, Math.round(r.height * 10) / 10];
			}),
		);
	const before = await boxes();
	await expect(rows.first()).toContainText("2 个文件");
	await page.evaluate(() =>
		(globalThis as unknown as { __lines: { open(): void } }).__lines.open(),
	);
	await expect(rows.first()).toContainText("12 个文件");
	await expect(rows.first()).toContainText("+12,345");
	expect(await boxes()).toEqual(before);

	// 看不见的一问都没问；翻到底才问后面的，中间滑过去的不问
	const first = await asked();
	expect(Math.max(...first.map((x) => Number(x.slice(1))))).toBeLessThan(15);
	await rows.last().evaluate((e) => e.scrollIntoView());
	await expect(rows.last()).toContainText("+12,345");
	const all = await asked();
	expect(new Set(all).size).toBe(all.length);
	expect(all).toContain(`q${ASKS - 1}`);
	expect(all.length).toBeLessThan(35);
});

test("切筛选：框不缩，筛选那一排不从手指底下挪走", async ({
	page,
	isMobile,
}) => {
	await page.addInitScript(() => localStorage.setItem("oryn.debug", "1"));
	await page.goto(`/t/${THREAD}`);
	await expect(page.locator("[data-index]").first()).toBeAttached();
	await page.evaluate(() => {
		const real = globalThis.fetch;
		globalThis.fetch = async (input, init) => {
			const req = new Request(input, init);
			if (!new URL(req.url).pathname.endsWith("/outline")) return real(req);
			return new Response(
				JSON.stringify({
					turns: Array.from({ length: 15 }, (_, i) => ({
						entryId: `q${i}`,
						seq: i + 1,
						at: Date.now() - (15 - i) * 60_000,
						text: `第 ${i + 1} 件：把重连改成退避`,
						chars: 100,
						edited: i % 4 === 0,
						...(i % 7 ? {} : { stopped: "error" }),
					})),
				}),
				{ headers: { "content-type": "application/json" } },
			);
		};
	});
	if (isMobile)
		await page
			.getByTestId("compact-thread-header")
			.getByTestId("thread-title")
			.click();
	else
		await page
			.getByRole("button", { name: /更多操作/ })
			.first()
			.click();
	await page
		.getByRole("menuitem", { name: /我的提问/ })
		.first()
		.click();
	const dialog = page.getByRole("dialog").last();
	await expect(dialog.getByRole("listitem")).toHaveCount(15);
	const place = () =>
		dialog.evaluate((el) => {
			const row = el.querySelector(".ask-filter [role=group]") as Element;
			const a = el.getBoundingClientRect();
			const b = row.getBoundingClientRect();
			return [a.top, a.height, b.top, b.height].map(Math.round);
		});
	// 等打开的动画走完
	await expect
		.poll(() =>
			dialog.evaluate(
				(el) =>
					document.getAnimations().filter((a) => {
						const on = (a.effect as KeyframeEffect | null)?.target;
						return a.playState !== "finished" && on?.contains(el);
					}).length,
			),
		)
		.toBe(0);
	const before = await place();
	for (const [name, left] of [
		["没做完", 3],
		["有改动", 4],
		["全部", 15],
	] as const) {
		await dialog
			.locator(".ask-filter")
			.getByRole("button", { name: new RegExp(name) })
			.click();
		await expect(dialog.getByRole("listitem")).toHaveCount(left);
		expect(await place()).toEqual(before);
		await page.waitForTimeout(300);
		expect(await place()).toEqual(before);
	}
});

test("等得久才写「正在读」，写出来时转圈不挪；一秒内读完的不闪这句", async ({
	page,
	isMobile,
}) => {
	await page.goto(`/t/${THREAD}`);
	await expect(page.locator("[data-index]").first()).toBeAttached();
	await page.evaluate(() => {
		const real = globalThis.fetch;
		const box = { wait: 2_500, seen: [] as [number, boolean, number][] };
		Object.assign(globalThis, { __read: box });
		globalThis.fetch = async (input, init) => {
			const req = new Request(input, init);
			if (!new URL(req.url).pathname.endsWith("/outline")) return real(req);
			const from = performance.now();
			box.seen = [];
			const look = () => {
				const dialog = document.querySelector("[data-dialog] [role=dialog]");
				const line = [...(dialog?.querySelectorAll("p") ?? [])].find((p) =>
					p.textContent?.includes("正在读"),
				);
				const spin = line?.parentElement?.querySelector("[role=status]");
				if (line && spin)
					box.seen.push([
						performance.now() - from,
						getComputedStyle(line).visibility === "visible",
						(spin as HTMLElement).offsetTop,
					]);
				if (performance.now() - from < box.wait + 200)
					requestAnimationFrame(look);
			};
			look();
			await new Promise((done) => setTimeout(done, box.wait));
			return real(req);
		};
	});
	const open = async () => {
		if (isMobile)
			await page
				.getByTestId("compact-thread-header")
				.getByTestId("thread-title")
				.click();
		else
			await page
				.getByRole("button", { name: /更多操作/ })
				.first()
				.click();
		await page
			.getByRole("menuitem", { name: /我的提问/ })
			.first()
			.click();
		const dialog = page.getByRole("dialog").last();
		await expect(dialog.getByRole("listitem").first()).toBeVisible();
		return page.evaluate(() => {
			const { __read } = globalThis as unknown as {
				__read: { wait: number; seen: [number, boolean, number][] };
			};
			const { seen } = __read;
			__read.wait = 500;
			return seen;
		});
	};
	const slow = await open();
	expect(slow.filter(([at, shown]) => shown && at < 800)).toEqual([]);
	expect(slow.some(([, shown]) => shown)).toBe(true);
	expect(new Set(slow.map(([, , top]) => top)).size).toBe(1);
	await page
		.getByRole("dialog")
		.last()
		.getByRole("button", { name: "关闭" })
		.first()
		.click();
	await expect(page.getByRole("dialog")).toHaveCount(0);
	const fast = await open();
	expect(fast.length).toBeGreaterThan(0);
	expect(fast.some(([, shown]) => shown)).toBe(false);
});
