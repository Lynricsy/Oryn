/**
 * 读图片字节：页面 CSP 的 `connect-src 'self'` 不放行 `blob:` / `data:` / 外站，这里的 fetch 替身照样拒绝它们，
 * 所以本机图片只要走了 fetch 就读不出来。真实 CSP 下的整条路径由 scripts/web-csp-probe.ts 验证。
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../i18n";
import { createImageUrl, readImageBlob, revokeImageUrl } from "./image-blob";

const bytes = async (b: Blob) => [...new Uint8Array(await b.arrayBuffer())];
let respond: () => Promise<Response>;

beforeEach(() => {
	respond = async () => new Response("remote");
	vi.stubGlobal(
		"fetch",
		vi.fn(async (src: string) => {
			if (new URL(src, location.href).origin !== location.origin)
				throw new TypeError("Failed to fetch");
			return respond();
		}),
	);
	let n = 0;
	URL.createObjectURL = vi.fn(() => `blob:${location.origin}/${++n}`);
	URL.revokeObjectURL = vi.fn();
});
afterEach(() => {
	vi.unstubAllGlobals();
	Reflect.deleteProperty(URL, "createObjectURL");
	Reflect.deleteProperty(URL, "revokeObjectURL");
});

describe("readImageBlob", () => {
	it("本机对象地址直接回登记的那份；释放后说明已失效", async () => {
		const file = new File([new Uint8Array([1, 2, 3])], "a.png");
		const url = createImageUrl(file);
		expect(await readImageBlob(url)).toBe(file);
		revokeImageUrl(url);
		await expect(readImageBlob(url)).rejects.toThrow(i18n.t("imageRead.gone"));
	});

	it("data: 地址就地解码：base64 与百分号编码", async () => {
		const png = await readImageBlob("data:image/png;base64,iVD/AA==");
		expect(png.type).toBe("image/png");
		expect(await bytes(png)).toEqual([0x89, 0x50, 0xff, 0x00]);
		const svg = await readImageBlob(
			"data:image/svg+xml;utf8,%3Csvg%3E%E5%9B%BE%3C/svg%3E",
		);
		expect(svg.type).toBe("image/svg+xml");
		expect(await bytes(svg)).toEqual([
			...new TextEncoder().encode("<svg>图</svg>"),
		]);
	});

	it("外站、断网与服务端拒绝各给出自己的原因", async () => {
		await expect(readImageBlob("https://img.example.com/a")).rejects.toThrow(
			i18n.t("imageRead.external"),
		);
		respond = async () => new Response(null, { status: 404 });
		await expect(readImageBlob("/a.png")).rejects.toThrow("404");
		respond = () => Promise.reject(new TypeError("Failed to fetch"));
		await expect(readImageBlob("/a.png")).rejects.toThrow(
			i18n.t("imageRead.network"),
		);
	});
});
