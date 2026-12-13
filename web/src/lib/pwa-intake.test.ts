/** PWA 分享目标：sw.js 存下的分享经 `takePwaIntake` 原样取回（一次）；预填正文的拼法。 */
import { afterEach, describe, expect, it, vi } from "vitest";
import SOURCE from "../../public/sw.js?raw";
import {
	type FakeCaches,
	FakeResponse,
	fakeCaches,
} from "../test/intake-cache";
import { pwaShareText, takePwaIntake } from "./pwa-intake";

type Handler = (event: Record<string, unknown>) => void;

/** 在内存 Cache Storage 上跑一次 sw.js 的 `POST /intake`，返回分享 id。 */
async function shareViaWorker(
	caches: FakeCaches,
	form: FormData,
): Promise<string> {
	const handlers = new Map<string, Handler>();
	const self = {
		location: { origin: location.origin },
		navigator: { userAgent: "", language: "en" },
		addEventListener: (type: string, fn: Handler) => handlers.set(type, fn),
		caches,
		crypto: globalThis.crypto,
	};
	new Function("self", "Response", SOURCE)(self, FakeResponse);
	let responded: Promise<FakeResponse> | undefined;
	handlers.get("fetch")?.({
		request: {
			method: "POST",
			url: `${location.origin}/intake`,
			formData: async () => form,
		},
		respondWith: (p: Promise<FakeResponse>) => {
			responded = p;
		},
	});
	const r = await responded;
	return (
		new URL(r?.headers.get("location") ?? "").searchParams.get("pwa") ?? ""
	);
}

afterEach(() => vi.unstubAllGlobals());

describe("takePwaIntake", () => {
	it("取回文字与文件（名字、类型、内容不变），取走即删；同一个 id 再取拿到同一份", async () => {
		const caches = fakeCaches();
		vi.stubGlobal("caches", caches);
		const form = new FormData();
		form.set("text", "看看");
		form.set("url", "https://example.com/a");
		form.append(
			"files",
			new File(["%PDF"], "报告 1.pdf", { type: "application/pdf" }),
		);
		form.append("files", new File(["hi"], "a.txt", { type: "text/plain" }));
		const id = await shareViaWorker(caches, form);

		const share = await takePwaIntake(id);
		expect(share).toMatchObject({
			title: "",
			text: "看看",
			url: "https://example.com/a",
			dropped: [],
		});
		expect(share?.files.map((f) => [f.name, f.type])).toEqual([
			["报告 1.pdf", "application/pdf"],
			["a.txt", "text/plain"],
		]);
		expect(await share?.files[1]?.text()).toBe("hi");
		expect(caches.stores.get("oryn-intake")?.size).toBe(0);
		// StrictMode 的二次挂载：缓存已空，仍拿到同一份
		expect(await takePwaIntake(id)).toBe(share);
	});

	it("不存在、id 不合法、浏览器没有 Cache Storage：null", async () => {
		vi.stubGlobal("caches", fakeCaches());
		expect(await takePwaIntake("nothing-here-1")).toBeNull();
		expect(await takePwaIntake("../x")).toBeNull();
		vi.stubGlobal("caches", undefined);
		expect(await takePwaIntake("no-cache-api-1")).toBeNull();
	});
});

describe("pwaShareText", () => {
	it("标题、文字、网址各占一段；文字里已有的标题或网址不重复，标题等于网址时只留网址", () => {
		expect(
			pwaShareText({ title: "文章", text: "", url: "https://x.test/a" }),
		).toBe("文章\n\nhttps://x.test/a");
		// Android 常把网址放在 text 里
		expect(
			pwaShareText({
				title: "文章",
				text: "文章 https://x.test/a",
				url: "https://x.test/a",
			}),
		).toBe("文章 https://x.test/a");
		expect(
			pwaShareText({
				title: "https://x.test/a",
				text: "",
				url: "https://x.test/a",
			}),
		).toBe("https://x.test/a");
		expect(pwaShareText({ title: " ", text: "", url: "" })).toBeNull();
	});
});
