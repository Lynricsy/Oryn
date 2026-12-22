/** SQLite 预览：分页起点、取消与迟到的响应、NULL 与空串、正在写入时重试、`.db` 的回退。 */
import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../../api/client";
import i18n from "../../../i18n";
import type {
	FileEntry,
	FileSource,
	SqliteReader,
} from "../../../lib/file-source";
import type { SQLiteRows } from "../../../lib/sqlite-api";
import { FileViewer } from "../FileViewer";
import SqlitePreview from "./SqlitePreview";

const PATH = "/r/a.db";

beforeEach(() => {
	// 虚拟列表靠元素尺寸决定渲染哪些行
	vi.spyOn(Element.prototype, "clientHeight", "get").mockReturnValue(400);
	vi.spyOn(Element.prototype, "clientWidth", "get").mockReturnValue(600);
});
afterEach(() => vi.restoreAllMocks());

/** 每次 rows 请求都挂起，由测试决定先后与结果。 */
function pendingReader() {
	const calls: {
		table: string;
		offset: number;
		signal: AbortSignal;
		resolve(r: SQLiteRows): void;
		reject(e: unknown): void;
	}[] = [];
	const reader: SqliteReader = {
		tables: async () => ["events", "projects"],
		schema: async () => [
			{ name: "id", type: "INTEGER", notNull: false, primaryKey: 1 },
			{ name: "name", type: "TEXT", notNull: true, primaryKey: 0 },
		],
		rows: (_path, { table, offset }, signal) => {
			return new Promise((resolve, reject) => {
				calls.push({ table, offset, signal, resolve, reject });
			});
		},
	};
	return { reader, calls };
}

const page = (name: string, count = 1, hasMore = false): SQLiteRows => ({
	columns: ["id", "name"],
	rows: Array.from({ length: count }, (_, i) => [String(i), `${name}-${i}`]),
	hasMore,
});
const next = () =>
	screen.getByRole("button", { name: i18n.t("files.preview.nextPage") });
const prev = () =>
	screen.getByRole("button", { name: i18n.t("files.preview.prevPage") });
const range = (from: number, to: number) =>
	i18n.t("files.preview.sqlite.range", { from, to });

describe("SqlitePreview", () => {
	it("下一页从实际收到的行数接着取（一页可能提前截断），上一页回到原来的起点", async () => {
		const user = userEvent.setup();
		const { reader, calls } = pendingReader();
		render(<SqlitePreview reader={reader} path={PATH} />);
		await vi.waitFor(() => expect(calls).toHaveLength(1));
		await act(async () => calls[0]?.resolve(page("a", 37, true)));
		expect(await screen.findByText(range(1, 37))).toBeTruthy();
		expect(prev()).toBeDisabled();
		await user.click(next());
		expect(calls[1]?.offset).toBe(37);
		await act(async () => calls[1]?.resolve(page("b", 5)));
		expect(await screen.findByText(range(38, 42))).toBeTruthy();
		expect(next()).toBeDisabled();
		// 行号接着上一页
		expect(screen.getByText("38")).toBeTruthy();
		await user.click(prev());
		expect(calls[2]?.offset).toBe(0);
	});

	it("换表与翻页取消上一个请求，迟到的旧响应不覆盖新结果", async () => {
		const user = userEvent.setup();
		const { reader, calls } = pendingReader();
		const { unmount } = render(<SqlitePreview reader={reader} path={PATH} />);
		await user.click(await screen.findByRole("button", { name: "projects" }));
		expect(calls[0]?.table).toBe("events");
		expect(calls[0]?.signal.aborted).toBe(true);
		await act(async () => calls[1]?.resolve(page("new", 1, true)));
		await act(async () => calls[0]?.resolve(page("stale")));
		expect(await screen.findByText("new-0")).toBeTruthy();
		expect(screen.queryByText("stale-0")).toBeNull();
		// 翻到下一页后立刻翻回：下一页的请求被取消，它的结果不显示
		await user.click(next());
		await user.click(prev());
		expect(calls[2]?.signal.aborted).toBe(true);
		await act(async () => calls[3]?.resolve(page("again")));
		await act(async () => calls[2]?.resolve(page("late")));
		expect(await screen.findByText("again-0")).toBeTruthy();
		expect(screen.queryByText("late-0")).toBeNull();
		await user.click(screen.getByRole("button", { name: "events" }));
		unmount();
		expect(calls.at(-1)?.signal.aborted).toBe(true);
	});

	it("NULL 有标记，空串留白，文字 NULL 与真正的 NULL 样式不同", async () => {
		const { reader, calls } = pendingReader();
		render(<SqlitePreview reader={reader} path={PATH} />);
		await vi.waitFor(() => expect(calls).toHaveLength(1));
		await act(async () =>
			calls[0]?.resolve({
				columns: ["a", "b", "c", "d"],
				rows: [[null, "", "NULL", "<BLOB 128 字节>"]],
				hasMore: false,
			}),
		);
		const cells = [
			...((await screen.findByText("1")).parentElement?.children ?? []),
		];
		expect(cells.map((c) => c.textContent)).toEqual([
			"1",
			"NULL",
			"",
			"NULL",
			"<BLOB 128 字节>",
		]);
		expect(cells[1]?.querySelector("span")).toHaveClass("italic");
		expect(cells[3]?.querySelector("span")).toBeNull();
	});

	it("409 sqlite_busy：说明正在写入，重试后显示数据", async () => {
		const user = userEvent.setup();
		const { reader, calls } = pendingReader();
		render(<SqlitePreview reader={reader} path={PATH} />);
		await vi.waitFor(() => expect(calls).toHaveLength(1));
		await act(async () =>
			calls[0]?.reject(new ApiError(409, "sqlite_busy", "busy")),
		);
		expect(await screen.findByRole("alert")).toHaveTextContent(
			i18n.t("files.preview.sqlite.busy"),
		);
		await user.click(
			screen.getByRole("button", { name: i18n.t("files.retry") }),
		);
		await act(async () => calls[1]?.resolve(page("ok")));
		expect(await screen.findByText("ok-0")).toBeTruthy();
		expect(screen.queryByRole("alert")).toBeNull();
	});
});

describe("FileViewer 的 SQLite 分流", () => {
	function source(content: string, sqlite?: SqliteReader) {
		const entry: FileEntry = {
			path: PATH,
			name: "a.db",
			type: "file",
			size: 4096,
			mtime: 0,
			mode: 420,
			mime: "application/octet-stream",
			text: false,
		};
		const readBlob = vi.fn();
		const src = {
			id: "mem",
			caps: { write: true, download: true },
			stat: async () => entry,
			readText: async (_p: string, max: number) => ({
				text: content.slice(0, max),
				truncated: true,
			}),
			readBlob,
			sqlite,
		} as unknown as FileSource;
		return { src, readBlob };
	}
	const HEAD = "SQLite format 3\0\u0010rest";

	it("文件头是 SQLite：列出表与字段，不下载整库", async () => {
		const { reader, calls } = pendingReader();
		const { src, readBlob } = source(HEAD, reader);
		render(<FileViewer source={src} path={PATH} />);
		const nav = await screen.findByRole("navigation", {
			name: i18n.t("files.preview.sqlite.tables"),
		});
		expect(within(nav).getAllByRole("button")).toHaveLength(2);
		await vi.waitFor(() => expect(calls).toHaveLength(1));
		expect(readBlob).not.toHaveBeenCalled();
	});

	it("扩展名是 .db 但不是 SQLite：显示原来的二进制信息与下载，不查询也不报错", async () => {
		const { reader } = pendingReader();
		const tables = vi.spyOn(reader, "tables");
		const { src } = source("\0\u0001Berkeley DB....", reader);
		render(<FileViewer source={src} path={PATH} onDownload={() => {}} />);
		expect(
			await screen.findByText(/application\/octet-stream · /),
		).toBeTruthy();
		expect(screen.queryByRole("alert")).toBeNull();
		expect(screen.queryByText(i18n.t("files.preview.sqlite.noOrb"))).toBeNull();
		expect(tables).not.toHaveBeenCalled();
	});

	it("来源没有运行中的 orb：说明原因", async () => {
		const { src } = source(HEAD);
		render(<FileViewer source={src} path={PATH} onDownload={() => {}} />);
		expect(
			await screen.findByText(i18n.t("files.preview.sqlite.noOrb")),
		).toBeTruthy();
	});
});
