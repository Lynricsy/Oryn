/**
 * 输入区斜杠命令：文本路径一律发 `prompt`（M1）、应答生成本地提示（M4）、长命令超时（M5）、
 * 附件随命令发出或留在输入区（M6）、/model 选择器、/plan-review 与入口类命令、不可用说明。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import type { Schemas } from "../../api/client";
import { qk } from "../../api/queries";
import i18n from "../../i18n";
import type * as AttachmentsLib from "../../lib/attachments";
import { mainState } from "../../mock/fixtures";
import { resetComposerDrafts } from "../../state/composer-drafts";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { Composer } from "./Composer";

const { cmd, upload } = vi.hoisted(() => ({ cmd: vi.fn(), upload: vi.fn() }));
vi.mock("../../lib/attachments", async (orig) => ({
	...(await orig<typeof AttachmentsLib>()),
	uploadAttachment: upload,
}));
vi.mock("../../realtime/socket", () => ({
	realtime: {
		cmd: (...args: unknown[]) => cmd(...args),
		uiResponse: () => true,
		subscribe: () => () => undefined,
		focus: () => undefined,
	},
	OmpCommandError: class extends Error {},
}));

const A = "T-0193a1b2-0000-7000-8000-0000000000f1";

type Frame = Record<string, unknown>;
type Reply = (f: Frame) => unknown;

function reply(handlers: Record<string, Reply> = {}) {
	cmd.mockImplementation(async (_tid: string, f: Frame) => {
		const h = handlers[f.type as string];
		if (h) return h(f);
		if (f.type === "get_state") return { isStreaming: false, isSettled: true };
		return {};
	});
}

const PROJECT = "prj_01JCZ8M3W4X5Y6Z7A8B9C0REF1";
const SPACE: Schemas["Space"] = {
	id: "spc_01JCZ8M3W4X5Y6Z7A8B9C0SPC1",
	name: "登录改造",
	goal: "",
	projectId: PROJECT,
	notifyLevel: "important",
	reviewMode: "off",
	threadId: A,
	createdAt: 1,
	updatedAt: 1,
};

function Where() {
	return <span data-testid="where">{useLocation().pathname}</span>;
}

function mount({
	coordinator = false,
	space,
}: {
	coordinator?: boolean;
	space?: Schemas["Space"];
} = {}) {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	client.setQueryData(qk.projects, {
		projects: [
			{
				id: PROJECT,
				name: "widgets",
				github: { bound: true, fullName: "acme/widgets" },
			},
		],
	});
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter initialEntries={["/space/x"]}>
				<Where />
				<Composer threadId={A} coordinator={coordinator} space={space} />
			</MemoryRouter>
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

async function send(text: string) {
	// 已有附件占位时把命令写在它前面（整段替换掉附件占位会移除附件）
	const kept = box().value;
	fireEvent.change(box(), {
		target: { value: kept ? `${text} ${kept}` : text },
	});
	// 菜单打开时 Enter 先补全高亮项：先 Esc 收起，再发送
	fireEvent.keyDown(box(), { key: "Escape" });
	await act(async () => {
		fireEvent.keyDown(box(), { key: "Enter" });
	});
}

function calls(): { frame: Frame; timeout: unknown }[] {
	return cmd.mock.calls.map((c) => ({ frame: c[1] as Frame, timeout: c[2] }));
}

function framesOf(t: string): Frame[] {
	return calls()
		.map((c) => c.frame)
		.filter((f) => f.type === t);
}

function notices(): string[] {
	return getThreadStore(A)
		.getState()
		.notices.map((n) => n.text);
}

async function attachFile() {
	upload.mockResolvedValue({
		id: "att_1",
		name: "spec.txt",
		size: 3,
		mime: "text/plain",
	});
	const input = screen.getByTestId("attach-file-input");
	await act(async () => {
		fireEvent.change(input, {
			target: {
				files: [new File(["abc"], "spec.txt", { type: "text/plain" })],
			},
		});
	});
	await vi.waitFor(() =>
		expect(strip().getByText("spec.txt")).toBeInTheDocument(),
	);
}

describe("Composer 斜杠命令", () => {
	beforeEach(() => {
		cmd.mockReset();
		upload.mockReset();
		resetThreadStores();
		resetComposerDrafts();
		uiStore.setState({ dialog: null, planReviewNonce: 0 });
	});

	it("M1：agent 忙时非客户端命令仍发 prompt（带 steer 行为），不发 steer / follow_up", async () => {
		reply();
		getThreadStore(A).getState().patchLocal({ running: true });
		mount();
		await send("/effort high");
		expect(framesOf("steer")).toHaveLength(0);
		expect(framesOf("prompt")).toEqual([
			{ type: "prompt", message: "/effort high", streamingBehavior: "steer" },
		]);
		expect(box().value).toBe("");
	});

	it("M1：Ctrl+Enter（排队）时 prompt 的 streamingBehavior 为 followUp", async () => {
		reply();
		getThreadStore(A).getState().patchLocal({ running: true });
		mount();
		fireEvent.change(box(), { target: { value: "/jobs kill bg_1" } });
		fireEvent.keyDown(box(), { key: "Escape" });
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Enter", ctrlKey: true });
		});
		expect(framesOf("follow_up")).toHaveLength(0);
		expect(framesOf("prompt")).toEqual([
			{
				type: "prompt",
				message: "/jobs kill bg_1",
				streamingBehavior: "followUp",
			},
		]);
	});

	it("M4：应答生成本地提示（没有可重试的回合、已派发 tan、已移除…）", async () => {
		reply({
			retry: () => ({ retried: false }),
			tan: () => ({ jobId: "bg_7" }),
			shake_context: () => ({
				removed: "Shook 3 tool results (~1200 tokens freed).",
			}),
			handoff: () => null,
			clear_context: () => ({ cleared: true, droppedCount: 12 }),
		});
		mount();
		await send("/retry");
		await send("/tan 修 lint");
		await send("/shake");
		await send("/handoff");
		await send("/clear");
		expect(notices()).toEqual([
			i18n.t("slash.result.nothingToRetry"),
			i18n.t("slash.result.tan", { id: "bg_7" }),
			i18n.t("slash.result.shake", {
				summary: "Shook 3 tool results (~1200 tokens freed).",
			}),
			i18n.t("slash.result.handoffCancelled"),
			i18n.t("slash.result.cleared", { count: 12 }),
		]);
	});

	it("M5：compact / handoff / omfg / guided-goal 与文本命令传 10 分钟超时", async () => {
		reply({ omfg: () => ({ state: "aborted" }) });
		mount();
		await send("/compact");
		await send("/handoff 交给下一位");
		await send("/omfg 别改测试");
		await send("/guided-goal");
		await send("/effort high");
		const timeoutOf = (t: string) =>
			calls().find((c) => c.frame.type === t)?.timeout;
		for (const t of ["compact", "handoff", "omfg", "guided_goal", "prompt"])
			expect(timeoutOf(t)).toBe(600_000);
		// 普通命令仍用默认超时
		await send("/fresh");
		expect(timeoutOf("fresh")).toBeUndefined();
	});

	it("M12.2：omfg 应答的 data.oryn → 已同步 / 只在 orb（原因填进 {{why}}）", async () => {
		const answers = [
			{
				state: "saved",
				savedPath: "~/.oryn/project-config/.omp/rules/x.md",
				oryn: { synced: true, scope: "project", path: "rules/x.md" },
			},
			{
				state: "saved",
				savedPath: "~/.omp/agent/rules/x.md",
				oryn: { synced: false, reason: "scope_unconfirmed", scope: "global" },
			},
		];
		reply({ omfg: () => answers.shift() });
		mount();
		await send("/omfg 别改测试");
		await send("/omfg 别改测试");
		expect(notices()).toEqual([
			"规则已保存到本项目的 Agent 配置（rules/x.md）。当前线程立即生效，其它线程在新建 orb 或下次唤醒时生效。",
			"规则只保存在当前 orb（~/.omp/agent/rules/x.md），没有写入 Oryn 中央配置：没有收到你对「全局」的选择。可以重新执行 /omfg，或到 Agent 配置里手动添加。",
		]);
	});

	it("M6：不带附件的命令执行后附件留在输入区并提示", async () => {
		reply({ tan: () => ({ jobId: "bg_2" }) });
		mount();
		await attachFile();
		await send("/tan 顺便修 lint");
		expect(framesOf("tan")).toEqual([{ type: "tan", work: "顺便修 lint" }]);
		expect(box().value).toBe("");
		expect(strip().getByText("spec.txt")).toBeInTheDocument();
		expect(screen.getByRole("status")).toHaveTextContent(
			i18n.t("slash.attachmentsKept", { name: "/tan" }),
		);
	});

	it("M6：/plan <prompt> 进入计划模式后把 prompt 连同附件发出，附件随之清空", async () => {
		reply({ set_plan_mode: (f) => ({ enabled: f.enabled }) });
		mount();
		await attachFile();
		await send("/plan 重构登录");
		const order = calls().map((c) => c.frame.type);
		expect(order.indexOf("set_plan_mode")).toBeLessThan(
			order.indexOf("prompt"),
		);
		expect(framesOf("prompt")).toEqual([
			{
				type: "prompt",
				message: "重构登录 [Attachment #1: spec.txt]",
				streamingBehavior: "steer",
				orynAttachments: ["att_1"],
			},
		]);
		await vi.waitFor(() => expect(screen.queryByText("spec.txt")).toBeNull());
	});

	it("旧 Core 不执行循环条件：控制面拒绝时说明原因、保留草稿", async () => {
		mount();
		cmd.mockRejectedValue(
			Object.assign(new Error("ignores --while / --until"), {
				code: "loop_condition_unsupported",
			}),
		);
		await send("/loop --until 'make test' 修");
		expect(framesOf("set_loop_mode")).toEqual([
			{
				type: "set_loop_mode",
				enabled: true,
				args: "--until 'make test' 修",
			},
		]);
		expect(screen.getByRole("alert")).toHaveTextContent(
			i18n.t("errors.loop_condition_unsupported"),
		);
		expect(box().value).toBe("/loop --until 'make test' 修");
	});

	it("旧 Core 不显示精确模式开关，手输 /precise 保留草稿、不发消息", async () => {
		reply();
		const state = { ...mainState(), preciseModeEnabled: undefined };
		getThreadStore(A)
			.getState()
			.apply([{ type: "state", state }]);
		mount();
		expect(
			screen.queryByRole("button", { name: i18n.t("mode.precise") }),
		).toBeNull();
		await send("/precise 修登录");
		expect(cmd).not.toHaveBeenCalled();
		expect(screen.getByRole("alert")).toHaveTextContent(
			i18n.t("slash.unavailable.precise"),
		);
		expect(box().value).toBe("/precise 修登录");
	});

	it("/precise 确认开启后只发送一次正文和附件，模式栏跟随本端与其它端的快照", async () => {
		const state = { ...mainState(), preciseModeEnabled: false };
		const store = getThreadStore(A);
		store.getState().apply([{ type: "state", state }]);
		// 项目的 ES2023 lib 还没有 Promise.withResolvers。
		let enable: (value: { enabled: boolean }) => void;
		reply({
			set_precise_mode: () =>
				new Promise((resolve) => {
					enable = resolve;
				}),
			get_state: () => ({ ...state, preciseModeEnabled: true }),
		});
		mount();
		const toggle = screen.getByRole("button", { name: i18n.t("mode.precise") });
		expect(toggle).toHaveAttribute("aria-pressed", "false");
		await attachFile();
		await send("/precise 修登录");
		fireEvent.keyDown(box(), { key: "Enter" });
		expect(framesOf("prompt")).toEqual([]);
		expect(framesOf("set_precise_mode")).toEqual([
			{ type: "set_precise_mode", enabled: true },
		]);
		await act(async () => enable({ enabled: true }));
		expect(framesOf("prompt")).toEqual([
			{
				type: "prompt",
				message: "修登录 [Attachment #1: spec.txt]",
				streamingBehavior: "steer",
				orynAttachments: ["att_1"],
			},
		]);
		expect(box().value).toBe("");
		expect(toggle).toHaveAttribute("aria-pressed", "true");
		act(() => store.getState().apply([{ type: "state", state }]));
		expect(toggle).toHaveAttribute("aria-pressed", "false");
	});

	it("互斥模式拒绝开场时解释原因并保留任务", async () => {
		getThreadStore(A)
			.getState()
			.apply([
				{ type: "state", state: { ...mainState(), preciseModeEnabled: false } },
			]);
		reply({
			set_precise_mode: () => {
				throw new Error("Exit goal mode first.");
			},
		});
		mount();
		await send("/precise 检查部署");
		expect(screen.getByRole("alert")).toHaveTextContent(
			i18n.t("mode.preciseConflict"),
		);
		expect(framesOf("prompt")).toEqual([]);
		expect(box().value).toBe("/precise 检查部署");
	});

	it.each([
		{ reason: "Core 未确认开启", enabled: false, snapshot: true },
		{ reason: "其它端已关闭", enabled: true, snapshot: false },
	])("$reason：保留草稿，不发消息", async ({ enabled, snapshot }) => {
		const state = { ...mainState(), preciseModeEnabled: false };
		getThreadStore(A)
			.getState()
			.apply([{ type: "state", state }]);
		reply({
			set_precise_mode: () => ({ enabled }),
			get_state: () => ({ ...state, preciseModeEnabled: snapshot }),
		});
		mount();
		await send("/precise 修登录");
		expect(framesOf("prompt")).toEqual([]);
		expect(box().value).toBe("/precise 修登录");
		expect(screen.getByRole("alert")).toHaveTextContent(
			i18n.t("mode.preciseFailed"),
		);
	});

	it("/queue 以 follow_up 发出并带附件", async () => {
		reply();
		mount();
		await attachFile();
		await send("/queue 之后看看");
		expect(framesOf("follow_up")).toEqual([
			{
				type: "follow_up",
				message: "之后看看 [Attachment #1: spec.txt]",
				orynAttachments: ["att_1"],
			},
		]);
	});

	/** 中央模型目录（`GET /api/v1/models/catalog`）；给了 `gate` 时应答挂起到放行。 */
	function stubCatalog(
		models: { provider: string; id: string; name: string; kind?: string }[],
		gate?: Promise<void>,
	) {
		vi.stubGlobal("fetch", async (input: RequestInfo | URL) => {
			const url = new URL(
				input instanceof Request ? input.url : String(input),
				"http://x",
			);
			if (url.pathname !== "/api/v1/models/catalog")
				return new Response(null, { status: 404 });
			await gate;
			return Response.json({
				models: models.map((m) => ({
					kind: "chat",
					selector: `${m.provider}/${m.id}`,
					...m,
				})),
				fetchedAt: 0,
				stale: false,
			});
		});
		onTestFinished(() => {
			vi.unstubAllGlobals();
		});
	}

	it("/model <选择器>：按中央目录的对话模型匹配，对上唯一模型直接切换；对不上打开模型对话框并预填搜索", async () => {
		reply();
		stubCatalog([
			{
				provider: "anthropic",
				id: "claude-sonnet-4-5",
				name: "Claude Sonnet 4.5",
			},
			{ provider: "openai", id: "gpt-5", name: "GPT-5" },
			// 非对话模型不参与匹配：否则 "sonnet" 会对上两个
			{
				provider: "voice",
				id: "sonnet-tts",
				name: "Sonnet TTS",
				kind: "tts",
			},
		]);
		mount();
		await send("/model sonnet");
		expect(framesOf("oryn_select_model")).toEqual([
			{
				type: "oryn_select_model",
				provider: "anthropic",
				modelId: "claude-sonnet-4-5",
			},
		]);
		expect(notices()).toContain(
			i18n.t("slash.result.model", { model: "Claude Sonnet 4.5" }),
		);
		await send("/model llama");
		expect(uiStore.getState().dialog).toEqual({
			kind: "model",
			query: "llama",
		});
	});

	describe("应答晚于切线程：旧线程的命令不动新线程的对话框", () => {
		const B = "T-0193a1b2-0000-7000-8000-0000000000f2";

		/**
		 * 挂上 A。`switchToB`：与 ThreadPage 一样按线程给输入区 key，切线程即卸载 A 的输入区；
		 * `remountA`：跨 compact 断点时 A 的输入区换一棵子树重新挂载，仍在 A。
		 */
		function mountSwitchable() {
			const client = new QueryClient({
				defaultOptions: { queries: { retry: false } },
			});
			const tree = (tid: string, key = tid) => (
				<QueryClientProvider client={client}>
					<MemoryRouter>
						<Composer key={key} threadId={tid} />
					</MemoryRouter>
				</QueryClientProvider>
			);
			const r = render(tree(A));
			return {
				switchToB: () => r.rerender(tree(B)),
				remountA: () => r.rerender(tree(A, `${A}-compact`)),
			};
		}

		/** 指定类型的命令挂起，直到测试手动放行。 */
		function holdReply(type: string, value: unknown) {
			let release: () => void = () => {};
			const gate = new Promise<void>((res) => {
				release = res;
			});
			reply({ [type]: () => gate.then(() => value) });
			return () => act(async () => release());
		}

		it("/btw <问题>：留在 A 时打开 btw；切到 B 后才应答则不打开、B 的对话框不变", async () => {
			reply();
			const { switchToB } = mountSwitchable();
			await send("/btw 第一个问题");
			expect(uiStore.getState().dialog).toEqual({ kind: "btw" });
			uiStore.getState().close();

			const release = holdReply("btw", {});
			await send("/btw 第二个问题");
			expect(framesOf("btw")).toHaveLength(2);
			switchToB();
			uiStore.getState().open({ kind: "goal" });
			await release();
			expect(uiStore.getState().dialog).toEqual({ kind: "goal" });
		});

		it("/btw <问题>：应答到达前输入区跨断点重新挂载，仍在 A，照常打开 btw", async () => {
			const release = holdReply("btw", {});
			const { remountA } = mountSwitchable();
			await send("/btw 问题");
			remountA();
			await release();
			expect(uiStore.getState().dialog).toEqual({ kind: "btw" });
		});

		it("/model <选择器>：对不上的应答在切到 B 后才到，不在 B 打开模型对话框", async () => {
			reply();
			// tsconfig 的 lib 不含 Promise.withResolvers
			let open: () => void = () => {};
			stubCatalog(
				[{ provider: "openai", id: "gpt-5", name: "GPT-5" }],
				new Promise<void>((res) => {
					open = res;
				}),
			);
			const release = () => act(async () => open());
			const { switchToB } = mountSwitchable();
			await send("/model llama");
			switchToB();
			uiStore.getState().open({ kind: "goal" });
			await release();
			expect(uiStore.getState().dialog).toEqual({ kind: "goal" });
		});
	});

	it("/plan-review：没有提案时说明原因，有提案时请求重新打开", async () => {
		reply();
		mount();
		await send("/plan-review");
		expect(screen.getByRole("alert")).toHaveTextContent(i18n.t("slash.noPlan"));
		expect(uiStore.getState().planReviewNonce).toBe(0);
		getThreadStore(A)
			.getState()
			.patchLocal({
				planProposal: {
					type: "plan_proposal",
					title: "P",
					planContent: "x",
					planFilePath: "/p.md",
					suggestedFileName: "p.md",
				} as never,
			});
		await send("/plan-review");
		expect(uiStore.getState().planReviewNonce).toBe(1);
	});

	it("/git 打开右栏改动面板，/agents 打开信息面板并说明还没有子 agent", async () => {
		reply();
		mount();
		await send("/git");
		expect(uiStore.getState()).toMatchObject({
			panelOpen: true,
			panelTab: "changes",
		});
		await send("/agents");
		expect(uiStore.getState().panelTab).toBe("info");
		expect(notices()).toEqual([i18n.t("slash.result.noSubagents")]);
	});

	it("/move 被拦下，说明原因，命令不发出", async () => {
		reply();
		mount();
		await send("/move ../other");
		expect(cmd).not.toHaveBeenCalled();
		expect(screen.getByRole("alert")).toHaveTextContent(
			i18n.t("slash.unavailable.workspace", { name: "move" }),
		);
		expect(box().value).toBe("/move ../other");
	});

	it("/session delete 先行拦下：命令不发出，提示指向线程菜单的删除 / 归档", async () => {
		reply();
		mount();
		await send("/session delete");
		expect(cmd).not.toHaveBeenCalled();
		expect(screen.getByRole("alert")).toHaveTextContent(
			i18n.t("slash.unavailable.sessionDelete"),
		);
		expect(box().value).toBe("/session delete");
	});

	it("/fast foo 报用法，不切换", async () => {
		reply();
		mount();
		await send("/fast foo");
		expect(cmd).not.toHaveBeenCalled();
		expect(screen.getByRole("alert")).toHaveTextContent(
			i18n.t("slash.badArgs", {
				name: "fast",
				arg: "foo",
				usage: "/fast [on|ultra|off|status]",
			}),
		);
	});

	it("Space 协调对话里 /new：去首屏，并把 Space 与它的项目交给首屏", async () => {
		onTestFinished(() => {
			uiStore.setState({ homeSeed: null });
		});
		mount({ coordinator: true, space: SPACE });
		await send("/new");
		expect(screen.getByTestId("where")).toHaveTextContent(/^\/$/);
		expect(uiStore.getState().homeSeed).toEqual({
			text: "",
			projectId: PROJECT,
			space: { id: SPACE.id, name: SPACE.name },
		});
	});

	it("Space 协调对话的 # 取 Space 所属项目的仓库；全局助手对话不弹", async () => {
		const paths: string[] = [];
		const refs = `/api/v1/projects/${PROJECT}/github/refs`;
		vi.stubGlobal("fetch", async (req: Request) => {
			const path = new URL(req.url).pathname;
			paths.push(path);
			return path === refs
				? Response.json({ refs: [] })
				: Response.json({ code: "not_found", message: "x" }, { status: 404 });
		});
		onTestFinished(() => {
			vi.unstubAllGlobals();
		});
		const typeRef = () =>
			fireEvent.change(box(), {
				target: { value: "#1", selectionStart: 2, selectionEnd: 2 },
			});
		const assistant = mount({ coordinator: true });
		typeRef();
		// 等过候选请求的防抖
		await act(() => new Promise((r) => setTimeout(r, 300)));
		expect(paths).not.toContain(refs);
		assistant.unmount();
		resetComposerDrafts();

		mount({ coordinator: true, space: SPACE });
		typeRef();
		expect(await screen.findByTestId("ref-menu")).toBeInTheDocument();
		await vi.waitFor(() => expect(paths).toContain(refs));
	});

	it("Space 协调对话的 @s: 列出 Space 所属项目的密钥", async () => {
		const secret = {
			id: "alpha-token",
			scope: "project",
			projectId: PROJECT,
			length: 12,
			createdAt: 1,
			updatedAt: 1,
		};
		vi.stubGlobal("fetch", async (req: Request) => {
			const url = new URL(req.url);
			if (url.pathname !== "/api/v1/chat-secrets")
				return Response.json(
					{ code: "not_found", message: "x" },
					{ status: 404 },
				);
			return Response.json({
				secrets: url.searchParams.get("projectId") === PROJECT ? [secret] : [],
			});
		});
		onTestFinished(() => {
			vi.unstubAllGlobals();
		});
		mount({ coordinator: true, space: SPACE });
		fireEvent.change(box(), {
			target: { value: "@s:", selectionStart: 3, selectionEnd: 3 },
		});
		expect(await screen.findByText("alpha-token")).toBeInTheDocument();
	});

	it("Space 协调对话：? 发起旁路提问，不进主对话；/btw 在命令菜单里，全局助手的没有", async () => {
		reply();
		const assistant = mount({ coordinator: true });
		fireEvent.change(box(), { target: { value: "/bt" } });
		expect(screen.queryByText("/btw")).toBeNull();
		assistant.unmount();
		resetComposerDrafts();

		mount({ coordinator: true, space: SPACE });
		fireEvent.change(box(), { target: { value: "/bt" } });
		expect(await screen.findByText("/btw")).toBeInTheDocument();
		fireEvent.change(box(), { target: { value: "?为什么派给它" } });
		expect(screen.queryByTestId("composer-prefix-as-text")).toBeNull();
		fireEvent.change(box(), { target: { value: "" } });
		await send("?为什么派给它");
		expect(cmd.mock.calls.map(([, frame]) => frame)).toContainEqual({
			type: "btw",
			question: "为什么派给它",
		});
		expect(cmd.mock.calls.some(([, frame]) => frame.type === "prompt")).toBe(
			false,
		);
		expect(uiStore.getState().dialog).toEqual({ kind: "btw" });
	});

	it("协调对话里 ? / ! / $ 开头：输入时写明会按普通消息发送；工作线程不提示", () => {
		const hint = () => screen.queryByTestId("composer-prefix-as-text");
		const view = mount({ coordinator: true });
		for (const text of ["?进展如何", "!ls", "$ 1+1"]) {
			fireEvent.change(box(), { target: { value: text } });
			expect(hint()).toHaveTextContent(
				i18n.t("composer.prefixAsText", { prefix: text[0] }),
			);
		}
		fireEvent.change(box(), { target: { value: "进展如何?" } });
		expect(hint()).toBeNull();
		view.unmount();
		resetComposerDrafts();

		mount();
		fireEvent.change(box(), { target: { value: "?进展如何" } });
		expect(hint()).toBeNull();
	});

	it("协调对话里 /fast ultra 放行，发出 set_ultrafast_mode 后刷新状态写回极速档", async () => {
		reply({
			get_state: () => ({
				isStreaming: false,
				isSettled: true,
				fastModeEnabled: true,
				ultrafastEnabled: true,
			}),
		});
		mount({ coordinator: true });
		await send("/fast ultra");
		expect(calls().map((c) => c.frame.type)).toEqual([
			"set_ultrafast_mode",
			"get_state",
		]);
		expect(framesOf("set_ultrafast_mode")).toEqual([
			{ type: "set_ultrafast_mode", enabled: true },
		]);
		expect(getThreadStore(A).getState().state?.ultrafastEnabled).toBe(true);
	});

	it("输入命令参数时光标后显示参数灰字，输入参数后消失", () => {
		reply();
		mount();
		const hint = () =>
			screen.queryByTestId("composer-arg-hint")?.textContent ?? null;
		fireEvent.change(box(), { target: { value: "/btw" } });
		expect(hint()).toBeNull();
		fireEvent.change(box(), { target: { value: "/btw " } });
		expect(hint()).toBe("/btw [question]");
		fireEvent.change(box(), { target: { value: "/btw why" } });
		expect(hint()).toBeNull();
	});
});
