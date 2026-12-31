/**
 * desktop_record 的转录渲染（M25 3.3）：start 一行；stop 是录像卡片——标题与说明取参数，录像先放控制面的存档、
 * 再退回环境里的原文件；未正常收尾的提示、放不了时的说明、出错的调用。
 */
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import type zhCN from "../../i18n/locales/zh-CN.json";
import { resolveToolRenderer } from "../registry";
import { ToolView } from "../ToolView";
import type { ToolRenderHost, ToolResultLike } from "../types";
import { desktopRecordRenderer, formatClock } from "./desktop-record";

const PATH = "/home/user/recordings/20261122-101500.mp4";

afterEach(() => {
	vi.restoreAllMocks();
});

function recording(extra: Record<string, unknown> = {}) {
	return {
		path: PATH,
		bytes: 3 * 1024 * 1024,
		durationMs: 83_400,
		width: 1280,
		height: 800,
		truncated: false,
		stoppedBy: "agent",
		...extra,
	};
}

const stopResult = (details: unknown): ToolResultLike => ({
	content: [{ type: "text", text: `录制已结束：${PATH}` }],
	details,
});

type RecordKey = keyof (typeof zhCN)["toolRender"]["desktopRecord"];
const tr = (key: RecordKey): string =>
	i18n.t(`toolRender.desktopRecord.${key}`);

describe("desktop_record 渲染器", () => {
	it("登记到注册表", () => {
		expect(resolveToolRenderer("desktop_record")).toBe(desktopRecordRenderer);
	});

	it("时长按 m:ss", () => {
		expect(formatClock(83_400)).toBe("1:23");
		expect(formatClock(600_000)).toBe("10:00");
		expect(formatClock(400)).toBe("0:00");
	});

	it("start：一行「开始录制桌面」，展开没有视频", () => {
		render(
			<ToolView
				name="desktop_record"
				args={{ action: "start" }}
				result={{
					content: [
						{ type: "text", text: `已开始录制桌面，视频写到 ${PATH}。` },
					],
				}}
				defaultOpen
				host={{ orbFileUrl: () => "/x" }}
			/>,
		);
		expect(document.body).toHaveTextContent(tr("start"));
		expect(screen.queryByTestId("record-video")).toBeNull();
	});

	const card = (
		host: ToolRenderHost | undefined,
		args: Record<string, unknown> = {},
		details: unknown = recording(),
	) =>
		render(
			<ToolView
				name="desktop_record"
				args={{ action: "stop", ...args }}
				result={stopResult(details)}
				defaultOpen
				host={host}
			/>,
		);

	it("stop：agent 写的标题与说明和存档的录像拼成一张卡片，可下载", () => {
		const snapshotUrl = vi.fn(() => "/api/v1/blobs/abc");
		card(
			{ snapshotUrl, orbFileUrl: () => "/orb.mp4" },
			{ title: "登录页深色模式", summary: "切换后背景与输入框一起变深。" },
		);
		expect(snapshotUrl).toHaveBeenCalledWith(PATH);
		const box = screen.getByTestId("recording-card");
		expect(box).toHaveTextContent("登录页深色模式");
		expect(box).toHaveTextContent("切换后背景与输入框一起变深。");
		expect(box).toHaveTextContent("1:23");
		expect(box).toHaveTextContent("3.0 MB");
		expect(box).toHaveTextContent("1280×800");
		expect(box).not.toHaveTextContent(tr("truncated"));
		const video = screen.getByLabelText("登录页深色模式");
		expect(video).toHaveAttribute("src", "/api/v1/blobs/abc");
		expect(video).toHaveAttribute("preload", "none");
		const link = screen.getByRole("link", { name: i18n.t("embed.download") });
		expect(link).toHaveAttribute("href", "/api/v1/blobs/abc");
		expect(link).toHaveAttribute("download", "20261122-101500.mp4");
	});

	it("封面和后台取帧都失败也不切换播放和下载来源", () => {
		const image = vi.spyOn(HTMLImageElement.prototype, "src", "set");
		const load = vi.spyOn(HTMLMediaElement.prototype, "src", "set");
		const src = "/api/v1/blobs/abc";
		card({ snapshotUrl: () => src, orbFileUrl: () => "/orb.mp4" });
		const poster = image.mock.contexts[0] as HTMLImageElement;
		expect(poster).toHaveAttribute("src", `${src}/poster`);
		expect(load).not.toHaveBeenCalled();
		fireEvent.error(poster);
		const probe = load.mock.contexts[0];
		expect(probe).toBeInstanceOf(HTMLVideoElement);
		expect(probe).not.toBe(screen.getByTestId("record-video"));
		expect(load.mock.calls[0]?.[0]).toMatch(/^\/api\/v1\/blobs\/abc#t=/);
		fireEvent.error(probe as HTMLVideoElement);
		expect(screen.getByTestId("record-video")).toHaveAttribute("src", src);
		expect(screen.getByRole("link")).toHaveAttribute("href", src);
	});

	it("没有存档的旧录像从环境里放：标题写「桌面录像」，点播放才请求", () => {
		card({ snapshotUrl: () => null, orbFileUrl: () => "/orb.mp4" });
		const video = screen.getByLabelText(tr("video"));
		expect(video).toHaveAttribute("src", "/orb.mp4");
		// 取环境里的文件会唤醒冻结的 orb
		expect(video).toHaveAttribute("preload", "none");
	});

	it("环境冻结时不取文件，再次打开仍能看到上次播放的首帧", () => {
		const host = { orbFileUrl: () => "/frozen.mp4" };
		const frame = "data:image/jpeg;base64,/9j/AAA=";
		const ctx: Pick<CanvasRenderingContext2D, "drawImage"> = {
			drawImage: vi.fn(),
		};
		vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(
			ctx as CanvasRenderingContext2D,
		);
		vi.spyOn(HTMLCanvasElement.prototype, "toDataURL").mockReturnValue(frame);
		const { unmount } = card(host);
		const video = screen.getByTestId("record-video");
		Object.defineProperties(video, {
			videoWidth: { value: 640 },
			videoHeight: { value: 360 },
		});
		fireEvent.play(video);
		fireEvent.loadedData(video);
		unmount();
		card(host);
		expect(ctx.drawImage).toHaveBeenCalledWith(video, 0, 0, 640, 360);
		expect(screen.getByTestId("record-video")).toHaveAttribute("poster", frame);
	});

	it("存档放不了时改放环境里的原文件，再失败才报错并给「在文件中打开」", () => {
		const openOrbFile = vi.fn();
		card({
			snapshotUrl: () => "/blob",
			orbFileUrl: () => "/orb.mp4",
			openOrbFile,
		});
		fireEvent.error(screen.getByTestId("record-video"));
		expect(screen.getByTestId("record-video")).toHaveAttribute(
			"src",
			"/orb.mp4",
		);
		fireEvent.error(screen.getByTestId("record-video"));
		expect(screen.queryByTestId("record-video")).toBeNull();
		expect(document.body).toHaveTextContent(tr("loadFailed"));
		fireEvent.click(screen.getByRole("button", { name: tr("openInFiles") }));
		expect(openOrbFile).toHaveBeenCalledWith(PATH);
	});

	it("分享页：有存档照样播放；没有存档时说明放不了，标题照常", () => {
		const { unmount } = card({ snapshotUrl: () => "/public/blob" });
		expect(screen.getByTestId("record-video")).toHaveAttribute(
			"src",
			"/public/blob",
		);
		unmount();
		card({ snapshotUrl: () => null }, { title: "登录" });
		expect(screen.queryByTestId("record-video")).toBeNull();
		expect(document.body).toHaveTextContent(tr("notSaved"));
		expect(document.body).toHaveTextContent("登录");
	});

	it("truncated 与自动停止时给提示", () => {
		const { unmount } = render(
			<ToolView
				name="desktop_record"
				args={{ action: "stop" }}
				result={stopResult(recording({ truncated: true, stoppedBy: "limit" }))}
				defaultOpen
				host={{ orbFileUrl: () => "/v.mp4" }}
			/>,
		);
		expect(document.body).toHaveTextContent(tr("truncated"));
		expect(document.body).toHaveTextContent(tr("incomplete"));
		expect(document.body).toHaveTextContent(tr("stoppedByLimit"));
		unmount();
		const { unmount: unmount2 } = render(
			<ToolView
				name="desktop_record"
				args={{ action: "stop" }}
				result={stopResult(recording({ stoppedBy: "error" }))}
				defaultOpen
			/>,
		);
		expect(document.body).toHaveTextContent(tr("stoppedByError"));
		expect(document.body).not.toHaveTextContent(tr("truncated"));
		unmount2();
		render(
			<ToolView
				name="desktop_record"
				args={{ action: "stop" }}
				result={stopResult(recording({ stoppedBy: "control" }))}
				defaultOpen
			/>,
		);
		expect(document.body).toHaveTextContent(tr("stoppedByControl"));
		expect(document.body).not.toHaveTextContent(tr("stoppedByError"));
	});

	it("出错的调用显示 details.error.message，没有就用结果文本，不渲染视频", () => {
		const { unmount } = render(
			<ToolView
				name="desktop_record"
				args={{ action: "stop" }}
				result={{
					content: [{ type: "text", text: "现在没有在录制" }],
					isError: true,
					details: {
						tool: "desktop_record",
						error: { code: "not_recording", message: "no recording" },
					},
				}}
				defaultOpen
				host={{ orbFileUrl: () => "/v.mp4" }}
			/>,
		);
		expect(document.querySelector(".tv-card--error")).not.toBeNull();
		expect(document.body).toHaveTextContent("no recording");
		expect(screen.queryByTestId("record-video")).toBeNull();
		unmount();
		// start 被人工操作挡住（control_user）：同样按出错卡片显示
		const { unmount: unmountStart } = render(
			<ToolView
				name="desktop_record"
				args={{ action: "start" }}
				result={{
					content: [{ type: "text", text: "用户正在操作桌面" }],
					isError: true,
					details: {
						tool: "desktop_record",
						error: { code: "control_user", message: "user has control" },
					},
				}}
				defaultOpen
			/>,
		);
		expect(document.querySelector(".tv-card--error")).not.toBeNull();
		expect(document.body).toHaveTextContent(tr("start"));
		expect(document.body).toHaveTextContent("user has control");
		unmountStart();
		render(
			<ToolView
				name="desktop_record"
				args={{ action: "start" }}
				result={{
					content: [{ type: "text", text: "unavailable: dial failed" }],
					isError: true,
				}}
				defaultOpen
			/>,
		);
		expect(document.body).toHaveTextContent("unavailable: dial failed");
	});
});
