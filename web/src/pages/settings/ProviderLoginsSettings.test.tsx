import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { aiDataConsentKey } from "../../api/ai-consent-queries";
import { modelCatalogKeys } from "../../api/model-catalog-queries";
import { ConfirmHost } from "../../components/ui/ConfirmHost";
import { MockServer } from "../../mock/server";
import { SettingsPage } from "../SettingsPage";

let server: MockServer;
let client: QueryClient;
let requests: Request[];

beforeEach(() => {
	server = new MockServer();
	client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	requests = [];
	vi.stubGlobal("fetch", async (req: Request) => {
		requests.push(req.clone());
		return (
			(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
		);
	});
});

afterEach(() => {
	client.clear();
	vi.unstubAllGlobals();
});

function mount(provider = "stencil") {
	client.setQueryData(modelCatalogKeys.all, { models: [] });
	client.setQueryData(aiDataConsentKey, { required: false });
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter
				initialEntries={[`/settings/provider-logins?provider=${provider}`]}
			>
				<SettingsPage section="provider-logins" />
				<ConfirmHost />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

function expectPrivate(value: string) {
	expect(requests.some((req) => req.url.includes(value))).toBe(false);
	expect(
		JSON.stringify(
			client
				.getQueryCache()
				.getAll()
				.map((q) => q.state),
		),
	).not.toContain(value);
	expect(
		JSON.stringify(
			client
				.getMutationCache()
				.getAll()
				.map((m) => m.state),
		),
	).not.toContain(value);
}

describe("供应商登录", () => {
	it("旧链接直接选中 Antigravity，切换后可查看 Stencil 的多种模型和配额", async () => {
		mount("antigravity");
		expect(
			await screen.findByRole("switch", { name: "启用 Antigravity 模型" }),
		).toBeVisible();
		fireEvent.click(screen.getByRole("link", { name: "Stencil" }));
		expect(await screen.findByText("stencil/claude-sonnet-5")).toBeVisible();
		expect(screen.getByText("stencil/gpt-6-astra")).toBeVisible();
		expect(screen.getByRole("meter", { name: /5h/ })).toHaveAttribute(
			"aria-valuenow",
			"32",
		);
		expect(screen.getByText(/可用重置次数/)).toHaveTextContent("0");
	});

	it("密钥只通过请求体交给控制面，登出确认只影响所选账号", async () => {
		mount();
		await screen.findByText("owner@example.com");
		fireEvent.click(
			await screen.findByRole("button", { name: "使用 API Key" }),
		);
		const key = "example-stencil-value";
		fireEvent.change(
			screen.getByLabelText("Stencil API Key", { selector: "input" }),
			{
				target: { value: ` ${key} ` },
			},
		);
		fireEvent.click(screen.getByRole("button", { name: "保存" }));
		const credential = await screen.findByText("API Key", { exact: true });
		const request = requests.find((req) => req.url.endsWith("/stencil/key"));
		expect(await request?.json()).toEqual({ apiKey: key });
		expectPrivate(key);
		expect(client.getQueryState(modelCatalogKeys.all)?.isInvalidated).toBe(
			true,
		);
		expect(client.getQueryState(aiDataConsentKey)?.isInvalidated).toBe(true);
		const row = credential.closest("li");
		if (!row) throw new Error("缺少账号行");
		const remove = within(row).getByRole("button", {
			name: "登出",
		});
		fireEvent.click(remove);
		fireEvent.click(await screen.findByTestId("confirm-cancel"));
		expect(credential).toBeVisible();
		fireEvent.click(remove);
		fireEvent.click(await screen.findByTestId("confirm-ok"));
		await waitFor(() => expect(credential).not.toBeInTheDocument());
		expect(screen.getByText("owner@example.com")).toBeVisible();
	});

	it.each([
		["openai-codex", "OAuth 登录"],
		["anthropic", "长期授权"],
	])("%s 提交完整回调后显示账号，缓存不含回调码", async (provider, label) => {
		mount(provider);
		await screen.findByText("尚未登录");
		fireEvent.click(screen.getByRole("button", { name: label }));
		const callback =
			provider === "anthropic"
				? "private-example#demo"
				: "http://localhost:1455/auth/callback?code=private-example&state=demo";
		const input = await screen.findByLabelText(
			provider === "anthropic" ? "回调地址或授权码" : "完整回调地址",
		);
		fireEvent.change(input, { target: { value: ` ${callback} ` } });
		fireEvent.click(screen.getByRole("button", { name: "完成登录" }));
		expect(await screen.findByText("owner@example.com")).toBeVisible();
		expect(
			await requests.find((req) => req.url.endsWith("/code"))?.json(),
		).toEqual({ code: callback });
		expectPrivate("private-example");
	});

	it("设备码授权后自动取回账号，不需要手动提交回调", async () => {
		mount("openai-codex");
		await screen.findByText("尚未登录");
		fireEvent.click(screen.getByRole("button", { name: "设备码登录" }));
		expect(await screen.findByText("ABCD-EFGH")).toBeVisible();
		expect(
			await screen.findByText("owner@example.com", {}, { timeout: 3500 }),
		).toBeVisible();
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(requests.some((req) => req.url.endsWith("/code"))).toBe(false);
	});

	it("离开有待处理授权的页面会释放登录会话", async () => {
		const view = mount("anthropic");
		await screen.findByText("尚未登录");
		fireEvent.click(screen.getByRole("button", { name: "OAuth 登录" }));
		await screen.findByLabelText("回调地址或授权码");
		view.unmount();
		mount("openai-codex");
		await screen.findByText("尚未登录");
		fireEvent.click(screen.getByRole("button", { name: "设备码登录" }));
		expect(await screen.findByText("ABCD-EFGH")).toBeVisible();
	});

	it("设备登录只展示设备码，关闭弹窗释放登录会话", async () => {
		mount("openai-codex");
		await screen.findByText("尚未登录");
		fireEvent.click(screen.getByRole("button", { name: "设备码登录" }));
		expect(await screen.findByText("ABCD-EFGH")).toBeVisible();
		expect(screen.queryByLabelText(/回调地址/)).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "取消" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(
			requests.some(
				(req) =>
					req.method === "DELETE" &&
					req.url.includes("/provider-logins/login/"),
			),
		).toBe(true);
		fireEvent.click(screen.getByRole("button", { name: "OAuth 登录" }));
		expect(await screen.findByLabelText("完整回调地址")).toBeVisible();
	});
});
