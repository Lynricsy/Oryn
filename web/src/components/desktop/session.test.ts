/**
 * 桌面会话：票据换 URL、两种缩放对应的 RFB 属性、只读 / 粘贴 / 发键透传、事件转成 onStatus / onClipboard（带关闭码），
 * 软键盘期间关掉点按聚焦、RFB 构造失败时关掉 WebSocket，close 之后不再回调；按屏（M45）的地址：main 不带 `screen`，其余带。
 * noVNC 用假 RFB 替换。
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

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
	// noVNC 内部字段（holdRemoteSize 读写）
	_fbWidth = 1280;
	_fbHeight = 800;
	_sock = { sock: true };
	_screenID = 7;
	_screenFlags = 0;
	_supportsSetDesktopSize = true;
	static messages = { setDesktopSize: vi.fn() };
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
	static instances: FakeSocket[] = [];
	binaryType = "blob";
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

describe("openDesktopSession", () => {
	it("先取票据，WebSocket 地址带票据（同源、按页面协议），交给 RFB 并设为二进制", async () => {
		const { target, onStatus, rfb, ws } = await connected();
		expect(ticketCalls).toBe(1);
		expect(ws.url).toBe(
			`ws://${location.host}/api/v1/orbs/orb-abc/desktop/ws?ticket=tk%2F1`,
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
			`ws://${location.host}/api/v1/orbs/orb-abc/desktop/ws?ticket=tk%2F1&screen=r3s7q2ab`,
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
			`ws://${location.host}/api/v1/orbs/orb-abc/desktop/ws?ticket=tk%2F1&screen=r3s7q2ab`,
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

describe("holdRemoteSize（触屏操作期间临时跟随）", () => {
	const setSize = FakeRfb.messages.setDesktopSize;
	beforeEach(() => setSize.mockClear());

	it("开启时记下远端分辨率；先退出跟随再关闭 → 请求还原到记下的分辨率", async () => {
		const { s, rfb } = await connected();
		s.setScale("fit");
		rfb.dispatchEvent(new CustomEvent("connect"));
		s.setScale("follow");
		s.holdRemoteSize(true);
		// 远端按手机尺寸改了分辨率
		rfb._fbWidth = 390;
		rfb._fbHeight = 700;
		s.setScale("fit");
		s.holdRemoteSize(false);
		expect(rfb.resizeSession).toBe(false);
		expect(setSize).toHaveBeenCalledWith(rfb._sock, 1280, 800, 7, 0);
	});

	it("连上之前开启：在连上时记下", async () => {
		const { s } = open();
		s.setScale("follow");
		s.holdRemoteSize(true);
		await vi.waitFor(() => expect(rfbs).toHaveLength(1));
		const rfb = rfbs[0] as FakeRfb;
		rfb._fbWidth = 1440;
		rfb._fbHeight = 900;
		rfb.dispatchEvent(new CustomEvent("connect"));
		rfb._fbWidth = 390;
		s.setScale("fit");
		s.holdRemoteSize(false);
		expect(setSize).toHaveBeenCalledWith(rfb._sock, 1440, 900, 7, 0);
	});

	it("关闭时仍在跟随（用户把偏好改成了跟随）就不还原；分辨率没变也不发", async () => {
		const { s, rfb } = await connected();
		rfb.dispatchEvent(new CustomEvent("connect"));
		s.holdRemoteSize(true);
		rfb._fbWidth = 390;
		s.holdRemoteSize(false);
		expect(setSize).not.toHaveBeenCalled();
		rfb._fbWidth = 1280;
		s.setScale("fit");
		s.holdRemoteSize(true);
		s.holdRemoteSize(false);
		expect(setSize).not.toHaveBeenCalled();
	});

	it("记着分辨率时关闭会话：断开前停止跟随并还原", async () => {
		const { s, rfb } = await connected();
		s.setScale("fit");
		rfb.dispatchEvent(new CustomEvent("connect"));
		s.setScale("follow");
		s.holdRemoteSize(true);
		rfb._fbWidth = 390;
		rfb._fbHeight = 700;
		s.close();
		expect(rfb.resizeSession).toBe(false);
		expect(setSize).toHaveBeenCalledWith(rfb._sock, 1280, 800, 7, 0);
		expect(setSize.mock.invocationCallOrder[0]).toBeLessThan(
			rfb.disconnect.mock.invocationCallOrder[0] ?? 0,
		);
	});

	it("服务端不支持改分辨率：不发", async () => {
		const { s, rfb } = await connected();
		rfb._supportsSetDesktopSize = false;
		s.setScale("fit");
		rfb.dispatchEvent(new CustomEvent("connect"));
		s.setScale("follow");
		s.holdRemoteSize(true);
		rfb._fbWidth = 390;
		s.setScale("fit");
		s.holdRemoteSize(false);
		expect(setSize).not.toHaveBeenCalled();
	});
});
