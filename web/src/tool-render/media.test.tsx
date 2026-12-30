import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ToolView } from "./ToolView";
import type { ToolResultLike } from "./types";

afterEach(() => vi.restoreAllMocks());

const SHA = "a".repeat(64);
const PNG_SHA = "b".repeat(64);

describe("read 的音视频结果", () => {
	it("转录里的音频是 blob 引用：点播放时取回并按块声明的类型包成对象 URL 再播放", async () => {
		const fetched: string[] = [];
		vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
			fetched.push(String(input));
			return new Response(new Uint8Array([1, 2, 3]), {
				headers: { "Content-Type": "application/octet-stream" },
			});
		});
		const made: Blob[] = [];
		URL.createObjectURL = vi.fn((b: Blob) => {
			made.push(b);
			return "blob:obj-1";
		});
		URL.revokeObjectURL = vi.fn();
		const play = vi
			.spyOn(HTMLMediaElement.prototype, "play")
			.mockResolvedValue(undefined);
		const result: ToolResultLike = {
			content: [
				{ type: "text", text: "Audio: a.wav · 0:03" },
				{
					type: "audio",
					data: `blob:sha256:${SHA}`,
					mimeType: "audio/wav",
					durationSeconds: 3,
				},
			],
			details: { resolvedPath: "/work/a.wav" },
		};
		const { unmount } = render(
			<ToolView
				name="read"
				args={{ path: "a.wav" }}
				result={result}
				defaultOpen
			/>,
		);
		// 打开对话不取音频；已知时长先显示
		expect(fetched).toEqual([]);
		expect(document.body).toHaveTextContent("0:03");
		expect(document.querySelector(".tv-meta")).toHaveTextContent("音频");
		await act(async () => {
			fireEvent.click(screen.getByRole("button", { name: "播放" }));
		});
		expect(fetched).toEqual([`/api/v1/blobs/${SHA}`]);
		expect(made[0]?.type).toBe("audio/wav");
		expect(screen.getByTestId("tts-audio")).toHaveAttribute(
			"src",
			"blob:obj-1",
		);
		expect(play).toHaveBeenCalledTimes(1);
		unmount();
		expect(URL.revokeObjectURL).toHaveBeenCalledWith("blob:obj-1");
	});

	it("实时帧里音频数据已被裁掉：先放会话里的持久副本，加载失败换原文件，都失败才报错；分享页提示入库后回放", () => {
		const result: ToolResultLike = {
			content: [
				{ type: "text", text: "Audio: a.wav" },
				{
					type: "audio",
					data: "",
					mimeType: "audio/wav",
					orynElided: 4096,
					sourcePath: "local://attached-audio-1.wav",
				},
			],
			details: { resolvedPath: "/work/a.wav" },
		};
		const { unmount } = render(
			<ToolView
				name="read"
				args={{ path: "a.wav" }}
				result={result}
				defaultOpen
				host={{
					orbFileUrl: (p) => `/orb/${p}`,
					localPath: (u) => `~/s/local/${u.slice("local://".length)}`,
				}}
			/>,
		);
		const audio = () => screen.queryByTestId("tts-audio");
		expect(audio()).toHaveAttribute(
			"src",
			"/orb/~/s/local/attached-audio-1.wav",
		);
		fireEvent.error(audio() as HTMLAudioElement);
		expect(audio()).toHaveAttribute("src", "/orb//work/a.wav");
		expect(document.body).not.toHaveTextContent("音频加载失败");
		fireEvent.error(audio() as HTMLAudioElement);
		expect(audio()).toBeNull();
		expect(document.body).toHaveTextContent("音频加载失败");
		unmount();
		render(
			<ToolView
				name="read"
				args={{ path: "a.wav" }}
				result={result}
				defaultOpen
			/>,
		);
		expect(screen.queryByTestId("tts-audio")).toBeNull();
		expect(document.body).toHaveTextContent("约 3 KB");
	});

	it("视频引用：先放会话里的 local:// 持久副本，加载失败再试原文件，都失败退回联系表预览；分享页只有预览", () => {
		const result: ToolResultLike = {
			content: [
				{ type: "text", text: "Video: clip.mp4" },
				{
					type: "video",
					videoId: "vid_r_abc",
					sourcePath: "local://attached-video-1.mp4",
					mimeType: "video/mp4",
					preview: {
						type: "image",
						data: `blob:sha256:${PNG_SHA}`,
						mimeType: "image/png",
					},
					metadata: {
						durationSeconds: 65,
						width: 640,
						height: 360,
						hasAudio: true,
					},
				},
			],
			details: { resolvedPath: "/work/clip.mp4" },
		};
		const { container, unmount } = render(
			<ToolView
				name="read"
				args={{ path: "clip.mp4" }}
				result={result}
				defaultOpen
				host={{
					orbFileUrl: (p) => `/orb/${p}`,
					localPath: (u) =>
						u.startsWith("local://")
							? `~/.oryn/threads/T-1/s/local/${u.slice(8)}`
							: null,
				}}
			/>,
		);
		const video = () => container.querySelector("video");
		expect(video()).toHaveAttribute(
			"src",
			"/orb/~/.oryn/threads/T-1/s/local/attached-video-1.mp4",
		);
		expect(video()).toHaveAttribute("preload", "none");
		expect(video()).toHaveAttribute("poster", `/api/v1/blobs/${PNG_SHA}`);
		expect(container.querySelector(".tv-meta")).toHaveTextContent("视频");
		expect(document.body).toHaveTextContent("1:05 · 640×360 · 有声音");
		fireEvent.error(video() as HTMLVideoElement);
		expect(video()).toHaveAttribute("src", "/orb//work/clip.mp4");
		fireEvent.error(video() as HTMLVideoElement);
		expect(video()).toBeNull();
		expect(screen.getByAltText("视频预览拼图")).toBeInTheDocument();
		expect(document.body).toHaveTextContent("视频加载失败");
		unmount();
		const shared = render(
			<ToolView
				name="read"
				args={{ path: "clip.mp4" }}
				result={result}
				defaultOpen
			/>,
		);
		expect(shared.container.querySelector("video")).toBeNull();
		expect(screen.getByAltText("视频预览拼图")).toHaveAttribute(
			"src",
			`/api/v1/blobs/${PNG_SHA}`,
		);
	});
});

describe("video_read 卡片", () => {
	const args = {
		action: "read",
		video_id: "vid_1",
		start_seconds: 1,
		end_seconds: 2.5,
		modalities: ["frames", "audio"],
	};

	it("历史回放：帧与音频的 blob 里是整串 data URL 文本，取回校验后显示与播放；被裁掉、取回失败的帧各给说明", async () => {
		const BAD_SHA = "c".repeat(64);
		// omp externalizeImageDataUrlSync：blob 内容是 data URL 的 UTF-8 文本，不是解码后的字节
		const bodies: Record<string, string> = {
			[PNG_SHA]: "data:image/jpeg;base64,/9j/AAA=",
			[SHA]: "data:audio/wav;base64,UklGRg==",
			[BAD_SHA]: "<html>not a data url</html>",
		};
		vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
			const sha = String(input).split("/").pop() ?? "";
			return new Response(bodies[sha] ?? "", {
				headers: { "Content-Type": "application/octet-stream" },
			});
		});
		const play = vi
			.spyOn(HTMLMediaElement.prototype, "play")
			.mockResolvedValue(undefined);
		const result: ToolResultLike = {
			content: [{ type: "text", text: "3 frames + audio slice" }],
			providerMetadata: {
				type: "video_read",
				execution: "client",
				output: {
					frames: [
						{ timestamp_seconds: 1, image_url: `blob:sha256:${PNG_SHA}` },
						{ timestamp_seconds: 1.5, image_url: "", orynElided: 900 },
						{ timestamp_seconds: 2, image_url: `blob:sha256:${BAD_SHA}` },
					],
					audio: { start_seconds: 1, audio_url: `blob:sha256:${SHA}` },
				},
			},
		};
		const { container } = render(
			<ToolView name="video_read" args={args} result={result} defaultOpen />,
		);
		expect(container.querySelector(".tv-sum")).toHaveTextContent("vid_1");
		expect(container.querySelector(".tv-sum")).toHaveTextContent("0:01–0:02.5");
		expect(container.querySelector(".tv-meta")).toHaveTextContent("3 帧");
		await screen.findByText(/1 帧画面加载失败/);
		const imgs = container.querySelectorAll("img.tv-img");
		expect(imgs).toHaveLength(1);
		expect(imgs[0]).toHaveAttribute("src", "data:image/jpeg;base64,/9j/AAA=");
		expect(document.body).toHaveTextContent("1 帧画面已交给模型");
		expect(document.body).toHaveTextContent("音频片段从 0:01 开始");
		await act(async () => {
			fireEvent.click(screen.getByRole("button", { name: "播放" }));
		});
		expect(screen.getByTestId("tts-audio")).toHaveAttribute(
			"src",
			"data:audio/wav;base64,UklGRg==",
		);
		expect(play).toHaveBeenCalledTimes(1);
	});

	it("长截图标成顶部裁切的定宽图，普通截图与小图不变", () => {
		const { container } = render(
			<ToolView
				name="read"
				args={{ path: "a.png" }}
				result={{
					content: [
						{ type: "image", data: "iVBORw0KGgo=", mimeType: "image/png" },
					],
				}}
				defaultOpen
			/>,
		);
		const img = container.querySelector("img.tv-img") as HTMLImageElement;
		const loaded = (w: number, h: number) => {
			Object.defineProperty(img, "naturalWidth", {
				configurable: true,
				value: w,
			});
			Object.defineProperty(img, "naturalHeight", {
				configurable: true,
				value: h,
			});
			fireEvent.load(img);
			return img.hasAttribute("data-tall");
		};
		expect(loaded(400, 1600)).toBe(true);
		expect(loaded(1280, 800)).toBe(false);
		expect(loaded(20, 120)).toBe(false);
	});

	it("未知 video_id 的诊断按错误显示；元数据给出时长、分辨率、帧率与声音", () => {
		const diag =
			"Unknown video_id. Only videos attached to this conversation can be read.";
		const { unmount } = render(
			<ToolView
				name="video_read"
				args={args}
				result={{
					content: [{ type: "text", text: diag }],
					providerMetadata: {
						type: "video_read",
						execution: "client",
						output: diag,
					},
				}}
				defaultOpen
			/>,
		);
		expect(document.body).toHaveTextContent(diag);
		unmount();
		const { container } = render(
			<ToolView
				name="video_read"
				args={{ action: "metadata", video_id: "vid_1" }}
				result={{
					content: [{ type: "text", text: "1m 5s · 640×360" }],
					providerMetadata: {
						type: "video_metadata",
						execution: "client",
						output: {
							duration_seconds: 65,
							width: 640,
							height: 360,
							source_fps: 29.97,
							has_audio: false,
						},
					},
				}}
				defaultOpen
			/>,
		);
		expect(container.querySelector(".tv-sum")).toHaveTextContent("视频信息");
		const body = container.querySelector(".tv-body");
		for (const s of ["1:05", "640×360", "29.97 fps", "无声"])
			expect(body).toHaveTextContent(s);
	});

	it("区间的十分位按取整后进位：59.99 秒写成 1:00，59.94 秒写成 0:59.9", () => {
		const { container } = render(
			<ToolView
				name="video_read"
				args={{
					action: "read",
					video_id: "vid_1",
					start_seconds: 59.94,
					end_seconds: 59.99,
				}}
			/>,
		);
		expect(container.querySelector(".tv-sum")).toHaveTextContent("0:59.9–1:00");
	});
});
