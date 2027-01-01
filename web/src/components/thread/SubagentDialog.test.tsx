/**
 * 子 agent 离线可看：agent 不可查询时对话框用已入库的子 agent 会话条目，不向 agent 发命令，控制按钮禁用；
 * 信息面板的子 agent 列表也列出这些已入库的子 agent。存档按完整路径区分，标签读持久化标题。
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
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Entry } from "../../api/client";
import i18n from "../../i18n";
import { modelBrand, shortModelName } from "../../lib/model-brand";
import { makeOrb } from "../../mock/fixtures";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import type {
	LiveTool,
	SubagentLive,
	ThreadViewState,
} from "../../state/thread-reducer";
import { uiStore } from "../../state/ui";
import { SubagentDialog } from "./Dialogs";
import { InfoPanel } from "./InfoPanel";

const { cmd } = vi.hoisted(() => ({ cmd: vi.fn() }));
vi.mock("../../realtime/socket", () => ({
	realtime: {
		cmd: (...args: unknown[]) => cmd(...args),
		subscribe: () => () => undefined,
		focus: () => undefined,
	},
	OmpCommandError: class extends Error {},
}));

const T = "T-subagent-dialog";
const ART = "2026-11-15T00-00-00_abc";
const SUB = `${ART}/0-Scout.jsonl`;
/** 同一线程里较晚的另一个主会话，子 agent 同样编号 0-Scout。 */
const ART2 = "2026-11-15T09-00-00_def";
const SUB2 = `${ART2}/0-Scout.jsonl`;
/** session_init.task 是完整任务提示词，不是单行标签。 */
const LONG_TASK = `你是负责调查的子 agent。${"请逐条核对 foo 相关文件。".repeat(12)}`;
const TITLE = "核对 foo";

function entry(
	seq: number,
	file: string,
	type: string,
	payload: Record<string, unknown>,
): Entry {
	return { seq, file, entryId: `e${seq}`, type, payload };
}

function reply(seq: number, file: string, content: string): Entry {
	return entry(seq, file, "message", {
		message: { role: "assistant", content: [{ type: "text", text: content }] },
	});
}

function text(seq: number, file: string, content: string): Entry {
	return entry(seq, file, "message", { message: { role: "user", content } });
}

const ENTRIES: Entry[] = [
	entry(1, `${ART}.jsonl`, "message", {
		message: { role: "user", content: "主线消息" },
	}),
	entry(2, SUB, "session_init", { agent: "scout", task: LONG_TASK, tools: [] }),
	entry(3, SUB, "message", {
		message: { role: "user", content: "子 agent 的任务" },
	}),
	entry(4, SUB, "message", {
		message: {
			role: "assistant",
			content: [{ type: "text", text: "子 agent 的回答" }],
		},
	}),
	// 标题晚于初始化与首批消息到达
	entry(5, SUB, "title_change", { title: TITLE, source: "auto" }),
];

function liveSub(patch: Partial<SubagentLive>): Record<string, SubagentLive> {
	return {
		k: {
			key: "k",
			index: 0,
			id: "0-Scout",
			agent: "scout",
			updatedAt: 0,
			...patch,
		},
	};
}

function setup(patch: Partial<ThreadViewState>, file?: string, id = "0-Scout") {
	getThreadStore(T).getState().patchLocal(patch);
	return render(
		<MemoryRouter>
			<QueryClientProvider client={new QueryClient()}>
				<SubagentDialog
					threadId={T}
					id={id}
					file={file}
					onClose={() => undefined}
				/>
			</QueryClientProvider>
		</MemoryRouter>,
	);
}

function renderPanel(patch: Partial<ThreadViewState>) {
	getThreadStore(T).getState().patchLocal(patch);
	return render(
		<QueryClientProvider client={new QueryClient()}>
			<InfoPanel threadId={T} />
		</QueryClientProvider>,
	);
}

/** 冷加载 / 无时刻的行都已结束、默认收在分组末尾：确认收起后点开折叠行。 */
function expandSettled(n: number, name: RegExp) {
	expect(screen.queryByRole("button", { name })).toBeNull();
	fireEvent.click(screen.getByRole("button", { name: `已结束 ${n} 个` }));
}

/** 发给 agent 的命令类型（对话框会拉 `get_subagents` 快照组派发树）。 */
function sentTypes(): string[] {
	return cmd.mock.calls.map(([, f]) => f.type);
}

/** 对话框第一行的状态头像（转录里没有 task 卡片，对话框里第一个状态头像就是它）。 */
function headerAvatar(): HTMLElement {
	const el = screen
		.getByRole("dialog")
		.querySelector<HTMLElement>("[role=img][data-state]");
	if (!el) throw new Error("对话框里没有状态头像");
	return el;
}

beforeEach(() => {
	i18n.changeLanguage("zh-CN");
	resetThreadStores();
	uiStore.getState().close();
	cmd.mockReset();
	cmd.mockResolvedValue({ messages: [] });
});

describe("SubagentDialog", () => {
	it("agent 不可查询：显示已入库的转录，离线说明在头像 tooltip 里（不再有说明条），不发命令，控制按钮禁用", async () => {
		setup({ agentStatus: "none", entries: ENTRIES });
		expect(await screen.findByText("子 agent 的任务")).toBeInTheDocument();
		expect(screen.getByText("子 agent 的回答")).toBeInTheDocument();
		expect(screen.queryByText("主线消息")).toBeNull();
		expect(screen.queryByRole("status")).toBeNull();
		const avatar = headerAvatar();
		expect(avatar).toHaveAttribute("data-state", "archived");
		expect(avatar.getAttribute("title")).toContain("已保存的转录");
		expect(avatar).toHaveAttribute("title", i18n.t("subagent.offline"));
		expect(cmd).not.toHaveBeenCalled();
		for (const name of ["取消", "终止", "复活", "发送"])
			expect(screen.getByRole("button", { name })).toBeDisabled();
		expect(screen.getByPlaceholderText("引导这个子 agent…")).toBeDisabled();
	});

	it("agent 在线但已有入库转录：仍用本地，不拉 get_subagent_messages", async () => {
		setup({ agentStatus: "ready", entries: ENTRIES });
		expect(await screen.findByText("子 agent 的回答")).toBeInTheDocument();
		expect(sentTypes()).not.toContain("get_subagent_messages");
		expect(screen.queryByRole("status")).toBeNull();
		expect(screen.getByRole("button", { name: "取消" })).toBeEnabled();
	});

	it("主会话在跑的调用与子会话里的编号相同：子会话的卡片仍是自己的工具与结果", async () => {
		const live: LiveTool = {
			toolCallId: "call_0",
			toolName: "task",
			args: { name: "0-Scout" },
			startedAt: 0,
			ended: false,
		};
		setup({
			agentStatus: "ready",
			entries: [
				...ENTRIES,
				entry(6, SUB, "message", {
					message: {
						role: "assistant",
						content: [
							{
								type: "toolCall",
								id: "call_0",
								name: "bash",
								arguments: { command: "ls web" },
							},
						],
					},
				}),
				entry(7, SUB, "message", {
					message: {
						role: "toolResult",
						toolCallId: "call_0",
						toolName: "bash",
						content: [{ type: "text", text: "src" }],
						isError: false,
					},
				}),
			],
			liveTools: { call_0: live },
			liveToolOrder: ["call_0"],
		});
		await screen.findByText("子 agent 的回答");
		const head = document.querySelector(".tv-card .sp-head");
		expect(head).toHaveAttribute("data-kind", "cmd");
		expect(head).toHaveTextContent("ls web");
		expect(head?.querySelector('.tl-tile[data-state="ok"]')).not.toBeNull();
	});

	it("没有入库转录且 agent 在线：向 agent 拉取", async () => {
		setup({ agentStatus: "ready", entries: [], snapshotReceived: true });
		await vi.waitFor(() =>
			expect(cmd).toHaveBeenCalledWith(T, {
				type: "get_subagent_messages",
				subagentId: "0-Scout",
			}),
		);
	});

	it("历史还在补发：不向 agent 拉取；补发追上快照仍没有才拉", async () => {
		getThreadStore(T).setState({ snapshotLastSeq: 5 });
		setup({
			agentStatus: "ready",
			entries: [],
			snapshotReceived: true,
			lastSeq: 2,
		});
		await vi.waitFor(() => expect(sentTypes()).toContain("get_subagents"));
		expect(sentTypes()).not.toContain("get_subagent_messages");
		act(() => getThreadStore(T).getState().patchLocal({ lastSeq: 5 }));
		await vi.waitFor(() =>
			expect(sentTypes()).toContain("get_subagent_messages"),
		);
	});

	describe("运行中续取转录", () => {
		const text = (s: string) => ({
			role: "assistant",
			content: [{ type: "text", text: s }],
		});
		/** 依次应答 get_subagent_messages，返回每次请求带的 fromByte。 */
		function serve(replies: object[]): (number | undefined)[] {
			const offsets: (number | undefined)[] = [];
			cmd.mockImplementation(async (_t, f) => {
				if (f.type !== "get_subagent_messages") return { subagents: [] };
				offsets.push(f.fromByte);
				return replies[Math.min(offsets.length, replies.length) - 1];
			});
			return offsets;
		}
		const open = () =>
			setup({
				agentStatus: "ready",
				entries: [],
				snapshotReceived: true,
				subagents: liveSub({ status: "started" }),
			});

		beforeEach(() => vi.useFakeTimers({ shouldAdvanceTime: true }));
		afterEach(() => vi.useRealTimers());

		it("只取新增的部分并接在后面", async () => {
			const offsets = serve([
				{
					sessionFile: "a",
					nextByte: 100,
					reset: false,
					messages: [text("甲")],
				},
				{
					sessionFile: "a",
					nextByte: 160,
					reset: false,
					messages: [text("乙")],
				},
				{ sessionFile: "a", nextByte: 160, reset: false, messages: [] },
			]);
			open();
			expect(await screen.findByText("甲")).toBeInTheDocument();
			await vi.advanceTimersByTimeAsync(2100);
			expect(await screen.findByText("乙")).toBeInTheDocument();
			expect(screen.getByText("甲")).toBeInTheDocument();
			await vi.advanceTimersByTimeAsync(2100);
			expect(offsets.slice(0, 3)).toEqual([undefined, 100, 160]);
			expect(screen.getAllByText("乙")).toHaveLength(1);
		});

		it("会话文件变短（reset）：整份换掉", async () => {
			serve([
				{
					sessionFile: "a",
					nextByte: 100,
					reset: false,
					messages: [text("旧")],
				},
				{ sessionFile: "a", nextByte: 40, reset: true, messages: [text("新")] },
			]);
			open();
			expect(await screen.findByText("旧")).toBeInTheDocument();
			await vi.advanceTimersByTimeAsync(2100);
			expect(await screen.findByText("新")).toBeInTheDocument();
			expect(screen.queryByText("旧")).toBeNull();
		});

		it("换了会话文件：从头重取，不把两份拼在一起", async () => {
			const offsets = serve([
				{
					sessionFile: "a",
					nextByte: 100,
					reset: false,
					messages: [text("旧")],
				},
				{
					sessionFile: "b",
					nextByte: 300,
					reset: false,
					messages: [text("半截")],
				},
				{
					sessionFile: "b",
					nextByte: 300,
					reset: false,
					messages: [text("完整")],
				},
			]);
			open();
			expect(await screen.findByText("旧")).toBeInTheDocument();
			await vi.advanceTimersByTimeAsync(2100);
			expect(await screen.findByText("完整")).toBeInTheDocument();
			expect(offsets.slice(0, 3)).toEqual([undefined, 100, undefined]);
			expect(screen.queryByText("旧")).toBeNull();
			expect(screen.queryByText("半截")).toBeNull();
		});
	});

	it("冷加载标题读持久化的 title_change，不用完整 task；与热态的 description 一致", () => {
		const cold = setup({ agentStatus: "none", entries: ENTRIES });
		const coldName = screen.getByRole("dialog").getAttribute("aria-label");
		expect(coldName).toBe(TITLE);
		cold.unmount();
		resetThreadStores();
		setup({
			agentStatus: "none",
			entries: ENTRIES,
			subagents: liveSub({ description: TITLE, task: LONG_TASK }),
		});
		expect(screen.getByRole("dialog").getAttribute("aria-label")).toBe(
			coldName,
		);
	});

	it("页头：状态头像、标题是 description；元信息行是类型 badge、等宽短名、所用 role 与模型短名", () => {
		setup({
			agentStatus: "ready",
			entries: ENTRIES,
			subagents: liveSub({
				id: "0-Scout",
				status: "started",
				description: TITLE,
				progress: {
					status: "running",
					modelRole: "smol",
					resolvedModel: "anthropic/claude-sonnet-4-5",
				},
			}),
		});
		const avatar = headerAvatar();
		expect(avatar).toHaveAttribute("data-state", "running");
		const header = screen.getByRole("dialog").querySelector("header");
		if (!header) throw new Error("对话框里没有页头");
		expect(
			within(header).getByRole("heading", { name: TITLE }),
		).toBeInTheDocument();
		const meta = within(header).getByTestId("subagent-meta");
		expect(within(meta).getByText("scout")).toBeInTheDocument();
		const short = within(meta).getByText("0-Scout");
		expect(short).toHaveClass("font-mono");
		expect(within(meta).getByText("smol")).toBeInTheDocument();
		const model = "anthropic/claude-sonnet-4-5";
		expect(
			within(meta).getByTitle(i18n.t("subagent.model", { model })),
		).toHaveTextContent(shortModelName("claude-sonnet-4-5", modelBrand(model)));
		// 状态由头像表示，不再有状态徽标与说明条
		expect(screen.queryByText("running")).toBeNull();
		expect(screen.queryByRole("status")).toBeNull();
	});

	it("嵌套子 agent 的短名是 id 的最后一段，完整 id 进悬停提示", () => {
		setup(
			{
				agentStatus: "none",
				entries: [],
				subagents: liveSub({ id: "FixTest1.Leaf2", agent: "task" }),
			},
			undefined,
			"FixTest1.Leaf2",
		);
		const meta = screen.getByTestId("subagent-meta");
		expect(within(meta).getByText("task")).toBeInTheDocument();
		expect(screen.getByRole("heading", { name: "Leaf2" })).toHaveAttribute(
			"title",
			"FixTest1.Leaf2",
		);
	});

	it("指定较早主会话的同名存档：只显示该文件的消息，不当作在线的同 id 子 agent 控制", async () => {
		setup(
			{
				agentStatus: "ready",
				entries: [text(1, SUB, "旧会话的消息"), text(2, SUB2, "新会话的消息")],
				subagents: liveSub({ status: "running" }),
			},
			SUB,
		);
		expect(await screen.findByText("旧会话的消息")).toBeInTheDocument();
		expect(screen.queryByText("新会话的消息")).toBeNull();
		expect(screen.queryByText("running")).toBeNull();
		expect(screen.queryByRole("status")).toBeNull();
		const avatar = headerAvatar();
		expect(avatar).toHaveAttribute("data-state", "archived");
		expect(avatar.getAttribute("title")).toContain("已保存的转录");
		expect(avatar).toHaveAttribute("title", i18n.t("subagent.archived"));
		for (const name of ["取消", "终止", "复活", "发送"])
			expect(screen.getByRole("button", { name })).toBeDisabled();
		expect(sentTypes()).toEqual(["get_subagents"]);
	});

	it("只给 id 时取当前（最晚）主会话的存档", async () => {
		setup({
			agentStatus: "none",
			entries: [text(1, SUB, "旧会话的消息"), text(2, SUB2, "新会话的消息")],
		});
		expect(await screen.findByText("新会话的消息")).toBeInTheDocument();
		expect(screen.queryByText("旧会话的消息")).toBeNull();
	});

	it("本地存档中的可见 advisor custom_message 渲染成顾问卡，display:false 隐藏注入不展示", async () => {
		setup({
			agentStatus: "none",
			entries: [
				text(1, SUB, "开始分析代码"),
				{
					seq: 2,
					file: SUB,
					entryId: "e2",
					type: "custom_message",
					payload: {
						type: "custom_message",
						customType: "mid-run-todo-nudge",
						display: false,
						content: "<system-reminder>不应展示的隐藏注入</system-reminder>",
					},
				},
				{
					seq: 3,
					file: SUB,
					entryId: "e3",
					type: "custom_message",
					payload: {
						type: "custom_message",
						customType: "advisor",
						display: true,
						content:
							'<advisory severity="concern" guidance="weigh">\n子 agent 漏检了空指针分支\n</advisory>',
						details: {
							notes: [
								{ severity: "concern", note: "子 agent 漏检了空指针分支" },
							],
						},
					},
				},
			],
		});
		expect(await screen.findByText("开始分析代码")).toBeInTheDocument();
		const row = screen.getByRole("button", {
			name: /子 agent 漏检了空指针分支/,
		});
		fireEvent.click(row);
		const card = await screen.findByTestId("advisor-card");
		expect(card.getAttribute("data-severity")).toBe("concern");
		expect(card).toHaveTextContent("子 agent 漏检了空指针分支");
		expect(screen.queryByText(/不应展示的隐藏注入/)).toBeNull();
		expect(sentTypes()).not.toContain("get_subagent_messages");
	});
});

describe("信息面板子 agent 列表", () => {
	it("正在跑的那一步只列一遍；读到的追加指示留在这一层里", async () => {
		const call = (id: string, i: string) => ({
			role: "assistant",
			content: [{ type: "toolCall", id, name: "bash", arguments: { i } }],
		});
		cmd.mockImplementation(async (_t, f) =>
			f.type === "get_subagent_messages"
				? {
						messages: [
							{ role: "user", content: "改重连" },
							call("c1", "读协议"),
							{ role: "toolResult", toolCallId: "c1", content: [] },
							{ role: "user", steering: true, content: "上限用 10 秒" },
							call("c2", "跑用例"),
						],
						nextByte: 10,
					}
				: { subagents: [] },
		);
		renderPanel({
			agentStatus: "ready",
			entries: [],
			snapshotReceived: true,
			subagents: liveSub({
				status: "started",
				progress: {
					status: "running",
					currentTool: "bash",
					currentToolIntent: "跑用例",
				},
			}),
		});
		fireEvent.click(screen.getByRole("button", { name: /scout/i }));
		const layer = await screen.findByTestId("subagent-layer");
		await vi.waitFor(() =>
			expect(within(layer).getByTestId("subagent-told")).toHaveTextContent(
				"上限用 10 秒",
			),
		);
		expect(within(layer).getAllByText("读协议")).toHaveLength(1);
		expect(within(layer).getAllByText("跑用例")).toHaveLength(1);
	});

	it("agent 离线、无实时与快照：列出已入库的子 agent（标签是持久化标题），点开即该存档的转录", async () => {
		renderPanel({ agentStatus: "none", entries: ENTRIES });
		expandSettled(1, /scout/i);
		const row = screen.getByRole("button", { name: /scout/i });
		expect(row).toHaveTextContent(TITLE);
		expect(row).not.toHaveTextContent("请逐条核对");
		fireEvent.click(row);
		const layer = screen.getByTestId("subagent-layer");
		expect(await within(layer).findByText("子 agent 的回答")).toBeVisible();
		expect(within(layer).queryByRole("button", { name: "停止" })).toBeNull();
		expect(cmd).not.toHaveBeenCalled();
		fireEvent.click(within(layer).getByRole("button", { name: "看完整过程" }));
		expect(uiStore.getState().dialog).toEqual({
			kind: "subagent",
			id: "0-Scout",
			file: SUB,
		});
	});

	it("热态（实时 description）与冷态（持久化标题）的行标签一致", () => {
		const cold = renderPanel({ agentStatus: "none", entries: ENTRIES });
		expandSettled(1, /scout/i);
		const coldText = screen.getByRole("button", { name: /scout/i }).textContent;
		cold.unmount();
		resetThreadStores();
		renderPanel({
			agentStatus: "none",
			entries: ENTRIES,
			subagents: liveSub({ description: TITLE, task: LONG_TASK }),
		});
		expandSettled(1, /scout/i);
		expect(screen.getByRole("button", { name: /scout/i }).textContent).toBe(
			coldText,
		);
	});

	it("实时子 agent 没有 description 时用其存档的持久化标题", () => {
		renderPanel({
			agentStatus: "none",
			entries: ENTRIES,
			subagents: liveSub({ task: LONG_TASK }),
		});
		expandSettled(1, /scout/i);
		const row = screen.getByRole("button", { name: /scout/i });
		expect(row).toHaveTextContent(TITLE);
		expect(row).not.toHaveTextContent("请逐条核对");
	});

	it("不同主会话的同名存档各占一行，分别打开各自的文件", async () => {
		renderPanel({
			agentStatus: "none",
			entries: [reply(1, SUB, "旧"), reply(2, SUB2, "新")],
		});
		expandSettled(2, /0-Scout/);
		const rows = screen.getAllByRole("button", { name: /0-Scout/ });
		expect(rows).toHaveLength(2);
		const layer = () => within(screen.getByTestId("subagent-layer"));
		fireEvent.click(rows[0] as HTMLElement);
		expect(await layer().findByText("旧")).toBeInTheDocument();
		fireEvent.click(layer().getByRole("button", { name: "返回" }));
		fireEvent.click(rows[1] as HTMLElement);
		expect(await layer().findByText("新")).toBeInTheDocument();
	});

	it("顾问转录不列为子 agent", () => {
		renderPanel({
			agentStatus: "none",
			entries: [
				text(1, `${ART}/__advisor.jsonl`, "主顾问"),
				text(2, `${ART}/0-Scout/__advisor.jsonl`, "子顾问"),
			],
		});
		expect(screen.queryByRole("button", { name: /advisor/ })).toBeNull();
	});

	it("在跑的点开能追加和停下，不离开对话", async () => {
		renderPanel({
			agentStatus: "ready",
			entries: ENTRIES,
			subagents: liveSub({ status: "started", description: TITLE }),
		});
		const row = screen.getByRole("button", { name: /scout/i });
		expect(within(row).getByRole("img")).toHaveAttribute(
			"data-state",
			"running",
		);
		fireEvent.click(row);
		const layer = within(screen.getByTestId("subagent-layer"));
		fireEvent.change(layer.getByRole("textbox"), {
			target: { value: "先看重连" },
		});
		fireEvent.click(layer.getByRole("button", { name: "发送" }));
		await vi.waitFor(() =>
			expect(cmd.mock.calls.map(([, f]) => f)).toContainEqual(
				expect.objectContaining({
					type: "steer_subagent",
					subagentId: "0-Scout",
					message: "先看重连",
				}),
			),
		);
		fireEvent.click(layer.getByRole("button", { name: "停止" }));
		expect(sentTypes()).toContain("cancel_subagent");
		expect(uiStore.getState().dialog).toBeNull();
	});

	it("只剩存档的行：头像是存档态，tooltip 说明只剩保存的转录", () => {
		renderPanel({ agentStatus: "none", entries: ENTRIES });
		expandSettled(1, /scout/i);
		const avatar = within(
			screen.getByRole("button", { name: /scout/i }),
		).getByRole("img");
		expect(avatar).toHaveAttribute("data-state", "archived");
		expect(avatar).toHaveAttribute("title", i18n.t("subagent.offline"));
	});
});

describe("子 agent 派发树", () => {
	/** 嵌套存档：子 agent 的会话在派发者会话去掉 `.jsonl` 的产物目录里。 */
	const WORKER = `${ART}/0-Scout/0-Scout.0-Worker.jsonl`;
	const LEAF = `${ART}/0-Scout/0-Scout.0-Worker/0-Scout.0-Worker.0-Leaf.jsonl`;
	const OTHER = `${ART}/1-Other.jsonl`;
	const NESTED: Entry[] = [
		entry(1, SUB, "session_init", { agent: "scout", task: "t" }),
		entry(2, WORKER, "session_init", { agent: "worker", task: "t" }),
		entry(3, LEAF, "session_init", { agent: "leaf", task: "t" }),
		entry(4, OTHER, "session_init", { agent: "other", task: "t" }),
	];
	const LIVE: Record<string, SubagentLive> = Object.fromEntries(
		[
			["0-Scout", "scout", undefined],
			["0-Scout.0-Worker", "worker", "0-Scout"],
			["0-Scout.0-Worker.0-Leaf", "leaf", "0-Scout.0-Worker"],
			["1-Other", "other", undefined],
		].map(([id, agent, parentSubagentId], index) => [
			id,
			{
				key: id as string,
				index,
				id,
				agent,
				parentSubagentId,
				status: "started",
				updatedAt: 0,
			},
		]),
	);

	/** 子 agent 卡片里每行：agent 名、嵌套深度，以及有没有连到上级的 L 形引导线。 */
	function panelRows(): [string, number, boolean][] {
		// closest 返回 Element；根节点的按钮最近的 <ul> 就是卡片的顶层列表
		const list = screen
			.getByRole("button", { name: /scout/i })
			.closest("ul") as HTMLElement;
		return within(list)
			.getAllByRole("listitem")
			.map((li) => {
				let depth = 0;
				for (let p = li.parentElement; p && p !== list; p = p.parentElement)
					if (p.tagName === "LI") depth++;
				// 引导线画在本行（li 的第一个子元素）里
				const elbow = li.firstElementChild?.querySelector(
					":scope > [data-guide=elbow]",
				);
				return [
					li.querySelector(".font-medium")?.textContent ?? "",
					depth,
					elbow != null,
				];
			});
	}

	function renderDialog(
		id: string,
		patch: Partial<ThreadViewState>,
		file?: string,
	) {
		getThreadStore(T).getState().patchLocal(patch);
		return render(
			<MemoryRouter>
				<QueryClientProvider client={new QueryClient()}>
					<SubagentDialog
						threadId={T}
						id={id}
						file={file}
						onClose={() => undefined}
					/>
				</QueryClientProvider>
			</MemoryRouter>,
		);
	}

	it("orb 冻结只剩存档：按存档路径推出层级，下级以引导线连到上级，摘要计数含所有层级", () => {
		renderPanel({ agentStatus: "none", entries: NESTED });
		// 按根收起：两棵根子树都已结束
		expandSettled(2, /scout/i);
		expect(panelRows()).toEqual([
			["0-Scout", 0, false],
			["0-Worker", 1, true],
			["0-Leaf", 2, true],
			["1-Other", 0, false],
		]);
		expect(screen.getByText("共 4 个")).toBeInTheDocument();
	});

	it("热态（实时帧的 parentSubagentId）与冷态得到同一棵树", () => {
		const cold = renderPanel({ agentStatus: "none", entries: NESTED });
		expandSettled(2, /scout/i);
		const coldRows = panelRows();
		cold.unmount();
		resetThreadStores();
		renderPanel({ agentStatus: "none", entries: [], subagents: LIVE });
		expect(panelRows()).toEqual(coldRows);
		expect(screen.getByText("4 个运行中")).toBeInTheDocument();
	});

	it("刷新后（get_subagents 快照）也是同一棵树", async () => {
		cmd.mockImplementation(async (_t: string, f: { type: string }) =>
			f.type === "get_subagents"
				? {
						subagents: Object.values(LIVE).map(
							({ id, agent, parentSubagentId }) => ({
								id,
								agent,
								parentSubagentId,
								index: 0,
								status: "running",
								lastUpdate: 0,
							}),
						),
					}
				: {},
		);
		renderPanel({ agentStatus: "ready", entries: [] });
		await screen.findByText("4 个运行中");
		expect(panelRows()).toEqual([
			["0-Scout", 0, false],
			["0-Worker", 1, true],
			["0-Leaf", 2, true],
			["1-Other", 0, false],
		]);
	});

	it("孙 agent 对话框显示上级，点开换成上级的对话框；上级列出直接下级，可点开", () => {
		const leaf = renderDialog("0-Scout.0-Worker.0-Leaf", {
			agentStatus: "none",
			entries: NESTED,
		});
		const nav = screen.getByRole("navigation", { name: "派发层级" });
		expect(nav).toHaveTextContent("上级");
		expect(nav).not.toHaveTextContent("下级");
		fireEvent.click(within(nav).getByRole("button", { name: /worker/i }));
		expect(uiStore.getState().dialog).toEqual({
			kind: "subagent",
			id: "0-Scout.0-Worker",
			file: WORKER,
		});
		leaf.unmount();

		renderDialog(
			"0-Scout.0-Worker",
			{ agentStatus: "none", entries: NESTED },
			WORKER,
		);
		const nav2 = screen.getByRole("navigation", { name: "派发层级" });
		expect(nav2).toHaveTextContent("下级 1 个");
		expect(
			within(nav2)
				.getAllByRole("button")
				.map((b) => b.querySelector(".font-medium")?.textContent),
		).toEqual(["0-Scout", "0-Leaf"]);
		fireEvent.click(within(nav2).getByRole("button", { name: /leaf/i }));
		expect(uiStore.getState().dialog).toEqual({
			kind: "subagent",
			id: "0-Scout.0-Worker.0-Leaf",
			file: LEAF,
		});
		fireEvent.click(within(nav2).getByRole("button", { name: /scout/i }));
		expect(uiStore.getState().dialog).toEqual({
			kind: "subagent",
			id: "0-Scout",
			file: SUB,
		});
	});

	it("在线时上级入口按 id 打开（交给对话框取实时状态与控制）", () => {
		renderDialog("0-Scout.0-Worker.0-Leaf", {
			agentStatus: "none",
			entries: [],
			subagents: LIVE,
		});
		const nav = screen.getByRole("navigation", { name: "派发层级" });
		fireEvent.click(within(nav).getByRole("button", { name: /worker/i }));
		expect(uiStore.getState().dialog).toEqual({
			kind: "subagent",
			id: "0-Scout.0-Worker",
		});
	});

	it("根上、没有下级的子 agent 不显示层级区", () => {
		renderDialog("1-Other", { agentStatus: "none", entries: NESTED });
		expect(screen.queryByRole("navigation", { name: "派发层级" })).toBeNull();
	});
});

describe("已结束子 agent 的自动收起", () => {
	/** 订阅快照：`agent.subagents` 里带着服务端保留的、早已结束的子 agent 帧（会经 reducer 重放）。 */
	function subscribeSnapshot() {
		getThreadStore(T)
			.getState()
			.apply([
				{
					type: "thread.snapshot",
					snapshot: {
						type: "thread.snapshot",
						threadId: T,
						thread: {
							id: T,
							title: "t",
							titleSource: "auto",
							state: "idle",
							stateChangedAt: 0,
							pinned: false,
							labels: [],
							unread: false,
							createdAt: 0,
							updatedAt: 0,
						},
						agent: {
							status: "ready",
							working: false,
							pendingUi: [],
							subagents: [
								{
									type: "subagent_lifecycle",
									payload: {
										id: "0-Scout",
										agent: "scout",
										index: 0,
										status: "completed",
									},
								},
							],
							live: [],
						},
						// agent 就绪的线程有 orb；没有 orb 时 agent 进程确定不在，get_subagents 快照作废
						orb: makeOrb("orb-subagent-dialog", [T], "ready"),
						lastSeq: 0,
						transcriptRev: 0,
						fullReplay: false,
					},
				},
			]);
	}

	/** `get_subagents` 快照：Core 记的最后更新时刻。 */
	function coreSnapshot(lastUpdate: number) {
		cmd.mockImplementation(async (_t: string, f: { type: string }) =>
			f.type === "get_subagents"
				? {
						subagents: [
							{
								id: "0-Scout",
								agent: "scout",
								index: 0,
								status: "completed",
								lastUpdate,
							},
						],
					}
				: {},
		);
	}

	function mountPanel() {
		render(
			<QueryClientProvider client={new QueryClient()}>
				<InfoPanel threadId={T} />
			</QueryClientProvider>,
		);
	}

	it("冷打开：快照重放的旧终态按 Core 时刻直接收起，不因重放时刻多列一分钟", async () => {
		coreSnapshot(Date.now() - 10 * 60_000);
		subscribeSnapshot();
		mountPanel();
		await waitFor(() => expect(sentTypes()).toContain("get_subagents"));
		await screen.findByRole("button", { name: "已结束 1 个" });
		expect(screen.queryByRole("button", { name: /scout/i })).toBeNull();
	});

	it("冷打开：刚在 Core 里结束（含复活后再结束）的照常列出", async () => {
		coreSnapshot(Date.now() - 1_000);
		subscribeSnapshot();
		mountPanel();
		await screen.findByRole("button", { name: /scout/i });
		expect(screen.queryByRole("button", { name: /^已结束/ })).toBeNull();
	});
});
