/**
 * 保存在途时接着写的字：应答回来后还在，并仍算没保存。走 mock 后端，写请求的应答由用例放行。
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
import { Link, MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import {
	hasRegisteredUnsaved,
	installEditTracking,
} from "../../lib/leave-page";
import { M44_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { ProjectCreatePage } from "../projects/ProjectCreatePage";
import { ProjectSettingsPage } from "../projects/settings/ProjectSettingsPage";
import AssistantSettings from "./AssistantSettings";
import MemoryPage from "./agent/MemoryPage";
import BotsSettings from "./BotsSettings";
import GateSettings from "./GateSettings";
import GitIdentitySettings from "./GitIdentitySettings";
import { BotIdentityCard } from "./IdentitySettings";
import { ResearchCard } from "./ResearchCard";

const T = i18n.t;

/** 扣住写请求的应答，直到调用 */
let release: () => void;
let held: Promise<void>;
let writes: number;
const PROJECT = "prj_01JCZ0000000000000000ORYN";
let uninstall: () => void;

beforeEach(() => {
	writes = 0;
	held = new Promise((r) => {
		release = r;
	});
	const server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = new Request(input, init);
			const write = req.method !== "GET";
			const res = await server.handleFetch(req);
			if (write) {
				writes++;
				await held;
			}
			return res ?? new Response(null, { status: 404 });
		},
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

/** 离输入框最近的「保存 / 添加」按钮。 */
function saveButton(from: Element): HTMLButtonElement {
	for (let el = from.parentElement; el; el = el.parentElement) {
		const found = [...el.querySelectorAll("button")].find((b) =>
			/^(保存|添加|导入|加入|加)(?!.*的说明$)/.test(
				(b.getAttribute("aria-label") ?? b.textContent ?? "").trim(),
			),
		);
		if (found) return found;
	}
	throw new Error("没有保存按钮");
}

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
	[
		"助手提示词",
		setting(<AssistantSettings />),
		'[data-testid="assistant-prompt-card"] textarea',
	],
	[
		"后台研究偏好",
		setting(<ResearchCard />),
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
	["推送前的检查", project("github"), "textarea"],
	[
		"托管仓库 Webhook",
		project("overview", "prj_01JCZ000000000000000HOSTED"),
		"[data-testid=hosted-webhook] input",
	],
	["项目概览", project("overview"), "form input"],
	["项目环境", project("environment"), "form textarea"],
	[
		"persona",
		setting(<BotIdentityCard botId={M44_IDS.researcher} />),
		"textarea",
	],
])("%s：保存途中接着写的留着，仍算没保存", async (_, page, selector) => {
	const { container } = mount(...page);
	const el = await waitFor(() => {
		const found = container.querySelector<HTMLInputElement>(selector);
		if (!found) throw new Error(`还没有 ${selector}`);
		return found;
	});
	const [first, second] =
		el.type === "number"
			? ["7", "78"]
			: el.type === "email"
				? ["a@b.co", "a@b.com"]
				: ["https://first.example", "https://first.example/second"];
	fireEvent.change(el, { target: { value: first } });
	const save = saveButton(el);
	await waitFor(() => expect(save).toBeEnabled());
	fireEvent.click(save);
	await waitFor(() => expect(writes).toBeGreaterThan(0));
	const live = () => container.querySelector<HTMLInputElement>(selector);
	// 途中不让写的，也就不会丢
	if (live()?.matches(":disabled")) return;
	fireEvent.change(live() as Element, { target: { value: second } });
	await act(async () => release());
	await act(async () => {
		await new Promise((r) => setTimeout(r, 50));
	});
	expect(live()).toHaveValue(el.type === "number" ? Number(second) : second);
	expect(hasRegisteredUnsaved()).toBe(true);
});

it("新建项目：等应答时离开，应答回来不再跳转；还在原页面才跳", async () => {
	for (const leave of [true, false]) {
		held = new Promise((r) => {
			release = r;
		});
		writes = 0;
		const qc = new QueryClient();
		const { unmount } = render(
			<QueryClientProvider client={qc}>
				<MemoryRouter initialEntries={["/n"]}>
					<Link to="/other">去别处</Link>
					<Routes>
						<Route path="/n" element={<ProjectCreatePage />} />
						<Route path="/other" element={<p>别处的页面</p>} />
						<Route path="/projects/:id" element={<p>新项目页</p>} />
					</Routes>
				</MemoryRouter>
			</QueryClientProvider>,
		);
		const name = screen.getAllByRole("textbox")[0] as HTMLElement;
		fireEvent.change(name, { target: { value: "新项目" } });
		fireEvent.click(screen.getByRole("button", { name: "不带仓库" }));
		fireEvent.click(screen.getByRole("button", { name: "创建" }));
		await waitFor(() => expect(writes).toBe(1));
		// 等应答时写的字没有地方可存
		expect(name).toBeDisabled();
		if (leave) fireEvent.click(screen.getByText("去别处"));
		await act(async () => release());
		if (!leave) await screen.findByText("新项目页");
		else {
			await act(async () => {
				await new Promise((r) => setTimeout(r, 50));
			});
			expect(screen.getByText("别处的页面")).toBeInTheDocument();
		}
		unmount();
	}
});

it("新建全局记忆：存成就收起编辑区，等应答时不能再写", async () => {
	mount(...setting(<MemoryPage />));
	fireEvent.click(
		await screen.findByRole("button", { name: T("memoryPage.global.add") }),
	);
	const box = screen.getByRole("textbox", {
		name: T("memoryPage.global.newLabel"),
	});
	fireEvent.change(box, { target: { value: "一条记忆" } });
	expect(box).not.toHaveAttribute("readonly");
	fireEvent.click(screen.getByRole("button", { name: T("common.create") }));
	await waitFor(() => expect(box).toHaveAttribute("readonly"));
	await act(async () => release());
	await waitFor(() => expect(box).not.toBeInTheDocument());
});
