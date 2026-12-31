/** 手机上右侧栏的进出过渡：放了哪几段动画、放在谁身上，要真浏览器才看得到。 */
import { expect, type Page, test } from "@playwright/test";

const THREAD = "T-0193a1b2-0000-7000-8000-00000000a001";
const SPACE = "/space/spc_01JD0000000000000000SPC001";
const ROOM = "/assistant/rooms/room_01JDROOMLAUNCH000000000001";
/** 整页露出来、换页签、Bot 换分页、对话移回来 */
const NAMES = [
	"rail-layer-in",
	"rail-tab-in",
	"rail-pane-in",
	"rail-under-in",
	"rail-drop",
];

/** 做一件事，返回这期间放过的动画（去重，按先后）。 */
async function played(page: Page, act: () => Promise<unknown>) {
	await page.evaluate((names) => {
		const w = window as unknown as { __played: string[]; __spy?: boolean };
		w.__played = [];
		if (w.__spy) return;
		w.__spy = true;
		document.addEventListener(
			"animationstart",
			(e) =>
				names.includes(e.animationName) && w.__played.push(e.animationName),
			true,
		);
	}, NAMES);
	await act();
	await page.waitForTimeout(500);
	return page.evaluate(() => [
		...new Set((window as unknown as { __played: string[] }).__played),
	]);
}

const seen = (page: Page, id: string) =>
	page.getByTestId(id).filter({ visible: true }).last();

async function openInfo(page: Page) {
	await seen(page, "thread-view-menu").click();
	await page.locator("[data-view=info]").click();
}

test.beforeEach(({ isMobile }) => {
	test.skip(!isMobile, "只有手机上侧栏是盖住对话的一页");
});

test("线程：第一次打开只有整页的过渡，换页签才淡入；点返回对话移回来，系统后退不再叠一段", async ({
	page,
}) => {
	await page.goto(`/t/${THREAD}`);
	await expect(seen(page, "thread-view-menu")).toBeVisible();
	expect(await played(page, () => openInfo(page))).toEqual(["rail-layer-in"]);
	expect(
		await played(page, async () => {
			await seen(page, "thread-view-menu").click();
			await page.locator("[data-view=files]").click();
		}),
	).toEqual(["rail-tab-in"]);
	expect(await played(page, () => seen(page, "rail-to-chat").click())).toEqual([
		"rail-under-in",
	]);
	await expect(page.getByTestId("transcript-pane")).not.toHaveAttribute(
		"inert",
		/.*/,
	);

	await openInfo(page);
	expect(await played(page, () => page.goBack())).toEqual([]);
	await expect(page.getByTestId("transcript-pane")).not.toHaveAttribute(
		"inert",
		/.*/,
	);
	expect(new URL(page.url()).pathname).toBe(`/t/${THREAD}`);
});

test("文件：点开从右边进来，返回移回来，放完不留到下次露出来", async ({
	page,
}) => {
	await page.goto(`/t/${THREAD}`);
	await seen(page, "thread-view-menu").click();
	await page.locator("[data-view=files]").click();
	const readme = page.getByRole("treeitem", { name: "README.md" });
	await expect(readme).toBeVisible();
	await page.waitForTimeout(400);
	expect(await played(page, () => readme.click())).toEqual(["rail-layer-in"]);
	const back = page.getByRole("button", { name: "返回列表" });
	expect(await played(page, () => back.click())).toEqual(["rail-under-in"]);
	await expect(readme).toBeVisible();
	expect(await played(page, () => seen(page, "rail-to-chat").click())).toEqual([
		"rail-under-in",
	]);
	expect(
		await played(page, async () => {
			await seen(page, "thread-view-menu").click();
			await page.locator("[data-view=files]").click();
		}),
	).toEqual(["rail-layer-in"]);
});

/** 文件页的列表，动效按 `motion` 选；系统一直开着「减弱动态」。 */
async function openFiles(page: Page, motion: "full" | "reduce") {
	await page.emulateMedia({ reducedMotion: "reduce" });
	await page.addInitScript(
		(m) => localStorage.setItem("oryn.theme", JSON.stringify({ motion: m })),
		motion,
	);
	await page.goto(`/t/${THREAD}`);
	await seen(page, "thread-view-menu").click();
	await page.locator("[data-view=files]").click();
	const readme = page.getByRole("treeitem", { name: "README.md" });
	await expect(readme).toBeVisible();
	await page.waitForTimeout(400);
	return readme;
}

test("系统减弱动态、Oryn 选完整动效：展开文件夹照样有过渡", async ({
	page,
}) => {
	await openFiles(page, "full");
	const docs = page.getByRole("treeitem", { name: "docs" });
	expect(await played(page, () => docs.click())).toEqual(["rail-drop"]);
});

test("减少动效时点开文件、返回：换回完整动效后侧栏再露出来不重放", async ({
	page,
}) => {
	const readme = await openFiles(page, "reduce");
	const full = async () => {
		await page.evaluate(() => {
			document.documentElement.dataset.motion = "full";
		});
		// 换设置本身会让露着的侧栏页放一次，等它放完
		await page.waitForTimeout(400);
	};
	/** 放过一段以后收起侧栏再打开 */
	const reopen = () =>
		played(page, async () => {
			await seen(page, "rail-to-chat").click();
			await page.waitForTimeout(400);
			await seen(page, "thread-view-menu").click();
			await page.locator("[data-view=files]").click();
		});
	await readme.click();
	await page.waitForTimeout(400);
	await full();
	expect(await reopen()).toEqual(["rail-under-in", "rail-layer-in"]);
	await page.evaluate(() => {
		document.documentElement.dataset.motion = "reduce";
	});
	await page.getByRole("button", { name: "返回列表" }).click();
	await page.waitForTimeout(400);
	await full();
	expect(await reopen()).toEqual(["rail-under-in", "rail-layer-in"]);
});

test("线程：换到要现下载的页签，占位也淡入，不等下载完", async ({ page }) => {
	await page.route("**/files/FilesPanel*", async (route) => {
		await new Promise((done) => setTimeout(done, 1500));
		await route.continue();
	});
	await page.goto(`/t/${THREAD}`);
	await openInfo(page);
	expect(
		await played(page, async () => {
			await seen(page, "thread-view-menu").click();
			await page.locator("[data-view=files]").click();
		}),
	).toEqual(["rail-tab-in"]);
});

for (const [name, url] of [
	["Bot", "/assistant"],
	["群聊", ROOM],
] as const)
	test(`${name}：第二次打开也只有整页的过渡，换分页放到一半就关掉也一样`, async ({
		page,
	}) => {
		await page.goto(url);
		const tab = (i: number) =>
			page.locator("[data-rail-tab]").filter({ visible: true }).nth(i).click();
		const open = () => seen(page, "rail-toggle").click();
		const back = () => seen(page, "rail-to-chat").click();
		expect(await played(page, open)).toEqual(["rail-layer-in"]);
		expect(await played(page, () => tab(1))).toEqual(["rail-pane-in"]);
		expect(await played(page, back)).toEqual(["rail-under-in"]);
		expect(await played(page, open)).toEqual(["rail-layer-in"]);
		await tab(0);
		await back();
		await page.waitForTimeout(500);
		expect(await played(page, open)).toEqual(["rail-layer-in"]);
	});

test("Space：点返回对话移回来", async ({ page }) => {
	await page.goto(SPACE);
	expect(
		await played(page, () =>
			page.locator("[data-space-tab=threads]").first().click(),
		),
	).toEqual(["rail-layer-in"]);
	expect(await played(page, () => seen(page, "rail-to-chat").click())).toEqual([
		"rail-under-in",
	]);
});
