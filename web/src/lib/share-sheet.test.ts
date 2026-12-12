import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fake = vi.hoisted(() => ({
	kind: "web" as "web" | "tauri",
	shareSheet: vi.fn(),
}));
vi.mock("./host", () => ({ host: fake }));

import {
	openShareSheet,
	SHARE_MAX_FILES,
	shareSheetStore,
} from "./share-sheet";

const blob = (n = 4) => new Blob([new Uint8Array(n)], { type: "image/png" });

describe("openShareSheet", () => {
	beforeEach(() => {
		shareSheetStore.setState({ pending: null });
		fake.shareSheet.mockReset();
	});
	afterEach(() => {
		vi.unstubAllGlobals();
		Object.assign(navigator, { share: undefined, canShare: undefined });
	});

	describe("壳里", () => {
		beforeEach(() => {
			fake.kind = "tauri";
		});

		it("交给宿主的系统分享面板，不打开自绘菜单", async () => {
			fake.shareSheet.mockResolvedValue("dismissed");
			const p = { title: "T", url: "https://x.test/t/1" };
			expect(await openShareSheet(p)).toBe("dismissed");
			expect(fake.shareSheet).toHaveBeenCalledWith(p);
			expect(shareSheetStore.getState().pending).toBeNull();
		});

		it("宿主不支持（旧壳、Linux、原生失败）时打开自绘菜单", async () => {
			fake.shareSheet.mockResolvedValue("unsupported");
			const p = { url: "https://x.test/t/1" };
			expect(await openShareSheet(p)).toBe("fallback");
			expect(shareSheetStore.getState().pending).toBe(p);
		});

		it("文件超出暂存上限时不调用宿主，直接给自绘菜单（只能保存）", async () => {
			const files = Array.from({ length: SHARE_MAX_FILES + 1 }, (_, i) => ({
				name: `${i}.png`,
				blob: blob(),
			}));
			expect(await openShareSheet({ files })).toBe("fallback");
			expect(fake.shareSheet).not.toHaveBeenCalled();
			expect(shareSheetStore.getState().pending?.files).toHaveLength(
				SHARE_MAX_FILES + 1,
			);
		});
	});

	describe("浏览器里", () => {
		beforeEach(() => {
			fake.kind = "web";
		});

		it("canShare 为真时走 navigator.share，文件转成 File", async () => {
			const share = vi.fn().mockResolvedValue(undefined);
			Object.assign(navigator, { share, canShare: () => true });
			const r = await openShareSheet({
				title: "T",
				files: [{ name: "a.png", blob: blob() }],
			});
			expect(r).toBe("shared");
			const data = share.mock.calls[0]?.[0] as ShareData;
			expect(data.title).toBe("T");
			expect(data.files?.[0]).toBeInstanceOf(File);
			expect(data.files?.[0]?.name).toBe("a.png");
			expect(shareSheetStore.getState().pending).toBeNull();
		});

		it("用户关掉系统面板（AbortError）算 dismissed，不再弹自绘菜单", async () => {
			const share = vi
				.fn()
				.mockRejectedValue(new DOMException("x", "AbortError"));
			Object.assign(navigator, { share, canShare: () => true });
			expect(await openShareSheet({ url: "https://x.test" })).toBe("dismissed");
			expect(shareSheetStore.getState().pending).toBeNull();
		});

		it("其它失败（用户激活失效）退到自绘菜单", async () => {
			const share = vi
				.fn()
				.mockRejectedValue(new DOMException("x", "NotAllowedError"));
			Object.assign(navigator, { share, canShare: () => true });
			expect(await openShareSheet({ url: "https://x.test" })).toBe("fallback");
		});

		it("没有 Web Share 或 canShare 为假时打开自绘菜单", async () => {
			expect(await openShareSheet({ url: "https://x.test" })).toBe("fallback");
			Object.assign(navigator, { share: vi.fn(), canShare: () => false });
			shareSheetStore.setState({ pending: null });
			expect(await openShareSheet({ text: "hi" })).toBe("fallback");
			expect(shareSheetStore.getState().pending?.text).toBe("hi");
		});
	});
});
