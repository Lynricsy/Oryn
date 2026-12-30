/** 回合结束后主人看到的东西：成果直接可见、恢复了的失败不再报红、发出去的文件点得开。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { qk } from "../../api/queries";
import { makeOrb } from "../../mock/fixtures";
import type { JsonRecord } from "../../state/message-builder";
import { dropThreadStore, getThreadStore } from "../../state/stores";
import type { TranscriptItem } from "../../state/transcript";
import { TranscriptContext, type TranscriptContextValue } from "./context";
import { AttachmentChips } from "./MessageView";
import { Transcript } from "./Transcript";

afterEach(() => vi.restoreAllMocks());

const PNG = "iVBORw0KGgo=";
const row = (seq: number, message: JsonRecord): TranscriptItem => ({
	kind: "message",
	key: `e${seq}`,
	seq,
	entryId: `E${seq}`,
	message,
	live: false,
});
const user = row(1, {
	role: "user",
	timestamp: 0,
	content: [{ type: "text", text: "画一张图" }],
});
const agent = (seq: number, content: unknown[], extra: JsonRecord = {}) =>
	row(seq, { role: "assistant", timestamp: seq, content, ...extra });
const text = (t: string) => [{ type: "text", text: t }];
const call = (id: string, name: string, args: JsonRecord = {}) => ({
	type: "toolCall",
	id,
	name,
	arguments: args,
});
const result = (
	details: JsonRecord,
	images = 0,
	isError = false,
): JsonRecord => ({
	role: "toolResult",
	content: [
		{ type: "text", text: "ok" },
		...Array.from({ length: images }, () => ({
			type: "image",
			data: PNG,
			mimeType: "image/png",
		})),
	],
	details,
	isError,
});

function mount(
	items: TranscriptItem[],
	results: Record<string, JsonRecord> = {},
	extra: Partial<TranscriptContextValue> = {},
) {
	vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(4000);
	vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(800);
	const client = new QueryClient({
		defaultOptions: {
			queries: { retry: false, staleTime: Number.POSITIVE_INFINITY },
		},
	});
	for (const key of [qk.agentIdentity, qk.userIdentity, qk.gitIdentity])
		client.setQueryData(key, {});
	const ctx: TranscriptContextValue = {
		threadId: "T-results",
		toolResults: new Map(Object.entries(results)),
		liveTools: {},
		subagents: {},
		openSubagent: () => {},
		forkFrom: () => {},
		rewindTo: () => {},
		labelEntry: () => {},
		...extra,
	};
	return render(
		<QueryClientProvider client={client}>
			<TranscriptContext.Provider value={ctx}>
				<Transcript items={items} />
			</TranscriptContext.Provider>
		</QueryClientProvider>,
	).container;
}

describe("回合结束后的图与录屏", () => {
	it("生成的图与录屏不用点就看得到，过程里的截图在折叠行下排成小图", () => {
		const box = mount(
			[
				user,
				agent(2, [
					call("shot", "browser", { action: "run" }),
					call("img", "generate_image", { subject: "猫" }),
					call("start", "desktop_record", { action: "start" }),
					call("stop", "desktop_record", { action: "stop" }),
				]),
				agent(3, text("画好了"), { stopReason: "stop" }),
			],
			{
				shot: result({}, 2),
				img: result({}, 1),
				start: result({}),
				stop: result({ path: "/home/user/a.mp4", bytes: 9, durationMs: 9 }),
			},
		);
		const card = (id: string) =>
			box.querySelector(`[data-tool-call-id="${id}"]`);
		expect(card("img")?.querySelector("img.tv-img")).not.toBeNull();
		// 录像卡片直接放在回复里，不套工具卡
		expect(
			card("stop")?.querySelector('[data-testid="recording-card"]'),
		).not.toBeNull();
		expect(card("stop")?.querySelector(".tv-card")).toBeNull();
		expect(card("start")).toBeNull();
		expect(card("shot")).toBeNull();
		expect(
			screen.getByTestId("fold-images").querySelectorAll("img"),
		).toHaveLength(2);
	});

	it("eval 只保留有产物的媒体调用：生成图不重排小图，普通绘图、查模型、失败和只含代码的不算", () => {
		const threadId = "T-eval-media";
		getThreadStore(threadId).setState({
			orb: makeOrb("orb-media", [threadId]),
		});
		const code = 'await media.image.gen("cat")';
		const event = { op: "media", detail: 'media.image.gen("cat")' };
		const cells = (statusEvents: JsonRecord[]) => [
			{ index: 0, status: "complete", code, output: "", statusEvents },
		];
		const box = mount(
			[
				user,
				agent(2, [
					call("img", "eval", { code }),
					call("files", "eval", { code: "await render()" }),
					call("plot", "eval", { code }),
					call("models", "eval"),
					call("failed", "eval"),
					call("empty", "eval"),
				]),
				agent(3, text("做好了"), { stopReason: "stop" }),
			],
			{
				img: result({ cells: cells([event]) }, 1),
				files: result({
					cells: cells([]),
					mediaPaths: ["/tmp/voice.wav", "/tmp/clip.mp4"],
				}),
				plot: result({ cells: cells([]) }, 1),
				models: result(
					{ cells: cells([{ op: "media", detail: "media.job.models()" }]) },
					1,
				),
				failed: result(
					{ cells: cells([{ op: "media", error: "offline" }]) },
					1,
				),
				empty: result({ cells: cells([event]) }),
			},
			{ threadId },
		);
		dropThreadStore(threadId);
		const card = (id: string) =>
			box.querySelector(`[data-tool-call-id="${id}"]`);
		expect(card("img")?.querySelector("img.tv-img")).toBeInTheDocument();
		expect(card("files")?.querySelector("audio")).toBeInTheDocument();
		expect(card("files")?.querySelector("video")).toBeInTheDocument();
		for (const id of ["plot", "models", "failed", "empty"])
			expect(card(id)).toBeNull();
		expect(
			screen.getByTestId("fold-images").querySelectorAll("img"),
		).toHaveLength(3);
	});

	it("后台 eval 的图片在 async-result 里，回合结束后仍能看到", () => {
		const box = mount(
			[
				user,
				agent(2, [call("bg", "eval")]),
				row(3, {
					role: "custom",
					customType: "async-result",
					details: {
						jobs: [{ jobId: "bg_1", type: "eval", status: "completed" }],
					},
					content: [
						{ type: "text", text: "done" },
						{ type: "image", data: PNG, mimeType: "image/png" },
					],
				}),
				agent(4, text("画好了"), { stopReason: "stop" }),
			],
			{
				bg: result({
					async: { type: "eval", jobId: "bg_1", state: "running" },
				}),
			},
		);
		expect(box.querySelector("img[src^='data:image/png']")).toBeInTheDocument();
	});

	it("分享页：录像从公开的快照地址播放，标题取自 agent 填的参数", () => {
		const items = [
			user,
			agent(2, [
				call("stop", "desktop_record", {
					action: "stop",
					title: "登录流程",
					summary: "输入密码后进入首页。",
				}),
			]),
			agent(3, text("录好了"), { stopReason: "stop" }),
		];
		const sha = "a".repeat(64);
		const path = "/home/user/recordings/a.mp4";
		mount(
			items,
			{ stop: result({ path }) },
			{
				readOnly: true,
				toolEmbeds: new Map([
					["stop", [{ target: path, sha256: sha, size: 9, mime: "video/mp4" }]],
				]),
			},
		);
		expect(screen.getByLabelText("登录流程")).toHaveAttribute(
			"src",
			expect.stringContaining(sha),
		);
		expect(screen.getByText("输入密码后进入首页。")).toBeInTheDocument();
	});

	it("混合脚本里录的屏仍放进回复，脚本留作收起的卡片；脚本后面失败也不影响，停止失败的不算", () => {
		const stop = (exitCode: number, path: string, title: string) => ({
			tool: "desktop_record",
			mode: "execute",
			exitCode,
			args: { action: "stop", title, summary: "说明" },
			inner: { path },
		});
		const items = [
			user,
			agent(2, [
				call("mix", "bash", {
					command: "desktop_record stop --title 登录; echo done",
				}),
				call("bad", "bash", { command: "desktop_record stop; false" }),
				call("none", "bash", { command: "desktop_record stop; echo x" }),
			]),
			agent(3, text("录好了"), { stopReason: "stop" }),
		];
		const box = mount(
			items,
			{
				mix: result({ toolCommands: [stop(0, "/r/a.mp4", "登录")] }),
				bad: result({ toolCommands: [stop(0, "/r/b.mp4", "退出")] }, 0, true),
				none: result({ toolCommands: [stop(1, "/r/c.mp4", "没录上")] }),
			},
			{
				toolEmbeds: new Map([
					[
						"mix",
						[
							{
								target: "/r/a.mp4",
								sha256: "a".repeat(64),
								size: 9,
								mime: "video/mp4",
							},
						],
					],
				]),
			},
		);
		const row = (id: string) =>
			box.querySelector(`[data-tool-call-id="${id}"]`);
		expect(screen.getByLabelText("登录")).toHaveAttribute(
			"src",
			expect.stringContaining("a".repeat(64)),
		);
		// 录像不在脚本的卡片里，脚本卡片是收起的
		expect(screen.getByLabelText("登录").closest(".tv-card")).toBeNull();
		expect(row("mix")?.querySelector(".tv-card")).not.toBeNull();
		expect(row("mix")?.querySelector('[aria-expanded="true"]')).toBeNull();
		expect(row("bad")).toHaveTextContent("退出");
		expect(row("none")).toBeNull();
	});

	it("经 bash 工具命令生成的图同样；失败的生成不展开", () => {
		const command = 'generate_image --subject "猫"';
		const details = (exitCode: number) => ({
			toolCommands: [
				{
					tool: "generate_image",
					mode: "execute",
					exitCode,
					args: { subject: "猫" },
					inner: {},
				},
			],
		});
		const items = [
			user,
			agent(2, [call("img", "bash", { command })]),
			agent(3, text("画好了"), { stopReason: "stop" }),
		];
		const good = mount(items, { img: result(details(0), 1) });
		expect(
			good.querySelector('[data-tool-call-id="img"] img.tv-img'),
		).not.toBeNull();
		const bad = mount(items, { img: result(details(1), 0, true) });
		expect(bad.querySelector('[data-tool-call-id="img"]')).toBeNull();
	});
});

describe("自动重试", () => {
	const failed = (seq: number) =>
		agent(seq, [], {
			stopReason: "error",
			errorMessage: "429 Too Many Requests",
		});

	it("恢复后没有红色报错，只有一行说明，点开看原文", () => {
		const box = mount([
			user,
			failed(2),
			failed(3),
			failed(4),
			agent(5, text("重试成功后的回答"), { stopReason: "stop" }),
		]);
		expect(screen.queryByText(/出错/)).toBeNull();
		const line = screen.getByRole("button", {
			name: "模型限流 3 次，已自动恢复",
		});
		expect(box.textContent).not.toContain("Too Many Requests");
		fireEvent.click(line);
		expect(box.textContent).toContain("429 Too Many Requests");
	});

	it("一直失败时只有一条报错，写明原因、次数与原文", () => {
		const box = mount([user, failed(2), failed(3)]);
		expect(screen.getAllByText("模型限流")).toHaveLength(1);
		expect(box.textContent).toContain("已连续失败 2 次");
		expect(box.textContent).toContain("429 Too Many Requests");
	});
});

describe("引用的文件与发给助手的附件", () => {
	it("引用的文件能点开；图片直接显示；没读给 agent 的写明原因", () => {
		const box = mount([
			row(1, {
				role: "fileMention",
				files: [
					{ path: "/repo/src/a.ts", content: "x" },
					{ path: "/repo/big.log", content: "", skippedReason: "tooLarge" },
					{
						path: "/repo/b.png",
						content: "",
						image: { type: "image", data: PNG, mimeType: "image/png" },
					},
				],
			}),
		]);
		expect(
			screen.getByRole("button", { name: /src\/a\.ts/ }),
		).toBeInTheDocument();
		expect(box.textContent).toContain("文件太大，内容没有发给 agent");
		expect(box.querySelectorAll("img")).toHaveLength(1);
	});

	it("引用的录音能播放", () => {
		mount([
			row(1, {
				role: "fileMention",
				files: [
					{
						path: "/repo/talk.mp3",
						content: "Audio: talk.mp3",
						audio: { type: "audio", data: "AAAA", mimeType: "audio/mpeg" },
					},
				],
			}),
		]);
		expect(screen.getByTestId("tts-audio")).toBeInTheDocument();
	});

	it("发出去的视频点开在预览框里播放，不直接下载", async () => {
		const id = `att_${"B".repeat(26)}`;
		render(
			<AttachmentChips
				attachments={[
					{
						id,
						name: "demo.mp4",
						path: `/files/${id}/demo.mp4`,
						mime: "video/mp4",
						size: 2048,
					},
				]}
			/>,
		);
		fireEvent.click(screen.getByRole("button", { name: /demo\.mp4/ }));
		const dialog = await screen.findByRole("dialog");
		await waitFor(() =>
			expect(dialog.querySelector("video")?.getAttribute("src")).toContain(id),
		);
		expect(dialog.querySelector("a[download]")).not.toBeNull();
	});

	it("上传的 SVG（类型被认成文本）取回清洗后显示缩略图", async () => {
		vi.spyOn(globalThis, "fetch").mockResolvedValue(
			new Response(
				'<svg xmlns="http://www.w3.org/2000/svg"><script>1</script><circle r="4"/></svg>',
			),
		);
		const { container } = render(
			<AttachmentChips
				attachments={[
					{
						id: `att_${"A".repeat(26)}`,
						name: "logo.svg",
						path: "/files/logo.svg",
						mime: "text/plain",
						size: 9,
					},
				]}
			/>,
		);
		await waitFor(() =>
			expect(container.querySelector("img")?.src).toMatch(
				/^data:image\/svg\+xml.*circle/,
			),
		);
		expect(container.querySelector("img")?.src).not.toContain("script");
	});

	it("文件库里的图片有缩略图、点开进看图器，别的文件能下载；取不到缩略图时仍能下载", () => {
		const id = (c: string) => `afl_${c.repeat(26)}`;
		const { container } = render(
			<AttachmentChips
				attachments={[
					{
						id: null,
						fileId: id("A"),
						name: "库里的图.png",
						path: "/files/a/库里的图.png",
						mime: "image/png",
						size: 9,
					},
					{
						id: null,
						fileId: id("B"),
						name: "报告.pdf",
						path: "/files/b/报告.pdf",
						mime: "application/pdf",
						size: 9,
					},
				]}
			/>,
		);
		const thumb = container.querySelector("img") as HTMLImageElement;
		expect(thumb).toHaveAttribute(
			"src",
			`/api/v1/assistant/files/${id("A")}/content?inline=true`,
		);
		expect(screen.getByRole("link")).toHaveAttribute(
			"href",
			`/api/v1/assistant/files/${id("B")}/content`,
		);
		fireEvent.error(thumb);
		expect(container.querySelector("img")).toBeNull();
		expect(screen.getAllByRole("link")).toHaveLength(2);
	});
});

describe("主人自己运行的命令与上下文压缩", () => {
	it("多行命令与 Python 全文可见、可复制；失败时看得到结尾的错误，画出的图直接显示", () => {
		const output = [
			...Array.from({ length: 60 }, (_, i) => `line ${i}`),
			"fatal: 不是仓库",
		].join("\n");
		const box = mount([
			row(1, {
				role: "bashExecution",
				command: "cd web\nbun install\nbun run check",
				output,
				exitCode: 1,
				truncated: true,
				images: [{ type: "image", data: PNG, mimeType: "image/png" }],
			}),
			row(2, { role: "pythonExecution", code: "import os\nprint(os.name)" }),
		]);
		expect(box.textContent).toContain("bun run check");
		expect(box.textContent).toContain("print(os.name)");
		expect(box.textContent).toContain("fatal: 不是仓库");
		expect(box.textContent).toContain("输出已截断");
		expect(box.querySelectorAll("img.tv-img")).toHaveLength(1);
		expect(screen.getAllByRole("button", { name: "复制命令" })).toHaveLength(2);
		expect(
			screen.getByRole("button", { name: "复制输出" }),
		).toBeInTheDocument();
	});

	it("「上下文已压缩」展开看到留下的全文", () => {
		const box = mount([
			row(1, {
				role: "compactionSummary",
				summary: "## 目标\n重构重连",
				shortSummary: "Imported Codex compaction",
			}),
		]);
		fireEvent.click(screen.getByRole("button", { name: /上下文已压缩/ }));
		expect(box.textContent).toContain("重构重连");
	});
});
