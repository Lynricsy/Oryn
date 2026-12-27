/** ask 表单的 html 帧：图片原样渲染；普通 orb 线程（无 cwd）的相对路径以 fs/roots 的 workdir 为基准读取。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render as rawRender,
	waitFor,
} from "@testing-library/react";
import type { ReactElement, ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { orbFileSource } from "../../lib/file-source";
import { realtime } from "../../realtime/socket";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { AskFormBody } from "./AskFormView";

vi.mock("../../lib/file-source", async (importOriginal) => ({
	...(await importOriginal<Record<string, unknown>>()),
	orbFileSource: vi.fn(),
}));

const PNG =
	"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";

function htmlForm(images: string): string {
	return `<form><p>选样</p>${images}<fieldset><legend>选哪版</legend>
		<label><input type="radio" name="v" value="R1" checked> R1</label>
		<label><input type="radio" name="v" value="R2"> R2</label></fieldset></form>`;
}

const render = (node: ReactElement) =>
	rawRender(node, {
		wrapper: ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={new QueryClient()}>
				{children}
			</QueryClientProvider>
		),
	});

function mount(html: string) {
	return render(
		<AskFormBody
			threadId="T-ask"
			req={{ type: "extension_ui_request", id: "f1", method: "form", html }}
			answer={vi.fn()}
		/>,
	);
}

/** 手动控制的应答（tsconfig 的 lib 不含 Promise.withResolvers）。 */
function deferred<T>() {
	let resolve!: (v: T) => void;
	const promise = new Promise<T>((r) => {
		resolve = r;
	});
	return { promise, resolve };
}

describe("AskFormBody：html 帧中的图片", () => {
	const roots = vi.fn();
	const readBlob = vi.fn();

	beforeEach(() => {
		resetThreadStores();
		roots.mockReset();
		readBlob.mockReset();
		vi.mocked(orbFileSource).mockReset();
		vi.mocked(orbFileSource).mockReturnValue({ roots, readBlob } as never);
		URL.createObjectURL = vi.fn(() => "blob:mock-image");
		URL.revokeObjectURL = vi.fn();
		// 普通 orb 线程：有 orb，没有 cwd
		getThreadStore("T-ask").setState({
			thread: { id: "T-ask", orbId: "orb-1" },
			orb: { id: "orb-1", state: "ready", stateChangedAt: 1 },
		} as never);
	});

	afterEach(() => {
		resetThreadStores();
	});

	it("选项里的图片直接显示在选项下面：点图不选，点文字才选，提交的值不变", () => {
		const answer = vi.fn();
		const view = render(
			<AskFormBody
				threadId="T-ask"
				req={{
					type: "extension_ui_request",
					id: "f1",
					method: "form",
					html: `<form><fieldset><legend>选哪版</legend><label><input type="radio" name="v" value="R1"> 左栏：窄 <img src="data:image/png;base64,${PNG}" alt="左栏图"></label><label><input type="radio" name="v" value="R2"><img src="data:image/png;base64,${PNG}" alt="顶栏图"></label></fieldset></form>`,
				}}
				answer={answer}
			/>,
		);
		const radios = view.getAllByRole("radio") as HTMLInputElement[];
		const pictures = [
			view.getByRole("img", { name: "左栏图" }),
			view.getByRole("img", { name: "顶栏图" }),
		];
		expect(pictures.map((p) => p.closest("label"))).toEqual([null, null]);
		fireEvent.click(pictures[1] as HTMLElement);
		expect(radios[1]?.checked).toBe(false);
		// 只有图片的选项用图片的说明当文字
		fireEvent.click(view.getByText("顶栏图", { selector: "label *" }));
		expect(radios[1]?.checked).toBe(true);
		fireEvent.submit(view.getByTestId("ask-form"));
		expect(answer.mock.calls[0]?.[0]).toMatchObject({ data: { v: "R2" } });
	});

	it("三张 data URI 图片全部直接渲染，不经 orb 读取", () => {
		const imgs = ["red", "green", "blue"]
			.map((c) => `<img src="data:image/png;base64,${PNG}" alt="${c}">`)
			.join("");
		const { container } = mount(htmlForm(imgs));
		for (const c of ["red", "green", "blue"]) {
			expect(
				container.querySelector(`img[alt="${c}"]`)?.getAttribute("src"),
			).toBe(`data:image/png;base64,${PNG}`);
		}
		expect(orbFileSource).not.toHaveBeenCalled();
	});

	it("线程无 cwd 时，相对路径按 fs/roots 的 workdir 拼成绝对路径再读 fs/file", async () => {
		roots.mockResolvedValue([
			{ label: "files.roots.workspace", path: "/home/user/workspace/repo" },
			{ label: "files.roots.home", path: "/home/user" },
		]);
		readBlob.mockResolvedValue(new Blob(["x"], { type: "image/png" }));
		const { container } = mount(
			htmlForm('<img src="shots/../shots/ui.png" alt="界面截图">'),
		);
		await waitFor(() =>
			expect(
				container.querySelector('img[alt="界面截图"]')?.getAttribute("src"),
			).toBe("blob:mock-image"),
		);
		expect(readBlob).toHaveBeenCalledTimes(1);
		expect(readBlob).toHaveBeenCalledWith(
			"/home/user/workspace/repo/shots/ui.png",
		);
	});

	it("绝对路径不查 roots，原样读取", async () => {
		readBlob.mockResolvedValue(new Blob(["x"], { type: "image/png" }));
		mount(htmlForm('<img src="/home/user/a.png" alt="a">'));
		await waitFor(() =>
			expect(readBlob).toHaveBeenCalledWith("/home/user/a.png"),
		);
		expect(roots).not.toHaveBeenCalled();
	});

	it("同一表单多张相对路径图片只发一次 fs/roots", async () => {
		roots.mockResolvedValue([
			{ label: "files.roots.workspace", path: "/home/user/workspace/repo" },
		]);
		readBlob.mockResolvedValue(new Blob(["x"], { type: "image/png" }));
		mount(htmlForm('<img src="a.png" alt="a"><img src="b.png" alt="b">'));
		await waitFor(() => expect(readBlob).toHaveBeenCalledTimes(2));
		expect(roots).toHaveBeenCalledTimes(1);
		expect(readBlob).toHaveBeenCalledWith("/home/user/workspace/repo/a.png");
		expect(readBlob).toHaveBeenCalledWith("/home/user/workspace/repo/b.png");
	});

	it("fs/roots 未返回时卸载，不再读取图片", async () => {
		const pending = deferred<{ label: string; path: string }[]>();
		roots.mockReturnValue(pending.promise);
		const view = mount(htmlForm('<img src="a.png" alt="a">'));
		await waitFor(() => expect(roots).toHaveBeenCalledTimes(1));
		view.unmount();
		pending.resolve([{ label: "files.roots.workspace", path: "/home/user/r" }]);
		// 等一个宏任务：roots → workdir → readBlob 的微任务链全部走完
		const tick = deferred<void>();
		setTimeout(tick.resolve, 0);
		await tick.promise;
		expect(readBlob).not.toHaveBeenCalled();
	});
});

describe("不回答", () => {
	afterEach(() => {
		vi.restoreAllMocks();
		resetThreadStores();
	});

	it("只结束这一问：不按取消发（那会停掉整轮），也不提交预选的选项", async () => {
		const sent = vi.spyOn(realtime, "answerUi").mockResolvedValue(undefined);
		const answer = vi.fn();
		const view = render(
			<AskFormBody
				threadId="T-ask"
				req={{
					type: "extension_ui_request",
					id: "f1",
					method: "form",
					html: htmlForm(""),
				}}
				answer={answer}
			/>,
		);
		fireEvent.click(view.getByRole("button", { name: "不回答" }));
		await waitFor(() => expect(sent).toHaveBeenCalledTimes(1));
		expect(sent.mock.calls[0]?.[1]).toEqual({
			type: "extension_ui_response",
			id: "f1",
			cancelled: true,
			timedOut: true,
		});
		expect(answer).not.toHaveBeenCalled();
	});
});
