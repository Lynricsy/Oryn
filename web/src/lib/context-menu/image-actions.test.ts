/**
 * 图片菜单：
 * - 「复制图片」：WebKit 只认用户手势里同步发起的 clipboard.write，所以写剪贴板必须在取图之前、同一个调用栈里
 *   发起，PNG 以 Promise 交给 ClipboardItem，取到并转好再兑现（WL1-01）。
 * - 「下载」：跨源地址的 download 属性会被浏览器忽略、退化成把应用页导航走，所以跨源图片先取成 Blob URL 再下载，
 *   取不到（没有 CORS）就在新标签页打开（WL1-02）。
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
import {
	copyImageToClipboard,
	downloadImage,
	imageGroup,
} from "./image-actions";

/** 记下构造参数的 ClipboardItem 替身。 */
class FakeClipboardItem {
	readonly items: Record<string, unknown>;
	constructor(items: Record<string, unknown>) {
		this.items = items;
	}
}

let write: Mock<(items: FakeClipboardItem[]) => Promise<void>>;
let fetches: { resolve(r: Response): void; reject(e: unknown): void }[];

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
				new Promise<Response>((resolve, reject) => {
					fetches.push({ resolve, reject });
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

describe("下载图片（WL1-02）", () => {
	let clicked: { href: string; download: string }[];
	let open: Mock<typeof window.open>;

	beforeEach(() => {
		clicked = [];
		vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
			this: HTMLAnchorElement,
		) {
			clicked.push({ href: this.href, download: this.download });
		});
		open = vi.fn<typeof window.open>(() => null);
		vi.stubGlobal("open", open);
		Object.defineProperty(URL, "createObjectURL", {
			value: vi.fn(() => "blob:http://localhost/fake"),
			configurable: true,
		});
		Object.defineProperty(URL, "revokeObjectURL", {
			value: vi.fn(),
			configurable: true,
		});
	});

	afterEach(() => {
		vi.restoreAllMocks();
		Reflect.deleteProperty(URL, "createObjectURL");
		Reflect.deleteProperty(URL, "revokeObjectURL");
	});

	const download = () =>
		imageGroup("https://img.example.com/pic", null)
			.items.find((i) => i.key === "download")
			?.onSelect?.();

	it("同源与 data: 地址直接点 <a download>，不取图", () => {
		downloadImage("/api/files/a.png", "a.png");
		downloadImage("data:image/jpeg;base64,AAAA");
		expect(fetches).toHaveLength(0);
		expect(clicked[0]).toEqual({
			href: `${location.origin}/api/files/a.png`,
			download: "a.png",
		});
		expect(clicked[1]?.href).toBe("data:image/jpeg;base64,AAAA");
		expect(clicked[1]?.download).toMatch(/^image-\d+\.jpg$/);
	});

	it("跨源图片取成 Blob URL 再下载，不点原地址", async () => {
		download();
		expect(clicked).toEqual([]);
		expect(fetches).toHaveLength(1);
		fetches[0]?.resolve(
			new Response("jpg", { headers: { "Content-Type": "image/jpeg" } }),
		);
		await vi.waitFor(() => expect(clicked).toHaveLength(1));
		expect(clicked[0]?.href).toBe("blob:http://localhost/fake");
		expect(clicked[0]?.download).toMatch(/^image-\d+\.jpg$/);
		expect(open).not.toHaveBeenCalled();
	});

	it("跨源取不到（没有 CORS）时在新标签页打开原图，应用页不动", async () => {
		download();
		fetches[0]?.reject(new TypeError("Failed to fetch"));
		await vi.waitFor(() => expect(open).toHaveBeenCalledTimes(1));
		expect(open).toHaveBeenCalledWith(
			"https://img.example.com/pic",
			"_blank",
			"noopener",
		);
		expect(clicked).toEqual([]);
	});
});
