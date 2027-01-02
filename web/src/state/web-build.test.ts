import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
	CHECK_GAP_MS,
	CONFIRM_MS,
	watchWebBuild,
	webBuildStore,
} from "./web-build";

const html = (...names: string[]) =>
	`<!doctype html><html><head><link rel="stylesheet" href="/assets/index-0.css">${names
		.map((n) => `<script type="module" src="/assets/index-${n}.js"></script>`)
		.join("")}</head><body><div id="root"></div></body></html>`;
const page = (body: string, init: ResponseInit = {}) =>
	new Response(body, { headers: { "content-type": "text/html" }, ...init });

describe("watchWebBuild", () => {
	let serve: () => Response | Promise<Response>;
	let inView = false;
	let reconnect: () => void = () => undefined;
	let stop: () => void;
	const net = vi.fn(async (_url: string, _init: RequestInit) => serve());
	const state = () => webBuildStore.getState();
	const pass = (ms: number) => vi.advanceTimersByTimeAsync(ms);
	const gives = (...names: string[]) => {
		serve = () => page(html(...names));
	};

	beforeEach(() => {
		vi.useFakeTimers();
		sessionStorage.clear();
		net.mockClear();
		vi.stubGlobal("fetch", net);
		document.head.innerHTML =
			'<link rel="stylesheet" href="/assets/index-0.css"><script type="module" src="/assets/index-a.js"></script>';
		webBuildStore.setState({ served: null, card: false });
		inView = false;
		stop = watchWebBuild({
			onReconnected: (cb) => {
				reconnect = cb;
				return () => undefined;
			},
			rowInView: () => inView,
		});
	});
	afterEach(() => {
		stop();
		document.head.innerHTML = "";
		vi.unstubAllGlobals();
		vi.useRealTimers();
	});

	it("重连后取到另一份网页，隔一会儿还是它才提示；取的时候不走缓存", async () => {
		gives("b");
		reconnect();
		await pass(CONFIRM_MS - 1);
		expect(state().served).toBeNull();
		await pass(1);
		expect(state().served).toContain("index-b.js");
		expect(state().card).toBe(true);
		for (const [url, init] of net.mock.calls) {
			expect(url).toBe("/");
			expect(init.cache).toBe("no-store");
		}
	});

	it("网页没换（只升级了后端，或本页后来又加载了别的分块）：不提示", async () => {
		const extra = document.createElement("link");
		extra.setAttribute("href", "/assets/settings-9.css");
		document.head.append(extra);
		gives("a");
		reconnect();
		await pass(CHECK_GAP_MS * 3);
		expect(state().served).toBeNull();
		expect(net).toHaveBeenCalledTimes(1);
	});

	it.each([
		["代理错误页", () => page("<h1>Bad gateway</h1>", { status: 502 })],
		["别人的登录页", () => page("<form>Sign in</form>")],
		["别的程序的页面", () => page(html("x").replace('id="root"', ""))],
		[
			"不是网页",
			() =>
				new Response("{}", { headers: { "content-type": "application/json" } }),
		],
		["断网", () => Promise.reject(new TypeError("offline"))],
	])("%s 不算新版，试几次就停", async (_what, answer) => {
		serve = answer;
		reconnect();
		await pass(CHECK_GAP_MS * 10);
		expect(state().served).toBeNull();
		expect(net).toHaveBeenCalledTimes(3);
	});

	it("一分钟里来几次只取一次，最后一次不会漏", async () => {
		gives("a");
		for (let i = 0; i < 5; i++) {
			reconnect();
			document.dispatchEvent(new Event("visibilitychange"));
			await pass(1000);
		}
		expect(net).toHaveBeenCalledTimes(1);
		gives("b");
		await pass(CHECK_GAP_MS + CONFIRM_MS);
		expect(net).toHaveBeenCalledTimes(3);
		expect(state().served).toContain("index-b.js");
	});

	it("升级到一半新旧来回：不闪；稳下来才提示，卡片只出一次", async () => {
		let n = 0;
		serve = () => page(html(n++ % 2 ? "a" : "b"));
		const seen = new Set<string | null>();
		const off = webBuildStore.subscribe((s) => seen.add(s.served));
		for (let i = 0; i < 6; i++) {
			reconnect();
			await pass(CHECK_GAP_MS + CONFIRM_MS);
		}
		expect(seen.size).toBe(0);
		off();
		gives("b");
		reconnect();
		await pass(CHECK_GAP_MS + CONFIRM_MS * 2);
		expect(state()).toMatchObject({ card: true });
		webBuildStore.setState({ card: false });
		gives("a");
		reconnect();
		await pass(CHECK_GAP_MS + CONFIRM_MS);
		expect(state().served).toBeNull();
		gives("b");
		reconnect();
		await pass(CHECK_GAP_MS + CONFIRM_MS);
		expect(state().served).toContain("index-b.js");
		expect(state().card).toBe(false);
	});

	it("没刷新时又退回旧版：另算一次", async () => {
		gives("b");
		reconnect();
		await pass(CONFIRM_MS);
		webBuildStore.setState({ card: false });
		gives("old");
		reconnect();
		await pass(CHECK_GAP_MS + CONFIRM_MS);
		expect(state().served).toContain("index-old.js");
		expect(state().card).toBe(true);
	});

	it("侧栏那一行看得见时不另出卡片", async () => {
		inView = true;
		gives("b");
		reconnect();
		await pass(CONFIRM_MS);
		expect(state().served).toContain("index-b.js");
		expect(state().card).toBe(false);
	});

	it("页面在后台时不取，回到前台再取", async () => {
		const hidden = vi
			.spyOn(document, "visibilityState", "get")
			.mockReturnValue("hidden");
		gives("b");
		reconnect();
		await pass(CHECK_GAP_MS);
		expect(net).not.toHaveBeenCalled();
		hidden.mockReturnValue("visible");
		document.dispatchEvent(new Event("visibilitychange"));
		await pass(CONFIRM_MS);
		expect(state().served).toContain("index-b.js");
		hidden.mockRestore();
	});
});
