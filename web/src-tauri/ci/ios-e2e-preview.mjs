// 保留 Vite 的静态资源和 SPA 路由；只在 iOS E2E 的 mock 文档里插入观察器。
import { createWriteStream } from "node:fs";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { preview } from "vite";

function watchSink() {
	const base = "/__oryn_e2e_sink";
	const card = () => document.querySelector('[data-testid="sink-card"]');
	const label = (node) => node?.getAttribute?.("data-testid") ?? node?.localName;
	// Beacon 到达顺序不保证与调用顺序一致；同一页按 seq 回放，与 Swift 事件按 ts 对齐。
	// 页面标识只取一次：模拟器里 WebKit 的 timeOrigin 会随校时漂移（同一页见过差 1～100 多毫秒），每条现取会让
	// 按 (nav, seq) 排序的脚本把旧记录当成最后一条（run 50716833047：竖栏早已由原生接管，仍判成没接管）
	const nav = performance.timeOrigin;
	let seq = 0;
	const line = (event, info) => {
		const payload = {
			ts: Date.now(),
			nav,
			seq: ++seq,
			event,
			info,
		};
		navigator.sendBeacon(base, JSON.stringify(payload));
	};
	// 视口采样（软键盘步骤 h-keyboard 的断言）：视觉视口的偏移 / 高 / 缩放、根滚动位置、聚焦元素底边。
	// 探针装在页面脚本之前，同一事件里先于 lib/viewport.ts 的拉回执行：键盘相关的采样推到下一帧，记的是拉回之后的状态；
	// focusin 当场记一条，作为键盘弹出前的基线。与上一条相同的采样不重复发。
	let lastSample;
	const sample = (why) => {
		const vv = window.visualViewport;
		const active = document.activeElement;
		const info = {
			top: vv?.offsetTop,
			h: vv?.height,
			scale: vv?.scale,
			ih: window.innerHeight,
			sx: window.scrollX,
			sy: window.scrollY,
			kb: getComputedStyle(document.documentElement).getPropertyValue("--kb-inset").trim(),
			active: label(active),
			bottom: active && active !== document.body ? active.getBoundingClientRect().bottom : null,
		};
		const key = JSON.stringify(info);
		if (key === lastSample) return;
		lastSample = key;
		line("viewport", { why, ...info });
	};
	const later = (why) => () => requestAnimationFrame(() => sample(why));
	window.visualViewport?.addEventListener("resize", later("vv.resize"), { passive: true });
	window.visualViewport?.addEventListener("scroll", later("vv.scroll"), { passive: true });
	window.addEventListener("focusin", () => sample("focusin"), { capture: true, passive: true });
	// 只关心纵向：横向是下沉侧栏的开合，拖动时每帧都变。按纵向值有没有变化调度（含回到 0：纯根滚动复位时
	// offsetTop 一直是 0，不会有 visualViewport.scroll，不记这一条最后一条采样就停在推走时的旧值）
	let lastY = "0|0";
	window.addEventListener("scroll", () => {
		const y = `${window.scrollY}|${window.visualViewport?.offsetTop ?? 0}`;
		if (y === lastY) return;
		lastY = y;
		later("scroll")();
	}, { passive: true });
	// Duo 只关心跨断点后是否真的切换了布局。
	let sink;
	new MutationObserver(() => {
		const now = card() !== null;
		if (now !== sink) {
			sink = now;
			line("layout", { sink: now, w: window.innerWidth });
		}
		railSoon();
	}).observe(document.documentElement, { subtree: true, childList: true });
	// README 截图要等竖栏接管、网页按钮让位。
	let lastRail;
	const railSample = () => {
		const q = (s) => document.querySelector(s);
		const info = {
			side: document.documentElement.dataset.rail ?? null,
			native: q('[data-testid="rail"][data-native]') !== null,
			headerToggles: [...document.querySelectorAll("[data-sidebar-toggle]")].filter((e) => e.getClientRects().length > 0).length,
		};
		const key = JSON.stringify(info);
		if (key === lastRail) return;
		lastRail = key;
		line("rail", info);
	};
	let queued = false;
	const railSoon = () => {
		if (queued) return;
		queued = true;
		requestAnimationFrame(() =>
			requestAnimationFrame(() => {
				queued = false;
				railSample();
			}),
		);
	};
	new MutationObserver(railSoon).observe(document.documentElement, {
		subtree: true, attributes: true, attributeFilter: ["data-rail", "data-native", "aria-pressed", "aria-expanded"],
	});
	window.addEventListener("resize", railSoon, { passive: true });
	window.addEventListener("scroll", railSoon, { passive: true });
	window.visualViewport?.addEventListener("resize", railSoon, { passive: true });
}

// 仅在下载检查页加一个真实下载链接。
function watchDownload() {
	if (!location.search.includes("e2e-download")) return;
	const link = document.createElement("a");
	link.href = "/__oryn_e2e_download/e2e-download.bin";
	link.download = "e2e-download.bin";
	link.textContent = "e2e-download";
	link.style.cssText = "position:fixed;left:40px;top:45%;z-index:9999;padding:20px;background:#fff;color:#000";
	document.addEventListener("DOMContentLoaded", () => {
		// 应用挂载、首次滚到卡片（约 2.5 秒后）都停稳了才放出链接：太早点，这一下触摸会丢
		const wait = setInterval(() => {
			if (!document.querySelector('[data-testid="sink-card"]')) return;
			clearInterval(wait);
			setTimeout(() => document.body.append(link), 8000);
		}, 500);
	});
}

const [dist, port, artifact] = process.argv.slice(2);
const path = "/__oryn_e2e_sink";
const script = `<script>(${watchSink.toString()})();(${watchDownload.toString()})();</script>`;
const html = (await readFile(join(dist, "index.html"), "utf8")).replace(
	"<head>",
	`<head>${script}`,
);
const output = createWriteStream(artifact, { flags: "a" });
// 提供的是 mock 构建：vite.csp.ts 据此只报告 CSP、不拦截，否则上面的内联观察器跑不了
process.env.VITE_MOCK = "1";
await preview({
	build: { outDir: dist },
	preview: { host: "::", port: Number(port), strictPort: true },
	plugins: [{
		name: "oryn-ios-e2e-sink-trace",
		configurePreviewServer({ middlewares }) {
			middlewares.use(path, async (req, res) => {
				const isLoopback = ["::1", "127.0.0.1", "::ffff:127.0.0.1"].includes(
					req.socket.remoteAddress,
				);
				if (!isLoopback || req.method !== "POST" || req.headers.host !== `localhost:${port}`) {
					res.statusCode = 403;
					res.end();
					return;
				}
				try {
					let text = "";
					for await (const chunk of req) {
						text += chunk;
						if (text.length > 16384) {
							res.statusCode = 413;
							res.end();
							return;
						}
					}
					output.write(`${JSON.stringify(JSON.parse(text))}\n`);
					res.statusCode = 204;
				} catch {
					res.statusCode = 400;
				}
				res.end();
			});
			middlewares.use("/__oryn_e2e_download", (req, res) => {
				const downloadFile = Buffer.alloc(64 << 10);
				for (let i = 0; i < downloadFile.length; i++) downloadFile[i] = i % 251;
				const total = downloadFile.length;
				// 请求到达的时刻：下载迟迟没弹出面板时，分清是 WebKit 没发请求还是传得慢（运行 51930987375：点了 270 秒后才开始传）
				output.write(`${JSON.stringify({ ts: Date.now(), event: "download.request", range: req.headers.range ?? null })}\n`);
				if (req.headers.range === "bytes=0-0") {
					res.writeHead(206, { "Content-Range": `bytes 0-0/${total}`, "Content-Length": 1 });
					res.end(downloadFile.subarray(0, 1));
					return;
				}
				res.writeHead(200, {
					"Content-Type": "application/octet-stream",
					"Content-Disposition": 'attachment; filename="e2e-download.bin"',
					"Content-Length": total,
				});
				res.end(downloadFile);
			});
			// Vite 已执行 SPA fallback，静态资源仍由它提供。
			return () => middlewares.use((req, res, next) => {
				if (req.url !== "/index.html") return next();
				res.setHeader("Content-Type", "text/html; charset=utf-8");
				res.end(html);
			});
		},
	}],
});
