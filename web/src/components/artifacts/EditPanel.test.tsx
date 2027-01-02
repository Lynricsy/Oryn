/**
 * 元素直接编辑面板：三种不能编辑的说明；字段变化立即发预览；停手 800 ms 后保存，`baseVersion` 取偏移换算到的版本；
 * 409 提示后留着输入；文字框填完整原文；卸载时立即保存。保存在途时换元素见 `element-edit-race.test.tsx`。
 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
	PageSelection,
	ParentMessageBody,
} from "../../../sandbox/runtime/messages";
import { MAX_EDIT_TEXT_RUNES } from "../../lib/artifacts/editable";
import { dismissToast, toastsStore } from "../../state/toasts";
import { pickOption } from "../../test/select";
import { EditPanel, fieldValue } from "./EditPanel";
import { EDIT_SAVE_DELAY_MS, resetElementEditsForTest } from "./element-edits";

const ID = "art_01JDNAWEB0000000000000000A";
const HTML = `<!doctype html>\n<h1 style="margin: 0">标题</h1>\n<p class="x">很长的一段 &amp; 文字\n第二行</p>\n`;
const enc = new TextEncoder();
const offsetOf = (needle: string) =>
	enc.encode(HTML.slice(0, HTML.indexOf(needle))).length;

const STYLE = {
	color: "rgb(0, 0, 0)",
	"background-color": "rgba(0, 0, 0, 0)",
	"font-size": "32px",
	"font-weight": "700",
	"text-align": "start",
	padding: "0px",
	"border-radius": "0px",
};

function sel(over: Partial<PageSelection> = {}): PageSelection {
	return {
		path: "index.html",
		src: offsetOf("<h1"),
		tag: "h1",
		text: "标题",
		textOnly: false,
		style: { ...STYLE },
		...over,
	};
}

let editBodies: Record<string, unknown>[];
let editStatus: number[];
/** 接下来几次取原文的状态码；没有的照常返回。 */
let fileStatus: number[];
let posts: ParentMessageBody[];
const post = (b: ParentMessageBody) => {
	posts.push(b);
};

beforeEach(() => {
	vi.useFakeTimers({ shouldAdvanceTime: true });
	resetElementEditsForTest();
	editBodies = [];
	editStatus = [];
	fileStatus = [];
	posts = [];
	let next = 2;
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			const url = new URL(req.url);
			if (url.pathname === `/api/v1/artifacts/${ID}/element`) {
				editBodies.push((await req.json()) as Record<string, unknown>);
				if (editStatus.shift() === 409)
					return Response.json(
						{
							code: "conflict",
							message: "现在是版本 9",
							state: { version: 9, deleted: false, changed: ["index.html"] },
						},
						{ status: 409 },
					);
				return Response.json({ version: next++, delta: 0 });
			}
			if (url.pathname === `/api/v1/artifacts/${ID}/file`) {
				const status = fileStatus.shift();
				if (status) return new Response(null, { status });
				return new Response(enc.encode(HTML));
			}
			return new Response(null, { status: 404 });
		}),
	);
});

afterEach(() => {
	for (const t of toastsStore.getState().toasts) dismissToast(t.id);
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

function panel(over: Partial<Parameters<typeof EditPanel>[0]> = {}) {
	const props = {
		artifactId: ID,
		selection: sel(),
		version: 1,
		block: null,
		post,
		onClose: vi.fn(),
		...over,
	};
	return { props, ...render(<EditPanel {...props} />) };
}

async function idle() {
	await act(() => vi.advanceTimersByTimeAsync(EDIT_SAVE_DELAY_MS));
	await act(() => vi.advanceTimersByTimeAsync(0));
}

describe("EditPanel", () => {
	it("看旧版本、在回收站、脚本生成的元素：只显示原因", () => {
		const { rerender, props } = panel({ block: "old-version" });
		expect(screen.getByTestId("edit-blocked").textContent).toBe(
			"只有最新版本能编辑",
		);
		rerender(<EditPanel {...props} block="deleted" />);
		expect(screen.getByTestId("edit-blocked").textContent).toBe(
			"恢复这个 Artifact 后才能编辑",
		);
		rerender(
			<EditPanel {...props} block={null} selection={sel({ src: null })} />,
		);
		expect(screen.getByTestId("edit-blocked").textContent).toBe(
			"这个元素由页面的脚本生成，只能评论",
		);
		expect(screen.queryByTestId("edit-color")).toBeNull();
		rerender(
			<EditPanel
				{...props}
				block={null}
				selection={sel({ loc: "src/frames/home.tsx:12:5" })}
			/>,
		);
		expect(screen.getByTestId("edit-blocked").textContent).toBe(
			"这是设计画布的源码元素，请在对话里让 Agent 修改",
		);
		rerender(<EditPanel {...props} block="design-source" />);
		expect(screen.getByTestId("edit-blocked").textContent).toBe(
			"这是设计画布的源码元素，请在对话里让 Agent 修改",
		);
	});

	it("初始值来自计算样式；改颜色立即预览，停手后保存", async () => {
		panel();
		const color = screen.getByTestId("edit-color") as HTMLInputElement;
		expect(color.value).toBe("#000000");
		expect(
			(screen.getByTestId("edit-font-size") as HTMLInputElement).value,
		).toBe("32");
		expect(
			screen.getByTestId("edit-align-left").getAttribute("aria-pressed"),
		).toBe("true");

		fireEvent.change(color, { target: { value: "#f00" } });
		expect(posts).toEqual([
			{ kind: "preview-style", style: { color: "#ff0000" } },
		]);
		await act(() => vi.advanceTimersByTimeAsync(EDIT_SAVE_DELAY_MS - 100));
		expect(editBodies).toHaveLength(0);
		await idle();
		expect(editBodies).toEqual([
			{
				baseVersion: 1,
				path: "index.html",
				offset: offsetOf("<h1"),
				tag: "h1",
				style: { color: "#ff0000" },
			},
		]);
		expect(screen.getByTestId("edit-status").textContent).toBe("已保存为 v2");
		// 不碰页面里的选中：用户可能已经在选别的
		expect(posts.map((p) => p.kind)).toEqual(["preview-style"]);
	});

	it("不合规的值不预览不保存；第二次保存的 baseVersion 取上次保存返回的版本", async () => {
		panel();
		fireEvent.change(screen.getByTestId("edit-font-size"), {
			target: { value: "0.5" },
		});
		expect(
			screen.getByTestId("edit-font-size").getAttribute("aria-invalid"),
		).toBe("true");
		await idle();
		expect(posts).toEqual([]);
		expect(editBodies).toHaveLength(0);

		fireEvent.change(screen.getByTestId("edit-font-size"), {
			target: { value: "20" },
		});
		await idle();
		fireEvent.click(screen.getByTestId("edit-align-center"));
		fireEvent.change(screen.getByTestId("edit-padding"), {
			target: { value: "4px 8px" },
		});
		await idle();
		expect(editBodies.map((b) => [b.baseVersion, b.style])).toEqual([
			[1, { "font-size": "20px" }],
			[2, { "text-align": "center", padding: "4px 8px" }],
		]);
	});

	it("409：提示，输入与预览都留着，状态不显示已保存", async () => {
		editStatus = [409];
		panel();
		pickOption(screen.getByRole("combobox", { name: /字重/ }), "400");
		await idle();
		expect(editBodies).toHaveLength(1);
		expect(posts.map((p) => p.kind)).toEqual(["preview-style"]);
		expect(screen.getByTestId("edit-unsaved").textContent).toContain(
			"font-weight: 400",
		);
		expect(screen.getByRole("alert").textContent).toContain(
			"保存前来了新版本，没有保存。",
		);
		expect(screen.getByTestId("edit-status").textContent).toBe("");
	});

	it("原文还没取到就写：写的并进原文再保存，原文里的换行照旧", async () => {
		const p = sel({
			src: offsetOf("<p"),
			tag: "p",
			text: "很长的一段 & 文字 第二行",
			textOnly: true,
		});
		panel({ selection: p });
		const text = screen.getByTestId<HTMLTextAreaElement>("edit-text");
		expect(text.disabled).toBe(false);
		fireEvent.change(text, {
			target: { value: "很长的一段 & 文字 第二行，接着写" },
		});
		await act(() => vi.advanceTimersByTimeAsync(0));
		expect(text.value).toBe("很长的一段 & 文字\n第二行，接着写");
		await idle();
		expect(editBodies).toMatchObject([
			{ text: "很长的一段 & 文字\n第二行，接着写" },
		]);
	});

	it("页面给的文字可能不全时，取到原文才能写", async () => {
		const p = sel({
			src: offsetOf("<p"),
			tag: "p",
			text: "很长的一段",
			textCut: true,
			textOnly: true,
		});
		panel({ selection: p });
		const text = screen.getByTestId<HTMLTextAreaElement>("edit-text");
		expect(text.disabled).toBe(true);
		await act(() => vi.advanceTimersByTimeAsync(0));
		expect(text.disabled).toBe(false);
	});

	it("文字框填完整原文（解码实体）；改文字预览并随样式一起保存", async () => {
		const p = sel({
			src: offsetOf("<p"),
			tag: "p",
			text: "很长的一段 & 文字 第二行",
			textOnly: true,
		});
		panel({ selection: p });
		const text = screen.getByTestId("edit-text") as HTMLTextAreaElement;
		await act(() => vi.advanceTimersByTimeAsync(0));
		expect(text.value).toBe("很长的一段 & 文字\n第二行");

		fireEvent.change(text, { target: { value: "新文字 <b>" } });
		fireEvent.change(screen.getByTestId("edit-border-radius"), {
			target: { value: "6" },
		});
		expect(posts).toEqual([
			{ kind: "preview-text", text: "新文字 <b>" },
			{ kind: "preview-style", style: { "border-radius": "6px" } },
		]);
		await idle();
		expect(editBodies).toEqual([
			expect.objectContaining({
				offset: offsetOf("<p"),
				tag: "p",
				text: "新文字 <b>",
				style: { "border-radius": "6px" },
			}),
		]);
	});

	it("换元素或关掉面板时，没保存的改动立即保存", async () => {
		const { rerender, props, unmount } = panel();
		fireEvent.change(screen.getByTestId("edit-background-color"), {
			target: { value: "#123456" },
		});
		rerender(
			<EditPanel
				{...props}
				selection={sel({ src: offsetOf("<p"), tag: "p" })}
			/>,
		);
		await act(() => vi.advanceTimersByTimeAsync(0));
		expect(editBodies).toEqual([
			expect.objectContaining({
				tag: "h1",
				style: { "background-color": "#123456" },
			}),
		]);
		fireEvent.change(screen.getByTestId("edit-color"), {
			target: { value: "#abcdef" },
		});
		unmount();
		await act(() => vi.advanceTimersByTimeAsync(0));
		expect(editBodies.at(-1)).toEqual(
			expect.objectContaining({ tag: "p", style: { color: "#abcdef" } }),
		);
	});

	it("原文还没取到就写、面板这时重建：写的字在新面板里，取到后照存", async () => {
		const title = sel({ textOnly: true });
		const { rerender, props } = panel({ selection: title });
		const field = () => screen.getByTestId<HTMLTextAreaElement>("edit-text");
		fireEvent.change(field(), { target: { value: "标题，刚写的" } });
		rerender(<EditPanel key="new" {...props} selection={title} />);
		expect(field().value).toBe("标题，刚写的");
		await idle();
		expect(field().value).toBe("标题，刚写的");
		expect(editBodies.map((b) => b.text)).toEqual(["标题，刚写的"]);
	});

	it("原文还没取到就写、随即换到别的元素：照样存进原来那个", async () => {
		const title = sel({ textOnly: true });
		const { rerender, props } = panel({ selection: title });
		fireEvent.change(screen.getByTestId("edit-text"), {
			target: { value: "标题，刚写的" },
		});
		const other = sel({ src: offsetOf("<p"), tag: "p" });
		rerender(<EditPanel {...props} selection={other} />);
		await idle();
		expect(editBodies.map((b) => [b.offset, b.text])).toEqual([
			[title.src, "标题，刚写的"],
		]);
	});

	it("原文没取到：写的字留在框里、列在没存上的改动里，重试取到后并进去存上", async () => {
		fileStatus = [500, 500];
		const p = sel({
			src: offsetOf("<p"),
			tag: "p",
			text: "很长的一段 & 文字 第二行",
			textOnly: true,
		});
		panel({ selection: p });
		const text = screen.getByTestId<HTMLTextAreaElement>("edit-text");
		fireEvent.change(text, {
			target: { value: "很长的一段 & 文字 第二行，接着写" },
		});
		await idle();
		expect(text.value).toBe("很长的一段 & 文字 第二行，接着写");
		expect(text.disabled).toBe(false);
		expect(editBodies).toHaveLength(0);
		const list = screen.getByTestId("edit-unsaved");
		expect(list).toHaveTextContent("很长的一段 & 文字 第二行，接着写");

		// 再写的也算在内；再失败还在
		fireEvent.change(text, {
			target: { value: "很长的一段 & 文字 第二行，接着写完" },
		});
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		await idle();
		expect(screen.getByTestId("edit-unsaved")).toHaveTextContent("接着写完");

		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		await idle();
		expect(text.value).toBe("很长的一段 & 文字\n第二行，接着写完");
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
		expect(editBodies).toMatchObject([
			{ text: "很长的一段 & 文字\n第二行，接着写完" },
		]);
	});

	it("原文没取到就换了元素：写的字列着，不打开原来那个也能重试存上", async () => {
		fileStatus = [500];
		const title = sel({ textOnly: true });
		const { rerender, props } = panel({ selection: title });
		fireEvent.change(screen.getByTestId("edit-text"), {
			target: { value: "标题，刚写的" },
		});
		rerender(
			<EditPanel
				{...props}
				selection={sel({ src: offsetOf("<p"), tag: "p" })}
			/>,
		);
		await idle();
		expect(editBodies).toHaveLength(0);
		expect(screen.getByTestId("edit-unsaved")).toHaveTextContent(
			"标题，刚写的",
		);
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		await idle();
		expect(editBodies).toMatchObject([
			{ offset: title.src, text: "标题，刚写的" },
		]);
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
	});

	it("原文没取到、面板也关了：弹出提示；再打开时字还在，放弃后不留", async () => {
		fileStatus = [500];
		const title = sel({ textOnly: true });
		const { unmount, props } = panel({ selection: title });
		fireEvent.change(screen.getByTestId("edit-text"), {
			target: { value: "标题，刚写的" },
		});
		unmount();
		await idle();
		expect(toastsStore.getState().toasts).toHaveLength(1);
		render(<EditPanel {...props} />);
		const field = () => screen.getByTestId<HTMLTextAreaElement>("edit-text");
		expect(field().value).toBe("标题，刚写的");
		fireEvent.click(screen.getByRole("button", { name: "放弃" }));
		await idle();
		expect(field().value).toBe("标题");
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
		expect(editBodies).toHaveLength(0);
	});

	it("文件里对不上这个元素：写的字同样留着、列出来", async () => {
		panel({ selection: sel({ src: 1, textOnly: true }) });
		const text = screen.getByTestId<HTMLTextAreaElement>("edit-text");
		fireEvent.change(text, { target: { value: "标题，刚写的" } });
		await idle();
		expect(text.value).toBe("标题，刚写的");
		expect(text.disabled).toBe(false);
		expect(screen.getByTestId("edit-unsaved")).toHaveTextContent(
			"标题，刚写的",
		);
	});

	it("没取到原文时改的样式照存，写的字不跟着被撤掉", async () => {
		fileStatus = [500];
		panel({ selection: sel({ textOnly: true }) });
		fireEvent.change(screen.getByTestId("edit-text"), {
			target: { value: "标题，刚写的" },
		});
		fireEvent.change(screen.getByTestId("edit-color"), {
			target: { value: "#ff0000" },
		});
		await idle();
		expect(editBodies.map((b) => [b.text, b.style])).toEqual([
			[undefined, { color: "#ff0000" }],
		]);
		expect(screen.getByTestId("edit-unsaved")).toHaveTextContent(
			"标题，刚写的",
		);
	});

	it("新面板先挂上、旧面板才卸载：刚打的字在新面板里", async () => {
		const title = sel({ textOnly: true });
		const { rerender, props } = panel({ selection: title });
		const field = () => screen.getByTestId<HTMLTextAreaElement>("edit-text");
		await act(() => vi.advanceTimersByTimeAsync(0));
		fireEvent.change(field(), { target: { value: "标题，刚写的" } });
		fireEvent.change(screen.getByTestId("edit-color"), {
			target: { value: "#ff0000" },
		});
		rerender(<EditPanel key="new" {...props} selection={title} />);
		expect(field().value).toBe("标题，刚写的");
		expect(screen.getByTestId<HTMLInputElement>("edit-color").value).toBe(
			"#ff0000",
		);
		await idle();
		expect(editBodies.map((b) => [b.text, b.style])).toEqual([
			["标题，刚写的", { color: "#ff0000" }],
		]);
	});

	it("超长的文字切走后仍列在没存上的改动里；回到原元素接着改，改短后保存并撤掉", async () => {
		const long = "长".repeat(MAX_EDIT_TEXT_RUNES + 1);
		const title = sel({ textOnly: true });
		const { rerender, props } = panel({ selection: title });
		const field = () => screen.getByTestId<HTMLTextAreaElement>("edit-text");
		await vi.waitFor(() => expect(field()).toBeEnabled());
		fireEvent.change(field(), { target: { value: long } });
		await idle();
		const other = sel({ src: offsetOf("<p"), tag: "p" });
		rerender(<EditPanel {...props} selection={other} />);
		await idle();
		expect(editBodies).toHaveLength(0);
		expect(screen.getByTestId("edit-unsaved").textContent).toContain(long);

		rerender(<EditPanel {...props} selection={title} />);
		expect(field().value).toBe(long);
		fireEvent.change(field(), { target: { value: "改短了" } });
		await idle();
		expect(editBodies.map((b) => b.text)).toEqual(["改短了"]);
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
	});
});

describe("fieldValue", () => {
	it("颜色展开简写、字号与圆角补单位、其余原样校验", () => {
		expect(fieldValue("color", "abc")).toBe("#aabbcc");
		expect(fieldValue("color", "red")).toBeNull();
		expect(fieldValue("font-size", "16")).toBe("16px");
		expect(fieldValue("font-size", "0")).toBeNull();
		expect(fieldValue("border-radius", "0")).toBe("0px");
		expect(fieldValue("padding", "1px 2px")).toBe("1px 2px");
		expect(fieldValue("text-align", "")).toBeNull();
	});
});
