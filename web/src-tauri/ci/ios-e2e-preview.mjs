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
			open: card()?.hasAttribute("data-open"),
			info,
		};
		navigator.sendBeacon(base, JSON.stringify(payload));
	};
	const watch = (obj, method, detail) => {
		const original = obj[method];
		obj[method] = function (...args) {
			line(method, detail(this, args));
			return Reflect.apply(original, this, args);
		};
	};
	const rootScroll = (_, [arg]) => ({
		x: typeof arg === "number" ? arg : arg?.left,
		stack: new Error().stack,
	});
	for (const method of ["scroll", "scrollTo", "scrollBy"]) {
		watch(window, method, rootScroll);
	}
	watch(Element.prototype, "scrollIntoView", (node) => ({
		target: label(node),
		stack: new Error().stack,
	}));
	watch(HTMLElement.prototype, "focus", (node, [opts]) => ({
		target: label(node),
		preventScroll: opts?.preventScroll,
	}));
	const opts = { capture: true, passive: true };
	// 触摸事件带上当时的根横滚位置：按住拖动的步骤以 touchend 的 x 算卡片实际平移（sink 宽 − x），不靠手指位移推算
	for (const type of [
		"click", "touchstart", "touchend", "touchcancel", "focusin", "popstate", "resize",
	]) {
		window.addEventListener(
			type, (event) => line(type, { target: label(event.target), x: window.scrollX }), opts,
		);
	}
	window.visualViewport?.addEventListener(
		"resize", () => line("visualViewport.resize"), { passive: true },
	);
	// 视口采样（软键盘步骤 h-keyboard 的断言）：视觉视口的偏移 / 高 / 缩放、根滚动位置、--kb-inset、聚焦元素底边。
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
	let lastBand;
	window.addEventListener("scroll", () => {
		const x = window.scrollX;
		const band = Math.round(x / 16);
		if (band === lastBand) return;
		lastBand = band;
		line("window.scroll", { x, active: label(document.activeElement) });
	}, { passive: true });
	new MutationObserver((records) => {
		for (const event of records) {
			if (event.target.matches('[data-testid="sink-card"]')) line("data-open");
		}
	}).observe(document.documentElement, { subtree: true, attributes: true, attributeFilter: ["data-open"] });
	// 折叠屏往返（ios-duo-check.sh）：应用壳的 <main> 每出现一个新元素记一次 main.mount（不重挂载时全程只有一条）；
	// 下沉卡片出现 / 消失（跨 600px 换布局）时记 layout，带当时的视口宽
	const mains = new WeakSet();
	let mounts = 0;
	let sink;
	new MutationObserver(() => {
		for (const main of document.querySelectorAll("main")) {
			if (mains.has(main)) continue;
			mains.add(main);
			line("main.mount", { n: ++mounts });
		}
		const now = card() !== null;
		if (now !== sink) {
			sink = now;
			line("layout", { sink: now, w: window.innerWidth });
		}
		railSoon();
	}).observe(document.documentElement, { subtree: true, childList: true });
	// iPhone Duo 竖栏（ios-duo-check.sh）：竖栏一侧、竖栏是不是原生画的（网页只留 data-native 占位）、网页竖栏里的侧栏开关
	// （中心点，CSS px = 屏幕 pt，供 duoctl tap）、操作槽里的按钮数、操作槽里一个有开合状态的按钮（优先 aria-pressed 的
	// 信息面板，没有时取 aria-expanded 的「更多」菜单）的中心点与状态、竖排底栏在不在、
	// 页头里还看得见几个侧栏开关（竖栏在时应为 0）。与上一条相同不重复发。
	// 只在布局稳定后采：根滚动（下沉卡片开合）与视口变化的同一拍里 WebKit 可能给出过渡中的矩形（本机 x86Sim 实测：
	// 根滚动到 384 那一拍竖栏开关量成 x = 26，下一帧才回到 410），所以一律推到两帧之后再量；滚动也触发重采。
	// 同时记根滚动与视觉视口的横向位置（sx / vx）：本机还见过合上后稳定量成 26、画面上却在 410 的情况，
	// 量出的点落不进原生竖栏矩形时（ios-duo-check.sh 的 rail_settled），靠这两个值分辨是不是视口错位
	let lastRail;
	const center = (el) => {
		const r = el?.getBoundingClientRect();
		return r ? { x: Math.round(r.x + r.width / 2), y: Math.round(r.y + r.height / 2) } : null;
	};
	const railSample = () => {
		const q = (s) => document.querySelector(s);
		const act =
			q('[data-testid="rail-actions"] button[aria-pressed]') ??
			q('[data-testid="rail-actions"] button[aria-expanded]');
		const info = {
			side: document.documentElement.dataset.rail ?? null,
			native: q('[data-testid="rail"][data-native]') !== null,
			tap: center(q('[data-testid="rail-sidebar"]')),
			actions: document.querySelectorAll('[data-testid="rail-actions"] button').length,
			act: center(act),
			pressed: act ? (act.getAttribute("aria-pressed") ?? act.getAttribute("aria-expanded")) === "true" : null,
			tabs: q('[data-testid="rail"] [data-tone="rail"]') !== null,
			headerToggles: [...document.querySelectorAll("[data-sidebar-toggle]")].filter((e) => e.getClientRects().length > 0).length,
			w: window.innerWidth,
			sx: Math.round(window.scrollX),
			vx: Math.round(window.visualViewport?.pageLeft ?? window.scrollX),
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
	// 转录就绪（ios-e2e-check.sh 的 h-native 基线）：转录滚动容器里与它的可视区相交的消息行（带 data-entry-id 的行）数，
	// 变化时记 transcript。同样推到两帧之后再量，避开虚拟列表测高与恢复滚动位置的过渡帧
	let lastRows = -1;
	let rowsQueued = false;
	const transcriptSoon = () => {
		if (rowsQueued) return;
		rowsQueued = true;
		requestAnimationFrame(() =>
			requestAnimationFrame(() => {
				rowsQueued = false;
				const box = document.querySelector('[data-testid="transcript"]');
				let rows = 0;
				if (box) {
					const view = box.getBoundingClientRect();
					for (const row of box.querySelectorAll("[data-entry-id]")) {
						const r = row.getBoundingClientRect();
						if (r.height > 0 && r.bottom > view.top && r.top < view.bottom) rows++;
					}
				}
				if (rows === lastRows) return;
				lastRows = rows;
				line("transcript", { rows });
			}),
		);
	};
	new MutationObserver(transcriptSoon).observe(document.documentElement, { subtree: true, childList: true });
	// 转录容器自己滚动，scroll 不冒泡：在捕获阶段收
	document.addEventListener("scroll", transcriptSoon, { capture: true, passive: true });
	// 每 5 秒记一次「请求动画帧到真正执行」的毫秒数：等不到布局变化时，分清页面脚本停了（没有 beat）、
	// 模拟器不出帧（beat 的 ms 很大或只有 pending）还是页面自己没变
	let asked = 0;
	setInterval(() => {
		if (asked) {
			line("beat", { pending: Math.round(performance.now() - asked) });
			return;
		}
		asked = performance.now();
		requestAnimationFrame(() => {
			line("beat", { ms: Math.round(performance.now() - asked) });
			asked = 0;
		});
	}, 5000);
	line("ready");
}

// 下载检查（DownloadE2ETests）：地址带 ?e2e-download 时在页面上加一个真的 <a download>，并把轻提示的文字变化记进制品。
function watchDownload() {
	if (!location.search.includes("e2e-download")) return;
	const link = document.createElement("a");
	link.href = "/__oryn_e2e_download/e2e-download.bin";
	link.download = "e2e-download.bin";
	link.textContent = "e2e-download";
	link.style.cssText = "position:fixed;left:40px;top:45%;z-index:9999;padding:20px;background:#fff;color:#000";
	let last = "";
	const note = () => {
		const text = [...document.querySelectorAll('[data-testid="action-toast"]')].map((x) => x.textContent).join(" | ");
		if (text === last) return;
		last = text;
		void fetch("/__oryn_e2e_sink", { method: "POST", body: JSON.stringify({ kind: "toast", ts: Date.now(), text }) });
	};
	document.addEventListener("DOMContentLoaded", () => {
		new MutationObserver(note).observe(document.body, { subtree: true, childList: true, characterData: true });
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
// 下载用的文件：8 MiB，每 0.5 秒发 512 KiB；第 i 个字节是 i % 251（脚本据此逐字节核对）
const downloadFile = Buffer.alloc(8 << 20);
for (let i = 0; i < downloadFile.length; i++) downloadFile[i] = i % 251;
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
						// scrollTo 记录带调用栈，4 KiB 不够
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
			middlewares.use("/__oryn_e2e_download", async (req, res) => {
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
				let open = true;
				res.on("close", () => { open = false; });
				for (let at = 0; at < total && open; at += 512 << 10) {
					res.write(downloadFile.subarray(at, at + (512 << 10)));
					await new Promise((r) => setTimeout(r, 500));
				}
				res.end();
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
