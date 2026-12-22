/**
 * 开发服务器与 `vite preview` 带上线上的内容安全策略（与 orynd 同一份 `internal/webui/csp.txt`），CSP 问题在本地就能看到。
 *
 * 与线上的差别：
 * - 开发服务器的 `script-src` 多一个 nonce：React 热更新要注入一段内联脚本。热更新的 WebSocket 与页面同源，不受影响。
 * - `frame-src` 放行 orynd 的 portal / artifact 帧（`dev/orynd.yaml` 的 `portal_domain: localhost`）。
 * - 去掉 `frame-ancestors`：开发服务器常在 Oryn 的 Portal 面板（iframe）里打开。
 * - mock 模式（`dev:mock`）只报告、不拦截：mock 的 artifact 帧是 `blob:` 页面，会继承本页的策略，拦截的话帧里的内联脚本
 *   全都跑不了。线上帧有自己的地址与响应头，没有这个问题。`connect-src` 由 mock 的 fetch 自己照样拒绝。
 *   `frame-src` 也要放行 `blob:`：哪怕只报告，Chromium 里违规的帧也会时不时加载不出来（浏览器回归用例会超时）。
 */
import { readFileSync } from "node:fs";
import type { Connect, Plugin } from "vite";

declare const process: { env: Record<string, string | undefined> };

const NONCE = "oryn-dev";
const mock = process.env.VITE_MOCK === "1";

function policy(dev: boolean): string {
	const file = readFileSync(
		new URL("../internal/webui/csp.txt", import.meta.url),
		"utf8",
	);
	return file
		.trim()
		.split(/\r?\n/)
		.filter((d) => !d.startsWith("frame-ancestors"))
		.map((d) => {
			if (d.startsWith("frame-src"))
				return `frame-src 'self' http://*.localhost:*${mock ? " blob:" : ""}`;
			if (dev && d.startsWith("script-src")) return `${d} 'nonce-${NONCE}'`;
			return d;
		})
		.join("; ");
}

function send(csp: string): Connect.NextHandleFunction {
	const header = mock
		? "Content-Security-Policy-Report-Only"
		: "Content-Security-Policy";
	return (_req, res, next) => {
		res.setHeader(header, csp);
		next();
	};
}

export function productionCsp(): Plugin {
	return {
		name: "oryn-production-csp",
		apply: "serve",
		config: () => ({ html: { cspNonce: NONCE } }),
		configureServer(server) {
			server.middlewares.use(send(policy(true)));
		},
		configurePreviewServer(server) {
			server.middlewares.use(send(policy(false)));
		},
	};
}
