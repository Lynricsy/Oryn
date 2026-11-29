/**
 * 图片菜单的「复制图片」：WebKit 只认用户手势里同步发起的 clipboard.write，所以写剪贴板必须在取图之前、
 * 同一个调用栈里发起，PNG 以 Promise 交给 ClipboardItem，取到并转好再兑现（WL1-01）。
 */
import {
	afterEach,
	beforeEach,
	describe,
	expect,
	it,
	type Mock,
	vi,
} from "vitest";
import { copyImageToClipboard, imageGroup } from "./image-actions";

/** 记下构造参数的 ClipboardItem 替身。 */
class FakeClipboardItem {
	readonly items: Record<string, unknown>;
	constructor(items: Record<string, unknown>) {
		this.items = items;
	}
}

let write: Mock<(items: FakeClipboardItem[]) => Promise<void>>;
let fetches: { resolve(r: Response): void }[];

beforeEach(() => {
	write = vi.fn(async (items) => {
		await items[0]?.items["image/png"];
	});
	Object.defineProperty(navigator, "clipboard", {
		value: { write },
		configurable: true,
	});
	vi.stubGlobal("ClipboardItem", FakeClipboardItem);
	fetches = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(
			() =>
				new Promise<Response>((resolve) => {
					fetches.push({ resolve });
				}),
		),
	);
});

afterEach(() => {
	Reflect.deleteProperty(navigator, "clipboard");
	vi.unstubAllGlobals();
});

/** write 收到的唯一一项里 image/png 的值。 */
function pngOf(call: number): unknown {
	return write.mock.calls[call]?.[0][0]?.items["image/png"];
}

describe("复制图片", () => {
	it("菜单项：取图还没回来时已经同步调用 clipboard.write，PNG 是 Promise", async () => {
		const item = imageGroup("/img.png", null).items.find(
			(i) => i.key === "copyImage",
		);
		item?.onSelect?.();
		expect(fetches).toHaveLength(1);
		expect(write).toHaveBeenCalledTimes(1);
		const png = pngOf(0);
		expect(png).toBeInstanceOf(Promise);

		// 取到的已是 PNG：原样兑现，不再转码
		fetches[0]?.resolve(
			new Response("png", { headers: { "Content-Type": "image/png" } }),
		);
		const blob = (await png) as Blob;
		expect(blob.type).toBe("image/png");
		expect(await blob.text()).toBe("png");
	});

	it("copyImageToClipboard（灯箱用）同步发起写入；取图失败时整体失败", async () => {
		const done = copyImageToClipboard("/img.png");
		expect(write).toHaveBeenCalledTimes(1);
		expect(pngOf(0)).toBeInstanceOf(Promise);
		fetches[0]?.resolve(new Response(null, { status: 404 }));
		await expect(done).rejects.toThrow("HTTP 404");
	});
});
