/**
 * 额度用完后的那张卡：停下、换角色、接上、发消息。只比前后看不出来的事逐帧量：接上时正在看的行不动，按钮不挪。
 */
import { expect, type Page, test } from "@playwright/test";

const ID = "T-0193a1b2-0000-7000-8000-00000000a001";
const card = (page: Page) => page.locator("[data-recovery]");
const button = (page: Page, name: string) =>
	card(page).getByRole("button", { name, exact: true });
const scroller = (page: Page) => page.getByTestId("transcript");
const field = (page: Page) => page.locator("[data-composer] textarea");

interface Probe {
	recovery: {
		to: (id: string, scene: string) => void;
		go: (id: string) => void;
	};
	threads: Map<string, { state: string; recovery?: { revision: number } }>;
}

async function open(page: Page, scene: string): Promise<void> {
	await page.addInitScript((value) => {
		localStorage.setItem("oryn.mock.recovery", value);
		localStorage.setItem("oryn.debug", "1");
	}, scene);
	await page.goto(`/t/${ID}`);
	await expect(card(page)).toBeVisible();
	await settled(page);
}

/** 总高与位置连着 300ms 不变 */
const settled = (page: Page) =>
	scroller(page).evaluate(
		(el) =>
			new Promise<void>((resolve) => {
				let key = "";
				let since = performance.now();
				const tick = () => {
					const now = `${el.scrollHeight}:${el.scrollTop}`;
					if (now !== key) {
						key = now;
						since = performance.now();
					}
					if (performance.now() - since > 300) resolve();
					else requestAnimationFrame(tick);
				};
				tick();
			}),
	);

/** 换到另一种情况 */
const turn = (page: Page, scene: string) =>
	page.evaluate(
		([id, to]) => {
			const { __orynMock: mock } = globalThis as unknown as {
				__orynMock: Probe;
			};
			mock.recovery.to(id, to);
		},
		[ID, scene] as const,
	);
const go = (page: Page) =>
	page.evaluate((id) => {
		const { __orynMock: mock } = globalThis as unknown as { __orynMock: Probe };
		mock.recovery.go(id);
	}, ID);

/** 页面里各次请求；mock 在页面里应答，不经过网络 */
const calls = async (page: Page) => {
	await page.evaluate(() => {
		const list: string[] = [];
		Object.assign(globalThis, { __calls: list });
		const real = globalThis.fetch;
		globalThis.fetch = (input, init) => {
			const url = input instanceof Request ? input.url : String(input);
			if (url.includes("/recovery/")) list.push(url.split("/").at(-1) ?? "");
			return real(input, init);
		};
	});
	return () =>
		page.evaluate(
			() => (globalThis as unknown as { __calls: string[] }).__calls,
		);
};

test("各种情况之间切换：卡一样高，按钮不挪", async ({ page }) => {
	await open(page, "waiting");
	const box = () =>
		card(page).evaluate((el) => {
			const r = el.getBoundingClientRect();
			const buttons = [...el.querySelectorAll(".rc-acts button")].map((b) => {
				const at = b.getBoundingClientRect();
				return [at.left - r.left, at.top - r.top, at.width, at.height].map(
					Math.round,
				);
			});
			return { height: Math.round(r.height), buttons };
		});
	const first = await box();
	expect(first.buttons).toHaveLength(2);
	for (const scene of [
		"queued",
		"waking",
		"offline",
		"signed_out",
		"login_ready",
		"no_reset",
		"unreadable",
		"unsafe_retry",
		"owner_stopped",
	]) {
		await turn(page, scene);
		await expect(card(page)).toHaveAttribute("data-recovery", /./);
		expect(await box(), scene).toEqual(first);
	}
	// 只有一个动作时占满两格，高度仍一样
	await turn(page, "budget");
	await expect(button(page, "查看花费")).toBeVisible();
	const one = await box();
	expect(one.height).toBe(first.height);
	expect(one.buttons).toHaveLength(1);
});

test("停止等待连点两下：只停下，第二下不落到换上来的「手动重试」", async ({
	page,
}) => {
	await open(page, "waiting");
	const sent = await calls(page);
	// 第二下掐在按钮刚换成「手动重试」的那一刻
	await card(page).evaluate((el) => {
		new MutationObserver((_, seen) => {
			const swapped = [...el.querySelectorAll("button")].find(
				(b) => b.textContent === "手动重试",
			);
			if (!swapped) return;
			seen.disconnect();
			requestAnimationFrame(() => {
				swapped.click();
				el.setAttribute("data-second-click", "");
			});
		}).observe(el, { childList: true, subtree: true, characterData: true });
	});
	await button(page, "停止等待").click();
	await expect(card(page)).toHaveAttribute("data-second-click", "");
	await expect(card(page)).toContainText("不等了");
	await expect(button(page, "手动重试")).toBeVisible();
	expect(await sent()).toEqual(["stop"]);
	// 保护时间过了以后照常能点
	const retry = button(page, "手动重试");
	await expect(async () => {
		if ((await retry.count()) > 0) await retry.click({ timeout: 1000 });
		expect(await sent()).toContain("retry");
	}).toPass();
	expect(await sent()).toEqual(["stop", "retry"]);
});

test("换角色：点一个就换成它接着做，只发一次；新内容来了卡才收", async ({
	page,
}) => {
	await open(page, "waiting");
	const sent = await calls(page);
	await button(page, "换角色").click();
	const current = page.getByTestId("recovery-role-Hyacinthia");
	await expect(current).toBeDisabled();
	// 同一份额度的也点不了
	await expect(page.getByTestId("recovery-role-Cyrene")).toBeDisabled();
	await page.getByTestId("recovery-role-Nahida").click();
	await expect(card(page)).toContainText("马上接着做");
	await expect(page.getByText("接着做。重连现在固定等 2 秒")).toBeVisible();
	await expect(card(page)).toHaveCount(0);
	await expect(page.getByText("模型额度用完了，已自动恢复")).toBeVisible();
	expect(await sent()).toEqual(["role"]);
});

/** 从接上到写完（写完后过程收成一行，那一下不归这里管），逐帧记下主人那句话在屏幕上的位置；它上面没有会变高的东西，下面才是失败、卡和新内容 */
async function follow(page: Page): Promise<number[]> {
	await page.evaluate((id) => {
		const log: number[] = [];
		const { __orynMock: mock } = globalThis as unknown as { __orynMock: Probe };
		Object.assign(globalThis, { __frames: log });
		let began = false;
		const tick = () => {
			// 行会重新挂载，每帧重新找
			const mine = [...document.querySelectorAll(".tx-row")].find((row) =>
				row.textContent?.includes("把重连的等待时间改成越等越久"),
			);
			const working = mock.threads.get(id)?.state === "working";
			began ||= working;
			if (!mine || (began && !working)) return;
			log.push(Math.round(mine.getBoundingClientRect().top));
			requestAnimationFrame(tick);
		};
		tick();
	}, ID);
	await go(page);
	await expect(page.getByText("连上以后从头算。三条都过了。")).toBeVisible();
	await settled(page);
	return page.evaluate(
		() => (globalThis as unknown as { __frames: number[] }).__frames,
	);
}

test("贴着底接上：卡撤下那一刻不跳，新内容填满空出的地方才往上走", async ({
	page,
}) => {
	await open(page, "waiting");
	const ys = await follow(page);
	// 只会往上走，任何一帧都没有先掉下来
	for (let i = 1; i < ys.length; i++)
		expect((ys[i] as number) - (ys[i - 1] as number)).toBeLessThanOrEqual(1);
	expect(ys.at(-1) as number).toBeLessThan(ys[0] as number);
});

test("翻在上面时接上：正在看的那一行一直不动", async ({ page }) => {
	await open(page, "waiting");
	await scroller(page).hover();
	await page.mouse.wheel(0, -220);
	await expect
		.poll(() =>
			scroller(page).evaluate(
				(el) => el.scrollHeight - el.scrollTop - el.clientHeight,
			),
		)
		.toBeGreaterThan(100);
	await settled(page);
	const ys = await follow(page);
	expect(new Set(ys).size).toBe(1);
});

test("自己发消息：卡撤下，上一条失败写「没再等」，不冒出红色报错", async ({
	page,
}) => {
	await open(page, "waiting");
	await field(page).click();
	await page.keyboard.type("不等了，换个做法");
	await page.evaluate(() => {
		const seen: string[] = [];
		Object.assign(globalThis, { __seen: seen });
		new MutationObserver(() => {
			for (const el of document.querySelectorAll(
				"[data-testid=transcript] [role=alert], [data-testid=transcript] details",
			))
				if (el.textContent?.includes("429")) seen.push(el.textContent);
		}).observe(document.body, { childList: true, subtree: true });
	});
	await page
		.locator("[data-composer]")
		.getByRole("button", { name: "不等了，发送", exact: true })
		.click();
	await expect(card(page)).toHaveCount(0);
	await expect(page.getByText("模型额度用完了，没再等")).toBeVisible();
	expect(
		await page.evaluate(
			() => (globalThis as unknown as { __seen: string[] }).__seen,
		),
	).toEqual([]);
});

test("状态变过：没停成就照实说；手机上提示停在输入框上面", async ({
	page,
	isMobile,
}) => {
	await open(page, "waiting");
	await page.evaluate((id) => {
		const { __orynMock: mock } = globalThis as unknown as { __orynMock: Probe };
		const r = mock.threads.get(id)?.recovery;
		if (r) r.revision++;
	}, ID);
	await button(page, "停止等待").click();
	const toast = page.getByText("状态刚变了，没停成");
	await expect(toast).toBeVisible();
	await expect(button(page, "停止等待")).toBeVisible();
	if (!isMobile) return;
	const gap = () =>
		toast.evaluate((el) => {
			const tray = document.querySelector(".glass-dock");
			if (!tray) return Number.NaN;
			return (
				tray.getBoundingClientRect().top - el.getBoundingClientRect().bottom
			);
		});
	await expect.poll(gap).toBeGreaterThanOrEqual(4);
	// 点进去写字，输入框变高：提示跟着让
	await field(page).tap();
	await page.keyboard.type("先看看");
	await expect.poll(gap).toBeGreaterThanOrEqual(4);
});

test("拼音选字：组字时按钮换字不打断，选字的回车不发出去", async ({
	page,
	browserName,
}) => {
	test.skip(
		browserName !== "chromium",
		"Playwright 的 WebKit 没有真的输入法通道",
	);
	await open(page, "waiting");
	await field(page).click();
	const cdp = await page.context().newCDPSession(page);
	const sends = () =>
		page
			.locator("[data-composer]")
			.getByRole("button", { name: "不等了，发送", exact: true });
	for (const text of ["x", "xi", "xian"]) {
		await cdp.send("Input.imeSetComposition", {
			text,
			selectionStart: text.length,
			selectionEnd: text.length,
		});
		await expect(field(page)).toHaveValue(text);
	}
	await expect(sends()).toBeVisible();
	// 组字中的回车：浏览器报 229
	await cdp.send("Input.dispatchKeyEvent", {
		type: "rawKeyDown",
		key: "Process",
		code: "Enter",
		windowsVirtualKeyCode: 229,
	});
	await expect(field(page)).toHaveValue("xian");
	await cdp.send("Input.insertText", { text: "先" });
	await expect(field(page)).toHaveValue("先");
	await expect(field(page)).toBeFocused();
	await expect(card(page)).toContainText("接着做");
});

test("往上翻以后页头还写着在等，点了回到那张卡", async ({ page, isMobile }) => {
	test.skip(isMobile, "手机页头整块是菜单按钮，只看不点");
	await open(page, "waiting");
	await scroller(page).hover();
	await page.mouse.wheel(0, -1500);
	await expect(card(page)).not.toBeInViewport();
	await page.getByTestId("header-recovery").click();
	await expect(card(page)).toBeInViewport({ ratio: 1 });
});
