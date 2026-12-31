/**
 * 子 agent 整页：只渲染该子 agent 自己会话的转录（主会话同一套构建），输入坞发引导；agent 不可查询时只读。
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
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Entry, Thread } from "../api/client";
import { modelCatalogQuery } from "../api/model-catalog-queries";
import i18n from "../i18n";
import type * as AttachmentsLib from "../lib/attachments";
import type { Attachment } from "../lib/attachments";
import type * as ImagesLib from "../lib/images";
import type { PreparedImage } from "../lib/images";
import { makeOrb } from "../mock/fixtures";
import { clearKeptDrafts } from "../state/kept-drafts";
import { getThreadStore, indexStore, resetThreadStores } from "../state/stores";
import type { ThreadViewState } from "../state/thread-reducer";
import { uiStore } from "../state/ui";
import { SubagentPage } from "./SubagentPage";

const { cmd } = vi.hoisted(() => ({ cmd: vi.fn() }));
vi.mock("../realtime/socket", () => ({
	realtime: {
		cmd: (...args: unknown[]) => cmd(...args),
		subscribe: () => () => undefined,
		focus: () => undefined,
	},
	OmpCommandError: class extends Error {},
}));

const { upload, del, prepare } = vi.hoisted(() => ({
	upload: vi.fn(),
	del: vi.fn(),
	prepare: vi.fn(),
}));
vi.mock("../lib/attachments", async (orig) => ({
	...(await orig<typeof AttachmentsLib>()),
	uploadAttachment: upload,
	deleteAttachment: del,
	attachmentMaxBytes: () => 1 << 30,
	loadAttachmentLimits: () => undefined,
}));
vi.mock("../lib/images", async (orig) => ({
	...(await orig<typeof ImagesLib>()),
	prepareImage: prepare,
}));

function uploaded(id: string, name: string, size: number): Attachment {
	return {
		id,
		name,
		mime: "application/octet-stream",
		size,
		sha256: "0".repeat(64),
		createdAt: 0,
	};
}

const IMG: PreparedImage = {
	type: "image",
	data: "AAAA",
	mimeType: "image/webp",
	width: 1,
	height: 1,
} as PreparedImage;

const T = "T-subagent-page";
const ART = "2026-11-15T00-00-00_abc";
const SUB = `${ART}/0-Scout.jsonl`;

function entry(
	seq: number,
	file: string,
	type: string,
	payload: Record<string, unknown>,
	parentId?: string,
): Entry {
	return {
		seq,
		file,
		entryId: `e${seq}`,
		...(parentId ? { parentId } : {}),
		type,
		payload,
	};
}

const ENTRIES: Entry[] = [
	entry(1, `${ART}.jsonl`, "message", {
		message: { role: "user", content: "主线消息" },
	}),
	entry(2, SUB, "session_init", { agent: "scout", task: "任务", tools: [] }),
	entry(
		3,
		SUB,
		"message",
		{ message: { role: "user", content: "子 agent 的任务" } },
		"e2",
	),
	entry(
		4,
		SUB,
		"message",
		{
			message: {
				role: "assistant",
				content: [{ type: "text", text: "子 agent 的回答" }],
			},
		},
		"e3",
	),
	entry(5, SUB, "title_change", { title: "核对 foo", source: "auto" }, "e4"),
];

function setup(
	patch: Partial<ThreadViewState>,
	path = `/t/${T}/agent/0-Scout`,
) {
	getThreadStore(T)
		.getState()
		.patchLocal({ snapshotReceived: true, ...patch });
	const client = new QueryClient();
	client.setQueryData(modelCatalogQuery().queryKey, {
		models: [
			{ kind: "chat", provider: "p", id: "known", contextWindow: 200_000 },
		],
	});
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route
						path="/t/:threadId/agent/:subagentId"
						element={<SubagentPage />}
					/>
					<Route
						path="/assistant/b/:botId/t/:threadId/agent/:subagentId"
						element={<SubagentPage />}
					/>
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const steerBox = () =>
	screen.getByRole("textbox", { name: i18n.t("subagent.steer") });

beforeEach(() => {
	clearKeptDrafts();
	resetThreadStores();
	uiStore.getState().close();
	cmd.mockReset();
	cmd.mockResolvedValue({});
	upload.mockReset();
	del.mockReset();
	prepare.mockReset();
	// 虚拟列表按视口高度决定渲染哪些行；jsdom 没有布局
	vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(4000);
});

afterEach(() => {
	vi.restoreAllMocks();
	indexStore.getState().setAll([], 0);
});

describe("SubagentPage", () => {
	describe("页头回到线程与上级 agent 的链接落在所属线程页下", () => {
		const WORKER = `${ART}/0-Scout/0-Scout.0-Worker.jsonl`;
		const NESTED: Entry[] = [
			...ENTRIES,
			entry(6, WORKER, "session_init", { agent: "worker", tools: [] }),
		];
		const parentHref = () =>
			screen
				.getByTitle(i18n.t("subagent.parent"))
				.closest("a")
				?.getAttribute("href");
		const threadHref = () =>
			screen.getByTestId("subagent-thread").getAttribute("href");
		const fileQuery = `?file=${encodeURIComponent(SUB)}`;

		it("普通线程：/t/<id> 下", async () => {
			setup({ entries: NESTED }, `/t/${T}/agent/0-Scout.0-Worker`);
			expect(await screen.findByTestId("subagent-thread")).toBeInTheDocument();
			expect(threadHref()).toBe(`/t/${T}`);
			expect(parentHref()).toBe(`/t/${T}/agent/0-Scout${fileQuery}`);
		});

		it("Bot 线程：派出它的 Bot 下", async () => {
			indexStore.getState().setAll(
				[
					{
						id: T,
						title: "t",
						botOnly: true,
						originBotId: "bot_r",
					} as Thread,
				],
				1,
			);
			const base = `/assistant/b/bot_r/t/${T}`;
			setup({ entries: NESTED }, `${base}/agent/0-Scout.0-Worker`);
			expect(await screen.findByTestId("subagent-thread")).toBeInTheDocument();
			expect(threadHref()).toBe(base);
			expect(parentHref()).toBe(`${base}/agent/0-Scout${fileQuery}`);
		});
	});

	it("手机页头：第二行是所属线程，圆钮回到它；标题菜单里能停止、复活、终止", async () => {
		const width = window.innerWidth;
		window.innerWidth = 390;
		try {
			indexStore.getState().setAll([{ id: T, title: "修重连" } as Thread], 1);
			setup({ agentStatus: "ready", entries: ENTRIES });
			const title = await screen.findByTestId("subagent-title");
			expect(title).toHaveTextContent("修重连");
			expect(
				screen.getByRole("link", { name: "回到所属线程" }),
			).toHaveAttribute("href", `/t/${T}`);
			fireEvent.click(title);
			const menu = screen.getByTestId("title-menu");
			fireEvent.click(within(menu).getByRole("menuitem", { name: "复活" }));
			await waitFor(() =>
				expect(cmd.mock.calls.map((c) => c[1])).toContainEqual({
					type: "revive_subagent",
					agentId: "0-Scout",
				}),
			);
		} finally {
			window.innerWidth = width;
		}
	});

	it("记录读取失败：说明没能读取并给重试，不说「还没有消息」；重试成功后显示内容", async () => {
		let fail = true;
		cmd.mockImplementation(async (_t: string, f: { type: string }) => {
			if (f.type !== "get_subagent_messages") return {};
			if (fail) throw new Error("read transcript: i/o timeout");
			return {
				sessionFile: "x.jsonl",
				nextByte: 1,
				messages: [
					{
						role: "assistant",
						content: [{ type: "text", text: "取到了" }],
					},
				],
			};
		});
		setup({ agentStatus: "ready", entries: ENTRIES.slice(0, 1) });
		expect(
			await screen.findByText("没能读取这个子 agent 的记录"),
		).toBeInTheDocument();
		expect(screen.queryByText("还没有消息")).toBeNull();
		fail = false;
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		expect(await screen.findByText("取到了")).toBeInTheDocument();
	});

	it("只显示该子 agent 会话的转录，页头是它的标题；Enter 发引导并清空输入", async () => {
		setup({ agentStatus: "ready", entries: ENTRIES });
		expect(await screen.findByText("子 agent 的回答")).toBeInTheDocument();
		expect(screen.getByText("子 agent 的任务")).toBeInTheDocument();
		expect(screen.queryByText("主线消息")).toBeNull();
		expect(
			screen.getByRole("heading", { name: "核对 foo" }),
		).toBeInTheDocument();

		const box = steerBox();
		fireEvent.change(box, { target: { value: "  再看看 bar  " } });
		fireEvent.keyDown(box, { key: "Enter" });
		await vi.waitFor(() =>
			expect(
				cmd.mock.calls.find(([, f]) => f?.type === "steer_subagent")?.[1],
			).toEqual({
				type: "steer_subagent",
				subagentId: "0-Scout",
				message: "再看看 bar",
			}),
		);
		await vi.waitFor(() => expect(box).toHaveValue(""));
	});

	it("回执未到：连按 Enter 只发一次；期间接着写的留下，发出的那段去掉，再发不会把前一条又发一次", async () => {
		setup({ agentStatus: "ready", entries: ENTRIES });
		// web 的 lib 目标没有 Promise.withResolvers
		let resolveAck: (v: unknown) => void = () => undefined;
		const ack = new Promise((resolve) => {
			resolveAck = resolve;
		});
		cmd.mockImplementation((_t: string, frame: { type: string }) =>
			frame.type === "steer_subagent" ? ack : Promise.resolve({}),
		);
		const steers = () =>
			cmd.mock.calls.filter(([, frame]) => frame?.type === "steer_subagent");
		const box = steerBox();
		fireEvent.change(box, { target: { value: "先看 hub.go" } });
		fireEvent.keyDown(box, { key: "Enter" });
		fireEvent.keyDown(box, { key: "Enter" });
		expect(steers()).toHaveLength(1);
		expect(
			screen.getByRole("button", { name: i18n.t("common.send") }),
		).toBeDisabled();

		fireEvent.change(box, { target: { value: "先看 hub.go，再看 socket.ts" } });
		await act(async () => {
			resolveAck({});
			await ack;
		});
		expect(box).toHaveValue("，再看 socket.ts");
		expect(steers()).toHaveLength(1);
		expect(
			screen.getByRole("button", { name: i18n.t("common.send") }),
		).toBeEnabled();
	});

	it("引导失败：输入保留，错误显示在输入坞", async () => {
		setup({ agentStatus: "ready", entries: ENTRIES });
		cmd.mockImplementation((_t: string, frame: { type: string }) =>
			frame.type === "steer_subagent"
				? Promise.reject(new Error("subagent gone"))
				: Promise.resolve({}),
		);
		const box = steerBox();
		fireEvent.change(box, { target: { value: "继续" } });
		fireEvent.keyDown(box, { key: "Enter" });
		expect(await screen.findByRole("alert")).toHaveTextContent("subagent gone");
		expect(box).toHaveValue("继续");
	});

	it("粘贴的图片与文件随引导发出：图片内联、文件以附件 id 交给控制面；发出后附件条清空且不删除上传", async () => {
		setup({ agentStatus: "ready", entries: ENTRIES });
		prepare.mockResolvedValue(IMG);
		upload.mockImplementation(async (file: File) =>
			file.name === "run.log"
				? uploaded("att_log", "run.log", 7)
				: uploaded("att_img", "shot.png", 5),
		);
		const box = steerBox();
		fireEvent.paste(box, {
			clipboardData: {
				files: [
					new File(["img"], "shot.png", { type: "image/png" }),
					new File(["log"], "run.log", { type: "text/plain" }),
				],
			},
		});
		const send = screen.getByRole("button", { name: i18n.t("common.send") });
		// 只有附件、没有文字也能发，但要等上传完
		await vi.waitFor(() => expect(send).toBeEnabled());
		fireEvent.click(send);
		await vi.waitFor(() =>
			expect(cmd).toHaveBeenCalledWith(
				T,
				{
					type: "steer_subagent",
					subagentId: "0-Scout",
					message: "",
					images: [
						{
							type: "image",
							data: "AAAA",
							mimeType: "image/webp",
							orynRef: "att_img",
						},
					],
					orynAttachments: ["att_img", "att_log"],
				},
				expect.any(Number),
			),
		);
		await vi.waitFor(() => expect(screen.queryByText("run.log")).toBeNull());
		expect(del).not.toHaveBeenCalled();
	});

	it("放大编辑时草稿跟着走，粘贴的附件显示在编辑层里", async () => {
		setup({ agentStatus: "ready", entries: ENTRIES });
		fireEvent.change(steerBox(), { target: { value: "看这张图" } });
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("composerExpand.open") }),
		);
		const layer = await screen.findByTestId("composer-expanded");
		const box = within(layer).getByRole("textbox");
		expect(box).toHaveValue("看这张图");
		upload.mockRejectedValue(new Error("断网了"));
		fireEvent.paste(box, {
			clipboardData: {
				files: [new File(["x"], "报告.pdf", { type: "application/pdf" })],
			},
		});
		expect(await within(layer).findByText("报告.pdf")).toBeInTheDocument();
	});

	it("运行中：正在用的工具写在正文末尾，输入框下面的状态行只有状态与用时；输入框上面没有别的行", async () => {
		setup({
			agentStatus: "ready",
			entries: ENTRIES,
			subagents: {
				"0-Scout": {
					key: "0-Scout",
					index: 0,
					id: "0-Scout",
					status: "started",
					startedAt: Date.now() - 65_000,
					progress: { currentTool: "grep", currentToolIntent: "找重连入口" },
				},
			},
		});
		const working = await screen.findByTestId("subagent-working");
		expect(working).toHaveTextContent("找重连入口");
		const tray = screen.getByTestId("dock-tray");
		expect(tray).not.toContainElement(working);
		expect(tray).not.toHaveTextContent("找重连入口");
		const footer = within(tray).getByTestId("composer-footer");
		expect(footer).toHaveTextContent(i18n.t("subagent.state.running"));
		expect(footer).toHaveTextContent(/1:0\d|1\s*(m|分)/);
	});

	it("从 get_subagents 恢复的圆环同时标明占用比例和压缩位置", async () => {
		cmd.mockImplementation(async (_threadId, frame) =>
			frame.type === "get_subagents"
				? {
						subagents: [
							{
								id: "0-Scout",
								status: "running",
								progress: { contextTokens: 80_000, resolvedModel: "p/known" },
								compactionBoundaries: {
									thresholdPercent: 88,
									speculationPercent: null,
								},
							},
						],
					}
				: {},
		);
		setup({
			agentStatus: "ready",
			orb: makeOrb("orb-subagent", [T]),
			entries: ENTRIES,
		});
		const tray = await screen.findByTestId("dock-tray");
		const footer = within(tray).getByTestId("composer-footer");
		const ring = await within(footer).findByRole("img", { name: /88%/ });
		expect(ring).toHaveAccessibleName(/40%/);
		expect(within(footer).getByTestId("subagent-context")).toHaveAttribute(
			"title",
			ring.getAttribute("aria-label"),
		);
	});

	it("agent 不可查询：只读，输入坞禁用并说明原因，不发任何命令", async () => {
		setup({ agentStatus: "none", entries: ENTRIES });
		expect(await screen.findByText("子 agent 的回答")).toBeInTheDocument();
		expect(
			within(screen.getByTestId("dock-tray")).getByRole("status"),
		).toHaveTextContent(i18n.t("subagent.offline"));
		expect(steerBox()).toBeDisabled();
		expect(
			screen.getByRole("button", { name: i18n.t("common.send") }),
		).toBeDisabled();
		expect(cmd).not.toHaveBeenCalled();
	});

	it("发出去、还没读到的插话列在输入坞上，读到后不再列；里面的图之后打了码时说明收不回来", async () => {
		const steer = (key: string, message: string, redacted = false) => ({
			key,
			message,
			images: redacted ? 1 : 0,
			createdAt: 1,
			redacted,
		});
		vi.spyOn(globalThis, "fetch").mockImplementation(async (req) =>
			String(req instanceof Request ? req.url : req).endsWith(
				"/subagents/0-Scout/steers",
			)
				? Response.json({
						steers: [
							steer("a", "子 agent 的任务"),
							steer("b", "看这张图", true),
							steer("c", "看这张图"),
						],
					})
				: Response.json({}, { status: 404 }),
		);
		setup({
			agentStatus: "ready",
			entries: ENTRIES,
			subagents: { "0-Scout": { id: "0-Scout", status: "started" } as never },
		});
		const list = await screen.findByTestId("subagent-steers");
		const rows = within(list).getAllByRole("listitem");
		expect(rows).toHaveLength(2);
		expect(rows[0]).toHaveTextContent("看这张图");
		expect(rows[0]).toHaveTextContent(i18n.t("subagent.unreadRedacted"));
		expect(rows[1]).not.toHaveTextContent(i18n.t("subagent.unreadRedacted"));
		expect(within(list).queryByText("子 agent 的任务")).toBeNull();
	});

	it("没读到就结束了的插话不会悄悄消失：说明没有读到，可以放回输入框或丢弃", async () => {
		const calls: string[] = [];
		let open = ["看这张图", "/review 一下"];
		vi.spyOn(globalThis, "fetch").mockImplementation(async (req) => {
			const r = req as Request;
			if (r.method === "DELETE") {
				calls.push(r.url.split("/steers/")[1] ?? "");
				open = open.slice(1);
				return new Response(null, { status: 204 });
			}
			return r.url.endsWith("/subagents/0-Scout/steers")
				? Response.json({
						steers: ["子 agent 的任务", ...open].map((message) => ({
							key: `k-${message.length}`,
							message,
							images: 0,
							createdAt: 1,
							redacted: message === "看这张图",
						})),
					})
				: Response.json({}, { status: 404 });
		});
		setup({
			agentStatus: "ready",
			entries: ENTRIES,
			subagents: { "0-Scout": { id: "0-Scout", status: "aborted" } as never },
		});
		const list = await screen.findByTestId("subagent-steers");
		const rows = within(list).getAllByRole("listitem");
		expect(rows).toHaveLength(2);
		expect(rows[0]).toHaveTextContent(i18n.t("subagent.notRead"));
		expect(rows[0]).toHaveTextContent(i18n.t("subagent.notReadRedacted"));
		// 命令展开之后才进转录，对不上原文，不能断言没读到
		expect(rows[1]).toHaveTextContent(i18n.t("subagent.notFound"));
		const press = async (name: string) =>
			fireEvent.click(
				(await screen.findAllByRole("button", { name }))[0] as HTMLElement,
			);
		await press(i18n.t("subagent.steerRestore"));
		await waitFor(() =>
			expect(within(list).getAllByRole("listitem")).toHaveLength(1),
		);
		await press(i18n.t("subagent.steerDiscard"));
		await waitFor(() =>
			expect(screen.queryByTestId("subagent-steers")).toBeNull(),
		);
		expect(calls).toEqual(["k-4?restore=true", "k-10?restore=false"]);
	});
});
