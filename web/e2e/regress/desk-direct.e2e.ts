/**
 * 「等你的」里点「去桌面上操作」一步到桌面：收件箱、手机首页、快速作答，和 Bot 电脑屏上的请求；
 * 返回先到对话、再到来处；请求已经结束、机器没了、线程没了都落到说得清的地方。卡片底部按钮在窄屏上不折行。
 */
import { expect, type Locator, type Page, test } from "@playwright/test";

/** 有桌面、对话还空着的一条：这里只看去不去得了桌面，不等长对话画完 */
const THREAD = "T-0193a1b2-0000-7000-8000-00000000a003";
const MAIN = "T-0193a1b2-0000-7000-8000-00000000b011";
const REASON = "登录 GitHub 测试号";

/** 线程在等主人登录：服务端有这条请求，通知列表里有这一条 */
const waitForLogin = (page: Page) =>
	page.evaluate(
		async ([id, reason]) => {
			const load = (path: string) => import(path as string);
			const { mockServer } = await load("/src/mock/index.ts");
			const { notificationsStore } = await load("/src/state/notifications.ts");
			const { indexStore } = await load("/src/state/stores.ts");
			const req = {
				type: "extension_ui_request",
				id: "desk1",
				method: "select",
				title: `需要你操作桌面（登录）：${reason}`,
				options: ["完成", "跳过"],
			};
			mockServer.pendingUi.set(id, [req]);
			mockServer.frame(id, req);
			const { orbId } = indexStore.getState().threads[id];
			mockServer.desktop.setAsk(orbId, {
				threadId: id,
				requestId: req.id,
				kind: "sign_in",
				reason,
			});
			mockServer.refreshThreadState(id);
			await new Promise((r) => setTimeout(r, 300));
			indexStore.setState((s: { threads: Record<string, object> }) => ({
				threads: {
					...s.threads,
					[id]: { ...s.threads[id], stateChangedAt: 1 },
				},
			}));
			notificationsStore.setState((s: { items: object[] }) => ({
				items: [
					{
						id: "ntf_desk1",
						kind: "input",
						threadId: id,
						title: "重构 WebSocket",
						body: req.title,
						request: req,
						createdAt: Date.now(),
						deliveries: [],
					},
					...s.items,
				],
			}));
		},
		[THREAD, REASON] as const,
	);

/** 快速作答盖在首页上时，按的是它里面那个 */
const mainButton = (page: Page) =>
	page
		.locator(
			"[role=dialog] [data-ask-main], body:not(:has([data-ask-card][data-where=dialog])) [data-ask-main]",
		)
		.filter({ hasText: "去桌面上操作" })
		.filter({ visible: true })
		.first();

/** 列表刚变过的那一会儿不接点击（免得点错），过了再点 */
/** 先让开发服务器把要去的那一页编好（正式包里是现成的）：慢机器上第一次编译就要几秒，不该算进点击之后的等待。 */
const warm = (page: Page) =>
	page.evaluate(async () => {
		for (const path of [
			"/src/pages/ThreadPage.tsx",
			"/src/components/thread/RightPanel.tsx",
			"/src/components/desktop/DesktopPanel.tsx",
		])
			await import(path as string);
	});

const press = async (page: Page) => {
	await mainButton(page).waitFor();
	await warm(page);
	await page.waitForTimeout(600);
	await mainButton(page).click();
};

const from: Record<string, (page: Page) => Promise<void>> = {
	收件箱: async (page) => {
		await page.goto("/inbox");
		await page.locator("[data-ask-card]").first().waitFor();
		await waitForLogin(page);
	},
	首页: async (page) => {
		await page.goto("/");
		await page.locator("[data-ask-card]").first().waitFor();
		await waitForLogin(page);
	},
	快速作答: async (page) => {
		await page.goto("/");
		await page.getByText("件等你").filter({ visible: true }).first().waitFor();
		await waitForLogin(page);
		await page.evaluate(async () => {
			const m = await import(
				"/src/components/attention/QuickAnswerOverlay.tsx" as string
			);
			m.openQuickAnswer();
		});
	},
};

for (const [place, go] of Object.entries(from))
	test(`${place}里的登录请求：点一下就露出桌面和登录卡，返回先到对话再回来处`, async ({
		page,
		isMobile,
	}) => {
		test.skip(place === "首页" && !isMobile, "电脑首页没有这一列");
		await go(page);
		const start = new URL(page.url()).pathname;
		await press(page);
		const ask = page.getByTestId("desktop-ask").filter({ visible: true });
		await expect(ask).toContainText(REASON);
		await expect(ask.getByRole("button", { name: "我来登录" })).toBeVisible();
		await expect(page).toHaveURL(new RegExp(`/t/${THREAD}$`));
		if (!isMobile) {
			await page.goBack();
			await expect(page).toHaveURL(new RegExp(`${start}$`));
			return;
		}
		await page.goBack();
		await expect(ask).toHaveCount(0);
		await expect(page.getByTestId("desktop-ask-card")).toBeVisible();
		await expect(page).toHaveURL(new RegExp(`/t/${THREAD}$`));
		await page.goBack();
		await expect(page).toHaveURL(new RegExp(`${start}$`));
	});

test("正停在这条线程上从快速作答点过去：照样露出桌面，文件预览也不挡着", async ({
	page,
	isMobile,
}) => {
	await page.goto(`/t/${THREAD}`);
	await page.getByTestId("dock-tray").filter({ visible: true }).waitFor();
	await waitForLogin(page);
	await page.evaluate(
		async ([id]) => {
			const { uiStore } = await import("/src/state/ui.ts" as string);
			uiStore.getState().previewFile({ threadId: id, path: "README.md" });
			const m = await import(
				"/src/components/attention/QuickAnswerOverlay.tsx" as string
			);
			m.openQuickAnswer();
		},
		[THREAD] as const,
	);
	await press(page);
	const card = page
		.getByTestId("desktop-ask")
		.getByRole("button", { name: "我来登录" });
	await card.click({ trial: true });
	if (!isMobile) return;
	await page.goBack();
	await expect(page.getByTestId("desktop-ask-card")).toBeVisible();
});

/** Bot 的对话留几条：空的只看去不去得了电脑，几句的确认有对话时也一样。整段长对话在慢机器上光画就要几秒，不放进来 */
for (const [talk, keep] of [
	["空对话", 0],
	["有几句对话", 6],
] as const)
	test(`Bot 电脑屏上的请求：直接到「助手的电脑」里的登录卡（${talk}）`, async ({
		page,
		isMobile,
	}) => {
		await page.goto("/inbox");
		const act = page
			.locator("[data-ask-main]")
			.filter({ hasText: "去电脑上操作" });
		await act.waitFor();
		// 先有一台在跑的电脑，屏上挂着这件事
		await page.evaluate(
			async ([threadId, reason, keep]) => {
				const load = (path: string) => import(path as string);
				const { mockServer } = await load("/src/mock/index.ts");
				mockServer.entries.set(
					threadId,
					mockServer.entries.get(threadId).slice(0, keep),
				);
				await fetch("/api/v1/bots/bot_primary/computer/wake", {
					method: "POST",
				});
				const slot = mockServer.assistant.sharedComputer;
				for (let i = 0; i < 50 && !slot.orbId; i++)
					await new Promise((r) => setTimeout(r, 100));
				mockServer.desktop.setAsk(slot.orbId, {
					threadId,
					requestId: "bot1",
					kind: "sign_in",
					reason,
				});
				// 先让开发服务器把要去的页面和电脑那一层编好，不算进点击之后的等待
				await load("/src/pages/AssistantPage.tsx");
				await load("/src/components/assistant/ComputerLayer.tsx");
			},
			[MAIN, REASON, keep] as const,
		);
		// 列表刚变过的 450 毫秒内产品有意不接点击（SETTLE_MS，免得点到刚换上来的那张），等过了再点
		await page.waitForTimeout(600);
		await act.click();
		const ask = page.getByTestId("desktop-ask").filter({ visible: true });
		await expect(ask).toContainText(REASON);
		await expect(ask.getByRole("button", { name: "我来登录" })).toBeVisible();
		await expect(page.getByText("这个请求已经结束")).toHaveCount(0);
		// 宽屏上对话就在电脑旁边，手机上返回一步才看得到
		const said = page.locator("[data-entry-id]").filter({ visible: true });
		const talkShown = async () => {
			if (keep > 0) await expect(said.first()).toBeVisible();
			else await expect(said).toHaveCount(0);
		};
		if (!isMobile) return talkShown();
		await page.goBack();
		await expect(ask).toHaveCount(0);
		await expect(page.getByTestId("dock-tray").first()).toBeVisible();
		await talkShown();
		await page.goBack();
		await expect(page).toHaveURL(/\/inbox$/);
	});

test("请求已经结束、机器已经删了、线程没了：都落到说得清的地方", async ({
	page,
}) => {
	const at = (path: string) => `${path}?desktop=1`;
	await page.goto(at(`/t/${THREAD}`));
	await expect(page.getByText("这个请求已经结束")).toBeVisible();
	await expect(page.getByTestId("dock-tray").first()).toBeVisible();
	await expect(page).toHaveURL(new RegExp(`/t/${THREAD}$`));

	await page.goto("/inbox");
	await page.locator("[data-ask-card]").first().waitFor();
	await waitForLogin(page);
	await page.evaluate(
		async ([id]) => {
			const load = (path: string) => import(path as string);
			const { mockServer } = await load("/src/mock/index.ts");
			const { indexStore } = await load("/src/state/stores.ts");
			const s = indexStore.getState();
			mockServer.setOrb({
				...s.orbs[s.threads[id].orbId],
				state: "deleted",
				stateChangedAt: Date.now() + 1000,
			});
			await new Promise((r) => setTimeout(r, 300));
		},
		[THREAD] as const,
	);
	await press(page);
	await expect(page.getByText("orb 已删除").first()).toBeVisible();
	await expect(page.getByTestId("desktop-ask-card")).toBeVisible();

	await page.goto(at("/t/T-0193a1b2-0000-7000-8000-00000000dead"));
	await expect(page.getByRole("button", { name: "回首页" })).toBeVisible();

	// 卡还列着，别处刚答掉
	await page.goto("/inbox");
	const act = page
		.locator("[data-ask-main]")
		.filter({ hasText: "去电脑上操作" });
	await act.waitFor();
	await page.evaluate(async () => {
		const { mockServer } = await import("/src/mock/index.ts" as string);
		mockServer.attention.deskAsks.length = 0;
	});
	await act.click();
	await expect(page.getByText("这个请求已经结束")).toBeVisible();
	await expect(page.getByTestId("computer-empty")).toBeVisible();
});

/** 一排按钮里每个的位置、行数，和字有没有顶到边上（可点范围本来就比看着大，不能比 scrollWidth）。 */
const measure = (row: Locator) =>
	row.evaluate((el) =>
		[...el.querySelectorAll(":scope > :is(button, a)")].map((b) => {
			const range = document.createRange();
			range.selectNodeContents(
				b.querySelector(".grid > [aria-hidden=false]") ?? b,
			);
			const r = b.getBoundingClientRect();
			return {
				x: r.x,
				w: r.width,
				h: r.height,
				inside: range.getBoundingClientRect().width <= r.width - 16,
				lines: new Set(
					[...range.getClientRects()].map((x) => Math.round(x.top)),
				).size,
			};
		}),
	);

test("卡片底部的按钮在 320 宽也不折行，要做的比旁边的宽", async ({
	page,
	isMobile,
}) => {
	test.skip(!isMobile, "只有手机上两个撑满一行");
	await page.setViewportSize({ width: 320, height: 700 });
	for (const lng of ["zh-CN", "en"]) {
		await page.goto("/");
		await page.locator("[data-ask-card]").first().waitFor();
		await waitForLogin(page);
		await mainButton(page).waitFor();
		const speak = () =>
			page.evaluate(async (l) => {
				const m = await import("/src/i18n/index.ts" as string);
				await m.default.changeLanguage(l);
			}, lng);
		const check = (box: Awaited<ReturnType<typeof measure>>) => {
			const [no, yes] = box;
			expect(box, lng).toHaveLength(2);
			expect(yes?.w, lng).toBeGreaterThan((no?.w ?? 0) + 20);
			for (const b of box) {
				// 量出来会带 40.00006 这样的浮点误差
				expect(Math.abs(b.h - 40), lng).toBeLessThanOrEqual(0.01);
				expect(b.lines, lng).toBe(1);
				expect(b.inside, lng).toBe(true);
			}
		};
		await speak();
		check(
			await measure(page.locator(".ask-acts:has(a[data-ask-main])").first()),
		);

		// 要点两次的：点第一下前后都比旁边的宽，位置不变
		await page.goto("/inbox");
		await page.locator(".ask-acts [data-twice]").first().waitFor();
		await speak();
		const row = page.locator(".ask-acts:has([data-twice])").first();
		await row.scrollIntoViewIfNeeded();
		await page.waitForTimeout(600);
		const before = await measure(row);
		check(before);
		await row.locator("[data-twice]").click();
		await expect(row.getByRole("status")).not.toBeEmpty();
		// 按下去会缩到 98% 再弹回
		await page.waitForTimeout(300);
		const after = await measure(row);
		check(after);
		expect(
			after.map(({ x, w }) => [x, w]),
			lng,
		).toEqual(before.map(({ x, w }) => [x, w]));
	}
});
