/**
 * 设置 → Bots → 导入 / 导出（M47）：模板卡片 → 预览 → 导入 → 报告；粘贴样例包的预览（三种去向、警告、密钥、全文展开、
 * 记忆默认不导、冲突改名 / 跳过）与按选择发出的 `selection`；本地 JSON 检查；409 `import_in_progress`；
 * 「从别的助手」的提示词与复制；入口按钮；Bot 详情里的导出（含记忆）。走 mock 后端（`MockBotImport`）。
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
	onTestFinished,
	vi,
} from "vitest";
import { MOCK_IMPORT_SAMPLE } from "../../mock/bot-import";
import { M44_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import BotsSettings from "./BotsSettings";

let server: MockServer;
let calls: { method: string; path: string; search: string; body?: unknown }[];

beforeEach(() => {
	server = new MockServer();
	calls = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const u = new URL(req.url);
			const text = req.method === "GET" ? "" : await req.clone().text();
			calls.push({
				method: req.method,
				path: u.pathname,
				search: u.search,
				body: text ? JSON.parse(text) : undefined,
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

function Where() {
	const loc = useLocation();
	return <span data-testid="where">{loc.pathname + loc.search}</span>;
}

function mount(path: string) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route path="/settings/bots" element={<BotsSettings />} />
					<Route path="/settings/bots/import" element={<BotsSettings />} />
					<Route path="/settings/bots/:botId" element={<BotsSettings />} />
					<Route path="*" element={null} />
				</Routes>
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const card = (key: string) =>
	document.querySelector(`[data-preview-bot="${key}"]`) as HTMLElement | null;

async function previewSample() {
	mount("/settings/bots/import");
	fireEvent.change(await screen.findByLabelText("Bot 包 JSON"), {
		target: { value: JSON.stringify(MOCK_IMPORT_SAMPLE) },
	});
	fireEvent.click(screen.getByRole("button", { name: "预览" }));
	await screen.findByTestId("bot-import-preview");
}

describe("设置 → Bots → 导入", () => {
	it("列表页有「从模板创建」与「导入」入口", async () => {
		mount("/settings/bots");
		fireEvent.click(await screen.findByRole("button", { name: "从模板创建" }));
		expect(screen.getByTestId("where")).toHaveTextContent(
			"/settings/bots/import?from=templates",
		);
		expect(await screen.findByTestId("bot-templates")).toBeInTheDocument();
	});

	it("模板：卡片带介绍与技能 / 例程数；选中后预览全文，导入后报告例程已暂停", async () => {
		mount("/settings/bots/import?from=templates");
		const list = await screen.findByTestId("bot-templates");
		expect(within(list).getAllByRole("listitem")).toHaveLength(14);
		const daily = list.querySelector(
			'[data-template="daily-briefing"]',
		) as HTMLElement;
		expect(daily).toHaveTextContent("每日简报");
		expect(daily).toHaveTextContent("每个工作日早上，把值得知道的事整理成一页");
		expect(daily).toHaveTextContent("1 个技能 · 1 个例程");
		fireEvent.click(
			within(daily).getByRole("button", { name: "预览模板「每日简报」" }),
		);
		await screen.findByTestId("bot-import-preview");
		expect(screen.getByText("这些文字会进入 Bot 的提示词")).toBeInTheDocument();
		const c = card("id:oryn-template:daily-briefing") as HTMLElement;
		expect(within(c).getByTestId("preview-persona")).toHaveTextContent(
			"你是主人的简报员",
		);
		expect(c).toHaveTextContent("导入后暂停");
		fireEvent.click(screen.getByRole("button", { name: "导入 1 个 Bot" }));
		const report = await screen.findByTestId("bot-import-report");
		const post = calls.find((x) => x.path === "/api/v1/bots/import");
		expect(post?.body).toMatchObject({
			package: { schema: "oryn.bot", bots: [{ name: "每日简报" }] },
			selection: {
				bots: {
					"id:oryn-template:daily-briefing": {
						include: true,
						memory: false,
					},
				},
			},
		});
		expect(report).toHaveTextContent("新建 1 个，合并 0 个，跳过 0 个");
		expect(report).toHaveTextContent("都处于暂停状态");
		expect(
			within(report).getByRole("link", { name: "去「自动化」启用" }),
		).toHaveAttribute("href", "/settings/automations");
		expect(
			within(report).getByRole("link", { name: "打开主线" }),
		).toBeInTheDocument();
		// 建出来的定时一律暂停、交给这个 Bot
		const sc = server.automation.schedules.find(
			(s) => s.name === "工作日早间简报",
		);
		expect(sc?.enabled).toBe(false);
		expect(sc?.handToAssistant).toBe(true);
	});

	it("模板库（M49）：按分类分组；卡片写明什么时候汇报、建议接的触发与「先报告再动手」", async () => {
		mount("/settings/bots/import?from=templates");
		const list = await screen.findByTestId("bot-templates");
		const groups = [
			...list.querySelectorAll<HTMLElement>("[data-template-group]"),
		];
		expect(groups.map((g) => g.getAttribute("aria-label"))).toEqual([
			"写代码与评审",
			"分诊与排查",
			"发布",
			"简报与汇报",
			"研究与写作",
		]);
		// 每张卡都画出字形、名字、一句话介绍、什么时候汇报与「预览」（分诊组第一张 CI 失败分诊也一样）
		const cards = [...list.querySelectorAll<HTMLElement>("[data-template]")];
		expect(cards).toHaveLength(14);
		for (const c of cards) {
			const name = c.querySelector(".font-\\[550\\]")?.textContent ?? "";
			expect(name, c.dataset.template).not.toBe("");
			expect(within(c).getByTestId("template-reports").textContent).not.toBe(
				"",
			);
			expect(
				within(c).getByRole("button", { name: `预览模板「${name}」` }),
			).toBeInTheDocument();
		}
		const ci = list.querySelector('[data-template="ci-triage"]') as HTMLElement;
		expect(ci.closest("[data-template-group]")).toBe(groups[1]);
		expect(ci).toHaveTextContent(
			"🚦CI 失败分诊每周把失败的检查分成真失败和 flaky",
		);
		const coding = groups[0] as HTMLElement;
		expect(
			[...coding.querySelectorAll("[data-template]")].map((x) =>
				x.getAttribute("data-template"),
			),
		).toEqual(["code-reviewer", "pr-review", "dep-upgrade"]);
		const pr = list.querySelector('[data-template="pr-review"]') as HTMLElement;
		expect(within(pr).getByTestId("template-reports")).toHaveTextContent(
			"有新 PR 打开时在这里报告评审结论",
		);
		expect(pr).toHaveTextContent("新 PR 打开时");
		expect(pr).toHaveTextContent("先报告再动手");
		const bug = list.querySelector(
			'[data-template="bug-repro"]',
		) as HTMLElement;
		expect(bug).toHaveTextContent("issue 打上「bug」时");
		// 研究员没写「先报告」，也没有建议的触发
		const researcher = list.querySelector(
			'[data-template="researcher"]',
		) as HTMLElement;
		expect(researcher).not.toHaveTextContent("先报告再动手");
		expect(researcher).toHaveTextContent("你问了才查");
	});

	it("模板库（M49）：多于 8 个时可搜索名字、介绍、技能名与分类；没有匹配时说明", async () => {
		mount("/settings/bots/import?from=templates");
		const search = await screen.findByRole("searchbox", {
			name: "搜索模板（名字、用途、技能、分类）",
		});
		const shown = () =>
			[
				...screen
					.getByTestId("bot-templates")
					.querySelectorAll("[data-template]"),
			].map((x) => x.getAttribute("data-template"));
		fireEvent.change(search, { target: { value: "发布" } });
		expect(shown()).toEqual(["release-notes", "release-readiness"]);
		fireEvent.change(search, { target: { value: "security-checklist" } });
		expect(shown()).toEqual(["security-sweep"]);
		// 多个词都要命中：「PR」与分类「写代码与评审」里的「评审」
		fireEvent.change(search, { target: { value: "PR 评审" } });
		expect(shown()).toEqual(["pr-review", "dep-upgrade"]);
		fireEvent.change(search, { target: { value: "周报" } });
		expect(shown()).toEqual(["weekly-report"]);
		fireEvent.change(search, { target: { value: "简报与汇报" } });
		expect(shown()).toEqual(["daily-briefing", "weekly-report"]);
		fireEvent.change(search, { target: { value: "没有这种" } });
		expect(shown()).toEqual([]);
		expect(screen.getByText("没有和「没有这种」匹配的模板。")).toBeVisible();
	});

	it("模板预览（M49）展示上手说明，写明触发只是建议；只建了一个 Bot 时主按钮是「去和它说话」", async () => {
		mount("/settings/bots/import?from=templates");
		fireEvent.click(
			await screen.findByRole("button", { name: "预览模板「PR 评审」" }),
		);
		await screen.findByTestId("bot-import-preview");
		const ob = within(
			card("id:oryn-template:pr-review") as HTMLElement,
		).getByTestId("preview-onboarding");
		expect(ob).toHaveTextContent("第一次对话");
		expect(ob).toHaveTextContent("告诉我要盯哪个仓库");
		expect(ob).toHaveTextContent("有新 PR 打开时在这里报告评审结论");
		expect(ob).toHaveTextContent("新 PR 打开时PR 打开：评审后报告");
		expect(ob).toHaveTextContent("只是建议，不会自动建");
		fireEvent.click(
			within(ob).getByRole("button", {
				name: "展开「PR 打开：评审后报告」的全文",
			}),
		);
		expect(ob).toHaveTextContent("只读地评审它");
		fireEvent.click(screen.getByRole("button", { name: "导入 1 个 Bot" }));
		const report = await screen.findByTestId("bot-import-report");
		const botId = server.bots.activeBots().find((b) => b.name === "PR 评审")
			?.id as string;
		// 新 Bot 带首轮与模板的上手说明
		expect(server.bots.find(botId)).toMatchObject({
			firstRun: true,
			onboarding: {
				reports: "有新 PR 打开时在这里报告评审结论；没什么要紧的就只记一笔",
			},
		});
		fireEvent.click(within(report).getByRole("button", { name: "去和它说话" }));
		expect(screen.getByTestId("where")).toHaveTextContent(
			`/assistant/b/${botId}`,
		);
	});

	it("粘贴的包（不是模板）导入后主按钮仍是「完成」", async () => {
		await previewSample();
		fireEvent.click(screen.getByRole("button", { name: "导入 3 个 Bot" }));
		const report = await screen.findByTestId("bot-import-report");
		expect(
			within(report).queryByRole("button", { name: "去和它说话" }),
		).toBeNull();
		expect(within(report).getByRole("button", { name: "完成" })).toBeVisible();
		// 导入（非模板）的 Bot 没有首轮
		const digest = server.bots.activeBots().find((b) => b.name === "新闻摘要");
		expect(digest?.firstRun).toBeUndefined();
	});

	it("粘贴样例：三种去向、警告、密钥名单；导入过的技能不可选；记忆默认不导", async () => {
		await previewSample();
		expect(
			screen.getByText("来源：Grok Bot · 导出于 2026-12-01T09:00:00Z"),
		).toBeInTheDocument();
		expect(
			screen.getByText(/已忽略 1 个未定义字段：\$\.exportedBy/),
		).toBeInTheDocument();
		const writer = card("id:grok:writer") as HTMLElement;
		await waitFor(() => expect(writer).toHaveTextContent("与「写手」同名"));
		expect(writer).toHaveTextContent(
			"已忽略 1 个未定义字段：bots[0].temperature",
		);
		expect(writer).toHaveTextContent("密钥「NOTION_TOKEN」带的值已丢弃");
		expect(writer).toHaveTextContent("已移除 1 处疑似密钥或令牌");
		expect(writer).toHaveTextContent("已改为「weekly-report」");
		expect(writer).toHaveTextContent("Oryn 无法识别，已改为手动触发");
		expect(within(writer).getByTestId("preview-duties")).toHaveTextContent(
			"把一周的工程进展写成周报，把版本改动写成发布说明。",
		);
		expect(within(writer).getByTestId("preview-persona")).toHaveTextContent(
			"[已移除疑似密钥]",
		);
		expect(writer).toHaveTextContent("NOTION_TOKEN");
		expect(writer).toHaveTextContent("GITHUB_TOKEN");
		expect(
			within(writer).getByRole("radio", { name: /改名新建/ }),
		).toBeChecked();
		const memory = within(writer).getByRole("checkbox", {
			name: /同时导入 3 条记忆/,
		});
		expect(memory).not.toBeChecked();
		// 全文可展开
		fireEvent.click(
			within(writer).getByRole("button", {
				name: "展开「weekly-report」的全文",
			}),
		);
		expect(writer).toHaveTextContent("按「完成 / 进行中 / 风险」三段写");
		const researcher = card("id:grok:researcher") as HTMLElement;
		await waitFor(() =>
			expect(researcher).toHaveTextContent("合并进「研究员」"),
		);
		expect(
			within(researcher).getByRole("checkbox", { name: "arxiv-digest" }),
		).toBeDisabled();
		expect(researcher).toHaveTextContent("已导入过");
		expect(card("id:grok:digest")).toHaveTextContent("新建");
	});

	it("按选择导入：冲突跳过、取消一个例程、勾上记忆；报告写明跳过、合并与密钥去哪填", async () => {
		await previewSample();
		const writer = card("id:grok:writer") as HTMLElement;
		fireEvent.click(within(writer).getByRole("radio", { name: /跳过/ }));
		const researcher = card("id:grok:researcher") as HTMLElement;
		fireEvent.click(
			within(researcher).getByRole("checkbox", { name: /同时导入 1 条记忆/ }),
		);
		const digest = card("id:grok:digest") as HTMLElement;
		fireEvent.click(within(digest).getByRole("checkbox", { name: "早间摘要" }));
		fireEvent.click(screen.getByRole("button", { name: "导入 2 个 Bot" }));
		const report = await screen.findByTestId("bot-import-report");
		expect(
			calls.find((x) => x.path === "/api/v1/bots/import")?.body,
		).toMatchObject({
			selection: {
				bots: {
					"id:grok:writer": { include: true, conflict: "skip" },
					"id:grok:researcher": { memory: true },
					"id:grok:digest": { routines: [] },
				},
			},
		});
		expect(report).toHaveTextContent("新建 1 个，合并 1 个，跳过 1 个");
		const w = report.querySelector(
			'[data-report-bot="id:grok:writer"]',
		) as HTMLElement;
		expect(w).toHaveTextContent("已跳过");
		expect(w).toHaveTextContent("与现有 Bot「写手」同名，已跳过");
		const r = report.querySelector(
			'[data-report-bot="id:grok:researcher"]',
		) as HTMLElement;
		expect(r).toHaveTextContent("已合并");
		expect(r).toHaveTextContent("不改现有的身份与备忘");
		expect(r).toHaveTextContent("写入 1 个：paper-notes");
		expect(r).toHaveTextContent("跳过 arxiv-digest：已导入过");
		expect(r).toHaveTextContent("写入 1 条");
		const d = report.querySelector(
			'[data-report-bot="id:grok:digest"]',
		) as HTMLElement;
		expect(d).toHaveTextContent("跳过 早间摘要：未选择");
		expect(
			within(d).getByRole("link", { name: "Bot 设置" }),
		).toBeInTheDocument();
	});

	it("密钥名单在报告里指向「密钥与环境变量」", async () => {
		await previewSample();
		fireEvent.click(screen.getByRole("button", { name: "导入 3 个 Bot" }));
		const report = await screen.findByTestId("bot-import-report");
		const w = report.querySelector(
			'[data-report-bot="id:grok:writer"]',
		) as HTMLElement;
		expect(w).toHaveTextContent("写手 (2)");
		expect(
			server.bots.activeBots().find((b) => b.name === "写手 (2)")?.duties,
		).toBe("把一周的工程进展写成周报，把版本改动写成发布说明。");
		expect(w).toHaveTextContent("NOTION_TOKEN、GITHUB_TOKEN");
		expect(
			within(w).getByRole("link", { name: "去「密钥与环境变量」填写" }),
		).toHaveAttribute("href", "/settings/secrets");
	});

	it("本地检查：不是 JSON 时直接提示，不发请求", async () => {
		mount("/settings/bots/import");
		fireEvent.change(await screen.findByLabelText("Bot 包 JSON"), {
			target: { value: "这是我的 Bot：{ name: 1 }" },
		});
		fireEvent.click(screen.getByRole("button", { name: "预览" }));
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"这不是有效的 JSON",
		);
		expect(calls.some((x) => x.path.endsWith("/import/preview"))).toBe(false);
	});

	it("服务端拒绝的包显示原因", async () => {
		mount("/settings/bots/import");
		fireEvent.change(await screen.findByLabelText("Bot 包 JSON"), {
			target: { value: '{"schema":"other","version":1,"bots":[]}' },
		});
		fireEvent.click(screen.getByRole("button", { name: "预览" }));
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"不是 Oryn 的 Bot 包",
		);
	});

	it("同一来源正在导入 → 409 import_in_progress 的友好提示", async () => {
		server.botImport.busy.add("id:grok:digest");
		await previewSample();
		fireEvent.click(screen.getByRole("button", { name: "导入 3 个 Bot" }));
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"这个来源正在导入，等它完成后再试",
		);
		expect(screen.getByTestId("bot-import-preview")).toBeInTheDocument();
	});

	it("从别的助手：显示当前语言的提示词并可复制，之后回到粘贴", async () => {
		const writeText = vi.fn(async () => undefined);
		vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
		mount("/settings/bots/import");
		fireEvent.click(await screen.findByRole("radio", { name: "从别的助手" }));
		const prompt = await screen.findByTestId("bot-import-prompt");
		expect(prompt).toHaveTextContent("我要把你迁移到 Oryn");
		expect(calls.find((x) => x.path.endsWith("/import/prompt"))?.search).toBe(
			"?lang=zh",
		);
		fireEvent.click(screen.getByRole("button", { name: "复制提示词" }));
		expect(
			await screen.findByRole("button", { name: "已复制" }),
		).toBeInTheDocument();
		expect(writeText).toHaveBeenCalledWith(expect.stringContaining("oryn.bot"));
		fireEvent.click(screen.getByRole("button", { name: "我拿到 JSON 了" }));
		expect(screen.getByLabelText("Bot 包 JSON")).toBeInTheDocument();
	});
});

describe("设置 → Bots → 导出", () => {
	it("专职 Bot 可含记忆导出，下载 <名字>.oryn-bot.json", async () => {
		const created: Blob[] = [];
		const saved = {
			createObjectURL: URL.createObjectURL,
			revokeObjectURL: URL.revokeObjectURL,
		};
		Object.assign(URL, {
			createObjectURL: (b: Blob) => {
				created.push(b);
				return "blob:mock";
			},
			revokeObjectURL: () => undefined,
		});
		onTestFinished(() => {
			Object.assign(URL, saved);
		});
		const clicked: string[] = [];
		const click = vi
			.spyOn(HTMLAnchorElement.prototype, "click")
			.mockImplementation(function (this: HTMLAnchorElement) {
				clicked.push(this.download);
			});
		mount(`/settings/bots/${M44_IDS.researcher}`);
		fireEvent.click(await screen.findByRole("checkbox", { name: "含记忆" }));
		fireEvent.click(screen.getByRole("button", { name: "导出" }));
		await waitFor(() => expect(clicked).toEqual(["研究员.oryn-bot.json"]));
		const req = calls.find((x) => x.path.endsWith("/export"));
		expect(req?.search).toBe("?memory=1");
		const pkg = JSON.parse(await (created[0] as Blob).text());
		expect(pkg).toMatchObject({
			schema: "oryn.bot",
			version: 1,
			bots: [{ sourceId: M44_IDS.researcher, name: "研究员" }],
		});
		expect(pkg.bots[0].duties).toContain("追踪检索增强");
		expect(pkg.bots[0].memory).toHaveLength(2);
		click.mockRestore();
	});

	it("主 Bot 没有「含记忆」", async () => {
		mount(`/settings/bots/${M44_IDS.primary}`);
		expect(
			await screen.findByRole("button", { name: "导出" }),
		).toBeInTheDocument();
		expect(screen.queryByRole("checkbox", { name: "含记忆" })).toBeNull();
	});
});
