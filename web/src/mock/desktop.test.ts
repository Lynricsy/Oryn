/**
 * mock 建线程的 Profile 预检（M8）：只对新 orb 解析项目默认并检查占用；挂到已有 orb 不解析、不冲突。
 * 桌面出口（M36）：`OrbDesktop.proxy` 的计算、`PUT …/desktop/proxy`、Profile 的 `proxyId` 与删除代理的 409 引用方。
 */
import { describe, expect, it } from "vitest";
import type { Orb, Schemas } from "../api/client";
import {
	BROWSER_PROFILE_IDS,
	BROWSER_PROXY_IDS,
	DESKTOP_THREADS,
	projects,
} from "./fixtures";
import { MockServer } from "./server";

async function createThread(s: MockServer, body: unknown) {
	const res = await s.handleFetch(
		new Request("http://x/api/v1/threads", {
			method: "POST",
			body: JSON.stringify(body),
		}),
	);
	if (!res) throw new Error("mock 未处理 POST threads");
	return { status: res.status, json: await res.json() };
}

const ORYN = projects.find((p) => p.defaultBrowserProfileId);

describe("mock 建线程的 Profile 预检", () => {
	it("夹具前提：项目默认 Profile 已被主 orb 独占，新 orb 跟随默认时 409", async () => {
		expect(ORYN).toBeDefined();
		const r = await createThread(new MockServer(), {
			prompt: "x",
			projectId: ORYN?.id,
			executor: { kind: "new_orb" },
		});
		expect(r.status).toBe(409);
		expect(r.json.code).toBe("profile_in_use");
	});

	it("挂到已有 orb：不解析项目默认 Profile，不报冲突", async () => {
		const r = await createThread(new MockServer(), {
			prompt: "x",
			projectId: ORYN?.id,
			executor: { kind: "orb", orbId: "orb-01jcz8m3w4x5y6z7a8b9c0d1e2" },
		});
		expect(r.status).toBe(201);
		expect(r.json.thread.id).toMatch(/^T-mock-/);
	});
});

async function call(
	s: MockServer,
	method: string,
	path: string,
	body?: unknown,
) {
	const res = await s.handleFetch(
		new Request(`http://x/api/v1/${path}`, {
			method,
			...(body === undefined ? {} : { body: JSON.stringify(body) }),
		}),
	);
	if (!res) throw new Error(`mock 未处理 ${method} ${path}`);
	const text = await res.text();
	return { status: res.status, json: text ? JSON.parse(text) : undefined };
}

async function orbOf(s: MockServer, threadId: string): Promise<Orb> {
	const { json } = await call(s, "GET", "orbs");
	const orb = (json.orbs as Orb[]).find((o) => o.threadIds.includes(threadId));
	if (!orb) throw new Error(`没有线程 ${threadId} 的 orb`);
	return orb;
}

describe("mock 桌面出口（M36）", () => {
	it("跟随 Profile 绑定的代理；PUT 直连 / 指定代理 / 跟随改临时覆盖", async () => {
		const s = new MockServer();
		const orb = await orbOf(s, DESKTOP_THREADS.connected);
		expect(orb.desktop?.proxy).toMatchObject({
			choice: "follow",
			effective: {
				mode: "proxy",
				proxyId: BROWSER_PROXY_IDS.home,
				proxyName: "家里宽带",
				source: "profile",
			},
			supported: true,
		});
		let r = await call(s, "PUT", `orbs/${orb.id}/desktop/proxy`, {
			choice: "direct",
		});
		expect(r.json.desktop.proxy).toMatchObject({
			choice: "direct",
			effective: { mode: "direct", source: "override" },
		});
		r = await call(s, "PUT", `orbs/${orb.id}/desktop/proxy`, {
			choice: "proxy",
			proxyId: BROWSER_PROXY_IDS.corp,
		});
		expect(r.json.desktop.proxy).toMatchObject({
			choice: "proxy",
			proxyId: BROWSER_PROXY_IDS.corp,
			effective: { proxyName: "公司出口", source: "override" },
		});
		r = await call(s, "PUT", `orbs/${orb.id}/desktop/proxy`, {
			choice: "proxy",
			proxyId: "bpx_missing",
		});
		expect(r.status).toBe(404);
		r = await call(s, "PUT", `orbs/${orb.id}/desktop/proxy`, {
			choice: "follow",
		});
		expect(r.json.desktop.proxy.effective.source).toBe("profile");
	});

	it("旧 orbd 不支持出口代理：supported=false，PUT 回 409 orbd_outdated", async () => {
		const s = new MockServer();
		const orb = await orbOf(s, DESKTOP_THREADS.inUse);
		expect(orb.desktop?.proxy?.supported).toBe(false);
		const r = await call(s, "PUT", `orbs/${orb.id}/desktop/proxy`, {
			choice: "direct",
		});
		expect(r.status).toBe(409);
		expect(r.json.code).toBe("orbd_outdated");
	});

	it("删除代理的 409 引用方来自 Profile 的 proxyId 与 orb 的临时覆盖；解除后可删，夹具里的出错随切换清除", async () => {
		const s = new MockServer();
		const home = BROWSER_PROXY_IDS.home;
		let r = await call(s, "DELETE", `browser-proxies/${home}`);
		expect(r.status).toBe(409);
		expect(r.json.profiles).toEqual([
			{ id: BROWSER_PROFILE_IDS.work, name: "工作账号" },
		]);
		expect(r.json.orbs).toHaveLength(1);
		const docker = r.json.orbs[0].id as string;

		r = await call(s, "PATCH", `browser-profiles/${BROWSER_PROFILE_IDS.work}`, {
			proxyId: "",
		});
		expect(r.json.proxyId).toBeUndefined();
		expect(r.json.proxyName).toBeUndefined();
		const { json } = await call(s, "GET", "orbs");
		const before = (json.orbs as Orb[]).find((o) => o.id === docker);
		expect(before?.desktop?.proxy?.error?.code).toBe("proxy_auth_failed");
		r = await call(s, "PUT", `orbs/${docker}/desktop/proxy`, {
			choice: "follow",
		});
		expect(r.json.desktop.proxy.error).toBeUndefined();
		r = await call(s, "DELETE", `browser-proxies/${home}`);
		expect(r.status).toBe(204);
	});

	it("Profile 的 proxyName 跟随代理改名；绑定不存在的代理回 404", async () => {
		const s = new MockServer();
		await call(s, "PATCH", `browser-proxies/${BROWSER_PROXY_IDS.home}`, {
			name: "家宽",
		});
		const { json } = await call(s, "GET", "browser-profiles");
		const work = (json.profiles as Schemas["BrowserProfile"][]).find(
			(p) => p.id === BROWSER_PROFILE_IDS.work,
		);
		expect(work?.proxyName).toBe("家宽");
		const r = await call(
			s,
			"PATCH",
			`browser-profiles/${BROWSER_PROFILE_IDS.shop}`,
			{ proxyId: "bpx_missing" },
		);
		expect(r.status).toBe(404);
		expect(r.json.code).toBe("proxy_not_found");
	});
});
