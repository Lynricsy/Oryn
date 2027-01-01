import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { defineConfig, type Plugin } from "vite";
import { keepMarkedProbe, rejectLookbehind } from "./vite.lookbehind.ts";
import { stripUnusedPhosphorWeights } from "./vite.phosphor.ts";

// 沙箱资源：运行在 artifact 页面（不可信、不透明源）里的脚本，由 orynd 内联或按固定名字提供，所以文件名不带哈希。
// 在主构建之后执行，只往 dist/sandbox/ 里加文件，不清空 dist。库模式一次只能输出一个 IIFE，所以每个 IIFE
// 入口单独构建一次，用 --mode 选：缺省（production）是页面运行时，`--mode overview` 是画布的只读概览页，
// `--mode beacon` 是发布页的访客心跳，`--mode probe` 是设计检查的探针（M29），`--mode view` 是 HTML 视图的运行时（M33）。
const iife: Record<string, { entry: string; name: string; file: string }> = {
	production: {
		entry: "sandbox/runtime/main.ts",
		name: "orynRuntime",
		file: "sandbox/runtime.js",
	},
	overview: {
		entry: "sandbox/overview/main.ts",
		name: "orynOverview",
		file: "sandbox/overview.js",
	},
	beacon: {
		entry: "sandbox/beacon/main.ts",
		name: "orynBeacon",
		file: "sandbox/beacon.js",
	},
	probe: {
		entry: "sandbox/probe/main.ts",
		name: "orynProbe",
		file: "sandbox/probe.js",
	},
	view: {
		entry: "sandbox/view/main.ts",
		name: "orynView",
		file: "sandbox/view.js",
	},
};

// HTML 视图的内置库（render_html 的 libs）：orynd 把它们原样内联进视图文档，这里只把发布产物复制到 sandbox/lib/。
const viewLibs: Record<string, string> = {
	"sandbox/lib/chart.js": "./node_modules/chart.js/dist/chart.umd.min.js",
	"sandbox/lib/tailwind.js":
		"./node_modules/@tailwindcss/browser/dist/index.global.js",
};

function viewLibAssets(): Plugin {
	return {
		name: "oryn-view-libs",
		generateBundle() {
			for (const [fileName, src] of Object.entries(viewLibs))
				this.emitFile({
					type: "asset",
					fileName,
					source: readFileSync(fileURLToPath(new URL(src, import.meta.url))),
				});
		},
	};
}

// 类型化 artifact 的查看器：ES module，自带 React，输出 `sandbox/viewers/<名字>.{js,css}`（orynd 只认 viewerAssets
// 里的名字）。每个查看器单独构建一次（`--mode viewer-<名字>`）：多入口同构建会把 React 拆进带哈希的公共分块，
// 服务端不提供它。Office 查看器不打包 `@silurus/ooxml`：运行时从 `_oryn/viewer/ooxml/` 动态 import。
// 文档查看器另有两个按需加载的附属包（`document-math`、`document-mermaid`）：正文用到数学公式或 mermaid 时才下载。
// KaTeX 的样式与字体原样发布在 `katex/` 下（web/vite.config.ts 的 katexAssets）。
const viewers: Record<string, { entry: string; name: string }> = {
	"viewer-document": { entry: "document/main.tsx", name: "document" },
	"viewer-document-math": { entry: "document/math.ts", name: "document-math" },
	"viewer-document-mermaid": {
		entry: "document/mermaid.ts",
		name: "document-mermaid",
	},
	"viewer-slides": { entry: "slides/main.tsx", name: "slides" },
	"viewer-docx": { entry: "docx/main.tsx", name: "docx" },
	"viewer-xlsx": { entry: "xlsx/main.tsx", name: "xlsx" },
	"viewer-pptx": { entry: "pptx/main.tsx", name: "pptx" },
	"viewer-pdf": { entry: "pdf/main.tsx", name: "pdf" },
};

export default defineConfig(({ mode }) => {
	const viewer = viewers[mode];
	if (viewer)
		return {
			publicDir: false,
			plugins: [
				stripUnusedPhosphorWeights(),
				keepMarkedProbe(),
				rejectLookbehind(),
			],
			// 库模式不替换 process.env；React 要按生产版本打包
			define: { "process.env.NODE_ENV": JSON.stringify("production") },
			build: {
				outDir: "dist",
				emptyOutDir: false,
				copyPublicDir: false,
				// ES 库模式缺省不压缩空白；查看器是直接给页面加载的成品，且必须是单个文件
				rolldownOptions: { output: { minify: true, codeSplitting: false } },
				lib: {
					entry: `sandbox/viewers/${viewer.entry}`,
					formats: ["es"],
					fileName: () => `sandbox/viewers/${viewer.name}.js`,
					cssFileName: `sandbox/viewers/${viewer.name}`,
				},
			},
		};
	const target = iife[mode];
	if (!target) throw new Error(`未知的沙箱构建入口：${mode}`);
	return {
		publicDir: false,
		plugins: [rejectLookbehind(), mode === "view" && viewLibAssets()],
		build: {
			outDir: "dist",
			emptyOutDir: false,
			copyPublicDir: false,
			lib: {
				// 相对路径按 vite 的 root（web/）解析
				entry: target.entry,
				formats: ["iife"],
				name: target.name,
				fileName: () => target.file,
			},
		},
	};
});
