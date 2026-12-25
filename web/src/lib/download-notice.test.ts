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

	it("iOS 壳下不了这类链接，不谎报", () => {
		window.__ORYN_HOST__ = { kind: "tauri", platform: "ios", bridge: 19 };
		off = installDownloadNotice(window);
		click(URL_PATH, "big.zip");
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
