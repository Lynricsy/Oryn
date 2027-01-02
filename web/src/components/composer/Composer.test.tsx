/**
 * 输入区回归：等待应答期间的新草稿不被清空（W4）、同一草稿不重复发送、斜杠模式命令对账（W12）、
 * 切换线程时草稿各自保留、不串（W5）；跨 compact 断点重新挂载时草稿、错误行、光标保留（M12.1 问题 4）；
 * 触屏上工具行有拍照键，拍到的照片作为附件上传到本线程；全局助手对话的附件传进助手文件库、以 `orynFiles` 发送（M13）；
 * agent 未就绪时发出的消息立即以「发送中」气泡进转录、输入区清空，失败时草稿放回。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { type ReactNode, StrictMode } from "react";
import { MemoryRouter, Route, Routes, useNavigate } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb, Thread } from "../../api/client";
import { identityKeys } from "../../api/identity-queries";
import { qk } from "../../api/queries";
import i18n from "../../i18n";
import type * as AttachmentsLib from "../../lib/attachments";
import type { Attachment } from "../../lib/attachments";
import { fileGlyph, GLYPH } from "../../lib/composer-glyphs";
import type * as ImagesLib from "../../lib/images";
import { learnFromDemoMessage } from "../../lib/learn-from-demo";
import { RESTORE_HOLD_TIMEOUT_MS } from "../../lib/workspace-archive";
import { ThreadPage } from "../../pages/ThreadPage";
import { OmpCommandError } from "../../realtime/socket";
import {
	insertIntoComposer,
	patchComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import { trackTurn } from "../../state/running-turn";
import {
	getThreadStore,
	indexStore,
	resetThreadStores,
} from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import type { TranscriptItem } from "../../state/transcript";
import { FakeWithheld } from "../../test/withheld";
import { QueueBar } from "../thread/QueueBar";
import { TranscriptContext } from "../transcript/context";
import { pendingPromptStore } from "../transcript/pending-prompt";
import { Transcript } from "../transcript/Transcript";
import { Composer } from "./Composer";

const { cmd, upload, uploadLib, listAtt, del } = vi.hoisted(() => ({
	cmd: vi.fn(),
	upload: vi.fn(),
	uploadLib: vi.fn(),
	listAtt: vi.fn(),
	del: vi.fn(() => Promise.resolve()),
}));
vi.mock("../../lib/attachments", async (orig) => ({
	...(await orig<typeof AttachmentsLib>()),
	uploadAttachment: upload,
	uploadAssistantFile: uploadLib,
	listThreadAttachments: listAtt,
	deleteAttachment: del,
}));
vi.mock("../../lib/images", async (orig) => ({
	...(await orig<typeof ImagesLib>()),
	// 不解码：图片只作为文件附件
	prepareImage: () => Promise.reject(new Error("no decode")),
}));
vi.mock("../../realtime/socket", () => ({
	realtime: {
		// agent 就绪时模式条会查询开关状态、角色轨会预取角色数据：挂起不应答，不占用各用例给 `cmd` 设的应答
		cmd: (tid: string, frame: { type: string }, ...rest: unknown[]) =>
			[
				"get_vibe_mode",
				"get_loop_mode",
				"get_settings",
				"get_model_roles",
			].includes(frame.type)
				? new Promise(() => undefined)
				: cmd(tid, frame, ...rest),
		uiResponse: () => true,
		subscribe: () => () => undefined,
		focus: () => undefined,
		onBrowserRelayState: () => () => undefined,
		onBrowserRelayClients: () => () => undefined,
	},
	OmpCommandError: class extends Error {
		readonly code: string;
		constructor(_command: string, code: string, message: string) {
			super(message);
			this.code = code;
		}
	},
}));

/** 手动控制的应答（tsconfig 的 lib 不含 Promise.withResolvers）。 */
function deferred<T>() {
	let resolve: (v: T) => void = () => undefined;
	const promise = new Promise<T>((r) => {
		resolve = r;
	});
	return { promise, resolve };
}

const A = "T-0193a1b2-0000-7000-8000-0000000000e1";
const B = "T-0193a1b2-0000-7000-8000-0000000000e2";

function wrap(children: ReactNode, path = "/") {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter initialEntries={[path]}>{children}</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** 附件条（输入框镜像层与转录气泡里也有附件名，按附件条查）。 */
function strip() {
	return within(screen.getByTestId("attachment-strip"));
}

function box(): HTMLTextAreaElement {
	return screen.getByRole("textbox", {
		name: i18n.t("composer.label"),
	}) as HTMLTextAreaElement;
}

function type(value: string) {
	fireEvent.change(box(), { target: { value } });
}

function enter() {
	fireEvent.keyDown(box(), { key: "Enter" });
}

function framesOf(t: string): Record<string, unknown>[] {
	return cmd.mock.calls
		.map((c) => c[1] as Record<string, unknown>)
		.filter((f) => f.type === t);
}

let go: (to: string) => void = () => undefined;
function Nav() {
	go = useNavigate();
	return null;
}

/** 用户已经看着的回合 t1。 */
const RUNNING_TURN = {
	current: { id: "t1", text: "", verifiable: true },
	since: 0,
	prior: null,
};

describe("Composer", () => {
	beforeEach(() => {
		cmd.mockReset();
		resetThreadStores();
		resetComposerDrafts();
		// 默认 agent 已就绪：应答后清空的原有行为（未就绪的气泡路径见文末）
		getThreadStore(A).setState({ agentStatus: "ready" });
		getThreadStore(B).setState({ agentStatus: "ready" });
	});
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("主线：输入坞不放模型胶囊与页脚读数；普通线程两者都在", () => {
		const view = wrap(<Composer threadId={A} mainline />);
		expect(screen.queryByTestId("model-chip")).toBeNull();
		expect(screen.queryByTestId("composer-footer")).toBeNull();
		// 只剩输入框与发送：排成一行，没有单独的工具行
		const row = screen.getByTestId("composer-row");
		expect(row).toContainElement(screen.getByRole("textbox"));
		expect(row).toContainElement(
			screen.getByRole("button", { name: i18n.t("composer.send") }),
		);
		view.unmount();
		wrap(<Composer threadId={A} />);
		expect(screen.getByTestId("model-chip")).toBeTruthy();
		expect(screen.getByTestId("composer-footer")).toBeTruthy();
	});

	it("应答回来前编辑的新草稿保留（W4）", async () => {
		const { promise, resolve } = deferred<unknown>();
		cmd.mockImplementation(() => promise);
		wrap(<Composer threadId={A} />);
		type("first");
		enter();
		expect(framesOf("prompt")).toMatchObject([{ message: "first" }]);
		type("new draft while waiting");
		await act(async () => {
			resolve({});
			await promise;
		});
		expect(box().value).toBe("new draft while waiting");
	});

	it("草稿未改动时应答后清空；同一草稿在途时不重复发送", async () => {
		const { promise, resolve } = deferred<unknown>();
		cmd.mockImplementation(() => promise);
		wrap(<Composer threadId={A} />);
		type("once");
		enter();
		enter();
		expect(framesOf("prompt")).toHaveLength(1);
		await act(async () => {
			resolve({});
			await promise;
		});
		expect(box().value).toBe("");
	});

	it("工作区已保存（M39）：消息立即进排队条标「恢复后发送」、输入区清空，命令按恢复的暂存时限等应答", async () => {
		const { promise, resolve } = deferred<unknown>();
		cmd.mockImplementation(() => promise);
		getThreadStore(A)
			.getState()
			.patchLocal({
				thread: {
					id: A,
					title: "t",
					titleSource: "auto",
					state: "idle",
					stateChangedAt: 0,
					pinned: false,
					labels: [],
					unread: false,
					createdAt: 0,
					updatedAt: 0,
					workspace: {
						state: "saved",
						archiveId: "wsa_01JD39WSA00000000000000001",
						savedAt: 0,
						sizeBytes: 1,
					},
				},
			});
		wrap(
			<>
				<QueueBar threadId={A} />
				<Composer threadId={A} />
			</>,
		);
		type("升级完跑测试");
		enter();
		expect(framesOf("prompt")).toMatchObject([{ message: "升级完跑测试" }]);
		const call = cmd.mock.calls.find((c) => framesOf("prompt").includes(c[1]));
		expect(call?.[2]).toBe(RESTORE_HOLD_TIMEOUT_MS);
		expect(box().value).toBe("");
		const item = screen
			.getByText("升级完跑测试")
			.closest("[data-queue-held]") as HTMLElement;
		expect(item).toHaveAttribute("data-queue-held", "restore");
		expect(item).toHaveTextContent("恢复后发送");
		await act(async () => {
			resolve({});
			await promise;
		});
	});

	it("发消息前先撤销本线程挂起的视图请求（M33 C5），其余请求不动", async () => {
		cmd.mockResolvedValue({});
		getThreadStore(A)
			.getState()
			.apply(
				[
					{ id: "v1", method: "input", placeholder: "oryn-view:call_1" },
					{ id: "u1", method: "confirm", message: "" },
				].map((r) => ({
					type: "frame" as const,
					frame: { type: "extension_ui_request", title: "t", ...r } as never,
				})),
			);
		wrap(<Composer threadId={A} />);
		type("改用文字回答");
		enter();
		expect(
			getThreadStore(A)
				.getState()
				.pendingUi.map((r) => r.id),
		).toEqual(["u1"]);
		expect(framesOf("prompt")).toMatchObject([{ message: "改用文字回答" }]);
		await act(async () => undefined);
	});

	it("/vibe 斜杠命令按应答更新开关，第二次关闭（W12）", async () => {
		cmd.mockImplementation(async (_tid: string, f: Record<string, unknown>) => {
			if (f.type === "set_vibe_mode") return { enabled: f.enabled };
			if (f.type === "get_state")
				return { isStreaming: false, isSettled: true };
			return {};
		});
		wrap(<Composer threadId={A} />);
		type("/vibe");
		await act(async () => enter());
		await vi.waitFor(() => expect(box().value).toBe(""));
		type("/vibe");
		await act(async () => enter());
		await vi.waitFor(() =>
			expect(framesOf("set_vibe_mode").map((f) => f.enabled)).toEqual([
				true,
				false,
			]),
		);
	});

	it("切换线程后草稿不带到另一个线程，切回来仍在（W5）", () => {
		wrap(
			<>
				<Nav />
				<Routes>
					<Route path="/t/:threadId" element={<ThreadPage />} />
				</Routes>
			</>,
			`/t/${A}`,
		);
		type("draft for A");
		act(() => go(`/t/${B}`));
		expect(box().value).toBe("");
		type("draft for B");
		act(() => go(`/t/${A}`));
		expect(box().value).toBe("draft for A");
		act(() => go(`/t/${B}`));
		expect(box().value).toBe("draft for B");
	});

	describe("跨 compact 断点重新挂载（M12.1 问题 4）", () => {
		/** 与 ThreadPage 跨断点一样：同一线程的输入区换一棵子树重新挂载。 */
		function mountRemountable() {
			const client = new QueryClient({
				defaultOptions: { queries: { retry: false } },
			});
			const tree = (key: string) => (
				<QueryClientProvider client={client}>
					<MemoryRouter>
						<Composer key={key} threadId={A} />
					</MemoryRouter>
				</QueryClientProvider>
			);
			const r = render(tree("wide"));
			let n = 0;
			return () => {
				n += 1;
				r.rerender(tree(`compact-${n}`));
			};
		}

		it("文字、光标与焦点恢复", () => {
			const remount = mountRemountable();
			type("hello world");
			const before = box();
			before.focus();
			before.setSelectionRange(2, 5);
			remount();
			const after = box();
			expect(after).not.toBe(before);
			expect(after.value).toBe("hello world");
			expect(document.activeElement).toBe(after);
			expect([after.selectionStart, after.selectionEnd]).toEqual([2, 5]);
		});

		it("没在输入框里时不抢焦点", () => {
			const remount = mountRemountable();
			type("/");
			remount();
			expect(box().value).toBe("/");
			expect(document.activeElement).not.toBe(box());
		});

		it("错误行保留，下一次提交时清掉", async () => {
			// 只让 prompt 失败：页脚的缓存读数挂载时也会发 get_session_stats
			cmd.mockImplementation(
				async (_tid: string, f: Record<string, unknown>) => {
					if (f.type === "prompt") throw new Error("orb 正忙");
					return {};
				},
			);
			const remount = mountRemountable();
			type("hi");
			await act(async () => enter());
			expect(screen.getByRole("alert")).toHaveTextContent("orb 正忙");
			remount();
			expect(screen.getByRole("alert")).toHaveTextContent("orb 正忙");
			expect(box().value).toBe("hi");
			cmd.mockImplementation(async () => ({}));
			await act(async () => enter());
			expect(screen.queryByRole("alert")).toBeNull();
			expect(box().value).toBe("");
		});

		it("发送在途时重新挂载：应答成功后照样清空草稿", async () => {
			const { promise, resolve } = deferred<unknown>();
			cmd.mockImplementation(() => promise);
			const remount = mountRemountable();
			type("in flight");
			enter();
			remount();
			expect(box().value).toBe("in flight");
			await act(async () => {
				resolve({});
				await promise;
			});
			expect(box().value).toBe("");
		});

		it("发送未应答 → 重新挂载 → 再按 Enter：同一份草稿只发送一次；应答后可再发", async () => {
			const { promise, resolve } = deferred<unknown>();
			cmd.mockImplementation(() => promise);
			const remount = mountRemountable();
			type("only once");
			enter();
			remount();
			enter();
			expect(framesOf("prompt")).toHaveLength(1);
			await act(async () => {
				resolve({});
				await promise;
			});
			// 在途标记随应答清掉：同样的文字再发是新的一条
			cmd.mockResolvedValue({});
			type("only once");
			await act(async () => enter());
			expect(framesOf("prompt")).toHaveLength(2);
		});

		it("发送在途时重新挂载后又改了草稿：应答回来不清掉新草稿", async () => {
			const { promise, resolve } = deferred<unknown>();
			cmd.mockImplementation(() => promise);
			const remount = mountRemountable();
			type("in flight");
			enter();
			remount();
			type("typed after remount");
			await act(async () => {
				resolve({});
				await promise;
			});
			expect(box().value).toBe("typed after remount");
		});

		it("set_editor_text 只并入一次：重新挂载不再前置一遍", () => {
			const remount = mountRemountable();
			type("tail");
			act(() =>
				getThreadStore(A)
					.getState()
					.patchLocal({
						editorText: { text: "head ", prepend: true, nonce: 1 },
					}),
			);
			expect(box().value).toBe("head tail");
			remount();
			expect(box().value).toBe("head tail");
		});

		it("挂载前就排好的 insert（分享进来后跳到线程页）在 StrictMode 下只接一次", () => {
			patchComposerDraft(A, { text: "draft" });
			insertIntoComposer(A, "shared text");
			const client = new QueryClient({
				defaultOptions: { queries: { retry: false } },
			});
			render(
				<StrictMode>
					<QueryClientProvider client={client}>
						<MemoryRouter>
							<Composer threadId={A} />
						</MemoryRouter>
					</QueryClientProvider>
				</StrictMode>,
			);
			expect(box().value).toBe("draft\n\nshared text");
		});
	});
});

describe("Composer 附件入口", () => {
	afterEach(() => {
		vi.unstubAllGlobals();
		upload.mockReset();
	});

	it("触屏：附件菜单里有拍照，拍到的照片上传到本线程", async () => {
		vi.stubGlobal("matchMedia", (q: string) => ({
			matches: q === "(pointer: coarse)",
			media: q,
			addEventListener: () => undefined,
			removeEventListener: () => undefined,
		}));
		upload.mockReturnValue(new Promise(() => undefined));
		wrap(<Composer threadId={A} />);
		expect(screen.getByTestId("attach-file-input")).toBeInTheDocument();
		fireEvent.click(screen.getByTestId("attach-menu"));
		expect(screen.getByTestId("attach-camera")).toBeInTheDocument();
		const cam = screen.getByTestId("attach-camera-input");
		expect(cam).toHaveAttribute("capture", "environment");
		const photo = new File(["x"], "photo.jpg", { type: "image/jpeg" });
		await act(async () => {
			fireEvent.change(cam, { target: { files: [photo] } });
		});
		expect(upload).toHaveBeenCalledWith(
			photo,
			expect.objectContaining({ threadId: A }),
		);
		expect(screen.getByText("photo.jpg")).toBeInTheDocument();
	});

	it("非触屏：附件菜单里没有拍照", () => {
		wrap(<Composer threadId={A} />);
		expect(screen.getByTestId("attach-file-input")).toBeInTheDocument();
		fireEvent.click(screen.getByTestId("attach-menu"));
		expect(screen.queryByTestId("attach-camera")).toBeNull();
		expect(screen.queryByTestId("attach-camera-input")).toBeNull();
	});
});

describe("已随消息发出的附件不因移除草稿条目而删除（WC1-01）", () => {
	const att: Attachment = {
		id: "att_01JAAAAAAAAAAAAAAAAAAAAAAA",
		name: "a.txt",
		mime: "text/plain",
		size: 1,
		sha256: "0".repeat(64),
		createdAt: 1,
	};
	const removeBtn = () =>
		screen.queryByRole("button", {
			name: i18n.t("attachments.remove", { name: "a.txt" }),
		});

	beforeEach(() => {
		cmd.mockReset();
		upload.mockReset();
		upload.mockResolvedValue(att);
		del.mockReset();
		del.mockResolvedValue(undefined);
		resetThreadStores();
		resetComposerDrafts();
		getThreadStore(A).setState({ agentStatus: "ready" });
	});

	/** 上传 a.txt、写正文并按 Enter（应答挂起）；返回放行应答的函数。 */
	async function sendWithAttachment(text: string) {
		const { promise, resolve } = deferred<unknown>();
		cmd.mockImplementation(() => promise);
		wrap(<Composer threadId={A} />);
		// 先写正文再加附件：附件占位插在正文后（整段替换掉附件占位会移除附件）
		type(text);
		await act(async () => {
			fireEvent.change(screen.getByTestId("attach-file-input"), {
				target: { files: [new File(["x"], "a.txt", { type: "text/plain" })] },
			});
		});
		act(() => enter());
		expect(framesOf("prompt")).toMatchObject([
			{ message: `${text} [Attachment #1: a.txt]`, orynAttachments: [att.id] },
		]);
		return async () => {
			await act(async () => {
				resolve({});
				await promise;
			});
		};
	}

	it("应答前改写正文：成功后已发出的附件摘出草稿、新正文保留，不删除上传", async () => {
		const ack = await sendWithAttachment("第一条");
		// 控制面仍在投递附件：用户开始写下一条
		type("下一条");
		await ack();
		expect(box().value).toBe("下一条");
		expect(removeBtn()).toBeNull();
		expect(del).not.toHaveBeenCalled();
	});

	it("应答前点 × 移除在途附件：只摘出草稿，不删除上传", async () => {
		const ack = await sendWithAttachment("第一条");
		const btn = removeBtn();
		expect(btn).not.toBeNull();
		await act(async () => {
			if (btn) fireEvent.click(btn);
		});
		expect(removeBtn()).toBeNull();
		await ack();
		expect(del).not.toHaveBeenCalled();
	});

	it("1 GiB 附件慢投递、10 分钟后才应答：按投递上限等待，不在 120 秒时报发送失败", async () => {
		upload.mockResolvedValue({ ...att, size: 1024 ** 3 });
		// 按 realtime.cmd 的语义模拟：时限（缺省 120 秒）内没有应答即以超时失败；服务端 10 分钟后才投递完并应答
		let outcome = "pending";
		cmd.mockImplementation(
			(_tid: string, _frame: unknown, timeoutMs = 120_000) => {
				const reply = new Promise((resolve, reject) => {
					const timer = setTimeout(
						() => reject(new Error("command timed out")),
						timeoutMs,
					);
					setTimeout(() => {
						clearTimeout(timer);
						resolve({});
					}, 10 * 60_000);
				});
				reply.then(
					() => {
						outcome = "acked";
					},
					() => {
						outcome = "timed out";
					},
				);
				return reply;
			},
		);
		wrap(<Composer threadId={A} />);
		type("看看这个大文件");
		await act(async () => {
			fireEvent.change(screen.getByTestId("attach-file-input"), {
				target: { files: [new File(["x"], "a.txt", { type: "text/plain" })] },
			});
		});
		vi.useFakeTimers();
		try {
			act(() => enter());
			expect(framesOf("prompt")).toMatchObject([
				{
					message: "看看这个大文件 [Attachment #1: a.txt]",
					orynAttachments: [att.id],
				},
			]);
			await act(async () => {
				await vi.advanceTimersByTimeAsync(10 * 60_000);
			});
		} finally {
			vi.useRealTimers();
		}
		expect(outcome).toBe("acked");
		expect(box().value).toBe("");
	});
});

describe("全局助手与 Space 对话的附件（M13 4.2、M52）", () => {
	const K = "T-0193a1b2-0000-7000-8000-0000000000e3";
	const S = "T-0193a1b2-0000-7000-8000-0000000000e4";
	const th = (id: string, kind: Thread["kind"]): Thread => ({
		id,
		title: id,
		titleSource: "auto",
		state: "idle",
		stateChangedAt: 1,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 1,
		updatedAt: 1,
		kind,
	});

	beforeEach(() => {
		cmd.mockReset();
		cmd.mockResolvedValue({});
		upload.mockReset();
		uploadLib.mockReset();
		resetThreadStores();
		resetComposerDrafts();
		indexStore.getState().upsertThread(th(K, "assistant"));
		indexStore.getState().upsertThread(th(S, "space"));
	});

	it("有附件按钮；文件传进助手文件库，发送带 orynFiles、不带 orynAttachments", async () => {
		uploadLib.mockResolvedValue({
			id: "afl_1",
			name: "notes.txt",
			mime: "text/plain",
			size: 1,
			sha256: "0".repeat(64),
			scope: "conversation",
			source: "upload",
			createdAt: 1,
		});
		wrap(<Composer threadId={K} coordinator />);
		const file = new File(["x"], "notes.txt", { type: "text/plain" });
		type("看看这个");
		await act(async () => {
			fireEvent.change(screen.getByTestId("attach-file-input"), {
				target: { files: [file] },
			});
		});
		expect(uploadLib).toHaveBeenCalledWith(
			file,
			expect.objectContaining({ threadId: K }),
		);
		expect(upload).not.toHaveBeenCalled();
		await act(async () => {
			enter();
		});
		const [frame] = framesOf("prompt");
		expect(frame).toMatchObject({
			message: "看看这个 [Attachment #1: notes.txt]",
			orynFiles: ["afl_1"],
		});
		expect(frame).not.toHaveProperty("orynAttachments");
	});

	it("Space 协调对话（M52）也有附件入口：文件传进助手文件库，发送带 orynFiles", async () => {
		uploadLib.mockResolvedValue({
			id: "afl_s",
			name: "spec.pdf",
			mime: "application/pdf",
			size: 1,
			sha256: "0".repeat(64),
			scope: "conversation",
			source: "upload",
			createdAt: 1,
		});
		wrap(<Composer threadId={S} coordinator />);
		const file = new File(["x"], "spec.pdf", { type: "application/pdf" });
		type("按这个排期");
		await act(async () => {
			fireEvent.change(screen.getByTestId("attach-file-input"), {
				target: { files: [file] },
			});
		});
		expect(uploadLib).toHaveBeenCalledWith(
			file,
			expect.objectContaining({ threadId: S }),
		);
		expect(upload).not.toHaveBeenCalled();
		await act(async () => {
			enter();
		});
		const [frame] = framesOf("prompt");
		expect(frame).toMatchObject({ orynFiles: ["afl_s"] });
		expect(frame).not.toHaveProperty("orynAttachments");
	});

	it("附件菜单「当作演示学成技能」：视频进助手文件库，草稿接上固定提示，不自动发送（M47）", async () => {
		uploadLib.mockResolvedValue({
			id: "afl_demo",
			name: "demo.mp4",
			mime: "video/mp4",
			size: 1,
			sha256: "0".repeat(64),
			scope: "conversation",
			source: "upload",
			createdAt: 1,
		});
		wrap(<Composer threadId={K} coordinator />);
		type("先看看");
		fireEvent.click(screen.getByTestId("attach-menu"));
		expect(
			screen.getByRole("menuitem", { name: i18n.t("attachments.attach") }),
		).toBeTruthy();
		const item = screen.getByRole("menuitem", {
			name: i18n.t("attachments.learnDemo.item"),
		});
		fireEvent.click(item);
		const input = screen.getByTestId("learn-demo-input") as HTMLInputElement;
		expect(input.accept).toContain(".mov");
		const video = new File(["x"], "demo.mp4", { type: "video/mp4" });
		await act(async () => {
			fireEvent.change(input, { target: { files: [video] } });
		});
		expect(uploadLib).toHaveBeenCalledWith(
			video,
			expect.objectContaining({ threadId: K }),
		);
		// 视频作为附件占位落在正文后，固定提示接在下一段
		expect(box().value).toBe(
			`先看看 ${fileGlyph("demo.mp4")}\u2009#1\n\n${learnFromDemoMessage()}`,
		);
		expect(framesOf("prompt")).toEqual([]);
	});

	it("「当作演示学成技能」选了非视频：错误行说明原因，不上传、不改草稿", async () => {
		wrap(<Composer threadId={K} coordinator />);
		const notes = new File(["x"], "notes.txt", { type: "text/plain" });
		await act(async () => {
			fireEvent.change(screen.getByTestId("learn-demo-input"), {
				target: { files: [notes] },
			});
		});
		expect(uploadLib).not.toHaveBeenCalled();
		expect(box().value).toBe("");
		expect(
			screen.getByText(
				i18n.t("attachments.learnDemo.badType", { name: "notes.txt" }),
			),
		).toBeTruthy();
	});

	it("普通线程的回形针菜单：添加附件、插入密钥，没有学成技能", () => {
		wrap(<Composer threadId={A} />);
		expect(screen.getByTestId("attach-file-input")).toBeTruthy();
		fireEvent.click(screen.getByTestId("attach-menu"));
		expect(
			screen.getByRole("menuitem", { name: i18n.t("attachments.attach") }),
		).toBeTruthy();
		expect(screen.getByTestId("attach-insert-secret")).toBeTruthy();
		expect(screen.queryByTestId("attach-learn-demo")).toBeNull();
		expect(screen.queryByTestId("learn-demo-input")).toBeNull();
	});
});

describe("agent 未就绪时发送：转录先显示「发送中」气泡", () => {
	const ctx = {
		threadId: A,
		toolResults: new Map(),
		liveTools: {},
		subagents: {},
		openSubagent: () => {},
		forkFrom: () => {},
		rewindTo: () => {},
		labelEntry: () => {},
	};
	const userRow = (seq: number, text: string): TranscriptItem => ({
		kind: "message",
		key: `e${seq}`,
		seq,
		entryId: `E${seq}`,
		message: { role: "user", content: [{ type: "text", text }] },
		live: false,
	});
	const old = userRow(1, "早先的消息");

	beforeEach(() => {
		cmd.mockReset();
		upload.mockReset();
		resetThreadStores();
		resetComposerDrafts();
		pendingPromptStore.setState({ prompts: {} });
		// 已有一条 user 消息（seq 1），线程条目到 seq 2；agent 在启动
		getThreadStore(A).setState({ agentStatus: "starting", lastSeq: 2 });
		// jsdom 没有布局：给虚拟列表一个足够高的视口，所有行都挂载
		vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(
			4000,
		);
		vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(800);
	});
	afterEach(() => {
		vi.restoreAllMocks();
	});

	/** 转录与输入区同挂；返回用新条目重渲染转录的函数。 */
	function mount(items: TranscriptItem[] = [old]) {
		const client = new QueryClient({
			defaultOptions: {
				queries: { retry: false, staleTime: Number.POSITIVE_INFINITY },
			},
		});
		client.setQueryData(qk.agentIdentity, {});
		client.setQueryData(qk.userIdentity, {});
		client.setQueryData(qk.gitIdentity, {});
		client.setQueryData(identityKeys.roles, []);
		const tree = (rows: TranscriptItem[]) => (
			<QueryClientProvider client={client}>
				<MemoryRouter>
					<TranscriptContext.Provider value={ctx}>
						<Transcript items={rows} />
					</TranscriptContext.Provider>
					<Composer threadId={A} />
				</MemoryRouter>
			</QueryClientProvider>
		);
		const r = render(tree(items));
		return (rows: TranscriptItem[]) => r.rerender(tree(rows));
	}

	const sending = () => screen.queryAllByText(i18n.t("transcript.sending"));

	it("发送即显示气泡、输入区清空；对应的 user 条目到达后气泡消失，文字只出现一次", async () => {
		const { promise, resolve } = deferred<unknown>();
		cmd.mockImplementation(() => promise);
		const setItems = mount();
		type("你好");
		act(() => enter());
		expect(framesOf("prompt")).toMatchObject([{ message: "你好" }]);
		expect(box().value).toBe("");
		expect(sending()).toHaveLength(1);
		expect(screen.getAllByText("你好")).toHaveLength(1);
		// 应答先到、条目未到：气泡仍在，不空一下
		await act(async () => {
			resolve({});
			await promise;
		});
		expect(sending()).toHaveLength(1);
		act(() => setItems([old, userRow(3, "你好")]));
		expect(sending()).toHaveLength(0);
		expect(screen.getAllByText("你好")).toHaveLength(1);
		expect(pendingPromptStore.getState().prompts[A]).toBeUndefined();
	});

	it("连续发出的几条按顺序显示，user 条目逐条认领", () => {
		cmd.mockImplementation(() => new Promise(() => undefined));
		const setItems = mount();
		type("第一条");
		act(() => enter());
		type("第二条");
		act(() => enter());
		expect(framesOf("prompt")).toHaveLength(2);
		expect(sending()).toHaveLength(2);
		const first = screen.getByText("第一条");
		const second = screen.getByText("第二条");
		expect(
			first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
		act(() => setItems([old, userRow(3, "第一条")]));
		expect(sending()).toHaveLength(1);
		expect(screen.getAllByText("第一条")).toHaveLength(1);
		expect(screen.getAllByText("第二条")).toHaveLength(1);
		act(() => setItems([old, userRow(3, "第一条"), userRow(4, "第二条")]));
		expect(sending()).toHaveLength(0);
		expect(screen.getAllByText("第二条")).toHaveLength(1);
		expect(pendingPromptStore.getState().prompts[A]).toBeUndefined();
	});

	it("同样的文字在途时再发一次也是新的一条（草稿已离开输入区）", () => {
		cmd.mockImplementation(() => new Promise(() => undefined));
		mount();
		type("继续");
		act(() => enter());
		type("继续");
		act(() => enter());
		expect(framesOf("prompt")).toHaveLength(2);
		expect(sending()).toHaveLength(2);
	});

	it("存档损坏：保留刚才的输入并说明对话还在", async () => {
		cmd.mockRejectedValueOnce(
			new OmpCommandError(
				"prompt",
				"workspace_archive_corrupt",
				"do not retry",
			),
		);
		mount();
		type("接着做");
		await act(async () => enter());
		expect(box().value).toBe("接着做");
		expect(screen.getByRole("alert")).toHaveTextContent("对话还在");
		expect(screen.getByRole("alert")).toHaveTextContent("新建线程");
	});

	it("发送失败：气泡消失，草稿与附件放回输入区，显示错误", async () => {
		const att: Attachment = {
			id: "att_1",
			name: "a.txt",
			mime: "text/plain",
			size: 1,
			sha256: "0".repeat(64),
			createdAt: 1,
		};
		upload.mockResolvedValue(att);
		// tsconfig 的 lib 不含 Promise.withResolvers
		let reject: (e: unknown) => void = () => undefined;
		cmd.mockImplementation(
			() =>
				new Promise((_, r) => {
					reject = r;
				}),
		);
		mount();
		type("会失败的消息");
		await act(async () => {
			fireEvent.change(screen.getByTestId("attach-file-input"), {
				target: { files: [new File(["x"], "a.txt", { type: "text/plain" })] },
			});
		});
		act(() => enter());
		expect(framesOf("prompt")).toMatchObject([
			{
				message: "会失败的消息 [Attachment #1: a.txt]",
				orynAttachments: ["att_1"],
			},
		]);
		expect(box().value).toBe("");
		expect(screen.queryByTestId("attachment-strip")).toBeNull();
		expect(sending()).toHaveLength(1);
		await act(async () => reject(new Error("agent 启动失败")));
		expect(sending()).toHaveLength(0);
		expect(box().value).toBe(`会失败的消息 ${fileGlyph("a.txt")}\u2009#1 `);
		expect(strip().getByText("a.txt")).toBeInTheDocument();
		expect(screen.getByRole("alert")).toHaveTextContent("agent 启动失败");
	});

	it("准备期间连发的几条都没送达：不论结果谁先回来，按发送先后放回，排在新写的前面", async () => {
		const rejects: ((e: unknown) => void)[] = [];
		cmd.mockImplementation(() => new Promise((_, r) => rejects.push(r)));
		mount();
		for (const text of ["一", "二", "三"]) {
			type(text);
			act(() => enter());
		}
		type("新写的");
		expect(rejects).toHaveLength(3);
		for (const i of [2, 0, 1])
			await act(async () =>
				rejects[i]?.(new OmpCommandError("prompt", "send_not_received", "raw")),
			);
		expect(box().value).toBe("一\n\n二\n\n三\n\n新写的");
		expect(screen.getByRole("alert")).toHaveTextContent("没有送达");
	});

	it("无法确认送没送到：正文与附件放回，不盖掉这期间写的新内容，并说明原因", async () => {
		upload.mockResolvedValue({
			id: "att_1",
			name: "a.txt",
			mime: "text/plain",
			size: 1,
			sha256: "0".repeat(64),
			createdAt: 1,
		} satisfies Attachment);
		let reject: (e: unknown) => void = () => undefined;
		cmd.mockImplementation(
			() =>
				new Promise((_, r) => {
					reject = r;
				}),
		);
		mount();
		type("重启前发的");
		await act(async () => {
			fireEvent.change(screen.getByTestId("attach-file-input"), {
				target: { files: [new File(["x"], "a.txt", { type: "text/plain" })] },
			});
		});
		act(() => enter());
		expect(box().value).toBe("");
		type("正在写的新内容");
		await act(async () =>
			reject(new OmpCommandError("prompt", "draft_send_unconfirmed", "raw")),
		);
		expect(box().value).toContain("重启前发的");
		expect(box().value).toContain("正在写的新内容");
		expect(strip().getByText("a.txt")).toBeInTheDocument();
		expect(screen.getByRole("alert")).toHaveTextContent("可能已经收到");
	});

	it("agent 已就绪：不显示气泡，草稿等应答后才清空", async () => {
		getThreadStore(A).setState({ agentStatus: "ready" });
		const { promise, resolve } = deferred<unknown>();
		cmd.mockImplementation(() => promise);
		mount();
		type("立刻回答");
		act(() => enter());
		expect(sending()).toHaveLength(0);
		expect(box().value).toBe("立刻回答");
		await act(async () => {
			resolve({});
			await promise;
		});
		expect(box().value).toBe("");
	});

	it("orb 冻结（agent 仍是 ready）也按未就绪显示气泡", () => {
		getThreadStore(A).setState({
			agentStatus: "ready",
			orb: { state: "frozen" } as Orb,
		});
		cmd.mockImplementation(() => new Promise(() => undefined));
		mount();
		type("醒醒");
		act(() => enter());
		expect(sending()).toHaveLength(1);
		expect(box().value).toBe("");
	});

	it("bash 与斜杠命令不走气泡", () => {
		cmd.mockImplementation(() => new Promise(() => undefined));
		mount();
		type("!ls");
		act(() => enter());
		type("/unknown-cmd arg");
		act(() => enter());
		expect(sending()).toHaveLength(0);
	});
});

describe("发送失败回执在切走之后到达：切回时附件随草稿放回（WC1-04）", () => {
	const pdf: Attachment = {
		id: "att_1",
		name: "A.pdf",
		mime: "application/pdf",
		size: 1,
		sha256: "0".repeat(64),
		createdAt: 1,
	};
	let reject: (e: unknown) => void = () => undefined;

	beforeEach(() => {
		cmd.mockReset();
		upload.mockReset();
		resetThreadStores();
		resetComposerDrafts();
		pendingPromptStore.setState({ prompts: {} });
		getThreadStore(B).setState({ agentStatus: "ready" });
		upload.mockResolvedValue(pdf);
		// 只挂起并记下发消息的命令（prompt / follow_up）；其它命令不应答
		cmd.mockImplementation(
			(_tid: string, f: { type: string }) =>
				new Promise((_, r) => {
					if (f.type === "prompt" || f.type === "follow_up") reject = r;
				}),
		);
	});
	afterEach(() => {
		vi.restoreAllMocks();
	});

	/** 与 ThreadPage 一样按线程 key 重挂输入区；在 A 里加上附件、写好正文并发送，然后切去 B。 */
	async function sendThenLeave(message: string) {
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		const tree = (tid: string) => (
			<QueryClientProvider client={client}>
				<MemoryRouter>
					<Composer key={`composer:${tid}`} threadId={tid} />
				</MemoryRouter>
			</QueryClientProvider>
		);
		const r = render(tree(A));
		type(message);
		await act(async () => {
			fireEvent.change(screen.getByTestId("attach-file-input"), {
				target: {
					files: [new File(["x"], "A.pdf", { type: "application/pdf" })],
				},
			});
		});
		act(() => enter());
		expect(box().value).toBe("");
		r.rerender(tree(B));
		return () => r.rerender(tree(A));
	}

	it("「发送中」气泡路径：A 的 agent 启动中，失败后切回 A，正文、错误与附件都在", async () => {
		getThreadStore(A).setState({ agentStatus: "starting", lastSeq: 2 });
		const back = await sendThenLeave("看看这个文件");
		expect(framesOf("prompt")).toMatchObject([
			{
				message: "看看这个文件 [Attachment #1: A.pdf]",
				orynAttachments: ["att_1"],
			},
		]);
		await act(async () => reject(new Error("orb 唤醒失败")));
		back();
		expect(box().value).toBe(`看看这个文件 ${fileGlyph("A.pdf")}\u2009#1 `);
		expect(screen.getByRole("alert")).toHaveTextContent("orb 唤醒失败");
		expect(strip().getByText("A.pdf")).toBeInTheDocument();
		// 放回的仍是本草稿的附件：移除时照常删除上传
		del.mockClear();
		fireEvent.click(
			screen.getByRole("button", {
				name: i18n.t("attachments.remove", { name: "A.pdf" }),
			}),
		);
		expect(del).toHaveBeenCalledWith("att_1");
	});

	it("排队路径：-> 排队失败后切回 A，正文与附件都在", async () => {
		getThreadStore(A).setState({ agentStatus: "ready" });
		const back = await sendThenLeave("-> 排队看文件");
		expect(framesOf("follow_up")).toMatchObject([
			{
				message: "排队看文件 [Attachment #1: A.pdf]",
				orynAttachments: ["att_1"],
			},
		]);
		await act(async () => reject(new Error("排队被拒")));
		back();
		expect(box().value).toBe(`-> 排队看文件 ${fileGlyph("A.pdf")}\u2009#1 `);
		expect(strip().getByText("A.pdf")).toBeInTheDocument();
	});
});

describe("中文输入法（IME）回车确认英文不误发送", () => {
	beforeEach(() => {
		cmd.mockReset();
		resetThreadStores();
		resetComposerDrafts();
		getThreadStore(A).setState({ agentStatus: "ready" });
	});

	it("Safari / WKWebView：compositionend 后补发 keyCode=229 的 Enter 不发送，再次按 Enter 才发送", () => {
		cmd.mockImplementation(() => new Promise(() => undefined));
		wrap(<Composer threadId={A} />);
		const el = box();
		fireEvent.compositionStart(el);
		type("hello");
		fireEvent.compositionEnd(el, { data: "hello" });
		fireEvent.keyDown(el, {
			key: "Enter",
			keyCode: 229,
			isComposing: false,
		});
		expect(framesOf("prompt")).toHaveLength(0);
		expect(el.value).toBe("hello");

		fireEvent.keyDown(el, { key: "Enter", keyCode: 13 });
		expect(framesOf("prompt")).toMatchObject([{ message: "hello" }]);
	});

	it("compositionstart 之后、compositionend 之前即使 isComposing=false 也不发送", () => {
		cmd.mockImplementation(() => new Promise(() => undefined));
		wrap(<Composer threadId={A} />);
		const el = box();
		fireEvent.compositionStart(el);
		type("hello");
		fireEvent.keyDown(el, { key: "Enter", keyCode: 13, isComposing: false });
		expect(framesOf("prompt")).toHaveLength(0);
	});

	it("选词上屏（compositionend）后立刻按 Enter 应正常发送", () => {
		cmd.mockImplementation(() => new Promise(() => undefined));
		wrap(<Composer threadId={A} />);
		const el = box();
		fireEvent.compositionStart(el);
		type("你好");
		fireEvent.compositionEnd(el, { data: "你好" });
		fireEvent.keyDown(el, { key: "Enter", keyCode: 13, isComposing: false });
		expect(framesOf("prompt")).toMatchObject([{ message: "你好" }]);
	});
});

describe("继续快捷键 '.'（resume）与忙时空 Enter", () => {
	beforeEach(() => {
		cmd.mockReset();
		resetThreadStores();
		resetComposerDrafts();
		getThreadStore(A).setState({ agentStatus: "ready" });
	});

	it("空闲时输入 '.' 发 resume 而不是 prompt，不挂发送中气泡，应答后清空", async () => {
		cmd.mockResolvedValue({});
		wrap(<Composer threadId={A} />);
		type(".");
		await act(async () => {
			enter();
		});
		expect(framesOf("resume")).toEqual([{ type: "resume" }]);
		expect(framesOf("prompt")).toHaveLength(0);
		expect(box().value).toBe("");
		expect(pendingPromptStore.getState().prompts[A]).toBeUndefined();
	});

	describe("忙时怎样发", () => {
		const sendNow = async (text: string, key: object = {}) => {
			type(text);
			await act(async () => {
				fireEvent.keyDown(box(), { key: "Enter", ...key });
			});
		};
		beforeEach(() => {
			cmd.mockResolvedValue({});
		});
		afterEach(() => localStorage.clear());

		const buttons = () =>
			screen
				.getAllByRole("button")
				.map((b) => b.getAttribute("aria-label"))
				.filter((name) => name !== i18n.t("composer.abort"));

		it.each([null, "steer", "follow_up"])(
			"默认旁问，空闲时照常发送；0.5.0 记住的发法（%s）不再生效，发送键旁没有别的按钮",
			async (saved) => {
				if (saved) localStorage.setItem("oryn.composer.busySend", saved);
				wrap(<Composer threadId={A} />);
				await sendNow("开始");
				expect(framesOf("prompt")).toMatchObject([{ message: "开始" }]);
				const idle = buttons();
				act(() => getThreadStore(A).setState({ running: true }));
				expect(buttons()).toEqual(idle);
				await sendNow("为什么用 A");
				type("再跑测试");
				await act(async () => {
					fireEvent.click(
						screen.getByRole("button", { name: i18n.t("composer.send") }),
					);
				});
				expect(framesOf("follow_up")).toHaveLength(0);
				expect(framesOf("steer")).toMatchObject([
					{ message: "为什么用 A", orynAside: true },
					{ message: "再跑测试", orynAside: true },
				]);
				expect(box().value).toBe("");
				// 旁问不进排队条
				expect(getThreadStore(A).getState().optimisticQueue).toEqual([]);
				// 单独的 `.` 仍是继续
				await sendNow(".");
				expect(framesOf("resume")).toHaveLength(1);
			},
		);

		it("不能旁问的按引导发，按钮名称跟着变：引用密钥、在回答提问", async () => {
			wrap(<Composer threadId={A} />);
			act(() => getThreadStore(A).setState({ running: true }));
			const steer = () =>
				screen.queryByRole("button", { name: i18n.t("composer.steer") });
			expect(steer()).toBeNull();
			type("用 @s:sec_1 看看");
			expect(steer()).toBeEnabled();
			await act(async () => {
				enter();
			});
			expect(framesOf("steer")).toHaveLength(1);
			expect(framesOf("steer")[0]).not.toHaveProperty("orynAside");
			act(() =>
				getThreadStore(A).setState({
					pendingUi: [
						{ type: "extension_ui_request", id: "q", method: "form" },
					],
				} as never),
			);
			await sendNow("选第一个");
			expect(framesOf("steer")[1]).not.toHaveProperty("orynAside");
		});

		it("`/btw` 与 `?` 仍是旁路提问，`->` 与快捷键仍能排队、中断；按钮上不写成引导", async () => {
			getThreadStore(A).setState({ running: true, turn: RUNNING_TURN });
			wrap(<Composer threadId={A} />);
			type("/btw 为什么用 A");
			expect(
				screen.getByRole("button", { name: i18n.t("composer.send") }),
			).toBeEnabled();
			await sendNow("/btw 为什么用 A");
			await sendNow("? 为什么不用 B");
			expect(framesOf("btw").map((f) => f.question)).toEqual([
				"为什么用 A",
				"为什么不用 B",
			]);
			await sendNow("-> 再跑测试");
			await sendNow("再写文档", { ctrlKey: true });
			expect(framesOf("follow_up").map((f) => f.message)).toEqual([
				"再跑测试",
				"再写文档",
			]);
			await sendNow("先别做了", { altKey: true });
			expect(framesOf("abort_and_prompt")).toMatchObject([
				{ message: "先别做了" },
			]);
			expect(framesOf("steer")).toHaveLength(0);
		});

		it("协调对话没有旁问：照旧引导", async () => {
			wrap(<Composer threadId={A} coordinator />);
			act(() => getThreadStore(A).setState({ running: true }));
			type("先别合并");
			await act(async () => {
				fireEvent.click(
					screen.getByRole("button", { name: i18n.t("composer.steer") }),
				);
			});
			expect(framesOf("steer")).toHaveLength(1);
			expect(framesOf("steer")[0]).not.toHaveProperty("orynAside");
		});
	});

	it("忙时输入 '.'：Enter 发 resume；Ctrl+Enter 排队原文 '.'（follow_up）", async () => {
		cmd.mockResolvedValue({});
		getThreadStore(A).setState({ running: true });
		wrap(<Composer threadId={A} />);
		type(".");
		await act(async () => {
			enter();
		});
		expect(framesOf("resume")).toEqual([{ type: "resume" }]);
		expect(framesOf("steer")).toHaveLength(0);

		cmd.mockClear();
		type(".");
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Enter", ctrlKey: true });
		});
		expect(framesOf("resume")).toHaveLength(0);
		expect(framesOf("follow_up")).toMatchObject([{ message: "." }]);
	});

	it("协调对话输入 '.' 同样发送 resume", async () => {
		cmd.mockResolvedValue({});
		wrap(<Composer threadId={A} coordinator />);
		type(" . ");
		await act(async () => {
			enter();
		});
		expect(framesOf("resume")).toEqual([{ type: "resume" }]);
	});

	it("resume 失败（如 Nothing to resume）时展示错误提示且不丢失草稿", async () => {
		cmd.mockRejectedValue(new Error("Nothing to resume"));
		wrap(<Composer threadId={A} />);
		type(".");
		await act(async () => {
			enter();
		});
		expect(framesOf("resume")).toEqual([{ type: "resume" }]);
		expect(screen.getByRole("alert")).toHaveTextContent("Nothing to resume");
		expect(box().value).toBe(".");
	});

	it("忙时有排队消息，空输入框多按一次 Enter：什么也不发，不打断正在做的事", async () => {
		cmd.mockResolvedValue({ aborted: true });
		getThreadStore(A).setState({
			running: true,
			turn: RUNNING_TURN,
			queue: { steering: ["next step"], followUp: [], liveSteered: 0 },
		});
		wrap(<Composer threadId={A} />);
		cmd.mockClear();
		await act(async () => {
			enter();
		});
		expect(cmd).not.toHaveBeenCalled();
	});
});

describe("忙时「中断并发送」只中断看到的那个回合", () => {
	beforeEach(() => {
		cmd.mockReset();
		resetThreadStores();
		resetComposerDrafts();
		toastsStore.setState({ toasts: [] });
		getThreadStore(A).setState({
			agentStatus: "ready",
			running: true,
			turn: RUNNING_TURN,
		});
	});
	const send = () =>
		act(async () => {
			fireEvent.keyDown(box(), { key: "Enter", altKey: true });
		});

	it("带上回合标识；原来那条已经结束时没有发出，文字留在输入框", async () => {
		cmd.mockRejectedValue(Object.assign(new Error(), { code: "turn_changed" }));
		wrap(<Composer threadId={A} />);
		type("换个方向");
		await send();
		expect(framesOf("abort_and_prompt")).toMatchObject([
			{ message: "换个方向", orynTurn: "t1" },
		]);
		expect(box().value).toBe("换个方向");
		expect(toastsStore.getState().toasts).toHaveLength(1);

		cmd.mockResolvedValue({});
		await send();
		expect(box().value).toBe("");
	});

	it("停止按钮在应答之前显示正在停止", async () => {
		let answer: (v?: unknown) => void = () => undefined;
		const reply = new Promise<unknown>((r) => {
			answer = r;
		});
		cmd.mockReturnValue(reply);
		wrap(<Composer threadId={A} />);
		fireEvent.click(screen.getByRole("button", { name: "中断" }));
		expect(screen.getByRole("button", { name: "正在停止…" })).toHaveAttribute(
			"aria-busy",
			"true",
		);
		await act(async () => answer(undefined));
		expect(screen.getByRole("button", { name: "中断" })).toBeInTheDocument();
	});

	it("没有回合在跑、但即将自动继续时说明并可停止；这一轮刚开始、状态还没变时停止也不消失", async () => {
		const next = { id: "n1", text: "x", verifiable: true };
		getThreadStore(A).setState({
			running: false,
			turn: {
				current: { ...next, continues: "loop" },
				since: 0,
				prior: null,
			},
		});
		cmd.mockResolvedValue({ orynCancelled: "loop" });
		wrap(<Composer threadId={A} />);
		expect(screen.getByText("即将自动继续")).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "中断" }));
		await waitFor(() =>
			expect(cmd.mock.calls.at(-1)?.[1]).toEqual({
				type: "abort",
				orynTurn: "n1",
			}),
		);
		act(() =>
			getThreadStore(A).setState((s) => ({
				turn: trackTurn(s.turn, { ...next, id: "B" }, Date.now()),
			})),
		);
		expect(screen.queryByText("即将自动继续")).toBeNull();
		expect(screen.getByRole("button", { name: "中断" })).toBeInTheDocument();
	});
});

describe("忙时双击 Esc 撤回排队消息（abort_and_restore_queue）", () => {
	beforeEach(() => {
		cmd.mockReset();
		resetThreadStores();
		resetComposerDrafts();
		getThreadStore(A).setState({
			agentStatus: "ready",
			running: true,
			turn: RUNNING_TURN,
		});
	});

	it("有排队消息时双击 Esc 发 abort_and_restore_queue 并把撤回的文本放回输入区", async () => {
		cmd.mockResolvedValue({
			steering: [{ text: "先查日志" }],
			followUp: [{ text: "再补测试" }],
		});
		getThreadStore(A).setState({
			running: true,
			queue: { steering: ["先查日志"], followUp: ["再补测试"], liveSteered: 0 },
		});
		wrap(<Composer threadId={A} />);
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Escape" });
			fireEvent.keyDown(box(), { key: "Escape" });
		});
		expect(framesOf("abort_and_restore_queue")).toEqual([
			{ type: "abort_and_restore_queue", orynTurn: "t1" },
		]);
		expect(framesOf("abort")).toHaveLength(0);
		expect(box().value).toBe("先查日志\n再补测试");
	});

	it("无排队消息时双击 Esc 仍只发 abort", async () => {
		cmd.mockResolvedValue({});
		wrap(<Composer threadId={A} />);
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Escape" });
			fireEvent.keyDown(box(), { key: "Escape" });
		});
		expect(framesOf("abort")).toEqual([{ type: "abort", orynTurn: "t1" }]);
		expect(framesOf("abort_and_restore_queue")).toHaveLength(0);
	});

	it("撤回结果里的图片随文本回到输入区，再次发送仍带 images", async () => {
		const img = { type: "image", data: "iVBORw0KGgo=", mimeType: "image/png" };
		new FakeWithheld().stub();
		cmd.mockResolvedValue({
			steering: [],
			followUp: [{ text: "看这张图", images: [img] }],
		});
		getThreadStore(A).setState({
			queue: { steering: [], followUp: ["看这张图"], liveSteered: 0 },
		});
		wrap(<Composer threadId={A} />);
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Escape" });
			fireEvent.keyDown(box(), { key: "Escape" });
		});
		expect(framesOf("abort_and_restore_queue")).toHaveLength(1);
		// 放回的图片在正文后插入图片占位，发送时展开成 `[Image #1]`
		expect(box().value).toBe(`看这张图 ${GLYPH.image}\u2009#1 `);
		// 登记好它是聊天里的哪张图之后才能发送
		await waitFor(() =>
			expect(document.querySelector('li[data-status="done"]')).not.toBeNull(),
		);
		// 撤回后 agent 空闲：直接发送放回的草稿
		cmd.mockResolvedValue({});
		await act(async () => {
			getThreadStore(A).setState({
				running: false,
				queue: { steering: [], followUp: [], liveSteered: 0 },
			});
		});
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Enter" });
		});
		const sent = framesOf("prompt");
		expect(sent).toHaveLength(1);
		expect(sent[0]?.message).toBe("看这张图 [Image #1]");
		expect(sent[0]?.images).toMatchObject([img]);
	});

	it("撤回的文本带附件块时，输入区放回正文与附件占位（去掉附件块），附件按 id 复用线程附件", async () => {
		const id = "att_01HZZZZZZZZZZZZZZZZZZZZZZ1";
		listAtt.mockResolvedValue([
			{
				id,
				threadId: A,
				name: "spec.pdf",
				mime: "application/pdf",
				size: 10,
				sha256: "0".repeat(64),
				createdAt: 0,
			} satisfies Attachment,
		]);
		cmd.mockResolvedValue({
			steering: [
				{
					text: `看文档\n\n<oryn-attachments>\n- /a/${id}/spec.pdf (application/pdf, 10 bytes)\n</oryn-attachments>`,
				},
			],
			followUp: [],
		});
		getThreadStore(A).setState({
			queue: { steering: ["看文档"], followUp: [], liveSteered: 0 },
		});
		wrap(<Composer threadId={A} />);
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Escape" });
			fireEvent.keyDown(box(), { key: "Escape" });
		});
		expect(box().value).toBe(`看文档 ${fileGlyph("spec.pdf")}\u2009#1 `);
		expect(strip().getByText("spec.pdf")).toBeTruthy();
	});
});

describe("omp TUI 输入快捷对齐：? /btw、->/=> 队列简写、$/$$ Python eval", () => {
	beforeEach(() => {
		cmd.mockReset();
		resetThreadStores();
		resetComposerDrafts();
		getThreadStore(A).setState({ agentStatus: "ready" });
	});

	it("? <问题> 触发 btw 命令并清空输入区；协调对话按原文发 prompt", async () => {
		cmd.mockResolvedValue({});
		const view = wrap(<Composer threadId={A} />);
		type("? 这段为何报错");
		await act(async () => {
			enter();
		});
		expect(framesOf("btw")).toEqual([
			{ type: "btw", question: "这段为何报错" },
		]);
		expect(box().value).toBe("");
		view.unmount();

		cmd.mockClear();
		wrap(<Composer threadId={A} coordinator />);
		type("? 协调问题");
		await act(async () => {
			enter();
		});
		expect(framesOf("btw")).toHaveLength(0);
		expect(framesOf("prompt")).toMatchObject([{ message: "? 协调问题" }]);
	});

	it("-> / => 队列简写剥离前缀直接发 follow_up（含忙时与空闲时）", async () => {
		cmd.mockResolvedValue({});
		getThreadStore(A).setState({ running: true });
		wrap(<Composer threadId={A} />);
		type("-> 先合并再测试");
		await act(async () => {
			enter();
		});
		expect(framesOf("follow_up")).toMatchObject([{ message: "先合并再测试" }]);
		expect(framesOf("steer")).toHaveLength(0);

		cmd.mockClear();
		getThreadStore(A).setState({ running: false });
		type("=> 空闲也能排队");
		await act(async () => {
			enter();
		});
		expect(framesOf("follow_up")).toMatchObject([{ message: "空闲也能排队" }]);
	});

	it("$ / $$ 发 Python eval 命令（$$ 带 excluded）；协调对话按原文发 prompt", async () => {
		cmd.mockResolvedValue({});
		const view = wrap(<Composer threadId={A} />);
		type("$ print(42)");
		await act(async () => {
			enter();
		});
		expect(framesOf("eval")).toEqual([
			{ type: "eval", language: "python", code: "print(42)" },
		]);

		cmd.mockClear();
		type("$$ 1 + 1");
		await act(async () => {
			enter();
		});
		expect(framesOf("eval")).toEqual([
			{
				type: "eval",
				language: "python",
				code: "1 + 1",
				excluded: true,
			},
		]);
		view.unmount();
		cmd.mockClear();
		wrap(<Composer threadId={A} coordinator />);
		type("$ print(1)");
		await act(async () => {
			enter();
		});
		expect(framesOf("eval")).toHaveLength(0);
		expect(framesOf("prompt")).toMatchObject([{ message: "$ print(1)" }]);
	});
});
