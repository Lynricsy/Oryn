/**
 * 首页点了发送就一定发出去，之后接着打的字（含拼音选到一半）进新线程，不丢、不乱序。
 * 真的保存、跳转、焦点与输入法，jsdom 测不出来。
 */
import { expect, type Page, test } from "@playwright/test";
import { box, goTo, open, probe, send } from "./composer-probe";

test("首页草稿正在保存时点发送、接着写：照样新建，后写的带进新线程", async ({
	page,
	isMobile,
}) => {
	await open(page, "/");
	const prompt = page.getByRole("textbox", { name: "提示词" });
	await prompt.waitFor();
	await probe(page, "hold", "PUT composer/home-draft");
	await prompt.fill("修登录");
	await page.waitForFunction(
		() => Reflect.get(globalThis, "__probe").held === 1,
	);
	await send(page).click();
	await prompt.press("End");
	await prompt.pressSequentially("，再改首页");
	await probe(page, "release");
	// 电脑上跳转途中手不停：落进新线程，顺序不乱。触屏发出后收起键盘
	const more = isMobile ? "" : "和设置页，最后把用例补上再跑一遍";
	await page.keyboard.type(more, { delay: 60 });
	await expect(box(page)).toHaveValue(`，再改首页${more}`);
	await expect(
		page.getByTestId("transcript").getByText("修登录", { exact: true }),
	).toBeVisible();
	await goTo(page, "/");
	await expect(prompt).toHaveValue("");
});

/** 模拟拼音输入法：`spell` 逐个字母选词，`pick` 上屏。只有 Chromium 能模拟。 */
async function pinyin(page: Page) {
	const cdp = await page.context().newCDPSession(page);
	const key = async (name: string) => {
		const event = { windowsVirtualKeyCode: 229, key: name };
		await cdp.send("Input.dispatchKeyEvent", { type: "rawKeyDown", ...event });
		await cdp.send("Input.dispatchKeyEvent", { type: "keyUp", ...event });
	};
	const spell = async (letters: string) => {
		for (let n = 1; n <= letters.length; n++) {
			await key("Process");
			await cdp.send("Input.imeSetComposition", {
				text: letters.slice(0, n),
				selectionStart: n,
				selectionEnd: n,
			});
		}
	};
	const pick = async (word: string, by = "Process") => {
		await key(by);
		await cdp.send("Input.insertText", { text: word });
	};
	return { spell, pick };
}

for (const [where, typed, left, rest] of [
	["句首", "", 0, "改用新的login"],
	["句中", "再首页", 2, "再改用新的login首页"],
	["句尾", "再把首页", 0, "再把首页改用新的login"],
] as const)
	test(`首页发送后接着用拼音打，跳转时正选到${where}：不混进字母，顺序不乱`, async ({
		page,
		isMobile,
		browserName,
	}) => {
		test.skip(browserName !== "chromium", "只有 Chromium 能模拟输入法");
		await open(page, "/");
		const prompt = page.getByRole("textbox", { name: "提示词" });
		await prompt.click();
		const ime = await pinyin(page);
		await ime.spell("xiudenglu");
		await ime.pick("修登录");
		await probe(page, "hold", "POST threads");
		await send(page).click();
		await prompt.press("End");
		for (const word of typed) {
			await ime.spell("zi");
			await ime.pick(word);
		}
		for (let n = 0; n < left; n++) await page.keyboard.press("ArrowLeft");
		await ime.spell("gaiyo");
		await probe(page, "release");
		await expect(box(page)).toHaveValue(typed);
		// 触屏发出后收起键盘，要再点一下才接着打
		if (isMobile) {
			await box(page).click();
			await box(page).press("End");
			for (let n = 0; n < left; n++) await page.keyboard.press("ArrowLeft");
		}
		await ime.spell("gaiyongxinde");
		await ime.pick("改用新的");
		// 开着拼音打英文，回车上屏：留下，也不会发出去
		await ime.spell("login");
		await ime.pick("login", "Enter");
		await expect(box(page)).toHaveValue(rest);
		await expect(
			page.getByTestId("transcript").getByText("修登录", { exact: true }),
		).toBeVisible();
		await goTo(page, "/");
		await expect(prompt).toHaveValue("");
	});

test("首页发送后光标移到句中接着打，跳转后还在那里", async ({
	page,
	isMobile,
}) => {
	test.skip(isMobile, "触屏发出后收起键盘");
	await open(page, "/");
	const prompt = page.getByRole("textbox", { name: "提示词" });
	await prompt.waitFor();
	await probe(page, "hold", "POST threads");
	await prompt.fill("修登录");
	await prompt.press("Enter");
	await page.keyboard.type("再首页");
	await page.keyboard.press("ArrowLeft");
	await page.keyboard.press("ArrowLeft");
	await probe(page, "release");
	await page.keyboard.type("改一下这个用了很久的老旧", { delay: 60 });
	await expect(box(page)).toHaveValue("再改一下这个用了很久的老旧首页");
});

test("首页新建途中接着写：带进新线程，首页不留下", async ({ page }) => {
	await open(page, "/");
	const prompt = page.getByRole("textbox", { name: "提示词" });
	await prompt.waitFor();
	await probe(page, "hold", "POST threads");
	await prompt.fill("修登录");
	await send(page).click();
	await prompt.press("End");
	await prompt.pressSequentially("，再改首页");
	await probe(page, "release");
	await expect(box(page)).toHaveValue("，再改首页");
	await goTo(page, "/");
	await expect(prompt).toHaveValue("");
});
