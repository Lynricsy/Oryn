/**
 * 桌面会话：票据换 URL、两种缩放对应的 RFB 属性、只读 / 粘贴 / 发键透传、事件转成 onStatus / onClipboard（带关闭码），
 * 软键盘期间关掉点按聚焦、RFB 构造失败时关掉 WebSocket，close 之后不再回调；按屏（M45）的地址：main 不带 `screen`，其余带。
 * noVNC 用假 RFB 替换。
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { FINISH_MS, Typer } from "./typer";

const rfbs: FakeRfb[] = [];

class FakeRfb extends EventTarget {
	viewOnly = false;
	focusOnClick = false;
	clipViewport = true;
	scaleViewport = false;
	resizeSession = false;
	background = "";
	qualityLevel = 6;
	compressionLevel = 2;
	// noVNC 内部字段：pointer 直接发消息用
	_sock = { sock: true };
	_keyboard = { _keyDownList: { ControlLeft: 0xffe3 }, onkeyevent: vi.fn() };
	_mouseButtonMask = 0;
	_sendMouse = vi.fn();
	_clipboardServerCapabilitiesActions = { [1 << 28]: true };
	static messages = {
		pointerEvent: vi.fn(),
		extendedClipboardProvide: vi.fn(),
	};
	readonly target: HTMLElement;
	readonly channel: unknown;
	readonly options: unknown;
	disconnect = vi.fn(() => {
		this.dispatchEvent(
			new CustomEvent("disconnect", { detail: { clean: true } }),
		);
	});
	focus = vi.fn();
	blur = vi.fn();
	sendKey = vi.fn();
	clipboardPasteFrom = vi.fn();
	static throwNext = false;
	constructor(target: HTMLElement, channel: unknown, options: unknown) {
		super();
		if (FakeRfb.throwNext) {
			FakeRfb.throwNext = false;
			throw new Error("attach failed");
		}
		this.target = target;
		this.channel = channel;
		this.options = options;
		rfbs.push(this);
	}
}

vi.mock("@novnc/novnc", () => ({ default: FakeRfb }));

class FakeSocket extends EventTarget {
	static OPEN = 1;
	readyState = 1;
	static instances: FakeSocket[] = [];
	binaryType = "blob";
	send = vi.fn();
	close = vi.fn();
	readonly url: string;
	constructor(url: string) {
		super();
		this.url = url;
		FakeSocket.instances.push(this);
	}
	/** 模拟服务端关闭：先派发 close（带码），RFB 随后派发 disconnect */
	serverClose(code: number) {
		const ev = new Event("close") as Event & { code: number };
		Object.defineProperty(ev, "code", { value: code });
		this.dispatchEvent(ev);
		const rfb = rfbs.find((r) => r.channel === this);
		rfb?.dispatchEvent(
			new CustomEvent("disconnect", { detail: { clean: false } }),
		);
	}
}

const { openDesktopSession, desktopSocketUrl } = await import("./session");

let ticketCalls = 0;

beforeEach(() => {
	rfbs.length = 0;
	FakeSocket.instances = [];
	ticketCalls = 0;
	vi.stubGlobal("WebSocket", FakeSocket);
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL) => {
			const url = input instanceof Request ? input.url : String(input);
			if (url.endsWith("/api/v1/ws-ticket")) {
				ticketCalls++;
				return Response.json({ ticket: "tk/1", expiresIn: 30 });
			}
			return new Response(null, { status: 404 });
		}),
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
});

function open() {
	const target = document.createElement("div");
	const onStatus = vi.fn();
	const onClipboard = vi.fn();
	const s = openDesktopSession(target, "orb-abc", { onStatus, onClipboard });
	return { target, onStatus, onClipboard, s };
}

async function connected() {
	const h = open();
	await vi.waitFor(() => expect(rfbs).toHaveLength(1));
	const rfb = rfbs[0] as FakeRfb;
	return { ...h, rfb, ws: FakeSocket.instances[0] as FakeSocket };
}

function blockedTyper(log: string[]) {
	return new Typer({
		key: vi.fn(),
		offer: () => new Promise<void>(() => {}),
		restore: () => log.push("restore"),
		clipboard: () => "原文",
		terminal: () => false,
	});
}

describe("openDesktopSession", () => {
	it("先取票据，WebSocket 地址带票据（同源、按页面协议），交给 RFB 并设为二进制", async () => {
		const { target, onStatus, rfb, ws } = await connected();
		expect(ticketCalls).toBe(1);
		expect(ws.url).toBe(
			`ws://${location.host}/api/v1/orbs/orb-abc/desktop/ws?ticket=tk%2F1&clipboard=1`,
		);
		expect(ws.url).toBe(desktopSocketUrl("orb-abc", "tk/1"));
		expect(ws.binaryType).toBe("arraybuffer");
		expect(rfb.target).toBe(target);
		expect(rfb.channel).toBe(ws);
		expect(rfb.focusOnClick).toBe(true);
		expect(onStatus).toHaveBeenCalledWith("connecting", undefined);
		rfb.dispatchEvent(new CustomEvent("connect"));
		expect(onStatus).toHaveBeenLastCalledWith("connected", undefined);
	});

	it("握手完但第一帧还没到：仍是「正在连接」，画面到了才算连上", async () => {
		const { target, onStatus, rfb } = await connected();
		let alpha = 0;
		const canvas = document.createElement("canvas");
		vi.spyOn(canvas, "getContext").mockReturnValue({
			getImageData: () => ({ data: [0, 0, 0, alpha] }),
		} as unknown as CanvasRenderingContext2D);
		target.append(canvas);
		rfb.dispatchEvent(new CustomEvent("connect"));
		await new Promise((r) => setTimeout(r, 60));
		expect(onStatus).toHaveBeenLastCalledWith("connecting", undefined);
		alpha = 255;
		await vi.waitFor(() =>
			expect(onStatus).toHaveBeenLastCalledWith("connected", undefined),
		);
	});

	it("按屏（M45）：非 main 屏的地址带 screen，显式传 main 与缺省相同", async () => {
		expect(desktopSocketUrl("orb-abc", "tk/1", "main")).toBe(
			desktopSocketUrl("orb-abc", "tk/1"),
		);
		expect(desktopSocketUrl("orb-abc", "tk/1", "r3s7q2ab")).toBe(
			`ws://${location.host}/api/v1/orbs/orb-abc/desktop/ws?ticket=tk%2F1&screen=r3s7q2ab&clipboard=1`,
		);
		const target = document.createElement("div");
		openDesktopSession(
			target,
			"orb-abc",
			{ onStatus: vi.fn(), onClipboard: vi.fn() },
			"r3s7q2ab",
		);
		await vi.waitFor(() => expect(FakeSocket.instances).toHaveLength(1));
		expect(FakeSocket.instances[0]?.url).toBe(
			`ws://${location.host}/api/v1/orbs/orb-abc/desktop/ws?ticket=tk%2F1&screen=r3s7q2ab&clipboard=1`,
		);
	});

	it("缩放：follow = resizeSession + scaleViewport；fit = 只 scaleViewport；都不裁剪", async () => {
		const { s, rfb } = await connected();
		// 连接前的设置在 RFB 建好时生效（默认 follow）
		expect(rfb.resizeSession).toBe(true);
		expect(rfb.scaleViewport).toBe(true);
		expect(rfb.clipViewport).toBe(false);
		s.setScale("fit");
		expect(rfb.resizeSession).toBe(false);
		expect(rfb.scaleViewport).toBe(true);
		s.setScale("follow");
		expect(rfb.resizeSession).toBe(true);
	});

	it("连接前设的只读与缩放在 RFB 建好时生效", async () => {
		const { s } = open();
		s.setViewOnly(true);
		s.setScale("fit");
		await vi.waitFor(() => expect(rfbs).toHaveLength(1));
		expect(rfbs[0]?.viewOnly).toBe(true);
		expect(rfbs[0]?.resizeSession).toBe(false);
	});

	it("新版桌面先备份再借用，归还时不拿网页缓存的纯文本覆盖桌面", async () => {
		const { s, rfb, ws } = await connected();
		ws.dispatchEvent(
			new MessageEvent("message", { data: "clipboard=1:display-a" }),
		);
		rfb.dispatchEvent(new CustomEvent("connect"));
		const taken = s.offer("你好", "原文");
		expect(ws.send).toHaveBeenCalledWith("save:原文");
		expect(rfb.clipboardPasteFrom).toHaveBeenCalledWith("你好");
		FakeRfb.messages.extendedClipboardProvide(rfb._sock);
		await taken;
		s.paste("旧文字", true);
		expect(ws.send).toHaveBeenLastCalledWith("restore");
		expect(rfb.clipboardPasteFrom).toHaveBeenCalledTimes(1);
		s.paste("明确发送");
		expect(ws.send).toHaveBeenLastCalledWith("put:明确发送");
		s.setViewOnly(true);
		expect(s.offer("不应发送")).toBeNull();
		expect(s.paste("不应发送")).toBe(false);
		expect(ws.send).toHaveBeenCalledTimes(3);
	});

	it("等待归还最多一秒：移动直通，点击、松 Ctrl 和回车按顺序排在粘贴之后", async () => {
		const { s, rfb } = await connected();
		rfb.dispatchEvent(new CustomEvent("connect"));
		const log: string[] = [];
		const typer = blockedTyper(log);
		const keyboard = rfb._keyboard;
		keyboard.onkeyevent.mockImplementation((_sym, code, down) =>
			log.push(`${code}:${down}`),
		);
		rfb._sendMouse.mockImplementation((_x, _y, mask) =>
			log.push(`mouse:${mask}`),
		);
		const direct = keyboard.onkeyevent;
		vi.useFakeTimers();
		try {
			typer.text("字");
			typer.paste(() => log.push("paste"), s.pauseInput);
			rfb._sendMouse(1, 1, 0);
			keyboard.onkeyevent(0xffe3, "ControlLeft", false);
			keyboard.onkeyevent(0xff0d, "Enter", true);
			keyboard.onkeyevent(0xff0d, "Enter", false);
			rfb._sendMouse(2, 2, 1);
			rfb._sendMouse(2, 2, 0);
			await vi.advanceTimersByTimeAsync(FINISH_MS - 1);
			expect(log).toEqual(["mouse:0"]);
			await vi.advanceTimersByTimeAsync(1);
			expect(log).toEqual(["mouse:0", "restore", "paste"]);
			await vi.advanceTimersByTimeAsync(80);
			expect(log).toEqual([
				"mouse:0",
				"restore",
				"paste",
				"ControlLeft:false",
				"Enter:true",
				"Enter:false",
				"mouse:1",
				"mouse:0",
			]);
			expect(keyboard.onkeyevent).toBe(direct);
		} finally {
			vi.useRealTimers();
		}
	});

	it.each(["stop", "cut", "cancelPaste"] as const)(
		"取消等待 %s：丢弃粘贴、按键和点击，松开远端的 Ctrl",
		async (cancel) => {
			const { s, rfb } = await connected();
			rfb.dispatchEvent(new CustomEvent("connect"));
			const log: string[] = [];
			const typer = blockedTyper(log);
			const direct = rfb._keyboard.onkeyevent;
			const mouse = rfb._sendMouse;
			vi.useFakeTimers();
			try {
				typer.text("字");
				typer.paste(() => log.push("paste"), s.pauseInput);
				rfb._keyboard.onkeyevent(0xff0d, "Enter", true);
				rfb._sendMouse(2, 2, 1);
				typer[cancel]();
				await vi.advanceTimersByTimeAsync(FINISH_MS);
				expect(log).not.toContain("paste");
				expect(mouse).not.toHaveBeenCalled();
				expect(direct.mock.calls).toEqual([
					[0xffe3, "ControlLeft", false, null, null],
				]);
				expect(rfb._keyboard.onkeyevent).toBe(direct);
			} finally {
				vi.useRealTimers();
			}
		},
	);

	it("paste / sendKey 透传；只读时不发键", async () => {
		const { s, rfb } = await connected();
		s.paste("你好");
		expect(rfb.clipboardPasteFrom).toHaveBeenCalledWith("你好");
		s.sendKey(0x61);
		expect(rfb.sendKey).toHaveBeenLastCalledWith(0x61, null);
		s.sendKey(0xffe3, true);
		expect(rfb.sendKey).toHaveBeenLastCalledWith(0xffe3, null, true);
		s.setViewOnly(true);
		expect(rfb.viewOnly).toBe(true);
		s.sendKey(0x62);
		expect(rfb.sendKey).toHaveBeenCalledTimes(2);
	});

	it("只看时 paste 不交给 RFB 并返回 false（noVNC 只看会话会静默丢弃剪贴板写入）", async () => {
		const { s, rfb } = await connected();
		expect(s.paste("控制中")).toBe(true);
		s.setViewOnly(true);
		expect(s.paste("只看中")).toBe(false);
		expect(rfb.clipboardPasteFrom).toHaveBeenCalledTimes(1);
		expect(rfb.clipboardPasteFrom).not.toHaveBeenCalledWith("只看中");
	});

	it("paste 马上把内容交给远端（之后变成只看也粘贴得到）；offer 等远端来取", async () => {
		const { s, rfb } = await connected();
		const { messages } = FakeRfb;
		const provided = vi.spyOn(messages, "extendedClipboardProvide");
		s.paste("原来的");
		expect(provided.mock.calls).toEqual([[rfb._sock, [1], ["原来的"]]]);

		provided.mockClear();
		let taken = false;
		void s.offer("你好")?.then(() => {
			taken = true;
		});
		expect(rfb.clipboardPasteFrom).toHaveBeenLastCalledWith("你好");
		await Promise.resolve();
		expect(provided).not.toHaveBeenCalled();
		expect(taken).toBe(false);
		s.setViewOnly(true);
		expect(s.offer("只看中")).toBeNull();
	});

	it("剪贴板事件转成 onClipboard；断开带上 WebSocket 的关闭码", async () => {
		const { onClipboard, onStatus, rfb, ws } = await connected();
		rfb.dispatchEvent(
			new CustomEvent("clipboard", { detail: { text: "来自桌面" } }),
		);
		expect(onClipboard).toHaveBeenCalledWith("来自桌面");
		ws.serverClose(4429);
		expect(onStatus).toHaveBeenLastCalledWith("closed", 4429);
	});

	it("票据失败 → closed（无关闭码）", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn(async () =>
				Response.json({ code: "x", message: "x" }, { status: 500 }),
			),
		);
		const { onStatus } = open();
		await vi.waitFor(() =>
			expect(onStatus).toHaveBeenLastCalledWith("closed", undefined),
		);
		expect(rfbs).toHaveLength(0);
	});

	it("软键盘期间关掉点按聚焦：连接前后设置都落到 RFB.focusOnClick", async () => {
		const { s } = open();
		s.setFocusOnClick(false);
		await vi.waitFor(() => expect(rfbs).toHaveLength(1));
		const rfb = rfbs[0] as FakeRfb;
		expect(rfb.focusOnClick).toBe(false);
		s.setFocusOnClick(true);
		expect(rfb.focusOnClick).toBe(true);
	});

	it("RFB 构造失败：关掉已建立的 WebSocket（不占观看者名额），报 closed", async () => {
		FakeRfb.throwNext = true;
		const { onStatus } = open();
		await vi.waitFor(() =>
			expect(onStatus).toHaveBeenLastCalledWith("closed", undefined),
		);
		expect(FakeSocket.instances).toHaveLength(1);
		expect(FakeSocket.instances[0]?.close).toHaveBeenCalled();
	});

	it("close 断开 RFB，之后不再回调", async () => {
		const { s, onStatus, rfb } = await connected();
		const n = onStatus.mock.calls.length;
		s.close();
		expect(rfb.disconnect).toHaveBeenCalled();
		expect(onStatus).toHaveBeenCalledTimes(n);
	});
});

describe("pointer（触屏当触控板用）", () => {
	const send = FakeRfb.messages.pointerEvent;
	beforeEach(() => send.mockClear());

	it("连上且能操作时按远端坐标直接发；仅观看、断开后不发", async () => {
		const { s, rfb } = await connected();
		s.setViewOnly(false);
		s.pointer(10, 20, 1);
		// 还没连上：发出去会写坏握手
		expect(send).not.toHaveBeenCalled();
		rfb.dispatchEvent(new CustomEvent("connect"));
		s.pointer(640, 400, 1);
		expect(send.mock.calls).toEqual([[rfb._sock, 640, 400, 1]]);
		s.setViewOnly(true);
		s.pointer(1, 1, 0);
		s.setViewOnly(false);
		rfb.dispatchEvent(
			new CustomEvent("disconnect", { detail: { clean: false } }),
		);
		s.pointer(2, 2, 0);
		expect(send).toHaveBeenCalledTimes(1);
	});
});
