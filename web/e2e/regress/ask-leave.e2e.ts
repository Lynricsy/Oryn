/**
 * 写到一半的内容不丢：表单类与分步提问换页、后退、旋转后接着填，提问没了能复制；回答只在内存里，刷新前先问；要手动保存的整页表单离开前先确认。
 * 真的浏览器历史与刷新，jsdom 测不出来。
 */
import { expect, type Page, test } from "@playwright/test";

const T1 = "T-0193a1b2-0000-7000-8000-00000000a001";
const T2 = "T-0193a1b2-0000-7000-8000-00000000a002";
const LONG = "第一段写了很久。第二段也写了很久。";
const LOST = "ask-lost-answer";

const FORM = {
	type: "extension_ui_request",
	id: "form-1",
	method: "form",
	html: `<form><h3>发布前确认</h3>
		<label>说明 <textarea name="note"></textarea></label>
		<fieldset><legend>选哪版</legend>
			<label><input type="radio" name="v" value="A"> 稳定版</label>
			<label><input type="radio" name="v" value="B"> 预览版</label></fieldset>
		<label>部署密码 <input type="password" name="pw"></label></form>`,
};
const STEPS = {
	type: "extension_ui_request",
	id: "steps-1",
	method: "ask",
	questions: [
		{ id: "q1", question: "报告叫什么？", options: [{ label: "系统信息" }] },
		{ id: "q2", question: "发给谁？", options: [{ label: "自己" }] },
	],
};

/** 页内 mock 后端里用到的部分（`src/mock/server.ts` 的 `MockServer`，`oryn.debug` 打开时挂在 window 上）。 */
interface MockProbe {
	pendingUi: Map<string, object[]>;
	broadcast(msg: object, threadId: string): void;
	onClient(
		socket: { deliver(msg: object): void },
		msg: { type: string; id?: string; threadId: string; frame: object },
	): void;
}

/** 页内 mock 一建好就挂上这些提问；刷新后页面重新建 mock，照样挂上。 */
const ask = (page: Page, req: object | null) =>
	page.addInitScript(
		([threadId, pending]) => {
			localStorage.setItem("oryn.debug", "1");
			let mock: MockProbe | undefined;
			Object.defineProperty(globalThis, "__orynMock", {
				configurable: true,
				get: () => mock,
				set: (m: MockProbe) => {
					mock = m;
					m.pendingUi.set(threadId, pending ? [pending] : []);
				},
			});
		},
		[T1, req] as const,
	);

/** 不刷新页面换到别处，同侧栏链接与快捷键走的路由。 */
const goTo = (page: Page, path: string) =>
	page.evaluate((to) => {
		history.pushState({ idx: (history.state?.idx ?? 0) + 1 }, "", to);
		dispatchEvent(new PopStateEvent("popstate", { state: history.state }));
	}, path);

/** 在别的设备上作答：控制面广播 `ui.resolved`。 */
const resolveElsewhere = (page: Page, requestId: string) =>
	page.evaluate(
		([threadId, id]) => {
			const { __orynMock: mock } = globalThis as unknown as {
				__orynMock: MockProbe;
			};
			mock.pendingUi.set(threadId, []);
			mock.broadcast(
				{ type: "ui.resolved", threadId, requestId: id },
				threadId,
			);
		},
		[T1, requestId] as const,
	);

const composer = (page: Page) =>
	page.getByRole("textbox", { name: "消息", exact: true });

/** 记下页面写进本机存储与请求体的每一次内容，不只看最后剩下什么；在 `goto` 之前调。 */
async function writes(page: Page): Promise<string[]> {
	const log: string[] = [];
	await page.exposeFunction("__wrote", (v: string) => void log.push(v));
	await page.addInitScript(() => {
		const wrote = (v: unknown) =>
			Reflect.get(globalThis, "__wrote")(JSON.stringify(v));
		const set = Storage.prototype.setItem;
		Storage.prototype.setItem = function (k, v) {
			wrote([k, v]);
			set.call(this, k, v);
		};
		for (const name of ["put", "add"] as const) {
			const write = IDBObjectStore.prototype[name];
			IDBObjectStore.prototype[name] = function (value, key) {
				wrote(value);
				return key === undefined
					? write.call(this, value)
					: write.call(this, value, key);
			};
		}
		// 页内 mock 接住了接口请求，网络上看不到：在 fetch 这一层记
		const send = globalThis.fetch;
		globalThis.fetch = async (input, init) => {
			wrote(await new Request(input, init).clone().text());
			return send(input, init);
		};
	});
	return log;
}

test("表单提问：换线程、后退、旋转后接着填，哪里都不写；刷新前先问", async ({
	page,
}) => {
	const log = await writes(page);
	await ask(page, FORM);
	await page.goto(`/t/${T2}`);
	await composer(page).waitFor();
	await goTo(page, `/t/${T1}`);
	const form = page.getByTestId("ask-form");
	const note = form.locator("textarea[name=note]");
	await note.fill(LONG);
	await form.getByText("预览版").click();
	await page.goBack();
	await expect(page).toHaveURL(new RegExp(T2));
	await goTo(page, `/t/${T1}`);
	await expect(note).toHaveValue(LONG);
	await expect(form.locator("input[value=B]")).toBeChecked();

	await form.locator("input[name=pw]").fill("占位密码");
	await page.goBack();
	await expect(page).toHaveURL(new RegExp(T2));
	await goTo(page, `/t/${T1}`);
	await expect(form.locator("input[name=pw]")).toHaveValue("占位密码");

	const size = page.viewportSize();
	if (size) {
		await page.setViewportSize({ width: size.height, height: size.width });
		await expect(note).toHaveValue(LONG);
		await expect(form.locator("input[name=pw]")).toHaveValue("占位密码");
	}

	expect(log.length).toBeGreaterThan(0);
	expect(log.join("\n")).not.toContain(LONG.slice(0, 4));
	expect(log.join("\n")).not.toContain("占位密码");

	const asked = page.waitForEvent("dialog");
	const reloading = page.reload().catch(() => null);
	const dialog = await asked;
	expect(dialog.type()).toBe("beforeunload");
	await dialog.accept();
	await reloading;
	await expect(note).toHaveValue("");
});

test("回答没送达后改写：交出的是新写的，不是先前那份", async ({ page }) => {
	await ask(page, FORM);
	await page.goto(`/t/${T1}`);
	const form = page.getByTestId("ask-form");
	const note = form.locator("textarea[name=note]");
	await note.fill("先前那份");
	// 第一次作答服务端没收；之后收下的都记下来
	await page.evaluate(() => {
		const { __orynMock: mock } = globalThis as unknown as {
			__orynMock: MockProbe;
		};
		const onClient = mock.onClient.bind(mock);
		const accepted: object[] = [];
		Object.assign(globalThis, { __accepted: accepted });
		let refused = false;
		mock.onClient = (socket, msg) => {
			if (msg.type !== "ui.response") return onClient(socket, msg);
			if (refused) {
				accepted.push(msg.frame);
				return onClient(socket, msg);
			}
			refused = true;
			socket.deliver({
				type: "error",
				threadId: msg.threadId,
				id: msg.id,
				code: "agent_busy",
				message: "",
			});
		};
	});
	const submit = form.getByRole("button", { name: "提交" });
	await submit.click();
	const status = page.getByTestId("ask-send-status");
	const retry = status.getByRole("button", { name: "重试" });
	await expect(retry).toBeVisible();
	await note.fill(LONG);
	await ((await retry.isVisible()) ? retry : submit).click();
	await expect(form).toBeHidden();
	const accepted = await page.evaluate(() =>
		JSON.stringify(Reflect.get(globalThis, "__accepted")),
	);
	expect(accepted).toContain(LONG);
	expect(accepted).not.toContain("先前那份");
});

test("分步提问在别处作答：各题的文字只能复制，不能放进输入框", async ({
	page,
}) => {
	const log = await writes(page);
	await ask(page, STEPS);
	await page.goto(`/t/${T1}`);
	const card = page.getByTestId("ask-steps");
	await card.getByRole("textbox").fill(LONG);
	await card.getByRole("button", { name: "下一步" }).click();
	await card.getByRole("textbox").fill("第二题的回答");
	await resolveElsewhere(page, STEPS.id);
	const lost = page.getByTestId(LOST);
	await expect(lost).toContainText("报告叫什么？");
	await expect(lost).toContainText(LONG);
	await expect(lost).toContainText("第二题的回答");
	await expect(lost.getByRole("button", { name: "复制" })).toBeVisible();
	await expect(lost.getByRole("button", { name: "放进输入框" })).toHaveCount(0);
	await lost.getByRole("button", { name: "不要了" }).click();
	await expect(lost).toBeHidden();
	await expect(composer(page)).toHaveValue("");
	expect(log.length).toBeGreaterThan(0);
	expect(log.join("\n")).not.toContain(LONG.slice(0, 4));
	expect(log.join("\n")).not.toContain("第二题的回答");
});

test("Bot 备忘：改过后点链接、后退先确认；取消后内容还在；没改过不问", async ({
	page,
}) => {
	await page.goto("/settings/bots");
	const bot = page
		.getByTestId("bot-list")
		.locator('a[href^="/settings/bots/"]')
		.first();
	await bot.click();
	const notes = page.getByTestId("bot-notes").getByRole("textbox");
	const back = page.getByRole("link", { name: "全部 Bot" });
	const dialog = page.getByRole("dialog", { name: "离开当前页面？" });
	await notes.waitFor();
	await back.click();
	await expect(notes).toBeHidden();

	await bot.click();
	await notes.fill(LONG);
	await back.click();
	await expect(dialog).toBeVisible();
	await dialog.getByRole("button", { name: "取消" }).click();
	await expect(notes).toHaveValue(LONG);
	await page.goBack();
	await expect(dialog).toBeVisible();
	await dialog.getByRole("button", { name: "离开" }).click();
	await expect(notes).toBeHidden();
});
