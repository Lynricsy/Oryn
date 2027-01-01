// @vitest-environment node
/**
 * iOS 16.4–17.3 没有的接口：第三方库（mermaid、pdf.js）直接调用，加载前由 mermaid-compat / pdf-compat 补上。
 * 每条用例先删掉对应的原生接口，再按产品里的引入方式加载真的库。
 */
import { spawnSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import type { Plugin } from "vite";
import { afterEach, describe, expect, it, vi } from "vitest";
import config from "../../vite.config";

const restores: (() => void)[] = [];

/** 删掉一个原生接口，用例结束后放回。 */
function remove(owner: object, key: string) {
	const native = Object.getOwnPropertyDescriptor(owner, key);
	Reflect.deleteProperty(owner, key);
	restores.push(() => {
		Reflect.deleteProperty(owner, key);
		if (native) Object.defineProperty(owner, key, native);
	});
}

afterEach(() => {
	for (const restore of restores.splice(0)) restore();
	vi.resetModules();
});

describe("mermaid", () => {
	it("没有 URL.canParse 与 Object.groupBy：带链接的图与用例图照常解析", async () => {
		remove(URL, "canParse");
		remove(Object, "groupBy");
		vi.resetModules();
		const { default: mermaid } = await import(
			"../../sandbox/viewers/document/mermaid"
		);
		await expect(
			mermaid.parse(
				'flowchart TD\nA-->B\nclick A href "https://example.com/x"',
			),
		).resolves.toMatchObject({ diagramType: "flowchart-v2" });
		await expect(
			mermaid.parse("usecase-beta\nactor User\nUser --> Login"),
		).resolves.toMatchObject({ diagramType: "usecase" });
	});
});

/** 构建实际发布的 pdf.js worker（vite.config.ts 里的插件产出）。 */
function emittedPdfWorker(): string {
	const { plugins } = config({ command: "build", mode: "production" });
	const plugin = (plugins as unknown[])
		.flat(Number.POSITIVE_INFINITY)
		.find((p) => (p as Plugin | null)?.name === "oryn-office-assets") as {
		generateBundle: (this: {
			emitFile: (file: { fileName: string; source: string }) => void;
		}) => void;
	};
	let worker = "";
	plugin.generateBundle.call({
		emitFile: (file) => {
			if (file.fileName === "pdfjs/pdf.worker.min.mjs")
				worker = String(file.source);
		},
	});
	return worker;
}

describe("pdf.js", () => {
	it("主线程与 worker 都没有 Promise.withResolvers、transferToFixedLength：PDF 照常打开并取到文字", () => {
		const dir = mkdtempSync(join(tmpdir(), "oryn-pdf-"));
		try {
			const worker = join(dir, "pdf.worker.min.mjs");
			writeFileSync(worker, emittedPdfWorker());
			const at = (path: string) =>
				JSON.stringify(new URL(path, import.meta.url).href);
			// 另起进程：删原生接口不影响别的用例。pdf.js 在 Node 里于同一线程执行 worker 脚本，
			// 两边各自加载前都先删一遍，各自的垫片才算数
			const script = `
const strip = () => { delete Promise.withResolvers; delete ArrayBuffer.prototype.transferToFixedLength; };
strip();
globalThis.pdfjsWorker = await import(${JSON.stringify(pathToFileURL(worker).href)});
const inWorker = [typeof Promise.withResolvers, typeof ArrayBuffer.prototype.transferToFixedLength];
strip();
await import(${at("./artifacts/office/pdf-compat.js")});
const { getDocument } = await import(${at("../../node_modules/pdfjs-dist/legacy/build/pdf.mjs")});
const objects = ["<</Type/Catalog/Pages 2 0 R>>", "<</Type/Pages/Kids[3 0 R]/Count 1>>",
  "<</Type/Page/Parent 2 0 R/MediaBox[0 0 200 100]/Contents 4 0 R/Resources<</Font<</F 5 0 R>>>>>>",
  "<</Length 36>>stream\\nBT /F 12 Tf 10 50 Td (Hello) Tj ET   \\nendstream", "<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>"];
const pdf = "%PDF-1.4\\n" + objects.map((o, i) => (i + 1) + " 0 obj" + o + "endobj\\n").join("") + "trailer<</Root 1 0 R/Size 6>>";
const doc = await getDocument({ data: new TextEncoder().encode(pdf), verbosity: 0 }).promise;
const text = await (await doc.getPage(1)).getTextContent();
console.log(JSON.stringify({ inWorker, text: text.items.map((i) => i.str).join("") }));
process.exit(0);`;
			const run = spawnSync(
				process.execPath,
				["--input-type=module", "-e", script],
				{ encoding: "utf8" },
			);
			expect(run.stderr).not.toContain("TypeError");
			expect(JSON.parse(run.stdout)).toEqual({
				inWorker: ["function", "function"],
				text: "Hello",
			});
		} finally {
			rmSync(dir, { recursive: true, force: true });
		}
	});

	it("transferToFixedLength 的替身按长度截断或补零", async () => {
		remove(ArrayBuffer.prototype, "transferToFixedLength");
		vi.resetModules();
		// @ts-expect-error 没有类型声明的普通脚本，只要它的副作用
		await import("./artifacts/office/pdf-compat.js");
		const resize = (length?: number) => [
			...new Uint8Array(
				(
					Uint8Array.of(1, 2, 3).buffer as unknown as {
						transferToFixedLength: (length?: number) => ArrayBuffer;
					}
				).transferToFixedLength(length),
			),
		];
		expect(resize()).toEqual([1, 2, 3]);
		expect(resize(2)).toEqual([1, 2]);
		expect(resize(4)).toEqual([1, 2, 3, 0]);
	});
});
