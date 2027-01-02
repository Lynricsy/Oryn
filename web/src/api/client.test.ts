import { afterEach, describe, expect, it, vi } from "vitest";
import {
	api,
	DEFAULT_GET_TIMEOUT_MS,
	rawFetch,
	unwrap,
	WS_TICKET_TIMEOUT_MS,
} from "./client";

function hangingFetch() {
	return vi.fn((_input: RequestInfo | URL, init?: RequestInit) => {
		return new Promise<Response>((_resolve, reject) => {
			const sig = init?.signal;
			if (sig?.aborted) {
				reject(sig.reason ?? new DOMException("Aborted", "AbortError"));
				return;
			}
			sig?.addEventListener("abort", () => {
				reject(sig.reason ?? new DOMException("Aborted", "AbortError"));
			});
		});
	});
}

describe("client fetch timeout", () => {
	afterEach(() => {
		vi.useRealTimers();
		vi.unstubAllGlobals();
		vi.restoreAllMocks();
	});

	it("普通 GET 请求挂死超过默认超时时抛出 TimeoutError", async () => {
		vi.useFakeTimers();
		vi.stubGlobal("fetch", hangingFetch());
		const req = unwrap(api.GET("/api/v1/me"));
		const settled = expect(req).rejects.toMatchObject({ name: "TimeoutError" });
		await vi.advanceTimersByTimeAsync(DEFAULT_GET_TIMEOUT_MS);
		await settled;
	});

	it("对话目录等得比服务端的 20 秒期限久：慢盘上第 19 秒才回也收得到", async () => {
		vi.useFakeTimers();
		vi.stubGlobal(
			"fetch",
			vi.fn(
				(_input: RequestInfo | URL, init?: RequestInit) =>
					new Promise<Response>((done, reject) => {
						init?.signal?.addEventListener("abort", () =>
							reject(init.signal?.reason),
						);
						setTimeout(() => done(Response.json({ turns: [] })), 19_000);
					}),
			),
		);
		const req = unwrap(
			api.GET("/api/v1/threads/{id}/outline", {
				params: { path: { id: "T-1" } },
			}),
		);
		const settled = expect(req).resolves.toEqual({ turns: [] });
		await vi.advanceTimersByTimeAsync(19_000);
		await settled;
	});

	it("ws-ticket 请求挂死超过 WS_TICKET_TIMEOUT_MS 即快速超时", async () => {
		vi.useFakeTimers();
		vi.stubGlobal("fetch", hangingFetch());
		const req = unwrap(api.POST("/api/v1/ws-ticket"));
		const settled = expect(req).rejects.toMatchObject({ name: "TimeoutError" });
		await vi.advanceTimersByTimeAsync(WS_TICKET_TIMEOUT_MS);
		await settled;
	});

	it("调用方传入的 signal 先行取消时立即透传取消而不必等默认超时", async () => {
		vi.useFakeTimers();
		vi.stubGlobal("fetch", hangingFetch());
		const ac = new AbortController();
		const req = unwrap(api.GET("/api/v1/me", { signal: ac.signal }));
		const settled = expect(req).rejects.toMatchObject({ name: "AbortError" });
		ac.abort(new DOMException("Cancelled", "AbortError"));
		await settled;
	});

	it("rawFetch 只读请求（无 body）同样具备超时保护", async () => {
		vi.useFakeTimers();
		vi.stubGlobal("fetch", hangingFetch());
		const req = rawFetch("/api/v1/agent-config/files/AGENTS.md");
		const settled = expect(req).rejects.toMatchObject({ name: "TimeoutError" });
		await vi.advanceTimersByTimeAsync(30_000);
		await settled;
	});
});
