/** JSONL 预览：展开成树、无效行标红保留、按字段筛选、复制、部分载入提示，以及经 FileViewer 跳到原文行。 */
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../../i18n";
import type { FileEntry, FileSource } from "../../../lib/file-source";
import { FileViewer } from "../FileViewer";
import JsonlPreview from "./JsonlPreview";

const t = i18n.getFixedT(null, null, "files.preview.jsonl");
const TEXT = [
	'{"id":1,"user":{"name":"林"},"ok":true}',
	"",
	'{"id":2,"user":{"name":"岚"},"ok":false}',
	'{"id":3,"user":',
	'{"id":4,"user":{"name":"林"},"ok":null}',
].join("\n");

beforeEach(() => {
	// 虚拟列表靠元素尺寸决定渲染哪些行
	vi.spyOn(Element.prototype, "clientHeight", "get").mockReturnValue(400);
	vi.spyOn(Element.prototype, "clientWidth", "get").mockReturnValue(600);
	vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(26);
});
afterEach(() => vi.restoreAllMocks());

/** 第一层是记录，其余是展开出来的内容。 */
const records = () =>
	screen
		.getAllByRole("treeitem")
		.filter((r) => r.getAttribute("aria-level") === "1")
		.map((r) => Number.parseInt(r.textContent ?? "", 10));
const record = (line: number) => {
	const at = screen
		.getAllByRole("treeitem")
		.find(
			(r) =>
				r.getAttribute("aria-level") === "1" &&
				Number.parseInt(r.textContent ?? "", 10) === line,
		);
	if (!at) throw new Error(`没有第 ${line} 行的记录`);
	return at;
};
const button = (name: string) => screen.getByRole("button", { name });

describe("JsonlPreview", () => {
	it("记录展开成树，嵌套对象再展开；行号跳过空行", async () => {
		const user = userEvent.setup();
		render(<JsonlPreview text={TEXT} onJumpToLine={() => {}} />);
		expect(records()).toEqual([1, 3, 4, 5]);
		await user.click(record(3));
		const nested = screen.getByRole("treeitem", { name: /^user:/ });
		expect(nested).toHaveAttribute("aria-expanded", "false");
		await user.click(nested);
		expect(screen.getByRole("treeitem", { name: 'name:"岚"' })).toHaveAttribute(
			"aria-level",
			"3",
		);
	});

	it("无效行保留并标明，展开后给出原因和原文；可只看无效行", async () => {
		const user = userEvent.setup();
		render(<JsonlPreview text={TEXT} onJumpToLine={() => {}} />);
		expect(within(record(4)).getByText(t("invalidBadge"))).toBeTruthy();
		expect(within(record(3)).queryByText(t("invalidBadge"))).toBeNull();
		await user.click(
			await screen.findByRole("button", { name: t("invalid", { n: 1 }) }),
		);
		expect(records()).toEqual([4]);
		await user.click(record(4));
		const body = screen.getAllByRole("treeitem")[1];
		expect(body).toHaveTextContent(t("invalidReason", { reason: "" }).trim());
		expect(body).toHaveTextContent('{"id":3,"user":');
	});

	it("按字段等值筛选；无效行单独计数，不悄悄消失", async () => {
		const user = userEvent.setup();
		render(<JsonlPreview text={TEXT} onJumpToLine={() => {}} />);
		await user.type(screen.getByLabelText(t("field")), "user.name");
		// 只填了字段还不算筛选
		expect(records()).toHaveLength(4);
		await user.type(screen.getByLabelText(t("value")), "林");
		await vi.waitFor(() => expect(records()).toEqual([1, 5]));
		expect(screen.getByRole("status")).toHaveTextContent(
			t("matches", { shown: 2, total: 4 }),
		);
		expect(button(t("invalidSkipped", { n: 1 }))).toBeTruthy();
	});

	it("从树里的值直接筛选；复制的是这条记录的原文", async () => {
		const user = userEvent.setup();
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue();
		render(<JsonlPreview text={TEXT} onJumpToLine={() => {}} />);
		await user.click(record(5));
		await user.click(screen.getByRole("treeitem", { name: "ok:null" }));
		await user.click(button(t("copyRecord")));
		expect(writeText).toHaveBeenCalledWith(TEXT.split("\n")[4]);
		await user.click(button(t("filterBy")));
		await vi.waitFor(() => expect(records()).toEqual([5]));
	});

	it("键盘：下移、右展开、左回到上级并收起", async () => {
		const user = userEvent.setup();
		const jump = vi.fn();
		render(<JsonlPreview text={TEXT} onJumpToLine={jump} />);
		screen.getByRole("tree").focus();
		await user.keyboard("{ArrowDown}{ArrowRight}{ArrowDown}{ArrowDown}");
		const active = () =>
			document.getElementById(
				screen.getByRole("tree").getAttribute("aria-activedescendant") ?? "",
			);
		expect(active()).toHaveTextContent(/^user:/);
		await user.keyboard("{ArrowLeft}");
		expect(active()).toBe(record(3));
		expect(record(3)).toHaveAttribute("aria-expanded", "true");
		await user.keyboard("{ArrowLeft}");
		expect(record(3)).toHaveAttribute("aria-expanded", "false");
		await user.click(button(t("jump", { n: 3 })));
		expect(jump).toHaveBeenCalledWith(3);
	});

	it("只看无效行时内容变成全部有效（丢弃草稿）：恢复显示全部记录", async () => {
		const user = userEvent.setup();
		const { rerender } = render(
			<JsonlPreview text={TEXT} onJumpToLine={() => {}} />,
		);
		await user.click(
			await screen.findByRole("button", { name: t("invalid", { n: 1 }) }),
		);
		expect(records()).toEqual([4]);
		rerender(
			<JsonlPreview text={'{"a":1}\n{"a":2}'} onJumpToLine={() => {}} />,
		);
		expect(records()).toEqual([1, 2]);
	});

	it("只载入了一部分：写明载入到第几行，筛选时写明只筛了这些行", async () => {
		const user = userEvent.setup();
		render(
			<JsonlPreview text={`${TEXT}\n{"id":`} partial onJumpToLine={() => {}} />,
		);
		expect(records()).toEqual([1, 3, 4, 5]);
		expect(screen.getByText(t("partial", { n: 5 }))).toBeTruthy();
		await user.type(screen.getByLabelText(t("field")), "id");
		await user.type(screen.getByLabelText(t("value")), "1");
		expect(screen.getByText(t("filteredPartial", { n: 5 }))).toBeTruthy();
	});
});

describe("FileViewer 里的 JSONL", () => {
	function source(full: string, shown = full) {
		const entry: FileEntry = {
			path: "/r/a.jsonl",
			name: "a.jsonl",
			type: "file",
			size: shown === full ? full.length : 3 * 1024 * 1024,
			mtime: 0,
			mode: 420,
			text: true,
		};
		return {
			id: "mem",
			caps: { mkdir: false, rename: false, upload: false, download: true },
			stat: async () => entry,
			readBlob: async () => new Blob([full]),
			readText: async () => ({ text: shown, truncated: false }),
			downloadUrl: () => null,
		} as unknown as FileSource;
	}
	const selected = async () => {
		const editor = await screen.findByTestId("code-editor");
		return vi.waitFor(() => {
			const line = editor.querySelector(".cm-activeLine");
			expect(line).not.toBeNull();
			return line?.textContent;
		});
	};

	it("缺省显示预览；跳到原文行后以源码显示并选中该行", async () => {
		const user = userEvent.setup();
		render(<FileViewer source={source(TEXT)} path="/r/a.jsonl" />);
		await screen.findByRole("tree");
		await user.click(record(3));
		await user.click(button(t("jump", { n: 3 })));
		expect(await selected()).toBe(TEXT.split("\n")[2]);
	});

	it("外部请求跳到某行（全文搜索）：直接以源码显示；超出截断部分时读整份再定位", async () => {
		const full = Array.from({ length: 300 }, (_, i) => `{"id":${i + 1}}`).join(
			"\n",
		);
		const src = source(full, full.slice(0, 40));
		render(
			<FileViewer
				source={src}
				path="/r/a.jsonl"
				jumpTo={{ line: 280, n: 1 }}
			/>,
		);
		expect(await selected()).toBe('{"id":280}');
		expect(screen.queryByText(/只读显示前/)).toBeNull();
	});

	it("外部跳转撤销后，之前在预览里的跳行不会复活", async () => {
		const user = userEvent.setup();
		const src = source(TEXT);
		const view = (jumpTo?: { line: number; n: number }) => (
			<FileViewer source={src} path="/r/a.jsonl" jumpTo={jumpTo} />
		);
		const { rerender } = render(view());
		await screen.findByRole("tree");
		await user.click(record(3));
		await user.click(button(t("jump", { n: 3 })));
		await selected();
		rerender(view({ line: 5, n: 1 }));
		await vi.waitFor(async () =>
			expect(await selected()).toBe(TEXT.split("\n")[4]),
		);
		rerender(view());
		expect(await screen.findByRole("tree")).toBeTruthy();
	});

	it("跳到截断处之后但整份读取失败：仍显示已读到的开头，可以重试", async () => {
		const user = userEvent.setup();
		const full = Array.from({ length: 300 }, (_, i) => `{"id":${i + 1}}`).join(
			"\n",
		);
		const src = source(full, full.slice(0, 40));
		const readBlob = vi
			.spyOn(src, "readBlob")
			.mockRejectedValueOnce(new Error("断开"));
		render(
			<FileViewer
				source={src}
				path="/r/a.jsonl"
				jumpTo={{ line: 280, n: 1 }}
			/>,
		);
		const retry = await screen.findByRole("button", {
			name: i18n.t("files.retry"),
		});
		expect(await screen.findByTestId("code-editor")).toHaveTextContent(
			'{"id":1}',
		);
		await user.click(retry);
		await vi.waitFor(async () => expect(await selected()).toBe('{"id":280}'));
		expect(readBlob).toHaveBeenCalledTimes(2);
	});
});
