/**
 * 登录请求只在一处摊开，和桌面面板下面那排控件怎么换行：都要真的排版才看得出来。
 */
import { expect, type Page, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";

async function open(page: Page, touch: boolean) {
	await page.addInitScript(() =>
		localStorage.setItem("oryn.panel.width", "420"),
	);
	await page.goto(`/t/${THREAD}`);
	if (touch) {
		await page.getByTestId("thread-view-menu").first().click();
		await page.locator("[data-view=desktop]").first().click();
	} else {
		await page.getByTestId("dock-tray").first().waitFor();
		await page.evaluate(async () => {
			const { uiStore } = await import("/src/state/ui.ts" as string);
			uiStore.getState().openPanel("desktop");
		});
	}
	await page.getByTestId("desktop-dock").waitFor();
}

/** 让环境报上来一条登录请求（`ask`），或 agent 正在操作 */
const control = (page: Page, ask: boolean) =>
	page.evaluate(
		async ([id, ask]) => {
			const { indexStore, getThreadStore } = await import(
				"/src/state/stores.ts" as string
			);
			const st = getThreadStore(id);
			const orbId = st.getState().thread.orbId;
			const reason = "登录 GitHub 测试号";
			indexStore.setState(
				(s: { orbs: Record<string, { desktop: object }> }) => {
					const orb = s.orbs[orbId];
					const next = ask
						? {
								state: "ask",
								userHeld: false,
								ask: { threadId: id, requestId: "r1", kind: "sign_in", reason },
							}
						: { state: "agent", userHeld: false, agentUsing: true };
					return {
						orbs: {
							...s.orbs,
							[orbId]: {
								...orb,
								stateChangedAt: Number.MAX_SAFE_INTEGER,
								desktop: { ...orb.desktop, control: next },
							},
						},
					};
				},
			);
			st.setState({
				pendingUi: ask
					? [
							{
								type: "extension_ui_request",
								id: "r1",
								method: "select",
								title: `需要你操作桌面（登录）：${reason}`,
								options: ["完成", "跳过"],
							},
						]
					: [],
			});
		},
		[THREAD, ask] as const,
	);

test("桌面面板开着时对话底下只有一行，换到别的页签又是整张", async ({
	page,
}, info) => {
	test.skip(
		info.project.name !== "desktop",
		"手机上面板盖住对话，不会同时露着",
	);
	await open(page, false);
	await control(page, true);
	await expect(page.getByTestId("desktop-ask")).toBeVisible();
	await expect(page.getByTestId("desktop-ask-line")).toBeVisible();
	await expect(page.getByTestId("desktop-ask-card")).toHaveCount(0);
	await page.evaluate(async () => {
		const { uiStore } = await import("/src/state/ui.ts" as string);
		uiStore.getState().openPanel("info");
	});
	await expect(page.getByTestId("desktop-ask-card")).toBeVisible();
	await expect(page.getByTestId("desktop-ask-line")).toHaveCount(0);
});

test("临时预览的文件盖住桌面时对话里是整张卡，关掉预览又收成一行", async ({
	page,
}, info) => {
	test.skip(
		info.project.name !== "desktop",
		"手机上面板盖住对话，不会同时露着",
	);
	await open(page, false);
	await control(page, true);
	await expect(page.getByTestId("desktop-ask-line")).toBeVisible();
	const preview = (path: string | null) =>
		page.evaluate(
			async ([threadId, path]) => {
				const { uiStore } = await import("/src/state/ui.ts" as string);
				uiStore.getState().previewFile(path ? { threadId, path } : null);
			},
			[THREAD, path] as const,
		);
	await preview("README.md");
	await expect(page.getByTestId("desktop-ask-card")).toBeVisible();
	await expect(page.getByTestId("desktop-ask-line")).toHaveCount(0);
	await preview(null);
	await expect(page.getByTestId("desktop-ask-line")).toBeVisible();
	await expect(page.getByTestId("desktop-ask-card")).toHaveCount(0);

	// 卡上的「打开桌面」要真的露出桌面，不能还被预览盖着
	await preview("README.md");
	await page
		.getByTestId("desktop-ask-card")
		.getByRole("button", { name: "打开桌面" })
		.click();
	await expect(page.getByTestId("desktop-ask-line")).toBeVisible();
	await page.getByTestId("desktop-ask-line").click();
	await expect(
		page.getByTestId("desktop-ask").getByRole("button").first(),
	).toBeFocused();
});

test("英文大字号放不下一行时，按钮整组换到下一行并和状态左对齐；任务栏还能滑的那边渐隐", async ({
	page,
}, info) => {
	await open(page, info.project.name === "touch");
	await control(page, false);
	await page.evaluate(async () => {
		const m = await import("/src/i18n/index.ts" as string);
		await m.default.changeLanguage("en");
		document.documentElement.style.fontSize = "24px";
	});
	const actions = page.getByTestId("desktop-actions");
	const who = page.getByTestId("desktop-who");
	await expect
		.poll(async () => {
			const a = await actions.boundingBox();
			const w = await who.boundingBox();
			return a && w && a.y >= w.y + w.height && Math.abs(a.x - w.x) < 2;
		})
		.toBe(true);
	// 组里的按钮都在同一行
	const tops = await actions.locator(":scope > *").evaluateAll((l) =>
		l.map((e) => {
			const r = e.getBoundingClientRect();
			return r.top + r.height / 2;
		}),
	);
	expect(Math.max(...tops) - Math.min(...tops)).toBeLessThan(2);

	const dock = page.getByTestId("desktop-dock").getByRole("toolbar");
	await expect(dock).toHaveAttribute("data-more-end", "");
	await expect(dock).not.toHaveAttribute("data-more-start");
	await dock.evaluate((e) => e.scrollTo(e.scrollWidth, 0));
	await expect(dock).toHaveAttribute("data-more-start", "");
	await expect(dock).not.toHaveAttribute("data-more-end");
});
