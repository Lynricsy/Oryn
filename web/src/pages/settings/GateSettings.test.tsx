/**
 * 设置 → 守门人（M42）：加载后各分组都在；改模式只提交模式；工具覆盖写进 `toolRules`、改回「跟随模式」删掉该条；
 * 400 字段错误落到对应控件；允许说明的增删；未保存的编辑不被另一端的改动覆盖。走 mock 后端。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { Link, MemoryRouter, useSearchParams } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { GateSettingsPatch as Body } from "../../api/gate-queries";
import { gateKeys } from "../../api/gate-queries";
import { LeaveGuard } from "../../components/layout/LeaveGuard";
import { MockServer } from "../../mock/server";
import { answerConfirm } from "../../test/confirm";
import GateSettings from "./GateSettings";

let server: MockServer;
let patches: Body[];
/** 给了时 PATCH 直接回这个 400 消息（模拟服务端的字段校验） */
let rejectPatch: string | null;

beforeEach(() => {
	server = new MockServer();
	patches = [];
	rejectPatch = null;
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const u = new URL(req.url);
			if (req.method === "PATCH" && u.pathname === "/api/v1/assistant/gate") {
				patches.push((await req.clone().json()) as Body);
				if (rejectPatch)
					return new Response(
						JSON.stringify({ code: "invalid_request", message: rejectPatch }),
						{ status: 400, headers: { "Content-Type": "application/json" } },
					);
			}
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

function mount(tab = "") {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/settings/assistant-gate"]}>
				<GateSettings tab={tab} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	return qc;
}

const el = (selector: string) =>
	document.querySelector(selector) as HTMLElement;
/** 工具所在的行。 */
const toolRow = (name: string, server = "github") =>
	el(`[data-gate-server="${server}"] [data-gate-tool="${name}"]`).closest(
		"li",
	) as HTMLElement;

/** 自绘下拉：点开后点选项。 */
async function choose(combo: HTMLElement, option: string | RegExp) {
	fireEvent.click(combo);
	fireEvent.click(await screen.findByRole("option", { name: option }));
}

/** 按地址换标签的守门人页。 */
function TabbedGate() {
	const tab = useSearchParams()[0].get("tab");
	return (
		<>
			<Link to="?tab=log">记录</Link>
			<GateSettings tab={tab ? `?tab=${tab}` : ""} />
		</>
	);
}

describe("设置 → 守门人", () => {
	it("加载后展示模式、工具表、限额、身份、说明与模型", async () => {
		mount();
		await screen.findByText("list_issues");
		// 模式：自动是缺省
		expect(
			within(el('[data-gate-mode="auto"]')).getByRole("radio"),
		).toBeChecked();
		expect(el('[data-gate-mode="allow"]')).toHaveTextContent(
			"你发起的对话里，付款、改权限也会直接执行",
		);
		// 支付宝付款不经守门人：两档都要写明，免得以为选了「每次问我」就会问
		for (const m of ["auto", "ask"])
			expect(el(`[data-gate-mode="${m}"]`)).toHaveTextContent(
				"支付宝付款不归它管",
			);
		// 工具表：判定预览、注解、覆盖与放行提示、服务器错误
		expect(
			within(toolRow("list_issues")).getByText("免审"),
		).toBeInTheDocument();
		expect(within(toolRow("list_issues")).getByText("只读")).toBeVisible();
		expect(
			within(toolRow("delete_branch")).getByText("会仔细审查"),
		).toBeVisible();
		expect(within(toolRow("delete_branch")).getByText("破坏性")).toBeVisible();
		expect(within(toolRow("create_issue")).getByText("会审查")).toBeVisible();
		expect(toolRow("merge_pull_request")).toHaveTextContent(
			"付款和删除也会直接执行，不再审查",
		);
		// 不可用的服务器按原因码本地化，不显示后端英文
		expect(
			el('[data-gate-server="filesystem"] [data-gate-server-unusable]'),
		).toHaveTextContent("助手用不了本地进程型服务器，请换远程的");
		expect(el('[data-gate-server="filesystem"]')).not.toHaveTextContent(
			"not usable",
		);
		expect(el('[data-gate-oryn="publishArtifact"]')).toHaveTextContent(
			"发布 Artifact",
		);
		// 限额：缺省值提示；所有 Bot 合计的两项（M44）缺省 300 / 100
		expect(screen.getAllByText("缺省 100")).toHaveLength(2);
		expect(screen.getByText("缺省 300")).toBeVisible();
		expect(
			within(
				screen.getByRole("group", { name: "所有 Bot 合计" }),
			).getByLabelText("每小时对外消息"),
		).toHaveValue(300);
		expect(el('[data-gate-limit="totalQuotaNewRecipientsDaily"]')).toHaveValue(
			100,
		);
		expect(el('[data-gate-limit="bulkDeleteThreshold"]')).toHaveValue(10);
		// 身份与环境
		expect(el('[data-gate-field="identities"]')).toHaveValue(
			"owner@example.com\n@owner-handle\nexample.com",
		);
		expect(screen.getByTestId("gate-environment-count")).toHaveTextContent(
			/^\d+ \/ 2000$/,
		);
		// 允许说明带定时名
		await waitFor(() =>
			expect(el('[data-gate-list="allow"]')).toHaveTextContent(
				"只对定时「早间简报」",
			),
		);
		expect(screen.getByText("先问我")).toBeVisible();
		expect(screen.getByText("不要替我回复招聘邮件。")).toBeVisible();
		// 守门人模型：第一个在用
		expect(el('[data-gate-model="0"]').closest("li")).toHaveTextContent(
			"正在使用",
		);
		expect(
			screen.getByRole("link", { name: "打开模型与角色" }),
		).toHaveAttribute("href", "/settings/agent-models");
		expect(screen.queryByTestId("gate-reviews")).toBeNull();
	});

	it("「记录」标签：近 7 天的统计与审查记录", async () => {
		mount("?tab=log");
		// 统计
		await waitFor(() =>
			expect(el('[data-gate-stat="calls"]')).toHaveTextContent("132"),
		);
		expect(screen.getByText("底线卡")).toBeVisible();
		expect(screen.getByText("平均审查延迟")).toBeVisible();
		// 审查记录：底线理由本地化、对话链接
		const reviews = await screen.findByTestId("gate-reviews");
		const floor = el('[data-gate-review="gtr_01JD0000000000000000GTR012"]');
		expect(floor).toHaveTextContent(
			"这个动作涉及付款或有约束力的承诺，每次都要你批准。主人让助手跟进报价",
		);
		expect(floor).not.toHaveTextContent("binding commitment");
		expect(
			within(floor).getByRole("link", { name: /打开对话/ }),
		).toHaveAttribute("href", expect.stringMatching(/^\/t\/T-/));
		expect(reviews).toHaveTextContent("这条消息有 64 个收件人");
	});

	it("探测工具清单失败：本地化标签加错误原文", async () => {
		server.gate.probeErrors.linear = "listing the tools: HTTP 502";
		mount();
		await screen.findByText("list_issues");
		const row = el(
			'[data-gate-server="linear"] [data-gate-server-error]',
		).closest("li") as HTMLElement;
		expect(row).toHaveTextContent("取不到工具清单");
		expect(row).toHaveTextContent("listing the tools: HTTP 502");
	});

	it("改模式只提交模式，别的设置不动", async () => {
		mount();
		await screen.findByText("list_issues");
		const before = structuredClone(server.gate.settings);
		fireEvent.click(within(el('[data-gate-mode="ask"]')).getByRole("radio"));
		await waitFor(() => expect(server.gate.settings.mode).toBe("ask"));
		expect(patches).toEqual([{ mode: "ask" }]);
		expect(server.gate.settings).toEqual({ ...before, mode: "ask" });
		// 预览随模式重算
		await waitFor(() =>
			expect(
				toolRow("create_issue").querySelector('[data-gate-preview="ask"]'),
			).toHaveTextContent("每次问"),
		);
	});

	it("工具覆盖写进 toolRules，改回「跟随模式」删掉该条", async () => {
		mount();
		await screen.findByText("list_issues");
		await choose(
			screen.getByRole("combobox", { name: "github/create_issue 的覆盖" }),
			"禁用",
		);
		await waitFor(() => expect(patches).toHaveLength(1));
		expect(patches[0]?.toolRules).toContainEqual({
			surface: "mcp",
			target: "github/create_issue",
			decision: "deny",
		});
		await waitFor(() =>
			expect(
				toolRow("create_issue").querySelector('[data-gate-preview="deny"]'),
			).toHaveTextContent("禁用"),
		);

		await choose(
			screen.getByRole("combobox", {
				name: "github/merge_pull_request 的覆盖",
			}),
			"跟随模式",
		);
		await waitFor(() => expect(patches).toHaveLength(2));
		expect(
			patches[1]?.toolRules?.some(
				(r) => r.target === "github/merge_pull_request",
			),
		).toBe(false);
		expect(patches[1]?.toolRules).toContainEqual({
			surface: "mcp",
			target: "github/create_issue",
			decision: "deny",
		});
		await waitFor(() =>
			expect(toolRow("merge_pull_request")).not.toHaveTextContent(
				"不经守门人判断",
			),
		);

		// oryn 面的操作同样写进 toolRules
		await choose(
			screen.getByRole("combobox", { name: "发布 Artifact 的覆盖" }),
			"每次问",
		);
		await waitFor(() => expect(patches).toHaveLength(3));
		expect(patches[2]?.toolRules).toContainEqual({
			surface: "oryn",
			target: "publishArtifact",
			decision: "ask",
		});
	});

	it("400 字段错误显示在对应控件下方", async () => {
		mount();
		await screen.findByText("list_issues");
		rejectPatch = "quotaHourly: must be an integer from 1 to 10000";
		const hourly = el('[data-gate-limit="quotaHourly"]');
		fireEvent.change(hourly, { target: { value: "200" } });
		fireEvent.click(el('[data-gate-save="limits"]'));
		await waitFor(() => expect(patches).toHaveLength(1));
		expect(patches[0]).toEqual({ quotaHourly: 200 });
		const msg = await within(hourly.parentElement as HTMLElement).findByRole(
			"alert",
		);
		expect(msg).toHaveTextContent(
			"没有保存：must be an integer from 1 to 10000",
		);
		expect(hourly).toHaveAttribute("aria-invalid", "true");
		// 草稿保留，没被服务端值覆盖
		expect(hourly).toHaveValue(200);

		// 工具规则的错误落到那一行
		rejectPatch =
			'toolRules[2].target: duplicate rule for mcp "github/search_code"';
		await choose(
			screen.getByRole("combobox", { name: "github/search_code 的覆盖" }),
			"每次问",
		);
		await waitFor(() => expect(patches).toHaveLength(2));
		await waitFor(() =>
			expect(
				within(toolRow("search_code")).getByRole("alert"),
			).toHaveTextContent(
				'没有保存：duplicate rule for mcp "github/search_code"',
			),
		);
		// 本地校验：超出上限不让保存
		const perMessage = el('[data-gate-limit="quotaPerMessage"]');
		fireEvent.change(perMessage, { target: { value: "5000" } });
		expect(
			within(perMessage.parentElement as HTMLElement).getByRole("alert"),
		).toHaveTextContent("填 1 到 1000 的整数");
		expect(el('[data-gate-save="limits"]')).toBeDisabled();
	});

	it("允许说明可增删，新加的可设有效期", async () => {
		mount();
		await screen.findByText("list_issues");
		const input = el('[data-gate-add="allow"]');
		fireEvent.change(input, {
			target: { value: "  可以把周报抄送给 lee@partner.example。 " },
		});
		await choose(
			within(input.closest("div") as HTMLElement).getByRole("combobox", {
				name: "有效期",
			}),
			"7 天",
		);
		fireEvent.click(el('[data-gate-add-button="allow"]'));
		await waitFor(() => expect(patches).toHaveLength(1));
		const added = patches[0]?.allowInstructions?.at(-1);
		expect(added).toMatchObject({
			text: "可以把周报抄送给 lee@partner.example。",
			createdAt: 0,
		});
		expect(added?.expiresAt).toBeGreaterThan(Date.now() + 6 * 86_400_000);
		expect(patches[0]?.allowInstructions).toHaveLength(3);
		await screen.findByText("可以把周报抄送给 lee@partner.example。");
		expect(input).toHaveValue("");

		fireEvent.click(
			screen.getByRole("button", {
				name: "删除「每周报告可以发给 partner.example 的地址。」",
			}),
		);
		await waitFor(() => expect(patches).toHaveLength(2));
		expect(patches[1]?.allowInstructions?.map((a) => a.text)).toEqual([
			"早间简报可以在主线之外给我发一封邮件摘要。",
			"可以把周报抄送给 lee@partner.example。",
		]);
		await waitFor(() =>
			expect(
				screen.queryByText("每周报告可以发给 partner.example 的地址。"),
			).toBeNull(),
		);
		expect(server.gate.settings.allowInstructions).toHaveLength(2);
	});

	it("另一端改了设置：查询失效重拉，未保存的编辑不被覆盖，保存只动这一组", async () => {
		const qc = mount();
		await screen.findByText("list_issues");
		const env = el('[data-gate-field="environment"]');
		fireEvent.change(env, { target: { value: "只在工作日处理邮件。" } });
		// 另一端把模式改成了每次问我
		server.gate.settings = { ...server.gate.settings, mode: "ask" };
		await qc.invalidateQueries({ queryKey: gateKeys.all });
		await waitFor(() =>
			expect(
				within(el('[data-gate-mode="ask"]')).getByRole("radio"),
			).toBeChecked(),
		);
		expect(env).toHaveValue("只在工作日处理邮件。");
		fireEvent.click(el('[data-gate-save="about"]'));
		await waitFor(() => expect(patches).toHaveLength(1));
		await waitFor(() =>
			expect(server.gate.settings).toMatchObject({
				mode: "ask",
				environment: "只在工作日处理邮件。",
			}),
		);
	});

	it("写到一半点「记录」先问：留下时原文还在", async () => {
		render(
			<QueryClientProvider client={new QueryClient()}>
				<MemoryRouter initialEntries={["/settings/assistant-gate"]}>
					<LeaveGuard>
						<TabbedGate />
					</LeaveGuard>
				</MemoryRouter>
			</QueryClientProvider>,
		);
		await screen.findByText("list_issues");
		const env = () => el('[data-gate-field="environment"]');
		fireEvent.change(env(), { target: { value: "写到一半" } });
		fireEvent.click(screen.getByRole("link", { name: "记录" }));
		await answerConfirm(false);
		expect(env()).toHaveValue("写到一半");
		fireEvent.click(screen.getByRole("link", { name: "记录" }));
		await answerConfirm(true);
		expect(await screen.findByTestId("gate-stats")).toBeInTheDocument();
	});
});
