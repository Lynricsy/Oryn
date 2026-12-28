/** 分享进来的落点选择页（M52 计划 2.2）：直达、取消、导入失败逐个列出、四类落点各自的预填路径。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { IntakeTarget } from "../../api/intake-queries";
import i18n from "../../i18n";
import type { AssistantFile, Attachment } from "../../lib/attachments";
import { formatBytes } from "../../lib/format";
import type { IntakeImport, IntakeSource } from "../../lib/intake";
import { useIntentNavigation } from "../../lib/intent";
import { realtime } from "../../realtime/socket";
import {
	getComposerDraft,
	resetComposerDrafts,
	takeComposerRestores,
} from "../../state/composer-drafts";
import { shareIntakeStore } from "../../state/share-intake";
import { resetThreadStores } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { IntakePicker } from "./IntakePicker";

const att: Attachment = {
	id: "att_1",
	name: "a.png",
	mime: "image/png",
	size: 2048,
	sha256: "0".repeat(64),
	createdAt: 0,
};
const libFile: AssistantFile = {
	id: "afl_1",
	name: "a.png",
	mime: "image/png",
	size: 2048,
	sha256: "0".repeat(64),
	scope: "conversation",
	source: "upload",
	createdAt: 0,
};

const TARGETS: IntakeTarget[] = [
	{
		kind: "assistant",
		title: "全局助手",
		avatar: { kind: "assistant" },
		pool: "library",
	},
	{
		kind: "thread",
		threadId: "T-1",
		title: "修登录",
		avatar: { kind: "thread", icon: "🐛" },
		pool: "attachments",
	},
	{
		kind: "bot",
		threadId: "B-1",
		botId: "bot_x",
		title: "写作 Bot",
		avatar: { kind: "assistant" },
		pool: "library",
	},
	{
		kind: "space",
		threadId: "S-1",
		spaceId: "sp_1",
		title: "发布",
		avatar: { kind: "system" },
		pool: "library",
	},
];

let assistantMainCalls = 0;

beforeEach(() => {
	assistantMainCalls = 0;
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL) => {
			const url = new URL(
				input instanceof Request ? input.url : String(input),
				"http://x",
			);
			if (url.pathname === "/api/v1/intake/targets")
				return Response.json({
					targets: TARGETS,
					projects: [{ id: "p1", name: "Oryn" }],
					limits: { attachmentBytes: 1, libraryBytes: 1, maxFiles: 20 },
				});
			if (url.pathname === "/api/v1/assistant/main") {
				assistantMainCalls += 1;
				return Response.json({
					thread: {
						id: "A-1",
						kind: "assistant",
						main: true,
						title: "",
						state: "idle",
						createdAt: 0,
						updatedAt: 0,
					},
				});
			}
			return Response.json({});
		}),
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	shareIntakeStore.setState({ pending: null });
	uiStore.getState().takeHomeSeed();
	resetComposerDrafts();
	resetThreadStores();
	toastsStore.setState({ toasts: [] });
});

function source(
	over: Partial<Omit<IntakeSource, "import" | "discard">> = {},
	result: IntakeImport = { attachments: [att], files: [], failed: [] },
) {
	const mocks = {
		import: vi.fn<IntakeSource["import"]>(async () => result),
		discard: vi.fn<IntakeSource["discard"]>(),
	};
	const s: IntakeSource = {
		id: "share-01",
		source: "share",
		text: "第一行\n第二行",
		files: [{ name: "a.png", mime: "image/png", size: 2048 }],
		rejected: [{ name: "big.mov", reason: "too_large" }],
		...over,
		...mocks,
	};
	return { ...s, ...mocks };
}

function Where() {
	const loc = useLocation();
	const open = useIntentNavigation();
	return (
		<button type="button" data-testid="where" onClick={() => open("/t/B")}>
			{loc.pathname}
		</button>
	);
}

function mount(s: IntakeSource) {
	shareIntakeStore.getState().set(s);
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/inbox"]}>
				<IntakePicker />
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const where = () => screen.getByTestId("where").textContent;
const row = (name: RegExp) => screen.getByRole("button", { name });

describe("IntakePicker", () => {
	it("摘要：文字、文件名与大小、拒收项；「新线程」固定第一项，其后是服务端给的落点", async () => {
		mount(source());
		const picker = await screen.findByTestId("intake-picker");
		expect(screen.getByTestId("intake-text")).toHaveTextContent("第一行");
		expect(picker).toHaveTextContent("a.png");
		expect(picker).toHaveTextContent(formatBytes(2048));
		expect(picker).toHaveTextContent("big.mov");
		await screen.findByText("修登录");
		const rows = within(picker)
			.getAllByRole("button")
			.map((b) => b.textContent ?? "");
		expect(rows).toHaveLength(5);
		expect(rows[0]).toContain(i18n.t("intake.newThread"));
		expect(
			rows.slice(1).map((r) => r.replace(/(线程|全局助手|Bot|Space)$/, "")),
		).toEqual(["全局助手", "🐛修登录", "写作 Bot", "发布"]);
	});

	it("带 target 且该线程仍在列表里：不出选择页，直接导入到它的池、预填并进入，随后 discard", async () => {
		const s = source({ target: { threadId: "T-1" } });
		mount(s);
		await waitFor(() => expect(where()).toBe("/t/T-1"));
		expect(screen.queryByTestId("intake-picker")).toBeNull();
		expect(s.import).toHaveBeenCalledWith("attachments", expect.any(Function));
		expect(getComposerDraft("T-1").insert?.text).toBe("第一行\n第二行");
		expect(takeComposerRestores("T-1")).toEqual([
			{
				kind: "add",
				tag: "share:share-01",
				shared: true,
				items: [{ name: "a.png", size: 2048, attachment: att }],
			},
		]);
		expect(s.discard).toHaveBeenCalledTimes(1);
		expect(shareIntakeStore.getState().pending).toBeNull();
	});

	describe("扩展投递过、没等到结果的（maybeSentAt）", () => {
		const posted = (target?: string) =>
			source({
				source: "extension",
				note: "帮我看看",
				maybeSentAt: 1766707200000,
				...(target ? { target: { threadId: target } } : {}),
			});
		const toasts = () => toastsStore.getState().toasts.map((x) => x.text);

		it("核对到已经收到：不再预填，进那个对话并说明，随后 discard", async () => {
			const check = vi.spyOn(realtime, "wasReceived").mockResolvedValue(true);
			const s = posted("T-1");
			mount(s);
			await waitFor(() => expect(where()).toBe("/t/T-1"));
			expect(check).toHaveBeenCalledWith("T-1", "share-01", 1766707200000);
			expect(s.import).not.toHaveBeenCalled();
			expect(getComposerDraft("T-1").insert).toBeNull();
			expect(toasts()).toEqual([i18n.t("intake.alreadySent")]);
			expect(s.discard).toHaveBeenCalledTimes(1);
		});

		it("核对不出结果：照常预填，并说明可能已经收到", async () => {
			vi.spyOn(realtime, "wasReceived").mockRejectedValue(new Error("timeout"));
			mount(posted("T-1"));
			await waitFor(() => expect(where()).toBe("/t/T-1"));
			expect(getComposerDraft("T-1").insert?.text).toContain("帮我看看");
			expect(toasts()).toEqual([i18n.t("intake.maybeSent")]);
		});

		it("核对到确实没收到：照常预填，不提示", async () => {
			vi.spyOn(realtime, "wasReceived").mockResolvedValue(false);
			mount(posted("T-1"));
			await waitFor(() => expect(where()).toBe("/t/T-1"));
			expect(getComposerDraft("T-1").insert?.text).toContain("帮我看看");
			expect(toasts()).toEqual([]);
		});

		it("新线程没有键可查：选择页上直接说明；没投递过的不说", async () => {
			const check = vi.spyOn(realtime, "wasReceived");
			const view = mount(posted());
			expect(await screen.findByTestId("intake-picker")).toHaveTextContent(
				i18n.t("intake.maybeSent"),
			);
			expect(check).not.toHaveBeenCalled();
			view.unmount();
			mount(source({ id: "share-02" }));
			expect(await screen.findByTestId("intake-picker")).not.toHaveTextContent(
				i18n.t("intake.maybeSent"),
			);
		});
	});

	it("带 target 但列表里没有那个线程：照常出选择页", async () => {
		const s = source({ target: { threadId: "T-gone" } });
		mount(s);
		expect(await screen.findByTestId("intake-picker")).toBeInTheDocument();
		expect(s.import).not.toHaveBeenCalled();
	});

	it("直达导入途中点通知：旧分享仍预填并确认，但不抢回页面", async () => {
		const s = source({ target: { threadId: "T-1" } });
		let finish!: (result: IntakeImport) => void;
		s.import.mockReturnValue(
			new Promise((resolve) => {
				finish = resolve;
			}),
		);
		mount(s);
		await waitFor(() => expect(s.import).toHaveBeenCalledTimes(1));
		fireEvent.click(screen.getByTestId("where"));
		await act(async () =>
			finish({ attachments: [att], files: [], failed: [] }),
		);
		expect(where()).toBe("/t/B");
		expect(getComposerDraft("T-1").insert?.text).toBe("第一行\n第二行");
		expect(s.discard).toHaveBeenCalledTimes(1);
	});

	it("取消：discard（壳删暂存）并清空，不导入", async () => {
		const s = source();
		mount(s);
		await screen.findByTestId("intake-picker");
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("common.cancel") }),
		);
		expect(s.discard).toHaveBeenCalledTimes(1);
		expect(s.import).not.toHaveBeenCalled();
		expect(shareIntakeStore.getState().pending).toBeNull();
		expect(screen.queryByTestId("intake-picker")).toBeNull();
	});

	it("新线程：按所选项目交给首屏输入框（附件池），附言在前、文字在后", async () => {
		const s = source({ source: "extension", note: "帮我看看" });
		mount(s);
		await screen.findByTestId("intake-picker");
		await screen.findByText("修登录");
		fireEvent.click(
			screen.getByRole("combobox", { name: i18n.t("intake.project") }),
		);
		fireEvent.click(await screen.findByRole("option", { name: "Oryn" }));
		fireEvent.click(row(new RegExp(i18n.t("intake.newThread"))));
		await waitFor(() => expect(where()).toBe("/"));
		expect(s.import).toHaveBeenCalledWith("attachments", expect.any(Function));
		expect(uiStore.getState().homeSeed).toEqual({
			text: "帮我看看\n\n第一行\n第二行",
			projectId: "p1",
			attachments: [att],
		});
		expect(s.discard).toHaveBeenCalledTimes(1);
	});

	it("全局助手（主线还没有）：先建主线，再导入到文件库池，库文件进它的输入区", async () => {
		const s = source({}, { attachments: [], files: [libFile], failed: [] });
		mount(s);
		await screen.findByText("修登录");
		fireEvent.click(row(/全局助手/));
		await waitFor(() => expect(where()).toBe("/assistant/A-1"));
		expect(assistantMainCalls).toBe(1);
		expect(s.import).toHaveBeenCalledWith("library", expect.any(Function));
		expect(getComposerDraft("A-1").insert?.text).toBe("第一行\n第二行");
		expect(takeComposerRestores("A-1")).toEqual([
			{
				kind: "add",
				tag: "share:share-01",
				shared: true,
				items: [{ name: "a.png", size: 2048, libraryFile: libFile }],
			},
		]);
	});

	it("Bot 与 Space：进各自的页面，输入区按落点线程预填", async () => {
		const bot = source({ text: "给 Bot", files: [] });
		const view = mount(bot);
		await screen.findByText("写作 Bot");
		fireEvent.click(row(/写作 Bot/));
		await waitFor(() => expect(where()).toBe("/assistant/b/bot_x"));
		// 没有文件就不导入
		expect(bot.import).not.toHaveBeenCalled();
		expect(getComposerDraft("B-1").insert?.text).toBe("给 Bot");
		expect(takeComposerRestores("B-1")).toEqual([]);
		view.unmount();

		const space = source({}, { attachments: [], files: [libFile], failed: [] });
		mount(space);
		await screen.findByText("发布");
		fireEvent.click(row(/发布/));
		await waitFor(() => expect(where()).toBe("/space/sp_1"));
		expect(space.import).toHaveBeenCalledWith("library", expect.any(Function));
		expect(takeComposerRestores("S-1")).toHaveLength(1);
	});

	it("部分文件没传上去：逐个列在错误提示里，其余照常预填", async () => {
		const s = source(
			{},
			{
				attachments: [att],
				files: [],
				failed: [
					{ name: "b.bin", reason: "upload_failed" },
					{ name: "c.mov", reason: "too_large" },
				],
			},
		);
		mount(s);
		await screen.findByText("修登录");
		fireEvent.click(row(/修登录/));
		await waitFor(() => expect(where()).toBe("/t/T-1"));
		const toast = toastsStore.getState().toasts[0];
		expect(toast?.tone).toBe("err");
		expect(toast?.text).toContain("b.bin");
		expect(toast?.text).toContain("c.mov");
		expect(toast?.text).toContain(i18n.t("intake.reason.tooLarge"));
		expect(takeComposerRestores("T-1")[0]).toMatchObject({
			items: [{ attachment: att }],
		});
		expect(s.discard).toHaveBeenCalledTimes(1);
	});

	it("导入本身失败：留在选择页显示错误，不 discard，可以重选", async () => {
		const s = source();
		s.import.mockRejectedValueOnce(new Error("unknown_share"));
		mount(s);
		await screen.findByText("修登录");
		fireEvent.click(row(/修登录/));
		expect(await screen.findByRole("alert")).toHaveTextContent("unknown_share");
		expect(where()).toBe("/inbox");
		expect(s.discard).not.toHaveBeenCalled();
		await act(async () => {
			fireEvent.click(row(/修登录/));
		});
		await waitFor(() => expect(where()).toBe("/t/T-1"));
	});
});
