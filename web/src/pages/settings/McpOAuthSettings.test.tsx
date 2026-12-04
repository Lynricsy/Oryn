/**
 * 设置 → MCP 授权（M42）：列表的 URL、引用来源（项目名经项目列表解析）、状态与细节；授权调 POST 并打开返回的地址；
 * 断开前确认；登记客户端时 secret 留空不进 PUT 体；回调 query 的结果提示；空列表的说明。走 mock 后端。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import {
	afterEach,
	beforeEach,
	describe,
	expect,
	it,
	type Mock,
	vi,
} from "vitest";
import { MOCK_MCP_OAUTH_KEYS } from "../../mock/mcp-oauth";
import { MockServer } from "../../mock/server";
import { answerConfirm } from "../../test/confirm";
import McpOAuthSettings from "./McpOAuthSettings";

let server: MockServer;
let sent: { method: string; path: string; body: unknown }[];
let open: Mock<Window["open"]>;
/** 非空时 authorize 回这个错误码（409） */
let failAuthorize: string | null;

beforeEach(() => {
	server = new MockServer();
	sent = [];
	open = vi.fn<Window["open"]>(() => null);
	failAuthorize = null;
	vi.stubGlobal("open", open);
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const u = new URL(req.url);
			if (req.method !== "GET" && u.pathname.startsWith("/api/v1/mcp/"))
				sent.push({
					method: req.method,
					path: u.pathname,
					body: req.method === "PUT" ? await req.clone().json() : null,
				});
			if (failAuthorize && u.pathname.endsWith("/authorize"))
				return Response.json(
					{ code: failAuthorize, message: failAuthorize },
					{ status: 409 },
				);
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
});

function Where() {
	const loc = useLocation();
	return <span data-testid="where">{loc.pathname + loc.search}</span>;
}

function mount(path = "/settings/mcp") {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route
						path="/settings/mcp"
						element={
							<>
								<McpOAuthSettings />
								<Where />
							</>
						}
					/>
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** 服务器所在的行（定位钩子挂在行标题上）。 */
async function row(key: string): Promise<HTMLElement> {
	await waitFor(() =>
		expect(document.querySelector(`[data-mcp-oauth="${key}"]`)).not.toBeNull(),
	);
	return document
		.querySelector(`[data-mcp-oauth="${key}"]`)
		?.closest("li") as HTMLElement;
}

const K = MOCK_MCP_OAUTH_KEYS;

describe("设置 → MCP 授权", () => {
	it("每行显示 URL、引用来源（项目名）、状态与细节", async () => {
		mount();
		const notion = await row(K.notion);
		expect(notion).toHaveTextContent("https://mcp.notion.com/mcp");
		expect(notion).toHaveTextContent("全局 · notion");
		await waitFor(() => expect(notion).toHaveTextContent("Oryn · notion"));
		expect(notion).toHaveTextContent("未授权");
		expect(
			within(notion).getByRole("button", { name: "授权" }),
		).toBeInTheDocument();

		const sentry = await row(K.sentry);
		expect(sentry).toHaveTextContent("oryn-core · sentry");
		expect(sentry).toHaveTextContent("已授权");
		expect(sentry).toHaveTextContent("org:read project:read event:read");
		expect(sentry).toHaveTextContent("令牌到期");
		expect(sentry).toHaveTextContent("动态注册");
		expect(sentry).not.toHaveTextContent("clientSecret 不会生效");
	});

	it("reauth 行显示「需要重新授权」、最近错误与 clientSecret 被忽略的提示", async () => {
		mount();
		const jira = await row(K.atlassian);
		expect(jira).toHaveTextContent("需要重新授权");
		expect(jira).toHaveTextContent("invalid_grant");
		expect(jira).toHaveTextContent(
			"mcp.json 里的 clientSecret 不会生效，请在这里登记",
		);
		expect(
			within(jira).getByRole("button", { name: "重新授权" }),
		).toBeInTheDocument();
	});

	it("点授权：POST authorize，并打开返回的授权地址", async () => {
		mount();
		const notion = await row(K.notion);
		fireEvent.click(within(notion).getByRole("button", { name: "授权" }));
		await waitFor(() => expect(open).toHaveBeenCalledTimes(1));
		expect(sent).toEqual([
			{
				method: "POST",
				path: `/api/v1/mcp/oauth/${K.notion}/authorize`,
				body: null,
			},
		]);
		const url = String(open.mock.calls[0]?.[0]);
		expect(url).toMatch(/^https:\/\/auth\.example\.com\/oauth\/authorize\?/);
		expect(new URL(url).searchParams.get("state")).toBe(`mock-${K.notion}`);
		expect(open.mock.calls[0]?.[1]).toBe("_blank");
		// 弹窗被拦时的手动入口
		expect(await screen.findByTestId("mcp-oauth-open")).toHaveAttribute(
			"href",
			url,
		);
		// mock 当作随即授权完成：列表刷新后是「已授权」
		await waitFor(() => expect(notion).toHaveTextContent("已授权"));
	});

	it("⋯ → 断开：先弹确认，取消不发请求，确认后发 DELETE", async () => {
		mount();
		const sentry = await row(K.sentry);
		const disconnect = async () => {
			fireEvent.click(
				within(sentry).getByRole("button", {
					name: "https://mcp.sentry.dev/mcp 的更多操作",
				}),
			);
			fireEvent.click(await screen.findByRole("menuitem", { name: "断开" }));
		};
		await disconnect();
		expect((await answerConfirm(false)).title).toBe(
			"断开 https://mcp.sentry.dev/mcp？",
		);
		expect(sent).toEqual([]);
		await disconnect();
		await answerConfirm(true);
		await waitFor(() =>
			expect(sent).toEqual([
				{ method: "DELETE", path: `/api/v1/mcp/oauth/${K.sentry}`, body: null },
			]),
		);
		await waitFor(() => expect(sentry).toHaveTextContent("未授权"));
	});

	it("未授权的行没有「断开」", async () => {
		mount();
		const notion = await row(K.notion);
		fireEvent.click(
			within(notion).getByRole("button", {
				name: "https://mcp.notion.com/mcp 的更多操作",
			}),
		);
		expect(
			await screen.findByRole("menuitem", { name: "登记客户端" }),
		).toBeInTheDocument();
		expect(screen.queryByRole("menuitem", { name: "断开" })).toBeNull();
	});

	it("登记客户端：已有 secret 显示「已设置」，留空保存时 PUT 体不带 clientSecret", async () => {
		mount();
		const jira = await row(K.atlassian);
		fireEvent.click(
			within(jira).getByRole("button", {
				name: "https://mcp.atlassian.com/v1/sse 的更多操作",
			}),
		);
		fireEvent.click(
			await screen.findByRole("menuitem", { name: "登记客户端" }),
		);
		const form = await screen.findByTestId("mcp-oauth-client");
		expect(within(form).getByLabelText("Client ID")).toHaveValue("oryn-jira");
		expect(form).toHaveTextContent("已设置");
		expect(within(form).getByLabelText("Client Secret")).toHaveValue("");
		fireEvent.click(screen.getByRole("button", { name: "保存" }));
		await waitFor(() =>
			expect(sent).toEqual([
				{
					method: "PUT",
					path: `/api/v1/mcp/oauth/${K.atlassian}/client`,
					body: { clientId: "oryn-jira" },
				},
			]),
		);
		await waitFor(() =>
			expect(screen.queryByTestId("mcp-oauth-client")).toBeNull(),
		);
	});

	it("登记客户端：新填 Client ID 与 Secret 一起 PUT；没有登记时 Client ID 为空不能保存", async () => {
		mount();
		const notion = await row(K.notion);
		fireEvent.click(
			within(notion).getByRole("button", {
				name: "https://mcp.notion.com/mcp 的更多操作",
			}),
		);
		fireEvent.click(
			await screen.findByRole("menuitem", { name: "登记客户端" }),
		);
		const form = await screen.findByTestId("mcp-oauth-client");
		const save = screen.getByRole("button", { name: "保存" });
		expect(form).not.toHaveTextContent("已设置");
		expect(save).toBeDisabled();
		fireEvent.change(within(form).getByLabelText("Client ID"), {
			target: { value: " notion-app " },
		});
		fireEvent.change(within(form).getByLabelText("Client Secret"), {
			target: { value: "s3cret" },
		});
		fireEvent.click(save);
		await waitFor(() =>
			expect(sent).toEqual([
				{
					method: "PUT",
					path: `/api/v1/mcp/oauth/${K.notion}/client`,
					body: { clientId: "notion-app", clientSecret: "s3cret" },
				},
			]),
		);
		await waitFor(() => expect(notion).toHaveTextContent("主人登记"));
	});

	it("登记客户端：清空 Client ID 保存 = 清除登记", async () => {
		mount();
		const jira = await row(K.atlassian);
		fireEvent.click(
			within(jira).getByRole("button", {
				name: "https://mcp.atlassian.com/v1/sse 的更多操作",
			}),
		);
		fireEvent.click(
			await screen.findByRole("menuitem", { name: "登记客户端" }),
		);
		const form = await screen.findByTestId("mcp-oauth-client");
		fireEvent.change(within(form).getByLabelText("Client ID"), {
			target: { value: "" },
		});
		fireEvent.click(screen.getByRole("button", { name: "保存" }));
		await waitFor(() =>
			expect(sent).toEqual([
				{
					method: "PUT",
					path: `/api/v1/mcp/oauth/${K.atlassian}/client`,
					body: { clientId: "" },
				},
			]),
		);
	});

	it("带 ?authorized= 进入：显示授权成功并清掉 query", async () => {
		mount(`/settings/mcp?authorized=${K.sentry}`);
		const notice = await screen.findByTestId("mcp-oauth-notice");
		await waitFor(() =>
			expect(notice).toHaveTextContent("已授权 https://mcp.sentry.dev/mcp"),
		);
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent(
				/^\/settings\/mcp$/,
			),
		);
	});

	it("带 ?error= 进入：已知错误码用专门文案，未知的带上错误码", async () => {
		const view = mount("/settings/mcp?error=state_invalid");
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"授权请求已过期或已经用过",
		);
		view.unmount();
		mount("/settings/mcp?error=weird_thing");
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"授权失败（weird_thing）",
		);
	});

	it("授权失败：已知错误码显示专门文案，不打开任何地址", async () => {
		failAuthorize = "oauth_client_required";
		mount();
		const notion = await row(K.notion);
		fireEvent.click(within(notion).getByRole("button", { name: "授权" }));
		expect(await within(notion).findByRole("alert")).toHaveTextContent(
			"授权服务器不支持动态注册，请先「登记客户端」。",
		);
		expect(open).not.toHaveBeenCalled();
	});

	it("空列表：说明怎样在 mcp.json 里标记", async () => {
		server.mcpOAuth.servers = [];
		mount();
		expect(await screen.findByTestId("mcp-oauth-empty")).toBeInTheDocument();
		expect(document.querySelector("pre")).toHaveTextContent('"oauth": {}');
	});
});
