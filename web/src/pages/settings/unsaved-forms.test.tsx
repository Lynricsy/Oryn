/**
 * 要手动保存的整页表单：改过就登记为没保存（点链接、后退会先确认），改回原样就不再问；没动过时不问。
 * 走 mock 后端。拦截本身见 `components/layout/LeaveGuard.test.tsx`。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import {
	hasRegisteredUnsaved,
	installEditTracking,
	needsLeaveConfirm,
} from "../../lib/leave-page";
import { M44_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { ProjectCreatePage } from "../projects/ProjectCreatePage";
import { ProjectSettingsPage } from "../projects/settings/ProjectSettingsPage";
import AntigravitySettings from "./AntigravitySettings";
import AssistantSettings from "./AssistantSettings";
import MemoryPage from "./agent/MemoryPage";
import { BotImportPage } from "./BotImport";
import BotsSettings from "./BotsSettings";
import GateSettings from "./GateSettings";
import GitIdentitySettings from "./GitIdentitySettings";
import OnePasswordSettings from "./OnePasswordSettings";

const PROJECT = "prj_01JCZ0000000000000000ORYN";
let uninstall: () => void;

beforeEach(() => {
	const server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) =>
			(await server.handleFetch(new Request(input, init))) ??
			new Response(null, { status: 404 }),
	);
	uninstall = installEditTracking();
});
afterEach(() => {
	uninstall();
	vi.unstubAllGlobals();
});

function mount(path: string, route: string, element: ReactNode) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route path={route} element={element} />
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const project = (tab: string, id = PROJECT) =>
	[
		`/projects/${id}/settings/${tab}`,
		"/projects/:projectId/settings/:tab",
		<ProjectSettingsPage key="p" />,
	] as const;
const setting = (el: ReactNode) => ["/s", "/s", el] as const;

it.each<[string, readonly [string, string, ReactNode], string]>([
	[
		"Bot 备忘",
		[
			`/settings/bots/${M44_IDS.researcher}`,
			"/settings/bots/:botId",
			<BotsSettings key="b" />,
		],
		'[data-testid="bot-notes"] textarea',
	],
	["导入 Bot 的 JSON", setting(<BotImportPage />), "textarea"],
	[
		"助手提示词",
		setting(<AssistantSettings />),
		'[data-testid="assistant-prompt-card"] textarea',
	],
	[
		"后台研究偏好",
		setting(<AssistantSettings />),
		'[data-testid="research-card"] textarea',
	],
	["守门人限额", setting(<GateSettings />), "[data-gate-limit]"],
	["守门人身份", setting(<GateSettings />), "[data-gate-field=identities]"],
	["守门人环境", setting(<GateSettings />), "[data-gate-field=environment]"],
	["守门人放行指令", setting(<GateSettings />), "[data-gate-add=allow]"],
	["Git 身份", setting(<GitIdentitySettings />), "input[type=email]"],
	["记忆服务地址", setting(<MemoryPage />), "input[inputmode=url]"],
	[
		"记忆嵌入端点",
		setting(<MemoryPage />),
		"[data-endpoint=embed] input:not([type=checkbox])",
	],
	["记忆重排端点", setting(<MemoryPage />), "[data-endpoint=rerank] input"],
	[
		"1Password 账号",
		setting(<OnePasswordSettings />),
		"form input[type=email]",
	],
	["项目门禁", project("github"), "textarea"],
	[
		"托管仓库 Webhook",
		project("overview", "prj_01JCZ000000000000000HOSTED"),
		"[data-testid=hosted-webhook] input",
	],
	["新建项目", ["/n", "/n", <ProjectCreatePage key="n" />], "form input"],
	["项目概览", project("overview"), "form input"],
	["项目环境", project("environment"), "form textarea"],
	["项目密钥", project("secrets"), "form input"],
])("%s：没动过不问，改过先问，改回去不问", async (_, page, selector) => {
	const { container, unmount } = mount(...page);
	const el = await waitFor(() => {
		const found = container.querySelector<HTMLInputElement>(selector);
		if (!found) throw new Error(`还没有 ${selector}`);
		return found;
	});
	const original = el.value;
	expect(hasRegisteredUnsaved()).toBe(false);
	const next = el.type === "number" ? "7" : "https://改过.example/a@b";
	fireEvent.change(el, { target: { value: next } });
	expect(hasRegisteredUnsaved()).toBe(true);
	fireEvent.change(el, { target: { value: original } });
	expect(needsLeaveConfirm()).toBe(false);
	fireEvent.change(el, { target: { value: next } });
	unmount();
	expect(hasRegisteredUnsaved()).toBe(false);
});

it("Antigravity 改写规则：加一条没保存的先问，放弃后不问", async () => {
	mount(...setting(<AntigravitySettings />));
	const rules = await screen.findByTestId("antigravity-rules");
	const before = rules.querySelectorAll("input").length;
	fireEvent.click(screen.getByRole("button", { name: "添加规则" }));
	expect(rules.querySelectorAll("input").length).toBeGreaterThan(before);
	expect(hasRegisteredUnsaved()).toBe(true);
	fireEvent.click(screen.getByRole("button", { name: "放弃修改" }));
	expect(hasRegisteredUnsaved()).toBe(false);
});

it("保存成功后不再问", async () => {
	const { container } = mount(...setting(<GitIdentitySettings />));
	const email = await waitFor(() => {
		const found = container.querySelector("input[type=email]");
		if (!found) throw new Error("还没加载");
		return found;
	});
	fireEvent.change(email, { target: { value: "new@example.com" } });
	const name = container.querySelector("input[autocomplete=name]") as Element;
	fireEvent.change(name, { target: { value: "新名字" } });
	expect(needsLeaveConfirm()).toBe(true);
	await act(async () => {
		fireEvent.click(screen.getByRole("button", { name: "保存" }));
	});
	await waitFor(() => expect(needsLeaveConfirm()).toBe(false));
});
