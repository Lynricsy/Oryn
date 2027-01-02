import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ToolView } from "../ToolView";
import type { ToolResultLike } from "../types";

afterEach(() => vi.restoreAllMocks());

/**
 * 以 `write xd://<tool>` 派发完成的形式渲染一个设备卡片。参数校验通过后内层工具出错时
 * Core 同样带着 `xdev.args`（只是没有 inner），所以出错样例也走真实工具的渲染器。
 */
function renderDevice(
	tool: string,
	args: Record<string, unknown>,
	result?: { text: string; inner?: unknown; isError?: boolean },
	opts: { open?: boolean; running?: boolean } = {},
) {
	const res: ToolResultLike | undefined = result && {
		content: [{ type: "text", text: result.text }],
		details: { xdev: { tool, mode: "execute", args, inner: result.inner } },
		isError: result.isError,
	};
	return render(
		<ToolView
			name="write"
			args={{ path: `xd://${tool}`, content: JSON.stringify(args) }}
			result={res}
			running={opts.running}
			defaultOpen={opts.open}
		/>,
	);
}

const sum = (c: HTMLElement) => c.querySelector(".sp-obj");
const meta = (c: HTMLElement) => c.querySelector(".sp-read");
const body = (c: HTMLElement) => c.querySelector(".tv-body");

describe("checkpoint / rewind 卡片", () => {
	it("checkpoint 摘要给出调查目标，展开体给目标全文与开始时间", () => {
		const goal = "弄清重连为什么丢消息";
		const { container } = renderDevice(
			"checkpoint",
			{ goal },
			{
				text: `Checkpoint: ${goal}\nFinish exploration and formulate findings.`,
				inner: { goal, startedAt: "2026-11-15T08:30:00.000Z" },
			},
			{ open: true },
		);
		expect(sum(container)).toHaveTextContent(goal);
		// 头部摘要会被窄屏截断：短目标也在展开体里给出全文
		expect(body(container)?.querySelector(".tv-flag-text")).toHaveTextContent(
			goal,
		);
		expect(body(container)).toHaveTextContent("检查点已设立");
		// 工具的固定提示语不重复展示
		expect(body(container)).not.toHaveTextContent("Finish exploration");
	});

	it("checkpoint 的长目标在展开体给出全文", () => {
		const goal = `${"弄清重连为什么丢消息，".repeat(8)}并确认服务端重放边界`;
		const { container } = renderDevice(
			"checkpoint",
			{ goal },
			{ text: "Checkpoint", inner: { goal, startedAt: "x" } },
			{ open: true },
		);
		expect(body(container)?.querySelector(".tv-flag-text")).toHaveTextContent(
			"并确认服务端重放边界",
		);
	});

	it("rewind 成功时标「已回退」，展开体按 Markdown 渲染报告", () => {
		const report = "## 结论\n\n重连时 **afterSeq** 没带上。";
		const { container } = renderDevice(
			"rewind",
			{ report },
			{
				text: "Rewind requested.\nReport captured for context replacement.",
				inner: { report, rewound: true },
			},
			{ open: true },
		);
		expect(meta(container)?.querySelector(".tv-meta-ok")).toHaveTextContent(
			"已回退",
		);
		// 摘要跳过标题、去掉 Markdown 记号
		expect(sum(container)).toHaveTextContent("重连时 afterSeq 没带上。");
		expect(screen.getByRole("heading", { name: "结论" })).toBeInTheDocument();
		expect(body(container)?.querySelector("strong")).toHaveTextContent(
			"afterSeq",
		);
	});

	it("rewind 出错时不标已回退，展开体给出错误文本", () => {
		const { container } = renderDevice(
			"rewind",
			{ report: "无" },
			{
				text: "No active checkpoint. Create a checkpoint before calling rewind.",
				isError: true,
			},
			{ open: true },
		);
		expect(sum(container)?.querySelector(".tv-badge--ok")).toBeNull();
		expect(body(container)).toHaveTextContent("No active checkpoint");
	});
});

describe("memory_edit 卡片", () => {
	it("update：摘要给操作、记忆 id 与新内容，读数给结果，展开体给重要度与记忆库", () => {
		const { container } = renderDevice(
			"memory_edit",
			{
				op: "update",
				id: "m-42",
				content: "部署走 restart.sh",
				importance: 0.8,
			},
			{
				text: "Memory m-42 updated in bank proj (working).",
				inner: { status: "updated", bank: "proj", store: "working" },
			},
			{ open: true },
		);
		expect(sum(container)).toHaveTextContent("更新");
		expect(sum(container)).toHaveTextContent("m-42");
		expect(sum(container)).toHaveTextContent("部署走 restart.sh");
		expect(meta(container)?.querySelector(".tv-meta-ok")).toHaveTextContent(
			"已更新",
		);
		expect(body(container)).toHaveTextContent("0.80");
		expect(body(container)).toHaveTextContent("proj · working");
		// 成功时不再重复工具原文
		expect(body(container)).not.toHaveTextContent("Memory m-42 updated");
	});

	it("invalidate 指向替代记忆；只读事实用警告读数并给出工具原文", () => {
		const { container } = renderDevice(
			"memory_edit",
			{ op: "invalidate", id: "f-7", replacement_id: "m-9" },
			{
				text: "Memory f-7 is a read-only fact in bank proj (fact); it cannot be edited. Read it with memory://f-7.",
				inner: { status: "not_editable", bank: "proj", store: "fact" },
			},
			{ open: true },
		);
		expect(sum(container)).toHaveTextContent("作废");
		expect(sum(container)).toHaveTextContent("→ m-9");
		expect(meta(container)?.querySelector(".tv-meta-warn")).toHaveTextContent(
			"只读事实",
		);
		expect(body(container)).toHaveTextContent("memory://f-7");
	});
});

describe("tts 卡片", () => {
	it("摘要给输出路径与文本，读数给音频大小，展开体给长文本全文与音色格式", () => {
		const text = `构建完成，三个测试失败。${"失败的是重连、回放与截图三组用例，".repeat(3)}详情见 CI。`;
		const { container } = renderDevice(
			"tts",
			{ text, output_path: "out/done.mp3", voice_id: "eve" },
			{
				text: "Saved 48213 bytes to out/done.mp3 (voice=eve, codec=mp3).",
				inner: {
					bytes: 48213,
					voiceId: "eve",
					codec: "mp3",
					backend: "xai-tts",
				},
			},
			{ open: true },
		);
		expect(sum(container)).toHaveTextContent("out/done.mp3");
		expect(sum(container)).toHaveTextContent("构建完成，三个测试失败。");
		expect(meta(container)).toHaveTextContent("47 KB");
		expect(body(container)?.querySelector(".tv-prose")).toHaveTextContent(text);
		expect(body(container)).toHaveTextContent("eve");
		expect(body(container)).toHaveTextContent("xai-tts");
	});

	it("全部候选失败时展开体给出错误文本", () => {
		const { container } = renderDevice(
			"tts",
			{ text: "你好", output_path: "a.mp3" },
			{
				text: "No available speech model matches the speech role.",
				isError: true,
			},
			{ open: true },
		);
		expect(container.querySelector(".tv-card--error")).not.toBeNull();
		expect(body(container)).toHaveTextContent("No available speech model");
		expect(container.querySelector(".sp-num:not(:empty)")).toBeNull();
	});

	it("本地后端把 .mp3 改写为 .wav：摘要给实际路径，输入段标请求路径，输出段标改存与替换说明", () => {
		const { container } = renderDevice(
			"tts",
			{ text: "你好", output_path: "out/done.mp3" },
			{
				text: "Saved 96044 bytes to out/done.wav (voice=kokoro/af_heart, codec=wav, backend=local, 24000 Hz). No local MP3 encoder is bundled, so WAV (PCM16) was written instead of the requested container.",
				inner: {
					bytes: 96044,
					voiceId: "kokoro/af_heart",
					codec: "wav",
					backend: "local-inference",
				},
			},
			{ open: true },
		);
		expect(sum(container)).toHaveTextContent("out/done.wav");
		expect(sum(container)).not.toHaveTextContent("out/done.mp3");
		const input = container.querySelector(".tv-sec--in");
		expect(input).toHaveTextContent("请求路径");
		expect(input).toHaveTextContent("out/done.mp3");
		const output = container.querySelector(".tv-sec--out");
		expect(output?.querySelector(".tv-badge--warn")).toHaveTextContent(
			"已改存",
		);
		expect(output).toHaveTextContent("out/done.wav");
		expect(output).toHaveTextContent("No local MP3 encoder is bundled");
		expect(output).toHaveTextContent("24000 Hz");
	});

	it("音频在 orb 上（绝对路径、宿主给了 orbFileUrl）时给播放器，preload 为 none；分享页没有播放器", () => {
		const result: ToolResultLike = {
			content: [
				{
					type: "text",
					text: "Saved 48213 bytes to /work/out/a.mp3 (model=xai/grok-tts, voice=Ara)",
				},
			],
			details: { bytes: 48213, voiceId: "Ara", codec: "mp3", backend: "xai" },
		};
		const args = { text: "你好", output_path: "/work/out/a.mp3" };
		const { unmount } = render(
			<ToolView
				name="tts"
				args={args}
				result={result}
				defaultOpen
				host={{ orbFileUrl: (p) => `/orb${p}` }}
			/>,
		);
		const audio = screen.getByTestId("tts-audio");
		expect(audio).toHaveAttribute("src", "/orb/work/out/a.mp3");
		expect(audio).toHaveAttribute("preload", "none");
		expect(screen.getByRole("button", { name: "播放" })).toBeInTheDocument();
		// 括号里只有模型与音色、之后没有说明：不再重复正文
		expect(document.body).not.toHaveTextContent("Saved 48213 bytes");
		unmount();
		render(<ToolView name="tts" args={args} result={result} defaultOpen />);
		expect(screen.queryByTestId("tts-audio")).toBeNull();
	});

	it("音频加载中点暂停（play() 被 AbortError 打断）不算加载失败，同一播放器可再次播放", async () => {
		// 按 HTML 规范桩住媒体元素（jsdom 不实现播放）：play() 同步置 paused=false、派发 play，
		// 返回的 Promise 等数据够播才兑现；兑现前 pause() 以 AbortError 拒绝它并派发 pause。
		const media = new WeakMap<
			HTMLMediaElement,
			{ paused: boolean; reject?: (e: unknown) => void }
		>();
		const stateOf = (el: HTMLMediaElement) => {
			const s = media.get(el) ?? { paused: true };
			media.set(el, s);
			return s;
		};
		vi.spyOn(HTMLMediaElement.prototype, "paused", "get").mockImplementation(
			function (this: HTMLMediaElement) {
				return stateOf(this).paused;
			},
		);
		const play = vi
			.spyOn(HTMLMediaElement.prototype, "play")
			.mockImplementation(function (this: HTMLMediaElement) {
				const s = stateOf(this);
				s.paused = false;
				this.dispatchEvent(new Event("play"));
				return new Promise<void>((_, reject) => {
					s.reject = reject;
				});
			});
		vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(function (
			this: HTMLMediaElement,
		) {
			const s = stateOf(this);
			if (s.paused) return;
			s.paused = true;
			s.reject?.(
				new DOMException(
					"The play() request was interrupted by a call to pause().",
					"AbortError",
				),
			);
			s.reject = undefined;
			this.dispatchEvent(new Event("pause"));
		});
		render(
			<ToolView
				name="tts"
				args={{ text: "你好", output_path: "/work/out/a.mp3" }}
				result={{
					content: [
						{
							type: "text",
							text: "Saved 48213 bytes to /work/out/a.mp3 (model=xai/grok-tts, voice=Ara)",
						},
					],
					details: {
						bytes: 48213,
						voiceId: "Ara",
						codec: "mp3",
						backend: "xai",
					},
				}}
				defaultOpen
				host={{ orbFileUrl: (p) => `/orb${p}` }}
			/>,
		);
		fireEvent.click(screen.getByRole("button", { name: "播放" }));
		// play 事件已到、按钮变成「暂停」，数据还没回来时点暂停
		fireEvent.click(screen.getByRole("button", { name: "暂停" }));
		await act(async () => {});
		expect(screen.getByTestId("tts-audio")).toBeInTheDocument();
		expect(document.body).not.toHaveTextContent("音频加载失败");
		fireEvent.click(screen.getByRole("button", { name: "播放" }));
		expect(play).toHaveBeenCalledTimes(2);
	});
});

describe("xd://github pr_create", () => {
	it("派发只带 {op, repo} 时摘要用结果里的 PR 编号", () => {
		const { container } = renderDevice(
			"github",
			{ op: "pr_create", repo: "Lynricsy/Oryn" },
			{
				text: "Created PR #128: fix reconnect\nhttps://github.com/Lynricsy/Oryn/pull/128",
			},
		);
		expect(sum(container)).toHaveTextContent("创建 PR");
		expect(sum(container)).toHaveTextContent("#128");
		expect(sum(container)).toHaveTextContent("Lynricsy/Oryn");
		expect(meta(container)).toHaveTextContent("#128");
	});
});
