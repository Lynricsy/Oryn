/** ask 表单的 html 帧：图片原样渲染；普通 orb 线程（无 cwd）的相对路径以 fs/roots 的 workdir 为基准读取。 */
import { render, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { orbFileSource } from "../../lib/file-source";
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

function mount(html: string) {
	return render(
		<AskFormBody
			threadId="T-ask"
			req={{ type: "extension_ui_request", id: "f1", method: "form", html }}
			answer={vi.fn()}
		/>,
	);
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
});
