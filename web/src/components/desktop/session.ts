/**
 * 桌面会话（M8 4.3）：一次性票据 → `/api/v1/orbs/<id>/desktop/ws` → noVNC（RFB over WebSocket）。
 * - noVNC 在这里按需动态导入（只进 Desktop 的按需分块，不进首屏；它的 `core/util/browser.js` 有顶层 await）。
 * - WebSocket 由这里创建再交给 RFB，好拿到关闭码（4401 / 4409 / 4410 / 4429 / 4502 / 4503）；RFB 的 `disconnect` 事件只带 `clean`。
 * - 不在这里重连：关闭后由面板决定是否重试。`close()` 之后不再回调。
 * - 按屏连接（M45）：`screen` 缺省 `main`，main 时地址不带 `screen`（线程 orb 零变化）；目标屏已 park 时服务端先拉起它再对接，
 *   拉起失败关闭码 4502，绝不退回别的屏；orbd 不支持多屏时 4409。
 * - `VITE_MOCK === "1"`：不连后端，往 `target` 里放一张画了占位桌面的 `<canvas>`（每块屏画得不同，截图能区分）。
 *   非 main 屏先 `GET` 一次桌面 WS 地址代替升级（mock 服务端据此把 park 的屏拉起，就绪后才应答），之后 `connected`。
 */
import type RFB from "@novnc/novnc";
import { api, unwrap } from "../../api/client";
import { MAIN_SCREEN, screenDesktop } from "../../lib/desktop-screens";
import { indexStore } from "../../state/stores";
import type { DesktopScale } from "../../state/ui";
import type { PauseInput } from "./typer";

export type DesktopStatus = "connecting" | "connected" | "closed";

export interface DesktopSession {
	pauseInput?: PauseInput;
	setViewOnly(v: boolean): void;
	setScale(mode: DesktopScale): void;
	/**
	 * 直接发一次指针状态：远端像素坐标与按键位（1 左、4 右、8 / 16 / 32 / 64 滚轮上下左右）。
	 * 触屏把手指当触控板用（见 touchpad.ts），不走 noVNC 自带的「点哪里按哪里」。
	 */
	pointer(x: number, y: number, mask: number): void;
	/**
	 * 把文本写进远端剪贴板；只看或 RFB 未建好时不发（noVNC 会静默丢弃）并返回 false。
	 * 内容马上交过去，不等远端来取：变成只看之后 noVNC 不再应答，那时才有人粘贴就是空的。
	 */
	paste(text: string | null, restore?: boolean): boolean;
	/** 同上，但等远端来取时才给：有程序来取（在粘贴）就完成，一直没来也会完成，不让人干等。发不出去时返回 null */
	offer(text: string, cached?: string | null): Promise<void> | null;
	/** `down` 省略 = 按下再抬起 */
	sendKey(keysym: number, down?: boolean): void;
	focus(): void;
	/** 点 / 触画面时是否把焦点抢到画布（软键盘打开时关掉，保住软键盘输入框的焦点） */
	setFocusOnClick(on: boolean): void;
	close(): void;
}

/** 等远端来取剪贴板的上限 */
const TAKEN_MS = 1500;

/** noVNC 扩展剪贴板的格式与动作（core/rfb.js 里的同名常量没有导出） */
const CLIP_TEXT = 1;
const CLIP_PROVIDE = 1 << 28;

/** 桌面 WS 每帧至多 1 MiB；短字符串不用实际编码就能判定。 */
function fitsClipboardFrame(text: string, prefix: string) {
	const limit = 1024 * 1024 - prefix.length;
	return (
		text.length <= limit / 3 ||
		(text.length <= limit && new Blob([text]).size <= limit)
	);
}

/** noVNC 1.7 的内部字段；版本锁在 1.7.0。 */
interface RfbInside {
	_keyboard: {
		_keyDownList: Record<string, number>;
		onkeyevent: (
			sym: number,
			code: string,
			down: boolean,
			numLock: boolean | null,
			capsLock: boolean | null,
		) => void;
	};
	_mouseButtonMask: number;
	_mousePos: { x: number; y: number };
	_sendMouse(x: number, y: number, mask: number): void;
	_sock: object;
	_clipboardServerCapabilitiesActions?: Record<number, boolean>;
}

/** noVNC 1.7 没有公开的指针接口：直接发同一条 PointerEvent 消息；版本锁在 1.7.0。 */
type RfbMessages = {
	messages: {
		pointerEvent(sock: unknown, x: number, y: number, mask: number): void;
		extendedClipboardProvide(sock: object, ...rest: unknown[]): void;
	};
};

/** 各条连接在等「剪贴板被取走」的人 */
const takers = new WeakMap<object, () => void>();
let watching = false;
/** noVNC 收到远端来取时自己应答，不发事件：在它应答的那一步听一下。 */
function watchTaken({ messages }: RfbMessages) {
	if (watching) return;
	watching = true;
	const provide = messages.extendedClipboardProvide;
	messages.extendedClipboardProvide = (sock, ...rest) => {
		provide.call(messages, sock, ...rest);
		takers.get(sock)?.();
	};
}

export interface DesktopHandlers {
	onManagedClipboard?(displayId: string): void;
	onStatus(s: DesktopStatus, closeCode?: number): void;
	onClipboard(text: string): void;
	/** 远端分辨率：连上时一次，之后每次变化 */
	onSize?(width: number, height: number): void;
}

/** 桌面 WS 地址（与 `/api/v1/ws` 同源同协议）；非 main 屏带 `screen`。 */
export function desktopSocketUrl(
	orbId: string,
	ticket: string,
	screen: string = MAIN_SCREEN,
): string {
	const proto = location.protocol === "https:" ? "wss:" : "ws:";
	const at =
		screen === MAIN_SCREEN ? "" : `&screen=${encodeURIComponent(screen)}`;
	return `${proto}//${location.host}/api/v1/orbs/${encodeURIComponent(orbId)}/desktop/ws?ticket=${encodeURIComponent(ticket)}${at}&clipboard=1`;
}

/** 按缩放模式设置 RFB：跟随 = 远端分辨率随容器变化；适应 = 远端不变、本地等比缩放。两者都不裁剪。 */
export function applyScale(rfb: RFB, mode: DesktopScale) {
	rfb.clipViewport = false;
	rfb.scaleViewport = true;
	rfb.resizeSession = mode === "follow";
}

/** 等第一帧的上限：远端一直不给画面时不能停在「正在连接」。 */
const FIRST_FRAME_MS = 3000;

/** noVNC 的画布还没画过（左上角是透明的）。 */
function blank(target: HTMLElement): boolean {
	const c = target.querySelector("canvas");
	return c?.getContext("2d")?.getImageData(0, 0, 1, 1).data[3] === 0;
}

/**
 * `quality`：JPEG 画质（noVNC `qualityLevel`，0–9，缺省 6）；缩略图用低画质省流量。
 */
export function openDesktopSession(
	target: HTMLElement,
	orbId: string,
	h: DesktopHandlers,
	screen: string = MAIN_SCREEN,
	quality?: number,
): DesktopSession {
	if (import.meta.env.VITE_MOCK === "1")
		return mockSession(target, orbId, h, screen);
	let rfb: RFB | null = null;
	let closed = false;
	let viewOnly = false;
	let focusOnClick = true;
	let scale: DesktopScale = "follow";
	let rfbClass: RfbMessages | null = null;
	let sizes: MutationObserver | null = null;
	/** 画布的像素尺寸就是远端分辨率（不裁剪） */
	const watchSize = () => {
		const c = target.querySelector("canvas");
		if (!c || !h.onSize) return;
		const tell = () => h.onSize?.(c.width, c.height);
		sizes = new MutationObserver(tell);
		sizes.observe(c, { attributeFilter: ["width", "height"] });
		tell();
	};
	let live = false;
	const emit = (s: DesktopStatus, code?: number) => {
		if (!closed) h.onStatus(s, code);
	};
	emit("connecting");
	let ws: WebSocket | undefined;
	let managed = false;
	let deferPointer: ((x: number, y: number, mask: number) => void) | undefined;
	void (async () => {
		try {
			const { ticket } = await unwrap(api.POST("/api/v1/ws-ticket"));
			if (closed) return;
			// 动态导入：noVNC 的 browser.js 有顶层 await，且应只在打开 Desktop 面板时才下载
			const { default: Rfb } = await import("@novnc/novnc");
			if (closed) return;
			ws = new WebSocket(desktopSocketUrl(orbId, ticket, screen));
			ws.binaryType = "arraybuffer";
			// 只有新 orbd 确认后才有这一帧。先于 noVNC 收下它，旧版第一帧仍是二进制 RFB。
			ws.addEventListener(
				"message",
				(e) => {
					const prefix = "clipboard=1:";
					if (typeof e.data === "string" && e.data.startsWith(prefix)) {
						e.stopImmediatePropagation();
						managed = true;
						h.onManagedClipboard?.(e.data.slice(prefix.length));
					}
				},
				{ once: true },
			);
			let code: number | undefined;
			// 先于 RFB 登记：RFB 在同一个 close 事件里派发 disconnect 时，关闭码已经记下
			ws.addEventListener("close", (e) => {
				code = e.code;
			});
			const r = new Rfb(target, ws, { shared: true });
			rfb = r;
			rfbClass = Rfb as unknown as RfbMessages;
			watchTaken(rfbClass);
			r.focusOnClick = focusOnClick;
			// 适应模式的留边透出舞台自己的底色
			r.background = "transparent";
			r.viewOnly = viewOnly;
			if (quality !== undefined) r.qualityLevel = quality;
			applyScale(r, scale);
			r.addEventListener("connect", () => {
				live = true;
				watchSize();
				// 握手完到第一帧还隔一个来回，这时画布是空的：画面到了才算连上，之前一直是「正在连接」
				const until = Date.now() + FIRST_FRAME_MS;
				const wait = () => {
					if (!live) return;
					if (blank(target) && Date.now() < until) setTimeout(wait, 16);
					else emit("connected");
				};
				wait();
			});
			r.addEventListener("disconnect", () => {
				live = false;
				rfb = null;
				sizes?.disconnect();
				emit("closed", code);
			});
			r.addEventListener("clipboard", (e) => {
				const text = (e as CustomEvent<{ text?: string }>).detail?.text;
				if (!closed && typeof text === "string") h.onClipboard(text);
			});
		} catch {
			// RFB 构造失败时 WS 已经建立：关掉它，免得每次重试都在服务端多占一个观看者名额
			if (!rfb) ws?.close();
			emit("closed");
		}
	})();
	return {
		setViewOnly(v) {
			viewOnly = v;
			if (rfb) rfb.viewOnly = v;
		},
		setScale(mode) {
			scale = mode;
			if (rfb) applyScale(rfb, mode);
		},
		pauseInput(enqueue) {
			const r = rfb as unknown as RfbInside;
			const keyboard = r._keyboard;
			const held = Object.entries(keyboard._keyDownList);
			const key = keyboard.onkeyevent;
			const mouse = r._sendMouse;
			const buttons = r._mouseButtonMask;
			const touch = (x: number, y: number, mask: number) =>
				rfbClass?.messages.pointerEvent(r._sock, x, y, mask);
			// Ctrl 抬起和回车也入队，才不会在 V 之前到达。平时不替换 noVNC 的处理器。
			keyboard.onkeyevent = (...args) => enqueue(() => key(...args));
			const deferClicks =
				(send: typeof mouse, last: number) =>
				(x: number, y: number, mask: number) => {
					if (mask || last) enqueue(() => send.call(r, x, y, mask));
					else send.call(r, x, y, mask);
					last = mask;
				};
			r._sendMouse = deferClicks(mouse, buttons);
			deferPointer = deferClicks(touch, 0);
			return (cancelled) => {
				keyboard.onkeyevent = key;
				r._sendMouse = mouse;
				deferPointer = undefined;
				if (!cancelled) return;
				for (const [code, sym] of held) key(sym, code, false, null, null);
				r._mouseButtonMask = 0;
				if (buttons) mouse.call(r, r._mousePos.x, r._mousePos.y, 0);
			};
		},
		pointer(x, y, mask) {
			if (!rfb || !live || viewOnly) return;
			if (deferPointer) return deferPointer(x, y, mask);
			const { _sock: sock } = rfb as unknown as { _sock: unknown };
			rfbClass?.messages.pointerEvent(sock, x, y, mask);
		},
		paste(text, restore = false) {
			if (!rfb || viewOnly) return false;
			if (managed && ws && restore) {
				if (ws.readyState !== WebSocket.OPEN) return false;
				ws.send("restore");
				return true;
			}
			if (text === null) return false;
			if (managed && ws) {
				if (ws.readyState !== WebSocket.OPEN) return false;
				// 大段文字仍走 noVNC 的分块发送，不另存一份。
				if (fitsClipboardFrame(text, "put:")) {
					ws.send(`put:${text}`);
					return true;
				}
				ws.send("forget");
			}
			rfb.clipboardPasteFrom(text);
			const { _sock, _clipboardServerCapabilitiesActions: can } =
				rfb as unknown as RfbInside;
			if (can?.[CLIP_PROVIDE])
				rfbClass?.messages.extendedClipboardProvide(_sock, [CLIP_TEXT], [text]);
			return true;
		},
		offer(text, cached) {
			if (!rfb || viewOnly) return null;
			if (managed && ws) {
				if (ws.readyState !== WebSocket.OPEN) return null;
				// 断线时可能等不到 restore；只在借用前随帧带上旧版可还原的文字。
				ws.send(
					cached && fitsClipboardFrame(cached, "save:")
						? `save:${cached}`
						: "save",
				);
			}
			const { _sock: sock } = rfb as unknown as RfbInside;
			rfb.clipboardPasteFrom(text);
			return new Promise((resolve) => {
				const done = () => {
					clearTimeout(timer);
					if (takers.get(sock) === done) takers.delete(sock);
					resolve();
				};
				const timer = setTimeout(done, TAKEN_MS);
				takers.set(sock, done);
			});
		},
		sendKey(keysym, down) {
			if (!rfb || viewOnly) return;
			if (down === undefined) rfb.sendKey(keysym, null);
			else rfb.sendKey(keysym, null, down);
		},
		focus() {
			rfb?.focus({ preventScroll: true });
		},
		setFocusOnClick(on) {
			focusOnClick = on;
			if (rfb) rfb.focusOnClick = on;
		},
		close() {
			if (closed) return;
			closed = true;
			const r = rfb;
			rfb = null;
			r?.disconnect();
		},
	};
}

// ---------------------------------------------------------------- mock

/** 占位桌面的远端分辨率（与 orbd 的初始 1280x800 一致）。 */
const MOCK_W = 1280;
const MOCK_H = 800;

function token(name: string): string {
	return getComputedStyle(document.documentElement).getPropertyValue(name);
}

/**
 * 画一块占位桌面：浏览器运行时是一扇最大化的浏览器窗口（标签条、地址栏、几行正文），否则是空桌面。
 * 非 main 屏（M45）画另一个页面、换一种色块，左下角写屏幕 id：切屏截图一眼能分出是哪块屏。
 */
function drawMock(canvas: HTMLCanvasElement, browser: boolean, screen: string) {
	const g = canvas.getContext("2d");
	if (!g) return;
	const main = screen === MAIN_SCREEN;
	g.fillStyle = token("--panel");
	g.fillRect(0, 0, MOCK_W, MOCK_H);
	if (browser) drawBrowser(g, main);
	if (main) return;
	g.fillStyle = token("--text-faint");
	g.font = "600 22px sans-serif";
	g.fillText(`screen · ${screen}`, 28, MOCK_H - 28);
}

function drawBrowser(g: CanvasRenderingContext2D, main: boolean) {
	const tab = main ? "m8-home" : "cs.IR new";
	g.fillStyle = token("--raised");
	g.fillRect(0, 0, MOCK_W, 84);
	g.fillStyle = token("--panel");
	g.fillRect(12, 8, 240, 34);
	g.fillRect(0, 84, MOCK_W, MOCK_H - 84);
	g.fillStyle = token("--inset");
	g.fillRect(96, 48, MOCK_W - 192, 28);
	g.fillStyle = token("--text-faint");
	g.font = "16px sans-serif";
	g.fillText(tab, 28, 31);
	g.fillText(
		main ? "http://127.0.0.1:8765/" : "https://arxiv.org/list/cs.IR/new",
		112,
		67,
	);
	g.fillStyle = token("--text");
	g.font = "600 34px sans-serif";
	g.fillText(main ? "m8-home" : "Information Retrieval — new", 120, 180);
	g.fillStyle = token("--line-strong");
	for (let i = 0; i < 6; i++)
		g.fillRect(120, 230 + i * 34, main ? 860 - i * 90 : 520 + i * 70, 12);
	g.fillStyle = token(main ? "--brand" : "--accent-soft");
	g.fillRect(120, 470, 1040, 220);
	g.fillStyle = token(main ? "--brand-fg" : "--accent-ink");
	g.font = "600 28px sans-serif";
	g.fillText(
		main ? "click me" : "RAG evaluation · 3 papers",
		main ? 560 : 440,
		590,
	);
}

/** mock 的「升级」：非 main 屏先 GET 一次桌面 WS 地址（mock 服务端拉起 park 的屏、就绪后应答）；返回失败时的关闭码。 */
async function mockDial(
	orbId: string,
	screen: string,
): Promise<number | undefined> {
	if (screen === MAIN_SCREEN) return undefined;
	try {
		const res = await fetch(
			`/api/v1/orbs/${encodeURIComponent(orbId)}/desktop/ws?screen=${encodeURIComponent(screen)}`,
		);
		if (res.ok) return undefined;
		return res.status === 409 ? 4409 : 4502;
	} catch {
		return 4502;
	}
}

function mockSession(
	target: HTMLElement,
	orbId: string,
	h: DesktopHandlers,
	screen: string,
): DesktopSession {
	let closed = false;
	const canvas = document.createElement("canvas");
	canvas.width = MOCK_W;
	canvas.height = MOCK_H;
	canvas.dataset.mock = "1";
	canvas.dataset.screen = screen;
	// 与 noVNC 的画布一致：可编程聚焦、不进 Tab 序列
	canvas.tabIndex = -1;
	canvas.style.width = "100%";
	canvas.style.height = "100%";
	canvas.style.objectFit = "contain";
	const running = () => {
		const orb = indexStore.getState().orbs[orbId];
		return orb ? screenDesktop(orb, screen)?.browser === "running" : false;
	};
	let shown = false;
	let unsub = () => {};
	h.onStatus("connecting");
	void mockDial(orbId, screen).then((code) => {
		if (closed) return;
		if (code !== undefined) {
			h.onStatus("closed", code);
			return;
		}
		// 连上之后才把画布放进舞台：拉起期间舞台上是「正在启动这块屏」，不会闪出空白画面
		target.appendChild(canvas);
		shown = running();
		drawMock(canvas, shown, screen);
		unsub = indexStore.subscribe(() => {
			const next = running();
			if (next !== shown) {
				shown = next;
				drawMock(canvas, shown, screen);
			}
		});
		h.onStatus("connected");
		h.onSize?.(MOCK_W, MOCK_H);
		// 浏览器开着时给一条桌面剪贴板，弹层截图能看到「复制到本机」
		if (shown) h.onClipboard("https://github.com/Lynricsy/Oryn/pull/42");
	});
	return {
		setViewOnly() {},
		setScale() {},
		pointer() {},
		paste() {
			return true;
		},
		offer: () => Promise.resolve(),
		sendKey() {},
		focus() {
			canvas.focus();
		},
		setFocusOnClick() {},
		close() {
			if (closed) return;
			closed = true;
			unsub();
			canvas.remove();
		},
	};
}
