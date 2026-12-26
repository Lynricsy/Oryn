/** 下载提示：点下载立刻有反馈；桌面壳推来的开始 / 完成 / 失败接手并原地替换。 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../i18n";
import { dismissToast, toastsStore } from "../state/toasts";
import { downloadUrl } from "./artifacts/download";
import { installDownloadNotice } from "./download-notice";
import { HOST_EVENT } from "./host";

const toasts = () => toastsStore.getState().toasts;
const URL_PATH = "/api/v1/files/big.zip";
let off = () => {};

/** 走产品里同一个下载函数，并让派发之后的判断跑完。 */
function click(href: string, name: string) {
	downloadUrl(href, name);
	vi.advanceTimersByTime(0);
}

function shell(detail: Record<string, unknown>) {
	window.dispatchEvent(
		new CustomEvent(HOST_EVENT, { detail: { type: "download", ...detail } }),
	);
}

beforeEach(() => {
	vi.useFakeTimers();
});

afterEach(() => {
	off();
	for (const x of toasts()) dismissToast(x.id);
	delete window.__ORYN_HOST__;
	vi.useRealTimers();
});

describe("点击下载", () => {
	it("本站地址立刻提示文件名，重复点不叠加，几秒后自动消失", () => {
		off = installDownloadNotice(window);
		click(URL_PATH, "big.zip");
		click(URL_PATH, "big.zip");
		expect(toasts().map((x) => x.text)).toEqual([
			i18n.t("toasts.downloadPreparing", { name: "big.zip" }),
		]);
		vi.advanceTimersByTime(10_000);
		expect(toasts()).toEqual([]);
	});

	it("内存里的内容、别站地址、被页面拦下的点击都不提示", () => {
		off = installDownloadNotice(window);
		click(`blob:${location.origin}/x`, "a.png");
		click("https://other.example/a.zip", "a.zip");
		const stop = (e: Event) => e.preventDefault();
		document.addEventListener("click", stop);
		click(URL_PATH, "big.zip");
		document.removeEventListener("click", stop);
		expect(toasts()).toEqual([]);
	});

	it("旧 iOS 壳下不了这类链接，不谎报；bridge 23 起照常提示", () => {
		window.__ORYN_HOST__ = { kind: "tauri", platform: "ios", bridge: 22 };
		off = installDownloadNotice(window);
		click(URL_PATH, "big.zip");
		expect(toasts()).toEqual([]);
		off();
		window.__ORYN_HOST__ = { kind: "tauri", platform: "ios", bridge: 23 };
		off = installDownloadNotice(window);
		click(URL_PATH, "big.zip");
		expect(toasts()).toHaveLength(1);
	});

	it("iOS 下完后关掉分享面板：收起提示，不说已下载", () => {
		off = installDownloadNotice(window);
		shell({ id: 1, state: "started", name: "big.zip" });
		shell({ id: 1, state: "ready", name: "big.zip" });
		expect(toasts().map((x) => x.text)).toEqual([
			i18n.t("toasts.downloadReady", { name: "big.zip" }),
		]);
		shell({ id: 1, state: "dismissed", name: "big.zip" });
		expect(toasts()).toEqual([]);
	});
});

describe("桌面壳的下载状态", () => {
	it("开始后接手点击提示并一直留着，完成时原地换成结果", () => {
		off = installDownloadNotice(window);
		click(URL_PATH, "big.zip");
		const url = new URL(URL_PATH, location.href).href;
		shell({ id: 1, state: "started", name: "big (1).zip", url });
		vi.advanceTimersByTime(600_000);
		expect(toasts()).toMatchObject([
			{
				text: i18n.t("toasts.downloading", { name: "big (1).zip" }),
				busy: true,
			},
		]);
		shell({ id: 1, state: "done", name: "big (1).zip", url });
		expect(toasts()).toMatchObject([
			{
				text: i18n.t("toasts.downloaded", { name: "big (1).zip" }),
				busy: false,
			},
		]);
	});

	const MB = 1024 * 1024;
	/** 从 `from` 起每 0.5 秒报一次，共 `n` 次，每次多 `step` 字节。 */
	function progress(from: number, step: number, n: number, total?: number) {
		for (let i = 0; i < n; i++) {
			vi.advanceTimersByTime(500);
			shell({
				id: 1,
				state: "progress",
				received: from + step * i,
				total: total ?? null,
			});
		}
	}

	it("进度换算成百分比与最近几秒的速度；卡住后速度降到 0", () => {
		off = installDownloadNotice(window);
		shell({ id: 1, state: "started", name: "big.zip" });
		// 先慢后快：前 5 秒 2 MB/s，之后 8 MB/s，只算最近的
		progress(0, MB, 10, 100 * MB);
		progress(10 * MB, 4 * MB, 10, 100 * MB);
		expect(toasts()).toMatchObject([
			{
				busy: true,
				progress: { detail: "46% · 46.0 MB / 100.0 MB · 8.0 MB/s" },
			},
		]);
		progress(46 * MB, 0, 8, 100 * MB);
		expect(toasts()[0]?.progress).toEqual({
			detail: "46% · 46.0 MB / 100.0 MB · 0 B/s",
			ratio: 0.46,
		});
	});

	it("引擎断线后从头重下：进度回退，速度重新起算而不是负数", () => {
		off = installDownloadNotice(window);
		shell({ id: 1, state: "started", name: "big.zip" });
		progress(0, 2 * MB, 4, 8 * MB);
		progress(0, 0, 1, 8 * MB);
		expect(toasts()[0]?.progress?.detail).toBe("0% · 0 B / 8.0 MB");
		progress(MB, MB, 1, 8 * MB);
		expect(toasts()[0]?.progress?.detail).toBe(
			"12% · 1.0 MB / 8.0 MB · 2.0 MB/s",
		);
	});

	it("服务器没给总大小：只有已下载大小与速度，不编百分比", () => {
		off = installDownloadNotice(window);
		shell({ id: 1, state: "started", name: "big.zip" });
		progress(0, MB, 3, 0);
		expect(toasts()[0]?.progress).toEqual({
			detail: "2.0 MB · 2.0 MB/s",
			ratio: null,
		});
	});

	it("壳拿不到总大小时用一字节的范围请求问一次", async () => {
		const ask = vi.spyOn(globalThis, "fetch").mockResolvedValue(
			new Response("x", {
				status: 206,
				headers: { "Content-Range": `bytes 0-0/${8 * MB}` },
			}),
		);
		off = installDownloadNotice(window);
		const url = new URL(URL_PATH, location.href).href;
		shell({ id: 1, state: "started", name: "big.zip", url });
		progress(0, MB, 1);
		await vi.advanceTimersByTimeAsync(0);
		progress(MB, MB, 2);
		expect(toasts()[0]?.progress?.ratio).toBe(0.25);
		expect(ask).toHaveBeenCalledTimes(1);
		expect(ask).toHaveBeenCalledWith(
			url,
			expect.objectContaining({ headers: { Range: "bytes=0-0" } }),
		);
		ask.mockRestore();
	});

	it("关掉进行中的提示后进度不再弹回来，结果仍会告诉", () => {
		off = installDownloadNotice(window);
		shell({ id: 1, state: "started", name: "big.zip" });
		dismissToast("download#1");
		progress(0, MB, 2, 8 * MB);
		expect(toasts()).toEqual([]);
		shell({ id: 1, state: "done", name: "big.zip" });
		// 结束后才到的进度不把结果盖掉
		progress(8 * MB, 0, 1, 8 * MB);
		expect(toasts()).toMatchObject([
			{ text: i18n.t("toasts.downloaded", { name: "big.zip" }), busy: false },
		]);
	});

	it("同一地址同时下两份：一份失败不影响另一份的进行中提示", () => {
		off = installDownloadNotice(window);
		shell({ id: 1, state: "started", name: "a.zip" });
		shell({ id: 2, state: "started", name: "a (1).zip" });
		shell({ id: 1, state: "failed", name: "a.zip" });
		expect(toasts()).toMatchObject([
			{ text: i18n.t("toasts.downloadFailed", { name: "a.zip" }), tone: "err" },
			{ busy: true },
		]);
	});
});
