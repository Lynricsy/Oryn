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

export type DesktopStatus = "connecting" | "connected" | "closed";

export interface DesktopSession {
	setViewOnly(v: boolean): void;
	setScale(mode: DesktopScale): void;
	/**
	 * 记住远端分辨率（触屏上用户操作桌面期间临时切「跟随」，见 DesktopPanel）：开启时（未连上则在连上时）记下远端当前分辨率，
	 * 关闭或会话关闭时请求远端回到它。调用方先 {@link setScale} 再调它：开启时 RFB 的改尺寸请求还没得到应答，记下的仍是原分辨率；
	 * 关闭时已退出跟随，RFB 不会又按容器尺寸改回去（仍在跟随就不还原）。
	 */
	holdRemoteSize(on: boolean): void;
	/** 把文本写进远端剪贴板；只看或 RFB 未建好时不发（noVNC 会静默丢弃）并返回 false */
	paste(text: string): boolean;
	/** `down` 省略 = 按下再抬起 */
	sendKey(keysym: number, down?: boolean): void;
	focus(): void;
	/** 点 / 触画面时是否把焦点抢到画布（软键盘打开时关掉，保住软键盘输入框的焦点） */
	setFocusOnClick(on: boolean): void;
	close(): void;
}

/**
 * noVNC 1.7 的内部字段与消息：包只导出 RFB 类，当前帧缓冲尺寸与「请求远端改分辨率」都不在公开 API 里
 * （RFB 自己只按容器尺寸请求）。还原接管前的分辨率只能直接发同一条 SetDesktopSize 消息；版本锁在 1.7.0。
 */
interface RfbInternals {
	_fbWidth: number;
	_fbHeight: number;
	_sock: unknown;
	_screenID: number;
	_screenFlags: number;
	_supportsSetDesktopSize: boolean;
}
type RfbMessages = {
	messages: {
		setDesktopSize(
			sock: unknown,
			width: number,
			height: number,
			id: number,
			flags: number,
		): void;
	};
};

export interface DesktopHandlers {
	onStatus(s: DesktopStatus, closeCode?: number): void;
	onClipboard(text: string): void;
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
	return `${proto}//${location.host}/api/v1/orbs/${encodeURIComponent(orbId)}/desktop/ws?ticket=${encodeURIComponent(ticket)}${at}`;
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
	// holdRemoteSize 开着；restore = 要还原的远端分辨率
	let hold = false;
	let restore: { w: number; h: number } | null = null;
	let rfbClass: RfbMessages | null = null;
	const remember = (r: RFB) => {
		const i = r as unknown as RfbInternals;
		restore = i._fbWidth > 0 ? { w: i._fbWidth, h: i._fbHeight } : null;
	};
	const giveBack = (r: RFB) => {
		const size = restore;
		restore = null;
		if (r.resizeSession) return;
		const i = r as unknown as RfbInternals;
		if (
			!size ||
			!rfbClass ||
			!i._supportsSetDesktopSize ||
			(size.w === i._fbWidth && size.h === i._fbHeight)
		)
			return;
		rfbClass.messages.setDesktopSize(
			i._sock,
			size.w,
			size.h,
			i._screenID,
			i._screenFlags,
		);
	};
	let live = false;
	const emit = (s: DesktopStatus, code?: number) => {
		if (!closed) h.onStatus(s, code);
	};
	emit("connecting");
	let ws: WebSocket | undefined;
	void (async () => {
		try {
			const { ticket } = await unwrap(api.POST("/api/v1/ws-ticket"));
			if (closed) return;
			// 动态导入：noVNC 的 browser.js 有顶层 await，且应只在打开 Desktop 面板时才下载
			const { default: Rfb } = await import("@novnc/novnc");
			if (closed) return;
			ws = new WebSocket(desktopSocketUrl(orbId, ticket, screen));
			ws.binaryType = "arraybuffer";
			let code: number | undefined;
			// 先于 RFB 登记：RFB 在同一个 close 事件里派发 disconnect 时，关闭码已经记下
			ws.addEventListener("close", (e) => {
				code = e.code;
			});
			const r = new Rfb(target, ws, { shared: true });
			rfb = r;
			rfbClass = Rfb as unknown as RfbMessages;
			r.focusOnClick = focusOnClick;
			// 与远端根窗口底色（orbd 的 desktopBackground = 浅色 --panel）、舞台底色一致：适应模式的留边不显出色块
			r.background = "var(--panel)";
			r.viewOnly = viewOnly;
			if (quality !== undefined) r.qualityLevel = quality;
			applyScale(r, scale);
			// 连上时帧缓冲尺寸已知；跟随模式的改尺寸请求要等服务端声明支持（连上之后）才发，这时记下的仍是原分辨率
			r.addEventListener("connect", () => {
				live = true;
				if (hold) remember(r);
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
		holdRemoteSize(on) {
			if (on === hold) return;
			hold = on;
			if (!rfb || !live) return;
			if (on) remember(rfb);
			else giveBack(rfb);
		},
		paste(text) {
			if (!rfb || viewOnly) return false;
			rfb.clipboardPasteFrom(text);
			return true;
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
			// 记着远端分辨率时离开（返回、换屏、卸载）：断开前还原，不再按容器尺寸跟随
			if (r && live && hold) {
				r.resizeSession = false;
				giveBack(r);
			}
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
		// 浏览器开着时给一条桌面剪贴板，弹层截图能看到「复制到本机」
		if (shown) h.onClipboard("https://github.com/Lynricsy/Oryn/pull/42");
	});
	return {
		setViewOnly() {},
		setScale() {},
		holdRemoteSize() {},
		paste() {
			return true;
		},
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
