/** 安装 mock 模式：替换 `fetch` 与 `WebSocket`，由浏览器内 MockServer 应答。 */
import { embedDataUrl } from "./embeds";
import { MockServer, type MockSocket } from "./server";

export const mockServer = new MockServer();

class FakeWebSocket implements MockSocket {
	static readonly CONNECTING = 0;
	static readonly OPEN = 1;
	static readonly CLOSING = 2;
	static readonly CLOSED = 3;
	readonly CONNECTING = 0;
	readonly OPEN = 1;
	readonly CLOSING = 2;
	readonly CLOSED = 3;
	readyState = 0;
	readonly url: string;
	onopen: ((ev: Event) => void) | null = null;
	onmessage: ((ev: MessageEvent) => void) | null = null;
	onclose: ((ev: CloseEvent) => void) | null = null;
	onerror: ((ev: Event) => void) | null = null;

	constructor(url: string) {
		this.url = url;
		setTimeout(() => {
			this.readyState = 1;
			// 先登记连接，再触发 onopen（客户端在 onopen 里立即发 sub）
			mockServer.connect(this);
			this.onopen?.(new Event("open"));
		}, 20);
	}

	send(data: string) {
		if (this.readyState !== 1) return;
		mockServer.onClient(this, JSON.parse(data) as Record<string, unknown>);
	}

	deliver(msg: Record<string, unknown>) {
		if (this.readyState !== 1) return;
		const data = JSON.stringify(msg);
		setTimeout(
			() => this.onmessage?.(new MessageEvent("message", { data })),
			0,
		);
	}

	close() {
		if (this.readyState === 3) return;
		this.readyState = 3;
		mockServer.disconnect(this);
		this.onclose?.(new CloseEvent("close"));
	}
}

export function installMock() {
	mockServer.providerLogins.seedSubscriptions();
	const realFetch = globalThis.fetch.bind(globalThis);
	globalThis.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
		const req = input instanceof Request ? input : new Request(input, init);
		const res = await mockServer.handleFetch(req);
		if (res) return res;
		// 线上页面的 CSP 是 `connect-src 'self'`：mock 里读这些地址也要失败，不然只有上了真实控制面才发现
		if (!req.url.startsWith(`${location.origin}/`)) {
			console.error(
				`[oryn] mock: 线上 CSP 不放行 fetch(${req.url.slice(0, 80)})`,
			);
			throw new TypeError("Failed to fetch");
		}
		return realFetch(input, init);
	};
	globalThis.WebSocket = FakeWebSocket as unknown as typeof WebSocket;
	// 画布帧的画框地址（`<origin>/__mock_af/<令牌>/_oryn/v/<n>/<路径>`）换成 mock 生成的 blob
	interceptSrc(
		HTMLIFrameElement,
		(v) => mockServer.artifacts.resolveFrameUrl(v) ?? v,
	);
	// 项目仓库的文件图片（README 里的相对图片等）换成 data: 地址（M24）
	// 桌面任务栏的应用图标（M25）换成占位 SVG 的 data: 地址
	// 助手正文内嵌的快照（M51，`/api/v1/blobs/<sha>` 与分享页的公开 blob）换成 data: 地址
	interceptSrc(
		HTMLImageElement,
		(v) =>
			mockServer.repo.blobDataUrl(v) ??
			mockServer.desktop.iconDataUrl(v) ??
			embedDataUrl(v) ??
			v,
	);
	interceptSrc(HTMLMediaElement, (v) => embedDataUrl(v) ?? v);
	console.info("[oryn] mock 模式已启用");
}

/**
 * mock 里没有服务器应答的地址：拦截某类元素的 `src`（属性与 `setAttribute` 两条路），交给 `resolve` 换成可加载的地址。
 */
function interceptSrc(
	ctor:
		| typeof HTMLIFrameElement
		| typeof HTMLImageElement
		| typeof HTMLMediaElement,
	resolve: (src: string) => string,
) {
	const desc = Object.getOwnPropertyDescriptor(ctor.prototype, "src");
	if (desc?.set) {
		const set = desc.set;
		Object.defineProperty(ctor.prototype, "src", {
			...desc,
			set(this: HTMLElement, v: unknown) {
				set.call(this, resolve(String(v)));
			},
		});
	}
	const setAttribute = Element.prototype.setAttribute;
	Element.prototype.setAttribute = function (name: string, value: string) {
		const v =
			this instanceof ctor && name.toLowerCase() === "src"
				? resolve(String(value))
				: value;
		setAttribute.call(this, name, v);
	};
}
