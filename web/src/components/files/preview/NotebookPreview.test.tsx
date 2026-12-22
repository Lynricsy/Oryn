/** Notebook 单元格交给 agent：引用格式、截断与图片占位，以及点选、右键、触屏长按三种入口。 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import i18n from "../../../i18n";
import { installContextMenu } from "../../../lib/context-menu/dispatch";
import { useContextTarget } from "../../../lib/context-menu/registry";
import {
	getComposerDraft,
	resetComposerDrafts,
} from "../../../state/composer-drafts";
import { ContextMenuHost } from "../../ui/ContextMenu";
import NotebookPreview from "./NotebookPreview";
import {
	formatCellsQuote,
	MAX_OUTPUT_QUOTE,
	parseNotebook,
} from "./notebook-model";

const PNG = "iVBORw0KGgoAAAANSUhEUg";
const NB = JSON.stringify({
	metadata: { kernelspec: { language: "python" } },
	cells: [
		{ cell_type: "markdown", source: ["# 标题\n", "正文"] },
		{
			cell_type: "code",
			execution_count: 7,
			source: "print('```')",
			outputs: [
				{ output_type: "stream", text: ["\u001b[31m红\u001b[0m\n"] },
				{
					output_type: "display_data",
					data: { "image/png": PNG, "text/plain": "<Figure>" },
				},
			],
		},
		{ cell_type: "code", execution_count: null, source: "x = 1", outputs: [] },
	],
});
const q = i18n.getFixedT(null, null, "files.preview.notebook.quote");
const quote = (...cells: number[]) =>
	formatCellsQuote(parseNotebook(NB), "/r/a.ipynb", cells);

describe("formatCellsQuote", () => {
	it("单个单元格：路径、序号与执行序号、源码、输出，图片只写占位", () => {
		const text = quote(1);
		expect(text).toBe(
			[
				`${q("explain")}\`/r/a.ipynb\``,
				`${q("cell", { n: 2, type: `${q("type.code")} [7]` })}\n\`\`\`\`python\nprint('\`\`\`')\n\`\`\`\``,
				`${q("output")}\n\`\`\`\n红\n\`\`\``,
				q("image", { mime: "image/png" }),
			].join("\n\n"),
		);
		expect(text).not.toContain(PNG);
	});

	it("多个单元格依次列出；没有输出的不写输出段", () => {
		expect(quote(0, 2)).toBe(
			[
				`${q("explain")}\`/r/a.ipynb\``,
				`${q("cell", { n: 1, type: q("type.markdown") })}\n\`\`\`markdown\n# 标题\n正文\n\`\`\``,
				`${q("cell", { n: 3, type: q("type.code") })}\n\`\`\`python\nx = 1\n\`\`\``,
			].join("\n\n"),
		);
	});

	it("文本输出按上限截断，保留首尾并写明省略字数", () => {
		const long = `HEAD${"x".repeat(5000)}KeyError: 'a'`;
		const nb = parseNotebook(
			JSON.stringify({
				cells: [
					{
						cell_type: "code",
						source: "f()",
						outputs: [{ output_type: "error", traceback: [long] }],
					},
				],
			}),
		);
		const text = formatCellsQuote(nb, "a.ipynb", [0]);
		const omitted = q("omitted", { n: long.length - MAX_OUTPUT_QUOTE });
		expect(text).toContain("HEADx");
		expect(text).toContain("KeyError: 'a'");
		const body = text
			.split(`${q("output")}\n\`\`\`\n`)[1]
			?.replace(/\n```$/, "");
		expect(body?.replace(`\n${omitted}\n`, "")).toHaveLength(MAX_OUTPUT_QUOTE);
	});
});

function Thread({ id, children }: { id: string | null; children: ReactNode }) {
	const ref = useContextTarget<HTMLDivElement>({ askThreadId: id });
	return <div ref={ref}>{children}</div>;
}

describe("NotebookPreview 选择单元格", () => {
	let off: (() => void) | undefined;
	afterEach(() => {
		off?.();
		off = undefined;
		vi.useRealTimers();
		resetComposerDrafts();
	});

	function show(id: string | null = "T-1") {
		off = installContextMenu();
		return render(
			<>
				<Thread id={id}>
					<NotebookPreview text={NB} path="/r/a.ipynb" />
				</Thread>
				<ContextMenuHost />
			</>,
		);
	}
	const pick = (n: number) =>
		screen.getByRole("button", {
			name: i18n.t("files.preview.notebook.select", { n }),
		});
	const explain = () => i18n.t("files.preview.notebook.explain");
	const inserted = () => getComposerDraft("T-1").insert;

	it("点选多个后用底部按钮插入输入框，按文档顺序，之后清空选择", async () => {
		const user = userEvent.setup();
		show();
		await user.click(pick(3));
		await user.click(pick(1));
		expect(pick(1)).toHaveAttribute("aria-pressed", "true");
		await user.click(screen.getByRole("button", { name: explain() }));
		expect(inserted()).toEqual({ text: quote(0, 2) });
		expect(pick(1)).toHaveAttribute("aria-pressed", "false");
	});

	it("右键：点在选中项上作用于全部选中项，点在别处只作用于那一个", async () => {
		const user = userEvent.setup();
		show();
		await user.click(pick(1));
		await user.click(pick(2));
		fireEvent.contextMenu(screen.getByRole("heading", { name: "标题" }));
		await user.click(
			await screen.findByRole("menuitem", { name: new RegExp(explain()) }),
		);
		expect(inserted()).toEqual({ text: quote(0, 1) });
		await user.click(pick(1));
		fireEvent.contextMenu(pick(3));
		await user.click(
			await screen.findByRole("menuitem", { name: new RegExp(explain()) }),
		);
		expect(inserted()).toEqual({ text: quote(2) });
	});

	it("触屏长按左侧一栏打开同一菜单", () => {
		vi.useFakeTimers();
		show();
		fireEvent.pointerDown(pick(2), { pointerType: "touch", pointerId: 1 });
		act(() => vi.advanceTimersByTime(600));
		// 抬手派生的那次 click 不会顺带选中单元格
		fireEvent.pointerUp(pick(2), { pointerType: "touch", pointerId: 1 });
		fireEvent.click(pick(2));
		expect(pick(2)).toHaveAttribute("aria-pressed", "false");
		fireEvent.click(screen.getByText(explain()));
		expect(inserted()).toEqual({ text: quote(1) });
	});

	it("不属于线程的页面不提供选择", () => {
		show(null);
		expect(screen.queryAllByRole("button", { pressed: false })).toHaveLength(0);
	});
});
