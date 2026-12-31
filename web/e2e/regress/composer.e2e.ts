/**
 * 输入框里的内容不丢、不重发：断网时发送与操作排队消息、附件没传完就切走或刷新、发送途中接着写、撤销与重做、很多附件。
 * 真的按键、撤销、刷新与布局，jsdom 测不出来。
 */
import { expect, test } from "@playwright/test";
import {
	attach,
	box,
	goTo,
	messages,
	open,
	pinyin,
	probe,
	ROOM,
	send,
	strip,
	T1,
	T2,
} from "./composer-probe";

test("断网时发两条：按先后等着，取消的回到输入框，连上后只发一次", async ({
	page,
}) => {
	await open(page, `/t/${T1}`);
	await box(page).waitFor();
	await probe(page, "offline", true);
	await box(page).fill("第一条");
	await send(page).click();
	await expect(box(page)).toHaveValue("");
	await box(page).fill("第二条");
	await send(page).click();
	await expect(page.getByText("恢复连接后发送")).toHaveCount(2);
	await page.getByRole("button", { name: "不发了，放回输入框" }).last().click();
	await expect(box(page)).toHaveValue("第二条");
	expect(await messages(page)).toEqual([]);

	await probe(page, "offline", false);
	await expect(page.getByText("恢复连接后发送")).toHaveCount(0);
	await expect
		.poll(async () => (await messages(page)).map((f) => f.message))
		.toEqual(["第一条"]);
	await page.waitForTimeout(500);
	expect(await messages(page)).toHaveLength(1);
});

test("断网时发「!命令」、点中断：说明没有做成，命令原文还在", async ({
	page,
}) => {
	await open(page, `/t/${T2}`);
	await box(page).waitFor();
	const abort = page
		.getByRole("button", { name: "中断" })
		.filter({ visible: true })
		.last();
	await expect(abort).toBeVisible();
	await probe(page, "offline", true);
	await box(page).fill("!ls -la");
	await send(page).click();
	await expect(box(page)).toHaveValue("!ls -la");
	await abort.click();
	await expect(page.getByText("没有连接，没有停止")).toBeVisible();
});

test("附件没传完就切到别的线程：回来还在，传完能发", async ({ page }) => {
	await open(page, `/t/${T1}`);
	await box(page).waitFor();
	await probe(page, "hold", "POST attachments");
	await attach(page, ["报告.txt"]);
	await expect(strip(page)).toContainText("报告.txt");
	await goTo(page, `/t/${T2}`);
	await expect(strip(page)).toHaveCount(0);
	await probe(page, "release");
	await goTo(page, `/t/${T1}`);
	await expect(strip(page)).toContainText("报告.txt");
	await expect(strip(page).locator("[data-status=done]")).toHaveCount(1);
	await send(page).click();
	await expect.poll(async () => (await messages(page)).length).toBe(1);
	expect((await messages(page))[0]?.orynAttachments).toHaveLength(1);
});

test("附件没传完就刷新：说明要重新添加，不会当作发出去了", async ({ page }) => {
	await open(page, `/t/${T1}`);
	await box(page).waitFor();
	// 页内 mock 刷新后重建，草稿靠本机底稿带过去
	await page.evaluate(() => {
		Reflect.get(globalThis, "__probe").draftDown = true;
	});
	await probe(page, "hold", "POST attachments");
	await attach(page, ["报告.txt"]);
	await box(page).press("End");
	await box(page).pressSequentially("总结");
	page.on("dialog", (d) => void d.accept());
	await page.reload();
	await expect(box(page)).toHaveValue(/总结/);
	await expect(strip(page)).toContainText("请重新添加");
	await send(page).click();
	await expect(page.getByText("没有发出：")).toContainText("报告.txt");
	expect(await messages(page)).toEqual([]);
	await page.getByRole("button", { name: "移除并发送" }).click();
	await expect
		.poll(async () => (await messages(page)).map((f) => f.message))
		.toEqual(["总结"]);
});

test("首页断网时发送：连上后新建一条", async ({ page }) => {
	await open(page, "/");
	const prompt = page.getByRole("textbox", { name: "提示词" });
	await prompt.waitFor();
	await probe(page, "offline", true);
	await prompt.fill("地铁里写的");
	await send(page).click();
	await expect(page.getByTestId("home-offline")).toBeVisible();
	await probe(page, "offline", false);
	await expect(page).toHaveURL(/\/t\//);
	await goTo(page, "/");
	await expect(prompt).toHaveValue("");
});

test("房间发言途中接着写：只去掉发出的那段", async ({ page }) => {
	await open(page, `/assistant/rooms/${ROOM}`);
	const input = page.getByRole("textbox", { name: "在房间里发言" });
	await input.waitFor();
	await probe(page, "hold", `POST rooms/${ROOM}/messages`);
	await input.fill("大家好");
	await send(page).click();
	await input.press("End");
	await input.pressSequentially("，今天看两件事");
	await probe(page, "release");
	await expect(input).toHaveValue("，今天看两件事");
	await expect(send(page)).toBeEnabled();
});

test("引导子 agent 途中接着写：只去掉发出的那段", async ({ page }) => {
	await open(page, `/t/${T2}`);
	await box(page).waitFor();
	await goTo(page, `/t/${T1}/agent/Reconnect`);
	const input = page.getByRole("textbox", { name: "引导这个子 agent…" });
	await input.waitFor();
	await probe(page, "hold", "steer_subagent");
	await input.fill("先看 hub.go");
	await send(page).click();
	await input.press("End");
	await input.pressSequentially("，再看测试");
	await probe(page, "release");
	await expect(input).toHaveValue("，再看测试");
	expect(await messages(page)).toHaveLength(1);
});

test("撤销与重做：打字、加附件一步步退回去再回来", async ({ page }) => {
	await open(page, `/t/${T1}`);
	await box(page).click();
	await page.keyboard.type("看看这个");
	await attach(page, ["a.txt"]);
	await expect(strip(page).locator("[data-status=done]")).toHaveCount(1);
	const placed = await box(page).inputValue();
	expect(placed).not.toBe("看看这个");
	await box(page).focus();
	await page.keyboard.press("Control+z");
	await expect(box(page)).toHaveValue("看看这个");
	await expect(strip(page)).toHaveCount(0);
	await page.keyboard.press("Control+Shift+z");
	await expect(box(page)).toHaveValue(placed);
	await expect(strip(page).locator("[data-status=done]")).toHaveCount(1);
	await page.keyboard.press("Control+z");
	await page.keyboard.press("Control+z");
	await expect(box(page)).toHaveValue("");
});

test("一次加 30 个附件：都收下，输入框还在屏幕里", async ({ page }) => {
	await open(page, `/t/${T1}`);
	await box(page).waitFor();
	await attach(
		page,
		Array.from({ length: 30 }, (_, i) => `日志-${i + 1}.txt`),
	);
	await expect(strip(page).locator("[data-status=done]")).toHaveCount(30);
	await expect(box(page)).toBeInViewport();
	await expect(send(page)).toBeInViewport();
	const height = page.viewportSize()?.height ?? 0;
	expect((await strip(page).boundingBox())?.height).toBeLessThan(height * 0.4);
});

test("多行换成更长的单段后输入框缩回去；变窄后重新量高", async ({ page }) => {
	await open(page, `/t/${T1}`);
	await box(page).waitFor();
	const height = async () => (await box(page).boundingBox())?.height ?? 0;
	const fits = () =>
		box(page).evaluate((el) => el.scrollHeight <= el.clientHeight);
	await box(page).fill(Array.from({ length: 12 }, (_, i) => `${i}`).join("\n"));
	const tall = await height();
	await box(page).fill("把这一段换成更长的单段文字，看看高度。".repeat(3));
	await expect.poll(height).toBeLessThan(tall / 2);
	const before = await height();
	await page.setViewportSize({ width: 340, height: 844 });
	await expect.poll(fits).toBe(true);
	expect(await height()).toBeGreaterThanOrEqual(before);
});

test("附件名不被移除按钮挡住；折叠的粘贴与前面的字隔开", async ({ page }) => {
	await open(page, `/t/${T1}`);
	await box(page).waitFor();
	await attach(page, ["f1.txt", "a.md"]);
	await expect(strip(page).locator("[data-status=done]")).toHaveCount(2);
	for (const name of ["f1.txt", "a.md"]) {
		const card = strip(page).locator("li", { hasText: name });
		const text = await card.getByText(name, { exact: true }).boundingBox();
		const close = await card
			.getByRole("button", { name: new RegExp(`^移除.*${name}`) })
			.boundingBox();
		expect((text?.x ?? 0) + (text?.width ?? 0)).toBeLessThanOrEqual(
			close?.x ?? 0,
		);
	}
	await box(page).fill("前文");
	await box(page).evaluate((el) => {
		const data = new DataTransfer();
		data.setData("text/plain", "行\n".repeat(15));
		el.dispatchEvent(
			new ClipboardEvent("paste", {
				clipboardData: data,
				bubbles: true,
				cancelable: true,
			}),
		);
	});
	await expect(box(page)).toHaveValue(/^前文 \S/);
});

test("存了很多条长常用语：首页与线程的输入框不被撑出屏幕，小条里都能找到", async ({
	page,
	isMobile,
}) => {
	await open(page, "/");
	const prompt = page.getByRole("textbox", { name: "提示词" });
	await prompt.waitFor();
	await page.evaluate(async () => {
		for (let i = 1; i <= 15; i++)
			await fetch("/api/v1/composer/phrases", {
				method: "POST",
				headers: { "Content-Type": "application/json" },
				body: JSON.stringify({
					text: `第 ${i} 条：${"改完先跑相关测试，再写更新日志。".repeat(20)}`,
				}),
			});
	});
	const chips = page.getByTestId("composer-suggestions");
	const last = chips.getByRole("button", { name: /第 15 条/ });
	const width = page.viewportSize()?.width ?? 0;
	for (const path of ["/", `/t/${T1}`]) {
		await goTo(page, path);
		// 手机上线程的输入框平时一行，点进去才有常用语
		if (isMobile && path !== "/") await box(page).tap();
		await expect(last).toHaveCount(1);
		await expect(send(page)).toBeInViewport({ ratio: 1 });
		const strip = await chips.boundingBox();
		expect((strip?.x ?? 0) + (strip?.width ?? 0)).toBeLessThanOrEqual(width);
		// 进线程后候选会再取一次，按钮可能换新
		await expect(async () => {
			await last.scrollIntoViewIfNeeded();
			await expect(last).toBeInViewport({ timeout: 1000 });
		}).toPass();
	}
});

test("手机：输入框平时一行，点一下就能打字，点到别处收回；对话一直停在底部", async ({
	page,
	isMobile,
}) => {
	test.skip(!isMobile, "只有手机宽度收成一行");
	await open(page, `/t/${T1}`);
	const tray = page.getByTestId("dock-tray");
	const height = async () => (await tray.boundingBox())?.height ?? 0;
	const fromEnd = () =>
		page
			.getByTestId("transcript")
			.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight);
	await box(page).waitFor();
	await expect.poll(fromEnd).toBeLessThan(2);
	const oneLine = await page.getByTestId("composer-row").boundingBox();
	expect(oneLine?.height).toBeLessThan(60);
	const folded = await height();

	await box(page).tap();
	await expect(box(page)).toBeFocused();
	await expect.poll(height).toBeGreaterThan(folded + 60);
	await page.keyboard.type("写到一半");
	expect(await fromEnd()).toBeLessThan(2);

	await page.touchscreen.tap(195, 200);
	await box(page).blur();
	await expect.poll(height).toBe(folded);
	await expect(box(page)).toHaveValue("写到一半");
	await expect.poll(fromEnd).toBeLessThan(2);
});

test("工作时用拼音发一条：选词途中按回车不发，发出去是完整的一条旁问", async ({
	page,
	isMobile,
	browserName,
}) => {
	test.skip(browserName !== "chromium", "只有 Chromium 能模拟输入法");
	await open(page, `/t/${T2}`);
	// 手机上没有悬停的指针：用鼠标点会让指针停在页脚读数上，打字途中弹出详情卡
	if (isMobile) await box(page).tap();
	else await box(page).click();
	const ime = await pinyin(page);
	await ime.spell("xian");
	await ime.pick("先");
	await ime.spell("gaiyongxinde");
	await ime.pick("改用新的");
	await ime.spell("login");
	await ime.pick("login", "Enter");
	await expect(box(page)).toHaveValue("先改用新的login");
	expect(await messages(page)).toEqual([]);
	if (isMobile) await send(page).click();
	else await box(page).press("Enter");
	await expect(box(page)).toHaveValue("");
	await expect
		.poll(async () => messages(page))
		.toMatchObject([
			{ type: "steer", message: "先改用新的login", orynAside: true },
		]);
});
