/**
 * 设置 → Antigravity（M50）：风险确认之前不能启用；启用让模型目录与 AI 数据同意失效；登录对话框显示授权地址、
 * 授权码去空白后提交并刷新目录，中途关掉会取消登录；账号要处理时的顶部警示条。走 mock 后端。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { aiDataConsentKey } from "../../api/ai-consent-queries";
import { modelCatalogKeys } from "../../api/model-catalog-queries";
import { MockServer } from "../../mock/server";
import AntigravitySettings from "./AntigravitySettings";

let server: MockServer;
let sent: { method: string; path: string; body: unknown }[];

beforeEach(() => {
	server = new MockServer();
	sent = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const u = new URL(req.url);
			if (req.method !== "GET" && u.pathname.startsWith("/api/v1/antigravity"))
				sent.push({
					method: req.method,
					path: u.pathname,
					body:
						req.method === "PUT" || u.pathname.endsWith("/code")
							? await req.clone().json()
							: null,
				});
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
});

/** 挂载页面；目录与同意先放一份缓存，好断言它们被失效。 */
function mount() {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	qc.setQueryData(modelCatalogKeys.all, { models: [] });
	qc.setQueryData(aiDataConsentKey, { required: false });
	render(
		<QueryClientProvider client={qc}>
			<AntigravitySettings />
		</QueryClientProvider>,
	);
	const invalidated = () => ({
		catalog: qc.getQueryState(modelCatalogKeys.all)?.isInvalidated,
		consent: qc.getQueryState(aiDataConsentKey)?.isInvalidated,
	});
	return { invalidated };
}

describe("设置 → Antigravity", () => {
	it("确认风险之前不能启用；确认后启用，并让模型目录与同意重新读取", async () => {
		server.antigravity.status = {
			...server.antigravity.status,
			enabled: false,
			riskAckAt: undefined,
		};
		const { invalidated } = mount();
		const toggle = await screen.findByRole("switch", {
			name: "启用 Antigravity 模型",
		});
		expect(toggle).toBeDisabled();
		expect(
			screen.getByText(/repurposing the Antigravity harness/),
		).toBeVisible();

		fireEvent.click(screen.getByRole("checkbox", { name: /我已阅读上述条款/ }));
		await waitFor(() => expect(toggle).toBeEnabled());
		expect(sent).toEqual([
			{
				method: "PUT",
				path: "/api/v1/antigravity/settings",
				body: { acknowledgeRisk: true },
			},
		]);

		fireEvent.click(toggle);
		await waitFor(() => expect(toggle).toBeChecked());
		expect(sent[1]?.body).toEqual({ enabled: true });
		expect(invalidated()).toEqual({ catalog: true, consent: true });
	});

	it("登录：显示授权地址，授权码去空白后提交，账号变为可用并刷新目录", async () => {
		await server.handleFetch(
			new Request("http://x/api/v1/antigravity/account", { method: "DELETE" }),
		);
		const { invalidated } = mount();
		const signIn = await screen.findByRole("button", { name: "登录" });
		expect(invalidated().catalog).toBe(false);
		fireEvent.click(signIn);

		const dialog = await screen.findByTestId("antigravity-login");
		const link = await within(dialog).findByTestId("antigravity-login-url");
		expect(link.getAttribute("href")).toMatch(
			/^https:\/\/accounts\.google\.com\//,
		);
		fireEvent.change(within(dialog).getByRole("textbox", { name: "授权码" }), {
			target: { value: "  4/0AbC-code \n" },
		});
		fireEvent.click(screen.getByRole("button", { name: "完成登录" }));

		await waitFor(() =>
			expect(screen.queryByTestId("antigravity-login")).toBeNull(),
		);
		const code = sent.find((s) => s.path.endsWith("/code"));
		expect(code?.body).toEqual({ code: "4/0AbC-code" });
		expect(await screen.findByText("可用")).toBeVisible();
		expect(screen.getByText("Gemini 4 Carbon")).toBeVisible();
		expect(invalidated()).toEqual({ catalog: true, consent: true });
	});

	it("登录对话框没提交就关掉：取消这次登录", async () => {
		await server.handleFetch(
			new Request("http://x/api/v1/antigravity/account", { method: "DELETE" }),
		);
		mount();
		fireEvent.click(await screen.findByRole("button", { name: "登录" }));
		const dialog = await screen.findByTestId("antigravity-login");
		await within(dialog).findByTestId("antigravity-login-url");
		fireEvent.click(screen.getByRole("button", { name: "取消" }));
		await waitFor(() =>
			expect(sent.map((s) => `${s.method} ${s.path}`)).toEqual([
				"POST /api/v1/antigravity/login",
				"DELETE /api/v1/antigravity/login/lg_mock_1",
			]),
		);
	});

	it("要求验证时顶部警示条给出验证链接", async () => {
		const verify = "https://accounts.google.com/signin/continue?verify=1";
		server.antigravity.status = {
			...server.antigravity.status,
			account: { state: "verification", detail: verify },
		};
		mount();
		const link = await screen.findByTestId("antigravity-verify");
		expect(link.getAttribute("href")).toBe(verify);
		expect(screen.getByRole("alert")).toHaveTextContent(
			"Google 要求验证这个账号",
		);
	});

	it("被停用时警示条显示停用原文，不给验证链接", async () => {
		server.antigravity.status = {
			...server.antigravity.status,
			account: {
				state: "suspended",
				detail: "403 PERMISSION_DENIED reason: TOS_VIOLATION",
			},
		};
		mount();
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent("Antigravity 访问已被停用");
		expect(alert).toHaveTextContent("TOS_VIOLATION");
		expect(screen.queryByTestId("antigravity-verify")).toBeNull();
	});
});
