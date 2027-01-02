/** 输入框用例共用：在页内 mock 外包一层，能断网、拦住应答、记下发给 agent 的命令；以及常用的定位。 */
import type { Page } from "@playwright/test";

export const T1 = "T-0193a1b2-0000-7000-8000-00000000a001";
/** 正忙的线程 */
export const T2 = "T-0193a1b2-0000-7000-8000-00000000a002";
export const ROOM = "room_01JDROOMEMPTY0000000000001";

interface Frame {
	type: string;
	message?: string;
	orynAttachments?: string[];
}
interface Probe {
	frames: Frame[];
	offline(on: boolean): void;
	/** 拦住这类请求：`POST 路径` 或命令类型 */
	hold(what: string): void;
	release(): void;
	/** 写进本机、再不应答的草稿保存 */
	draftDown: boolean;
	/** 拦下了几个请求 */
	held: number;
}

/** 在页内 mock 外面包一层：断网、拦住应答、记下发给 agent 的命令。 */
export async function open(page: Page, path: string) {
	await page.addInitScript(() => {
		localStorage.setItem("oryn.debug", "1");
		const frames: Frame[] = [];
		let down = false;
		let held = "";
		let gate = Promise.resolve();
		let open = () => {};
		const probe: Probe = {
			frames,
			draftDown: false,
			held: 0,
			offline(on) {
				down = on;
				if (on) mock?.dropConnections();
				else dispatchEvent(new Event("online"));
			},
			hold(what) {
				held = what;
				gate = new Promise((r) => {
					open = () => r();
				});
			},
			release() {
				held = "";
				open();
			},
		};
		Reflect.set(globalThis, "__probe", probe);
		type Mock = {
			dropConnections(): void;
			onClient(s: unknown, m: { type: string; frame?: Frame }): void;
		};
		let mock: Mock | undefined;
		Object.defineProperty(globalThis, "__orynMock", {
			configurable: true,
			get: () => mock,
			set: (m: Mock) => {
				mock = m;
				const onClient = m.onClient.bind(m);
				m.onClient = (s, msg) => {
					if (msg.type === "cmd" && msg.frame) frames.push(msg.frame);
					if (held && msg.frame?.type === held)
						void gate.then(() => onClient(s, msg));
					else onClient(s, msg);
				};
			},
		});
		let Socket = globalThis.WebSocket;
		Object.defineProperty(globalThis, "WebSocket", {
			configurable: true,
			set: (v: typeof WebSocket) => {
				Socket = v;
			},
			get: () =>
				down
					? class {
							static OPEN = 1;
							readyState = 0;
							onclose: ((e: CloseEvent) => void) | null = null;
							constructor() {
								setTimeout(() => {
									this.readyState = 3;
									this.onclose?.(new CloseEvent("close"));
								}, 20);
							}
							send() {}
							close() {}
						}
					: Socket,
		});
		const real = globalThis.fetch.bind(globalThis);
		let send = globalThis.fetch;
		const wrapped: typeof fetch = async (input, init) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const path = new URL(req.url).pathname.replace("/api/v1/", "");
			if (down) throw new TypeError("Failed to fetch");
			// 页内 mock 不认的请求又会转回这一层，直接走真的
			if (!new URL(req.url).pathname.startsWith("/api/")) return real(req);
			if (probe.draftDown && req.method === "PUT" && /draft$/.test(path))
				throw new TypeError("Failed to fetch");
			if (held === `${req.method} ${path}`) {
				probe.held++;
				await gate;
			}
			const res = await send(req);
			if (path !== "me") return res;
			// 本机底稿只属于一次登录：给出会话标识，刷新后才放得回来
			const me = await res.json();
			return Response.json({ ...me, auth: { ...me.auth, sessionTag: "s1" } });
		};
		Object.defineProperty(globalThis, "fetch", {
			configurable: true,
			get: () => wrapped,
			set: (v: typeof fetch) => {
				send = v;
			},
		});
	});
	await page.goto(path);
}

type ProbeCall = "offline" | "hold" | "release";
export const probe = (page: Page, name: ProbeCall, arg?: string | boolean) =>
	page.evaluate(
		([n, a]) => {
			const p = Reflect.get(globalThis, "__probe");
			p[n as string](a);
		},
		[name, arg] as const,
	);
export const messages = (page: Page) =>
	page.evaluate(() =>
		(Reflect.get(globalThis, "__probe").frames as Frame[]).filter((f) =>
			["prompt", "steer", "follow_up", "steer_subagent"].includes(f.type),
		),
	);
export const goTo = (page: Page, path: string) =>
	page.evaluate((to) => {
		history.pushState({ idx: (history.state?.idx ?? 0) + 1 }, "", to);
		dispatchEvent(new PopStateEvent("popstate", { state: history.state }));
	}, path);

export const box = (page: Page) =>
	page.getByRole("textbox", { name: "消息", exact: true });
export const send = (page: Page) =>
	page.getByRole("button", { name: /^(发送|引导)$/ }).last();
export const attach = (page: Page, names: string[]) =>
	page.getByTestId("attach-file-input").setInputFiles(
		names.map((name) => ({
			name,
			mimeType: "text/plain",
			buffer: Buffer.from("abc"),
		})),
	);
export const strip = (page: Page) => page.getByTestId("attachment-strip");

/** 模拟拼音输入法：`spell` 逐个字母选词，`pick` 上屏。只有 Chromium 能模拟。 */
export async function pinyin(page: Page) {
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
