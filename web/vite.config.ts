/// <reference types="vitest/config" />
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { fileURLToPath } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defaultAllowedOrigins, defineConfig, type Plugin } from "vite";

// 配置文件在 Node 里运行；项目不装 Node 类型，只声明这里用到的环境变量
declare const process: { env: Record<string, string | undefined> };

// pdf.js 运行时按需拉取的静态资源目录（CMap、标准字体、图像解码 wasm、ICC 配置文件），
// 预览组件以同源路径 `/pdfjs/<dir>/` 传给 getDocument
const PDFJS_ROOT = fileURLToPath(
	new URL("./node_modules/pdfjs-dist/", import.meta.url),
);
const PDFJS_DIRS = ["cmaps", "standard_fonts", "wasm", "iccs"].filter((d) =>
	existsSync(`${PDFJS_ROOT}${d}`),
);
// quickjs-eval 只服务于 PDF 内嵌脚本（enableScripting），预览从不启用，不随产物发布
const PDFJS_SKIP = /^quickjs-eval/;
const PDFJS_MIME: Record<string, string> = {
	js: "text/javascript; charset=utf-8",
	wasm: "application/wasm",
	ttf: "font/ttf",
};

// 开发时由中间件直接读 node_modules 提供 `/pdfjs/<dir>/<file>`；构建时把这些文件原样作为资源产出
function pdfjsAssets(): Plugin {
	return {
		name: "oryn-pdfjs-assets",
		configureServer(server) {
			server.middlewares.use((req, res, next) => {
				const m = /^\/pdfjs\/([a-z_]+)\/([^/?#]+)(?:[?#]|$)/.exec(
					req.url ?? "",
				);
				if (!m?.[1] || !m[2] || !PDFJS_DIRS.includes(m[1])) return next();
				let file: string;
				try {
					file = decodeURIComponent(m[2]);
				} catch {
					return next();
				}
				// 文件名只允许单层普通名字，拒绝 `..`、隐藏文件与编码后的分隔符（防目录穿越）
				if (
					file.startsWith(".") ||
					/[/\\\0]/.test(file) ||
					PDFJS_SKIP.test(file)
				) {
					return next();
				}
				const full = `${PDFJS_ROOT}${m[1]}/${file}`;
				if (!existsSync(full) || !statSync(full).isFile()) return next();
				const ext = file.slice(file.lastIndexOf(".") + 1).toLowerCase();
				res.setHeader(
					"Content-Type",
					PDFJS_MIME[ext] ?? "application/octet-stream",
				);
				res.end(readFileSync(full));
			});
		},
		generateBundle() {
			for (const dir of PDFJS_DIRS) {
				for (const file of readdirSync(`${PDFJS_ROOT}${dir}`)) {
					const full = `${PDFJS_ROOT}${dir}/${file}`;
					if (PDFJS_SKIP.test(file) || !statSync(full).isFile()) continue;
					this.emitFile({
						type: "asset",
						fileName: `pdfjs/${dir}/${file}`,
						source: readFileSync(full),
					});
				}
			}
		},
	};
}

// Office 预览（src/lib/artifacts/office/）运行时从 `/office/ooxml/` 动态 import `@silurus/ooxml` 原样的 ESM 产物：
// 入口、分块、解析器 wasm 与 `assets/` 下的渲染 worker，库里按 `import.meta.url` 解析的相对地址因此都落在同一目录。
// pdf.js 的 worker 另发到 `/pdfjs/pdf.worker.min.mjs`（预览组件按 OfficeAssets.pdfjs 拼地址）。
// 同一批文件也嵌进 orynd，供 artifact 帧经 `_oryn/viewer/ooxml/`、`_oryn/viewer/pdfjs/` 取用（internal/artifacts/host.go）。
const OOXML_ROOT = fileURLToPath(
	new URL("./node_modules/@silurus/ooxml/dist/", import.meta.url),
);
const OOXML_FILE = /^(?:assets\/)?[A-Za-z0-9_][A-Za-z0-9._-]*\.(?:m?js|wasm)$/;
const PDFJS_WORKER = fileURLToPath(
	new URL(
		"./node_modules/pdfjs-dist/legacy/build/pdf.worker.min.mjs",
		import.meta.url,
	),
);

/** 要发布的 `@silurus/ooxml` 文件（相对 dist/ 的路径）。 */
function ooxmlFiles(): string[] {
	const files: string[] = [];
	for (const dir of ["", "assets/"]) {
		if (!existsSync(`${OOXML_ROOT}${dir}`)) continue;
		for (const name of readdirSync(`${OOXML_ROOT}${dir}`)) {
			const rel = `${dir}${name}`;
			if (OOXML_FILE.test(rel) && statSync(`${OOXML_ROOT}${rel}`).isFile())
				files.push(rel);
		}
	}
	return files;
}

function officeAssets(): Plugin {
	return {
		name: "oryn-office-assets",
		configureServer(server) {
			server.middlewares.use((req, res, next) => {
				const url = (req.url ?? "").replace(/[?#].*$/, "");
				let full: string | null = null;
				if (url === "/pdfjs/pdf.worker.min.mjs") full = PDFJS_WORKER;
				else if (url.startsWith("/office/ooxml/")) {
					const rel = url.slice("/office/ooxml/".length);
					// 只认单层文件名与 assets/ 下的文件名，拒绝 `..` 与编码过的分隔符（防目录穿越）
					if (OOXML_FILE.test(rel)) full = `${OOXML_ROOT}${rel}`;
				}
				if (!full || !existsSync(full) || !statSync(full).isFile())
					return next();
				res.setHeader(
					"Content-Type",
					full.endsWith(".wasm")
						? "application/wasm"
						: "text/javascript; charset=utf-8",
				);
				res.end(readFileSync(full));
			});
		},
		generateBundle() {
			for (const rel of ooxmlFiles())
				this.emitFile({
					type: "asset",
					fileName: `office/ooxml/${rel}`,
					source: readFileSync(`${OOXML_ROOT}${rel}`),
				});
			this.emitFile({
				type: "asset",
				fileName: "pdfjs/pdf.worker.min.mjs",
				source: readFileSync(PDFJS_WORKER),
			});
		},
	};
}

// 开发时把 API、健康检查、portal 授权端点（`/portal/auth`）、公开文件（`/f/…`）与分享的 Markdown 导出（`/s/<slug>.md`）
// 转发到本机 orynd（dev/orynd.yaml 监听 127.0.0.1:7600）；分享页 `/s/<slug>` 本身由 vite 提供
const orynd = "http://127.0.0.1:7600";

// `@phosphor-icons/react` 每个图标定义都打包了 6 套字重（bold/duotone/fill/light/regular/thin），
// 本项目 IconProps 仅允许 regular / bold / fill 三种，构建时剥离未用到的 duotone / light / thin（约省 55% 图标体积）。
const PHOSPHOR_KEEP = new Set(["regular", "bold", "fill"]);
const PHOSPHOR_DEF_RE = /@phosphor-icons\/react\/dist\/defs\/[^/]+\.es\.js$/;

function stripPhosphorDefs(code: string): string | null {
	const marker = "new Map([";
	const start = code.indexOf(marker);
	if (start === -1) return null;
	const listStart = start + marker.length;
	let i = listStart;
	const len = code.length;
	let depth = 1; // inside outer `[`
	let entryStart = -1;
	const kept: string[] = [];
	let removed = 0;

	while (i < len && depth > 0) {
		const ch = code[i];
		// Skip string literals
		if (ch === '"' || ch === "'" || ch === "`") {
			const q = ch;
			i++;
			while (i < len) {
				if (code[i] === "\\") {
					i += 2;
					continue;
				}
				if (code[i] === q) {
					i++;
					break;
				}
				i++;
			}
			continue;
		}
		// Skip line / block comments
		if (ch === "/" && code[i + 1] === "/") {
			i += 2;
			while (i < len && code[i] !== "\n") i++;
			continue;
		}
		if (ch === "/" && code[i + 1] === "*") {
			i += 2;
			while (i < len && !(code[i] === "*" && code[i + 1] === "/")) i++;
			i += 2;
			continue;
		}
		if (ch === "[" || ch === "(" || ch === "{") {
			if (depth === 1 && ch === "[") entryStart = i;
			depth++;
		} else if (ch === "]" || ch === ")" || ch === "}") {
			depth--;
			if (depth === 1 && ch === "]" && entryStart !== -1) {
				const entry = code.slice(entryStart, i + 1);
				const key = /^\[\s*["']([a-z]+)["']\s*,/.exec(entry)?.[1];
				if (key && !PHOSPHOR_KEEP.has(key)) removed++;
				else kept.push(entry);
				entryStart = -1;
			} else if (depth === 0) {
				break;
			}
		}
		i++;
	}
	if (depth !== 0 || removed === 0) return null;
	return `${code.slice(0, listStart)}\n${kept.join(",\n")}\n${code.slice(i)}`;
}

function stripUnusedPhosphorWeights(): Plugin {
	return {
		name: "oryn-strip-phosphor-weights",
		transform(code, id) {
			if (!PHOSPHOR_DEF_RE.test(id)) return null;
			const out = stripPhosphorDefs(code);
			return out ? { code: out, map: null } : null;
		},
	};
}

// 生产 Web：把首屏提示附在已有的同步主题脚本上，不增加阻塞请求。内容散列使再次启动不必等 theme-init.js 的 304。
function bootAssets(): Plugin {
	return {
		name: "oryn-boot-assets",
		apply: "build",
		enforce: "post",
		generateBundle(_, bundle) {
			const html = bundle["index.html"];
			if (html?.type !== "asset") return;
			const source = ["./public/theme-init.js", "./scripts/boot-start.js"]
				.map((path) => readFileSync(new URL(path, import.meta.url), "utf8"))
				.join("\n");
			const ref = this.emitFile({ type: "asset", name: "startup.js", source });
			const page = String(html.source);
			const attributes = process.env.VITE_MOCK === "1" ? [] : ["data-auth"];
			// 只取当前路由的静态闭包，不提前拉入编辑器、预览器等二次动态导入。
			for (const chunk of Object.values(bundle)) {
				if (chunk.type !== "chunk" || !chunk.isDynamicEntry) continue;
				const route = /^(Thread|Space|Assistant|Room|Settings|Stats)Page$/.exec(
					chunk.name,
				)?.[1];
				if (!route) continue;
				const files = new Set<string>();
				function collect(file: string) {
					const entry = bundle[file];
					if (
						files.has(file) ||
						page.includes(`"/${file}"`) ||
						entry?.type !== "chunk"
					)
						return;
					files.add(file);
					for (const css of entry.viteMetadata?.importedCss ?? [])
						files.add(css);
					for (const dep of entry.imports) collect(dep);
				}
				collect(chunk.fileName);
				if (files.size)
					attributes.push(
						`data-${route.toLowerCase()}="${[...files].join(" ")}"`,
					);
			}
			html.source = page.replace(
				'src="/theme-init.js"',
				`src="/${this.getFileName(ref)}" ${attributes.join(" ")}`,
			);
		},
	};
}

// `--mode launcher`（`bun run build:launcher`）只构建桌面壳内置的连接页（launcher.html → dist-launcher/），其余不变
export default defineConfig(({ mode }) => ({
	plugins: [
		stripUnusedPhosphorWeights(),
		react(),
		tailwindcss(),
		// 桌面壳连接页不含文件预览，不带 pdf.js 与 Office 预览资源
		...(mode === "launcher"
			? []
			: [pdfjsAssets(), officeAssets(), bootAssets()]),
	],
	build:
		mode === "launcher"
			? {
					outDir: "dist-launcher",
					emptyOutDir: true,
					// 托盘面板（Windows / macOS，src/tray）与连接页一起内置
					rolldownOptions: {
						input: { launcher: "launcher.html", tray: "tray.html" },
					},
				}
			: {
					// 超过 500KB 的只有按需加载的分块：mermaid 子图（elk、cytoscape 等）与文件预览的解码器，
					// 最大的是内联了 libheif WASM 的 HEIC 解码（约 3.2MB），只在打开 .heic 时加载，不在首屏
					chunkSizeWarningLimit: 3300,
					rolldownOptions: {
						output: {
							// 合并冷启动入口的 30+ 个零碎小分块为少量高缓存复用分块，并抑制异步路由的小碎片瀑布
							codeSplitting: {
								minSize: 20_000,
								groups: [
									{
										name: "vendor-react",
										test: /node_modules[\\/](?:react|react-dom|react-router|scheduler|zustand|@tanstack[\\/]react-query)[\\/]/,
										priority: 30,
									},
									{
										name: "vendor-i18n",
										test: /node_modules[\\/](?:i18next|react-i18next)[\\/]/,
										priority: 25,
									},
									{
										name: "vendor-icons",
										test: /node_modules[\\/]@phosphor-icons[\\/]/,
										priority: 25,
									},
									{
										name: "app-links",
										test: /[\\/](?:open-in-app|item-link|CopyButton|webauthn)\.tsx?$/,
										priority: 9,
										minSize: 0,
									},
									{
										name: "app-initial",
										tags: ["$initial"],
										priority: 10,
									},
									// 按入口优先分离轻依赖。否则工具函数被递归收入线程包，
									// 打开搜索或登录页也会下载整套转录、Markdown 和文件图标。
									{
										name: "palette",
										test: /[\\/]CommandPalette\.tsx$/,
										minSize: 0,
										priority: 9,
									},
									{
										name: "auth",
										test: /[\\/]AuthPages\.tsx$/,
										minSize: 0,
										priority: 9,
									},
									// 头像编辑器也用虚拟列表，先归入设置依赖，避免 GlyphPicker 反向拉入转录。
									{
										name: "preferences",
										test: /[\\/](?:IdentitySettings|workbench|UserAvatar)\.tsx$/,
										priority: 8,
									},
									{
										name: "thread-actions",
										test: /[\\/](?:ThreadHeader|ScheduleDialog)\.tsx$/,
										priority: 8,
									},
									{
										name: "app-thread-shared",
										test: /[\\/]src[\\/](?:components[\\/](?:transcript|thread|composer)[\\/]|tool-render[\\/])/,
										minShareCount: 2,
										priority: 5,
									},
								],
							},
						},
					},
				},
	server: {
		// 壳工程的 Rust 构建产物（src-tauri/target）不需要 vite 监视
		watch: { ignored: ["**/src-tauri/**"] },
		// mock 模式（`dev:mock`）的 artifact 帧是沙箱里的 blob 页面（不透明源，请求带 `Origin: null`），
		// 要从开发服务器加载 `sandbox/runtime/main.ts`：额外放行 `null`。
		// 真后端模式下帧挂在 `/_af/`（经下面的代理到 orynd），页面运行时的 `POST _oryn/v1` 带 `Origin: null`
		// 且要预检；vite 的 CORS 中间件排在代理之前，会自己回一个不带 ACAO 的 204 把预检截住。对 `null`
		// 返回 false 让 CORS 中间件整个跳过：代理路径由 orynd 回自己的 CORS 头，其余路径照旧没有 CORS 头。
		cors: {
			origin: (origin, cb) => {
				const allowed = process.env.VITE_MOCK
					? [defaultAllowedOrigins, "null"]
					: origin === "null"
						? false
						: defaultAllowedOrigins;
				// vite 的类型把 err 写成必填；cors 包按 Node 回调约定接受 null
				cb(null as unknown as Error, allowed);
			},
		},
		proxy: {
			"/api": { target: orynd, ws: true, changeOrigin: true },
			"/healthz": { target: orynd, changeOrigin: true },
			"/portal": { target: orynd, changeOrigin: true },
			"/f/": { target: orynd, changeOrigin: true },
			"^/s/[0-9a-f]{32}\\.md$": { target: orynd, changeOrigin: true },
			// 未配置 portal_domain 时 artifact 的帧与发布页挂在主域路径下（M14）
			"/_af/": { target: orynd, changeOrigin: true },
			"/p/": { target: orynd, changeOrigin: true },
		},
	},
	test: {
		environment: "jsdom",
		globals: true,
		setupFiles: ["./src/test/setup.ts"],
	},
}));
