/**
 * 预览分流与不可信内容边界：SVG 以 `data:` URL 显示（不透明源），位图用 object URL；超过上限的文件不读取内容；
 * HTML 只进不执行脚本的惰性 iframe，并在文档最前注入禁止网络请求的 CSP。
 */
import { EditorView } from "@codemirror/view";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import {
	type FileEntry,
	type FileSource,
	MAX_PREVIEW_BLOB_BYTES,
} from "../../lib/file-source";
import { FileViewer, formatFileQuote } from "./FileViewer";
import { lockdownHtml } from "./preview/InertFrame";

function memSource(entry: Partial<FileEntry>, content: string) {
	const full: FileEntry = {
		path: "/r/f",
		name: "f",
		type: "file",
		size: content.length,
		mtime: 0,
		mode: 420,
		...entry,
	};
	const readBlob = vi.fn(async () => new Blob([content]));
	const readText = vi.fn(async () => ({ text: content, truncated: false }));
	const src = {
		id: "mem",
		caps: { mkdir: false, rename: false, upload: false, download: true },
		stat: async () => full,
		readBlob,
		readText,
		downloadUrl: (p: string) => `/dl?path=${p}`,
	} as unknown as FileSource;
	return { src, readBlob, readText };
}

beforeEach(() => {
	vi.stubGlobal("URL", Object.assign(URL, { createObjectURL: () => "blob:x" }));
	// jsdom 的 Range 没有矩形接口，CodeMirror 跳行后的测量要用
	Object.assign(Range.prototype, {
		getClientRects: () => [],
		getBoundingClientRect: () => new DOMRect(),
	});
});
afterEach(() => vi.unstubAllGlobals());

describe("FileViewer 图片", () => {
	it("SVG 的预览用 data: URL，可切到源码", async () => {
		const svg =
			'<svg xmlns="http://www.w3.org/2000/svg"><script>1</script></svg>';
		const { src } = memSource(
			{ name: "a.svg", mime: "image/svg+xml", text: true },
			svg,
		);
		render(<FileViewer source={src} path="/r/a.svg" />);
		const img = await screen.findByRole("img", { name: "a.svg" });
		expect(img.getAttribute("src")).toBe(
			`data:image/svg+xml;base64,${btoa(svg)}`,
		);
		expect(
			screen.getByRole("button", { name: i18n.t("files.viewer.source") }),
		).toBeTruthy();
	});

	it("位图用 object URL", async () => {
		const { src } = memSource({ name: "a.png", mime: "image/png" }, "png");
		render(<FileViewer source={src} path="/r/a.png" />);
		const img = await screen.findByRole("img", { name: "a.png" });
		expect(img.getAttribute("src")).toBe("blob:x");
	});

	it("超过整份预览上限的文件只显示信息，不读取内容", async () => {
		const { src, readBlob } = memSource(
			{ name: "huge.pdf", size: MAX_PREVIEW_BLOB_BYTES + 1 },
			"",
		);
		render(
			<FileViewer source={src} path="/r/huge.pdf" onDownload={() => {}} />,
		);
		expect(
			await screen.findAllByRole("button", {
				name: i18n.t("files.actions.download"),
			}),
		).not.toHaveLength(0);
		expect(readBlob).not.toHaveBeenCalled();
	});
});

describe("FileViewer HTML 与音视频", () => {
	it("HTML 预览进不执行脚本的 iframe，源码视图可编辑", async () => {
		const html = "<p onclick='x()'>hi</p><script>alert(1)</script>";
		const { src } = memSource(
			{ name: "a.html", mime: "text/html", text: true },
			html,
		);
		render(<FileViewer source={src} path="/r/a.html" />);
		const frame = await screen.findByTitle("a.html");
		expect(frame.getAttribute("sandbox")).toBe("allow-same-origin");
		await vi.waitFor(() =>
			expect((frame as HTMLIFrameElement).srcdoc).toBe(lockdownHtml(html)),
		);
		await userEvent.click(
			screen.getByRole("button", { name: i18n.t("files.viewer.source") }),
		);
		// 切到源码后预览帧卸载（编辑器懒加载期间 Suspense 会先把它隐藏）
		await vi.waitFor(() => expect(screen.queryByTitle("a.html")).toBeNull(), {
			timeout: 5000,
		});
	});

	it("视频直接用下载地址流式播放，不整份读入", async () => {
		const { src, readBlob } = memSource({ name: "clip.mp4" }, "");
		const { container } = render(
			<FileViewer source={src} path="/r/clip.mp4" />,
		);
		await vi.waitFor(() =>
			expect(container.querySelector("video")?.getAttribute("src")).toBe(
				"/dl?path=/r/clip.mp4",
			),
		);
		expect(readBlob).not.toHaveBeenCalled();
	});
});

describe("FileViewer 渲染视图", () => {
	it("超过编辑上限的 Markdown：整份读取较慢时仍等到结果并渲染", async () => {
		const { src, readBlob } = memSource(
			{ name: "big.md", size: 3 * 1024 * 1024, text: true },
			"# 截断的开头",
		);
		readBlob.mockImplementation(
			() =>
				new Promise((resolve) =>
					setTimeout(() => resolve(new Blob(["# 完整标题\n\n正文"])), 50),
				),
		);
		render(<FileViewer source={src} path="/r/big.md" />);
		expect(
			await screen.findByRole("heading", { name: "完整标题" }),
		).toBeTruthy();
		expect(readBlob).toHaveBeenCalledTimes(1);
	});

	it("结构损坏的 Notebook 显示无法解析，返回按钮仍可用", async () => {
		const { src } = memSource(
			{ name: "a.ipynb", text: true },
			'{"cells":[null]}',
		);
		const onBack = vi.fn();
		render(<FileViewer source={src} path="/r/a.ipynb" onBack={onBack} />);
		expect(await screen.findByText(/cell 1 is not an object/)).toBeTruthy();
		await userEvent.click(
			screen.getByRole("button", { name: i18n.t("files.viewer.back") }),
		);
		expect(onBack).toHaveBeenCalled();
	});

	it("字段形状不对的 Notebook 单元按缺省渲染，不抛错", async () => {
		const nb = {
			cells: [
				{
					cell_type: "code",
					source: 5,
					outputs: [
						{ output_type: "error", traceback: "x", ename: "E", evalue: "v" },
						{ output_type: "stream", text: { a: 1 } },
						null,
					],
				},
				{ cell_type: "markdown", source: ["## 小节"] },
			],
			metadata: { kernelspec: "python" },
		};
		const { src } = memSource(
			{ name: "b.ipynb", text: true },
			JSON.stringify(nb),
		);
		render(<FileViewer source={src} path="/r/b.ipynb" />);
		expect(await screen.findByRole("heading", { name: "小节" })).toBeTruthy();
		expect(screen.getByText("E: v")).toBeTruthy();
	});
});

describe("FileViewer 跳行", () => {
	it("切到预览后同一文件来了新的跳行请求：以源码显示；同一请求下用户的选择照旧生效", async () => {
		const user = userEvent.setup();
		const { src } = memSource({ name: "a.md", text: true }, "# 标题\n\n正文");
		const preview = () =>
			screen.getByRole("button", { name: i18n.t("files.viewer.preview") });
		const { rerender } = render(
			<FileViewer source={src} path="/r/a.md" jumpTo={{ line: 3, n: 1 }} />,
		);
		await screen.findByTestId("code-editor");
		await user.click(preview());
		expect(await screen.findByRole("heading", { name: "标题" })).toBeTruthy();
		rerender(
			<FileViewer source={src} path="/r/a.md" jumpTo={{ line: 1, n: 2 }} />,
		);
		expect(await screen.findByTestId("code-editor")).toBeTruthy();
		expect(preview()).toHaveAttribute("aria-pressed", "false");
	});

	const HALF = "第一行\n第二行\n第三行的开";
	const WHOLE = "第一行\n第二行\n";
	const missing = (line: number) => `第 ${line} 行不在已载入的部分`;

	/** 编辑器里选中的行号与文字；没有选区时为 null。 */
	async function selectedLine(container: HTMLElement) {
		await screen.findByTestId("code-editor");
		const dom = await vi.waitFor(() => {
			const el = container.querySelector<HTMLElement>(".cm-editor");
			if (!el) throw new Error("编辑器还没挂载");
			return el;
		});
		const state = EditorView.findFromDOM(dom)?.state;
		if (!state) throw new Error("找不到编辑器视图");
		const { main } = state.selection;
		if (main.empty) return null;
		return {
			line: state.doc.lineAt(main.from).number,
			text: state.sliceDoc(main.from, main.to),
		};
	}

	describe.each([
		{ why: "超过整份读取上限", size: MAX_PREVIEW_BLOB_BYTES + 1 },
		{ why: "整份读取失败", size: 3 * 1024 * 1024 },
	])("只有开头可显示（$why）", ({ size }) => {
		function open(content: string, line: number) {
			const { src, readBlob } = memSource(
				{ name: "a.log", size, text: true },
				content,
			);
			readBlob.mockRejectedValue(new Error("读取失败"));
			const props = { source: src, path: "/r/a.log" };
			const view = render(<FileViewer {...props} jumpTo={{ line, n: 1 }} />);
			return {
				...view,
				jump: (next: number, n: number) =>
					view.rerender(<FileViewer {...props} jumpTo={{ line: next, n }} />),
			};
		}

		it.each([
			{ at: "最后一个完整的行", text: HALF, line: 2, picked: "第二行" },
			{ at: "末尾被截断的行", text: HALF, line: 3, picked: "第三行的开" },
			{ at: "以换行结尾时的末行", text: WHOLE, line: 2, picked: "第二行" },
		])("$at 已载入：选中该行，不提示", async ({ text, line, picked }) => {
			const { container } = open(text, line);
			expect(await selectedLine(container)).toEqual({ line, text: picked });
			expect(screen.queryByText(missing(line))).toBeNull();
		});

		it.each([
			{ at: "截断行的下一行", text: HALF, line: 4 },
			{ at: "以换行结尾时的下一行", text: WHOLE, line: 3 },
			{ at: "远在后面的行", text: HALF, line: 90_000 },
		])("$at 未载入：不选中任何行并提示", async ({ text, line }) => {
			const { container } = open(text, line);
			expect(await selectedLine(container)).toBeNull();
			const notice = screen.getByText(missing(line));
			expect(notice.closest("[role=status]")).not.toBeNull();
		});

		it("提示之后改跳已载入的行：选中该行，提示消失", async () => {
			const { container, jump } = open(HALF, 4);
			await selectedLine(container);
			expect(screen.getByText(missing(4))).toBeVisible();
			jump(1, 2);
			await vi.waitFor(async () =>
				expect(await selectedLine(container)).toEqual({
					line: 1,
					text: "第一行",
				}),
			);
			expect(screen.queryByText(missing(4))).toBeNull();
		});
	});

	it("整份读得到时照旧读整份再跳，不提示", async () => {
		const { src, readBlob } = memSource(
			{ name: "a.log", size: 3 * 1024 * 1024, text: true },
			HALF,
		);
		readBlob.mockResolvedValue(new Blob([`${HALF}头\n第四行\n`]));
		const { container } = render(
			<FileViewer source={src} path="/r/a.log" jumpTo={{ line: 4, n: 1 }} />,
		);
		expect(await selectedLine(container)).toEqual({ line: 4, text: "第四行" });
		expect(screen.queryByText(missing(4))).toBeNull();
	});
});

describe("lockdownHtml", () => {
	it("CSP meta 放在 doctype 之后、任何内容之前", () => {
		const out = lockdownHtml("<!DOCTYPE html><html><img src=/x>");
		expect(
			out.startsWith(
				'<!DOCTYPE html><meta http-equiv="Content-Security-Policy"',
			),
		).toBe(true);
		expect(out).toContain("default-src 'none'");
		expect(lockdownHtml("<b>x</b>").startsWith("<meta")).toBe(true);
	});
});

describe("formatFileQuote（文件预览的精确引用）", () => {
	const shown = "# 标题\n\n第一段\n第二段\n\n第一段\n";
	const prefix = i18n.t("review.quote.explainFile");

	it("选中文字在原文里恰好出现一次：带行号", () => {
		expect(
			formatFileQuote({ prefix, path: "docs/a.md", text: "第二段\n\n", shown }),
		).toBe(
			[
				`${prefix}\`docs/a.md\` ${i18n.t("review.quote.lines", { range: "4" })}`,
				"```",
				"第二段",
				"```",
			].join("\n"),
		);
		expect(
			formatFileQuote({ prefix, path: "a.md", text: "第一段\n第二段", shown }),
		).toContain(i18n.t("review.quote.lines", { range: "3–4" }));
	});

	it("出现多次、对不上原文或没有原文时不写行号；正文里的 ``` 不会截断代码块", () => {
		const head = `${prefix}\`a.md\``;
		expect(
			formatFileQuote({ prefix, path: "a.md", text: "第一段", shown }).split(
				"\n",
			)[0],
		).toBe(head);
		expect(
			formatFileQuote({ prefix, path: "a.md", text: "x\n```\ny", shown: null }),
		).toBe([head, "````", "x\n```\ny", "````"].join("\n"));
	});
});
