import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { hasRegisteredUnsaved } from "../../lib/leave-page";
import { readConfigDoc } from "../../lib/omp-config";
import { agentFetch, home, resetHome } from "./agent/agent-config-mock";
import SpotlightSettings from "./SpotlightSettings";

const recipient = "model:stencil@cloud.stencil.so";

function setup(
	files: Record<string, string>,
	consented: string[] = [],
	shadowed = false,
) {
	resetHome(files);
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	const writes: string[] = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), "http://x"), init);
			const path = new URL(req.url).pathname;
			if (req.method !== "GET") writes.push(path);
			if (path === "/api/v1/settings/ai-data-consent") {
				return Response.json({
					recipients: [
						{
							id: recipient,
							name: "Stencil",
							host: "cloud.stencil.so",
							purposes: ["chat"],
						},
					],
					consentedRecipientIds: consented,
					consentedAt: consented.length ? 1 : null,
					required: !consented.includes(recipient),
				});
			}
			if (path === "/api/v1/provider-logins") {
				return Response.json({
					providers: [
						{
							provider: "stencil",
							shadowed,
							accounts: [{ id: 1, type: "oauth" }],
							models: [],
						},
					],
				});
			}
			return agentFetch(req);
		},
	);
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<SpotlightSettings />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	return { client, writes };
}

afterEach(() => vi.unstubAllGlobals());

const config = () => readConfigDoc(home.files["config.yml"] ?? "").toJS();
const toggle = () =>
	screen.findByRole("switch", { name: "启用 Spotlight 实验" });
const input = (name: string, value: string) =>
	fireEvent.change(screen.getByLabelText(name), { target: { value } });
const click = (name: string) =>
	fireEvent.click(screen.getByRole("button", { name }));

describe("Spotlight 实验", () => {
	it("选项改过没保存：离开先确认；改回原样、保存成功后不问", async () => {
		setup({ "config.yml": "spotlight:\n  timeoutMs: 1000\n" });
		await toggle();
		expect(hasRegisteredUnsaved()).toBe(false);
		input("超时（毫秒）", "2000");
		expect(hasRegisteredUnsaved()).toBe(true);
		input("超时（毫秒）", "1000");
		expect(hasRegisteredUnsaved()).toBe(false);
		input("超时（毫秒）", "2000");
		click("保存");
		await waitFor(() => expect(hasRegisteredUnsaved()).toBe(false));
	});

	it("启停仅写非默认值，保留文件注释和用户的压缩设置", async () => {
		setup({
			"config.yml": "# keep\ncompaction: {spotlightTargetTokens: 70000}\n",
		});
		const control = await toggle();
		await waitFor(() => expect(control).toBeEnabled());
		expect(control).not.toBeChecked();
		expect(home.puts).toEqual([]);
		fireEvent.click(control);
		await waitFor(() => expect(control).toBeChecked());
		expect(config().spotlight).toEqual({ experiment: { enabled: true } });
		fireEvent.click(control);
		await waitFor(() => expect(control).not.toBeChecked());
		expect(config()).toEqual({ compaction: { spotlightTargetTokens: 70000 } });
		expect(home.files["config.yml"]).toContain("# keep");
	});

	it("校验比例、工具和超时，保留零值并按 Core 的层级写入", async () => {
		setup({
			"config.yml":
				"spotlight:\n  experiment:\n    extra: true\n  model: whiskers-1.0.0\n",
		});
		await toggle();
		input("工具范围", "*, read");
		input("原样保留比例", "1.1");
		input("不评分比例", "-1");
		input("超时（毫秒）", "1.2");
		click("保存");
		expect(home.puts).toEqual([]);
		expect(screen.getByLabelText("原样保留比例")).toBeInvalid();
		input("工具范围", "read, grep, read");
		input("原样保留比例", "0");
		input("不评分比例", "1");
		input("超时（毫秒）", "3500");
		fireEvent.click(screen.getByRole("combobox", { name: "思考档位" }));
		fireEvent.click(screen.getByRole("option", { name: "high" }));
		click("保存");
		await waitFor(() =>
			expect(config().spotlight).toEqual({
				experiment: {
					extra: true,
					tools: ["read", "grep"],
					holdout: 0,
					scoreFree: 1,
				},
				model: "whiskers-1.0.0",
				thinking: "high",
				timeoutMs: 3500,
			}),
		);
		click("恢复默认值");
		click("保存");
		await waitFor(() =>
			expect(config().spotlight).toEqual({ experiment: { extra: true } }),
		);
	});

	it("配置冲突保留草稿，须主动载入新版本", async () => {
		setup({});
		await toggle();
		input("工具范围", "read");
		home.files["config.yml"] = "spotlight: {experiment: {tools: [bash]}}\n";
		click("保存");
		const reload = await screen.findByRole("button", { name: /^载入最新内容/ });
		expect(screen.getByLabelText("工具范围")).toHaveValue("read");
		fireEvent.click(reload);
		await waitFor(() =>
			expect(screen.getByLabelText("工具范围")).toHaveValue("bash"),
		);
		expect(home.puts).toEqual([]);
	});

	it("复用供应商登录，不提供第二套凭据入口或自动同意", async () => {
		const { writes } = setup({}, ["model:stencil"]);
		await screen.findByText("等待同意");
		expect(screen.getByRole("link", { name: "供应商登录" })).toHaveAttribute(
			"href",
			"/settings/provider-logins?provider=stencil",
		);
		expect(document.querySelector('input[type="password"]')).toBeNull();
		expect(await toggle()).not.toBeChecked();
		expect(writes).toEqual([]);
	});

	it("账号被同名配置覆盖时给出提示，不覆盖自定义端点", async () => {
		setup(
			{ "config.yml": "spotlight: {url: 'https://elsewhere.test'}" },
			[recipient],
			true,
		);
		await screen.findByText(/models.yml.*stencil/);
		expect(await toggle()).toBeDisabled();
		expect(screen.getByRole("link", { name: "配置文件" })).toHaveAttribute(
			"href",
			"/settings/agent-config",
		);
	});
});
