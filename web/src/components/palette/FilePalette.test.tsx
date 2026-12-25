import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import type { MentionCandidate } from "../../lib/mentions";
import { handleOrbFetch, resetOrbFs } from "../../mock/orbfs";
import { realtime } from "../../realtime/socket";
import { getThreadStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { RightPanel } from "../thread/RightPanel";
import { FilePalette, fileRows } from "./FilePalette";
import { closePalette, openFilePalette, usePaletteOpen } from "./palette-state";

const T = "T-quick";
const ORB = "orb-quick0000000000000000001";
const REPO = "/home/user/workspace/repo";
const ROOTS = {
	home: "/home/user",
	workdir: REPO,
	linked: [{ mountName: "core", path: "/home/user/workspace/linked/core" }],
};
const file = (path: string, label = path): MentionCandidate => ({
	value: `@${path}`,
	label,
	group: "files",
});
const ITEMS = [
	file("src/"),
	file("src/util.ts "),
	file("src/main.ts "),
	file("../linked/core/src/util.ts "),
];

function seed(state: "ready" | "frozen") {
	getThreadStore(T).setState({
		thread: { id: T, orbId: ORB, state: "idle" } as never,
		orb: { id: ORB, state, stateChangedAt: 1 } as never,
	});
}

function Host() {
	return usePaletteOpen() ? <FilePalette threadId={T} /> : null;
}

function mount(panel = false) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	act(() => openFilePalette(T));
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				{panel && <RightPanel threadId={T} />}
				<Host />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const input = () =>
	screen.getByRole("combobox", { hidden: true }) as HTMLInputElement;
const key = (k: string) => fireEvent.keyDown(input(), { key: k });
const previewed = (path: string) =>
	waitFor(() =>
		expect(uiStore.getState().filePreview).toEqual({ threadId: T, path }),
	);

describe("FilePalette", () => {
	let cmd: ReturnType<typeof vi.spyOn>;
	beforeEach(() => {
		resetOrbFs();
		localStorage.clear();
		vi.stubGlobal("innerWidth", 1440);
		cmd = vi
			.spyOn(realtime, "cmd")
			.mockResolvedValue({ items: ITEMS } as never);
		vi.stubGlobal("fetch", async (input: RequestInfo, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			if (new URL(req.url).pathname.endsWith("/fs/roots"))
				return Response.json(ROOTS);
			return (
				(await handleOrbFetch(req)) ??
				Response.json({ artifacts: [], copies: [], unsaved: [], repos: [] })
			);
		});
		uiStore.setState({
			panelOpen: true,
			panelTab: "info",
			fileSel: {},
			fileDirty: {},
			filePreview: null,
		});
	});
	afterEach(() => {
		act(() => closePalette());
		vi.unstubAllGlobals();
		vi.restoreAllMocks();
	});

	it("保持 Core 的相关度顺序，文件在前、目录在后；标明主仓库或关联仓库", async () => {
		seed("ready");
		mount();
		await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(4));
		expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
			`util.tssrc${i18n.t("quickOpen.main")}`,
			`main.tssrc${i18n.t("quickOpen.main")}`,
			"util.tssrccore",
			`src/${i18n.t("quickOpen.main")}`,
		]);
		fireEvent.change(input(), { target: { value: "util" } });
		await waitFor(() =>
			expect(cmd).toHaveBeenLastCalledWith(T, {
				type: "get_mention_candidates",
				token: "@util",
				lock: "files",
			}),
		);
	});

	it("带引号与行号的候选、别类候选和根之外的路径", () => {
		const rows = fileRows(
			[
				{ ...file("x"), value: '@"my docs/a b.md:7" ' },
				{ value: "^m", label: "m", group: "models" },
				file("/etc/passwd "),
				file("a.ts "),
				file("./a.ts "),
			],
			ROOTS,
		);
		expect(rows.map((r) => [r.path, r.line])).toEqual([
			[`${REPO}/my docs/a b.md`, 7],
			[`${REPO}/a.ts`, undefined],
		]);
	});

	it("上下移动才预览；回车固定打开并带行号", async () => {
		seed("ready");
		mount();
		await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(4));
		expect(uiStore.getState().filePreview).toBeNull();
		key("ArrowDown");
		await previewed(`${REPO}/src/main.ts`);
		expect(uiStore.getState()).toMatchObject({ panelTab: "info", fileSel: {} });
		fireEvent.change(input(), { target: { value: "main:3" } });
		await waitFor(() =>
			expect(uiStore.getState().filePreview).toEqual({
				threadId: T,
				path: `${REPO}/src/util.ts`,
				line: 3,
			}),
		);
		key("Enter");
		expect(uiStore.getState()).toMatchObject({
			panelTab: "files",
			filePreview: null,
			fileSel: { [T]: { path: `${REPO}/src/util.ts`, line: 3 } },
		});
		expect(screen.queryByRole("dialog")).toBeNull();
	});

	it("取消后右栏恢复原样：原来的内容一直挂着，标签与开关不变", async () => {
		seed("ready");
		mount(true);
		const before = await screen.findByRole("complementary", {
			hidden: true,
			name: i18n.t("rightPanel.label"),
		});
		const content = before.children[1]?.lastElementChild;
		await waitFor(() =>
			expect(screen.getAllByRole("option").length).toBeGreaterThan(3),
		);
		key("ArrowDown");
		await screen.findByTestId("file-preview");
		key("Escape");
		await waitFor(() =>
			expect(screen.queryByTestId("file-preview")).toBeNull(),
		);
		expect(before.children[1]?.lastElementChild).toBe(content);
		expect(uiStore.getState()).toMatchObject({
			panelOpen: true,
			panelTab: "info",
			fileSel: {},
			filePreview: null,
		});
	});

	it("右栏正显示有未保存改动的文件：不预览并说明，回车仍可打开", async () => {
		seed("ready");
		uiStore.getState().noteFileDirty(T, true);
		mount();
		await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(4));
		key("ArrowDown");
		expect(screen.getByText(i18n.t("quickOpen.dirtyNoPreview"))).toBeVisible();
		uiStore
			.getState()
			.previewFile({ threadId: T, path: `${REPO}/src/main.ts` });
		expect(uiStore.getState().filePreview).toBeNull();
		key("Enter");
		expect(uiStore.getState().fileSel[T]?.path).toBe(`${REPO}/src/main.ts`);
	});

	it("手机上没有右栏：不预览，选中后在 Files 标签打开", async () => {
		vi.stubGlobal("innerWidth", 390);
		seed("ready");
		mount();
		await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(4));
		uiStore
			.getState()
			.previewFile({ threadId: T, path: `${REPO}/src/main.ts` });
		expect(uiStore.getState().filePreview).toBeNull();
		fireEvent.click(screen.getAllByRole("option")[1] as HTMLElement);
		expect(uiStore.getState()).toMatchObject({
			threadTab: "files",
			fileSel: { [T]: { path: `${REPO}/src/main.ts` } },
		});
	});

	it("orb 未就绪：只提示，不问 Core", () => {
		seed("frozen");
		mount();
		expect(
			screen.getByText(
				i18n.t("quickOpen.notReady", { state: i18n.t("orbState.frozen") }),
			),
		).toBeVisible();
		expect(cmd).not.toHaveBeenCalled();
	});
});
