/**
 * 设置与备忘里写到一半的内容：恢复旧版先问；重取失败时表单还在；旧页面保存只动自己改的那一项；
 * 关掉弹窗之后才存成的备忘不留旧草稿。走 mock 后端，用例决定哪些 GET 失败、写请求何时应答。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { type ReactNode, useState } from "react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import { BotNotesDialog } from "../../components/assistant/BotNotesDialog";
import { ProjectTodoList } from "../../components/project-todos/ProjectTodoList";
import SelectionActionsSettings from "../../components/settings/SelectionActionsSettings";
import i18n from "../../i18n";
import { M44_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { clearKeptDrafts, useKeptDraft } from "../../state/kept-drafts";
import { answerConfirm } from "../../test/confirm";
import AssistantSettings from "./AssistantSettings";
import MemoryPage from "./agent/MemoryPage";
import { OwnerSettingsCard } from "./agent/memory/OwnerSettingsCard";
import BotsSettings from "./BotsSettings";
import GateSettings from "./GateSettings";
import { ProactiveDialog } from "./ProactiveDialog";

const T = i18n.t;
const BOT = M44_IDS.researcher;
const PROJECT = "prj_01JCZ0000000000000000ORYN";

let server: MockServer;
/** 这些路径的 GET 回 502 */
let down: RegExp | null;
/** 写请求的应答等它放行 */
let hold: Promise<void> | null;

beforeEach(() => {
	server = new MockServer();
	down = null;
	hold = null;
	clearKeptDrafts();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = new Request(input, init);
			if (req.method === "GET" && down?.test(new URL(req.url).pathname))
				return Response.json(
					{ code: "bad_gateway", message: "上游不可用" },
					{ status: 502 },
				);
			const res = await server.handleFetch(req);
			if (req.method !== "GET") await hold;
			return res ?? new Response(null, { status: 404 });
		},
	);
});
afterEach(() => {
	vi.unstubAllGlobals();
});

/** 另一台设备（或 Bot）直接调接口，这个页面不知道。 */
async function elsewhere<T>(
	method: string,
	path: string,
	body?: unknown,
): Promise<T> {
	const res = await server.handleFetch(
		new Request(`http://localhost/api/v1/${path}`, {
			method,
			...(body === undefined
				? {}
				: {
						body: JSON.stringify(body),
						headers: { "Content-Type": "application/json" },
					}),
		}),
	);
	if (!res?.ok) throw new Error(`${method} ${path}：${res?.status}`);
	return res.json();
}

function mount(el: ReactNode, path = "/", route = "*") {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	const view = render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route path={route} element={el} />
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
	return { ...view, qc };
}

const mountBot = () =>
	mount(<BotsSettings />, `/settings/bots/${BOT}`, "/settings/bots/:botId");

const find = <E extends HTMLElement = HTMLTextAreaElement>(selector: string) =>
	waitFor(() => {
		const el = document.querySelector<E>(selector);
		if (!el || el.matches(":disabled")) throw new Error(`还没有 ${selector}`);
		return el;
	});

/** 右栏那样持有草稿的备忘对话框。 */
function SideNotes() {
	const [open, setOpen] = useState(true);
	const [draft, setDraft] = useKeptDraft<string | null>(
		`bot-notes:${BOT}`,
		null,
	);
	return (
		<>
			<button type="button" onClick={() => setOpen(true)}>
				打开备忘
			</button>
			{open && (
				<BotNotesDialog
					botId={BOT}
					draft={draft}
					onDraft={setDraft}
					onClose={() => setOpen(false)}
				/>
			)}
		</>
	);
}

const notesOf = async () =>
	(await elsewhere<{ text: string }>("GET", `bots/${BOT}/notes`)).text;

describe("恢复备忘的旧版", () => {
	const SITES: [string, () => unknown, string][] = [
		["设置页", mountBot, '[data-testid="bot-notes"] textarea'],
		[
			"右栏对话框",
			() => mount(<SideNotes />),
			'[data-testid="bot-side-notes"] textarea',
		],
	];
	it.each(SITES)(
		"%s：有没保存的内容先问，取消就留着并不恢复；同意才恢复",
		async (_, open, selector) => {
			await elsewhere("PUT", `bots/${BOT}/notes`, { text: "第一版" });
			await elsewhere("PUT", `bots/${BOT}/notes`, { text: "第二版" });
			open();
			const box = await find(selector);
			await waitFor(() => expect(box).toHaveValue("第二版"));
			fireEvent.change(box, { target: { value: "写到一半的备忘" } });
			fireEvent.click(screen.getByTestId("notes-history"));
			const restore = await screen.findByRole("button", {
				name: T("proactive.notesHistory.restore"),
			});
			await waitFor(() => expect(restore).toBeEnabled());
			fireEvent.click(restore);
			await answerConfirm(false);
			expect(await find(selector)).toHaveValue("写到一半的备忘");
			expect(await notesOf()).toBe("第二版");
			fireEvent.click(restore);
			await answerConfirm(true);
			await waitFor(async () => expect(await notesOf()).toBe("第一版"));
			await waitFor(() =>
				expect(document.querySelector(selector)).toHaveValue("第一版"),
			);
		},
	);

	it("没有没保存的内容时直接恢复，不问", async () => {
		await elsewhere("PUT", `bots/${BOT}/notes`, { text: "第一版" });
		await elsewhere("PUT", `bots/${BOT}/notes`, { text: "第二版" });
		mountBot();
		const box = await find('[data-testid="bot-notes"] textarea');
		await waitFor(() => expect(box).toHaveValue("第二版"));
		fireEvent.click(screen.getByTestId("notes-history"));
		const restore = await screen.findByRole("button", {
			name: T("proactive.notesHistory.restore"),
		});
		await waitFor(() => expect(restore).toBeEnabled());
		fireEvent.click(restore);
		await waitFor(() => expect(box).toHaveValue("第一版"));
	});
});

describe("右栏备忘：保存途中关掉", () => {
	const SELECTOR = '[data-testid="bot-side-notes"] textarea';
	const saveAndClose = async (text: string) => {
		let release = () => {};
		hold = new Promise((r) => {
			release = r;
		});
		fireEvent.change(await find(SELECTOR), { target: { value: text } });
		fireEvent.click(screen.getByRole("button", { name: T("common.save") }));
		await waitFor(async () => expect(await notesOf()).toBe(text));
		fireEvent.click(
			screen.getAllByRole("button", {
				name: T("common.close"),
			})[0] as HTMLElement,
		);
		expect(document.querySelector(SELECTOR)).toBeNull();
		return async () => {
			await act(async () => release());
			hold = null;
		};
	};

	it("存成之后 Bot 又改过：重开显示 Bot 的新备忘", async () => {
		mount(<SideNotes />);
		const release = await saveAndClose("主人写的");
		await release();
		await elsewhere("PUT", `bots/${BOT}/notes`, { text: "Bot 后来写的" });
		fireEvent.click(screen.getByText("打开备忘"));
		await waitFor(() =>
			expect(document.querySelector(SELECTOR)).toHaveValue("Bot 后来写的"),
		);
	});

	it("应答之前重开又接着写：接着写的留着", async () => {
		mount(<SideNotes />);
		const release = await saveAndClose("主人写的");
		fireEvent.click(screen.getByText("打开备忘"));
		fireEvent.change(await find(SELECTOR), {
			target: { value: "主人写的，又加一句" },
		});
		await release();
		expect(await find(SELECTOR)).toHaveValue("主人写的，又加一句");
	});
});

describe("重取失败时表单还在", () => {
	const memory = () => mount(<MemoryPage />);
	it.each<[string, () => ReturnType<typeof mount>, string, RegExp]>([
		[
			"守门人环境",
			() => mount(<GateSettings />),
			"[data-gate-field=environment]",
			/\/assistant\/gate$/,
		],
		[
			"守门人允许说明",
			() => mount(<GateSettings />),
			"[data-gate-add=allow]",
			/\/assistant\/gate$/,
		],
		[
			"后台研究偏好",
			() => mount(<AssistantSettings />),
			'[data-testid="research-card"] textarea',
			/\/research\/settings$/,
		],
		[
			"助手提示词",
			() => mount(<AssistantSettings />),
			'[data-testid="assistant-prompt-card"] textarea',
			/\/settings\/assistant$/,
		],
		[
			"主动偏好",
			() => mount(<ProactiveDialog onClose={() => {}} />),
			'[data-testid="proactive-card"] textarea',
			/\/assistant\/proactive$/,
		],
		[
			"Bot 备忘",
			mountBot,
			'[data-testid="bot-notes"] textarea',
			/\/bots\/[^/]+\/notes$/,
		],
		[
			"Bot 详情里的备忘",
			mountBot,
			'[data-testid="bot-notes"] textarea',
			/\/bots\/[^/]+$/,
		],
		[
			"右栏备忘",
			() => mount(<SideNotes />),
			'[data-testid="bot-side-notes"] textarea',
			/\/bots\/[^/]+\/notes$/,
		],
		["记忆服务地址", memory, "input[inputmode=url]", /\/memory\/settings$/],
		[
			"记忆嵌入端点",
			memory,
			"[data-endpoint=embed] input:not([type=checkbox])",
			/\/memory\/endpoints$/,
		],
	])("%s", async (_, open, selector, path) => {
		const { qc } = open();
		const el = await find<HTMLInputElement>(selector);
		fireEvent.change(el, { target: { value: "https://half.written" } });
		down = path;
		await act(() => qc.invalidateQueries());
		expect(await screen.findAllByText(/上游不可用|HTTP 502/)).not.toHaveLength(
			0,
		);
		expect(document.querySelector(selector)).toHaveValue(
			"https://half.written",
		);
		down = null;
		await act(() => qc.invalidateQueries());
		expect(document.querySelector(selector)).toHaveValue(
			"https://half.written",
		);
		await waitFor(() =>
			expect(screen.queryByText(/上游不可用|HTTP 502/)).toBeNull(),
		);
	});

	it("改到一半的项目待办", async () => {
		const { qc } = mount(
			<ProjectTodoList projectId={PROJECT} readOnly={false} variant="card" />,
		);
		fireEvent.click(
			(
				await screen.findAllByRole("button", { name: T("projectTodos.more") })
			)[0] as HTMLElement,
		);
		fireEvent.click(
			await screen.findByRole("menuitem", { name: T("common.edit") }),
		);
		const box = await screen.findByRole("textbox", { name: T("common.edit") });
		fireEvent.change(box, { target: { value: "改到一半" } });
		down = /\/todos$/;
		await act(() => qc.invalidateQueries());
		await screen.findByText(/上游不可用/);
		expect(box).toBeInTheDocument();
		expect(box).toHaveValue("改到一半");
	});

	it("助手设置晚于研究设置到达：写到一半的研究偏好还在", async () => {
		down = /\/settings\/assistant$/;
		const { qc } = mount(<AssistantSettings />);
		const selector = '[data-testid="research-card"] textarea';
		fireEvent.change(await find(selector), { target: { value: "先写偏好" } });
		down = null;
		await act(() => qc.invalidateQueries());
		await find('[data-testid="assistant-prompt-card"] textarea');
		expect(document.querySelector(selector)).toHaveValue("先写偏好");
	});
});

describe("旧页面的保存不带回别处改过的内容", () => {
	const patch = (path: string, body: unknown) => elsewhere("PATCH", path, body);

	it("拨联网开关：别处刚存的提示词与研究偏好还在", async () => {
		mount(<AssistantSettings />);
		const web = await screen.findByRole("switch", {
			name: T("assistantSettings.webAccess"),
		});
		const enabled = await screen.findByRole("switch", {
			name: T("settings.research.enabled"),
		});
		const was = enabled.getAttribute("aria-checked");
		await patch("settings/assistant", { systemPrompt: "别处写的提示词" });
		await patch("assistant/research/settings", {
			preferences: "别处写的偏好",
		});
		fireEvent.click(web);
		fireEvent.click(enabled);
		await waitFor(() =>
			expect(server.assistant.settings.webAccess).toBe(false),
		);
		await waitFor(() =>
			expect(enabled.getAttribute("aria-checked")).not.toBe(was),
		);
		await waitFor(() => expect(enabled).toBeEnabled());
		expect(server.assistant.settings.systemPrompt).toBe("别处写的提示词");
		const research = await elsewhere<{ settings: { preferences: string } }>(
			"GET",
			"assistant/research/settings",
		);
		expect(research.settings.preferences).toBe("别处写的偏好");
		// 这边也跟上别处的内容
		expect(
			document.querySelector('[data-testid="assistant-prompt-card"] textarea'),
		).toHaveValue("别处写的提示词");
	});

	it("守门人：改模式不动别处写的环境描述；加一条说明不抹掉别处加的", async () => {
		mount(<GateSettings />);
		const add = await find("[data-gate-add=block]");
		await patch("assistant/gate", {
			environment: "别处写的环境",
			blockInstructions: ["别处加的一条"],
		});
		fireEvent.click(
			within(
				document.querySelector('[data-gate-mode="ask"]') as HTMLElement,
			).getByRole("radio"),
		);
		type Gate = {
			settings: {
				mode: string;
				environment: string;
				blockInstructions: string[];
			};
		};
		const gate = () => elsewhere<Gate>("GET", "assistant/gate");
		await waitFor(async () => expect((await gate()).settings.mode).toBe("ask"));
		expect((await gate()).settings.environment).toBe("别处写的环境");

		await waitFor(() => expect(add).toBeEnabled());
		await patch("assistant/gate", {
			blockInstructions: ["别处加的一条", "别处又加的一条"],
		});
		fireEvent.change(add, { target: { value: "这里加的一条" } });
		fireEvent.click(
			within(add.closest("[data-gate-list]") as HTMLElement).getByRole(
				"button",
				{ name: T("gateSettings.block.addButton") },
			),
		);
		await waitFor(async () =>
			expect((await gate()).settings.blockInstructions).toEqual([
				"别处加的一条",
				"别处又加的一条",
				"这里加的一条",
			]),
		);
	});

	it("主动消息：改每日上限不动别处写的主动偏好", async () => {
		mount(<ProactiveDialog onClose={() => {}} />);
		const plus = await screen.findByRole("button", {
			name: T("settings.proactive.increase", {
				name: T("settings.proactive.limit.normalDaily"),
			}),
		});
		const get = () =>
			elsewhere<{
				settings: { normalDaily: number; preferences: string };
			}>("GET", "assistant/proactive");
		const before = (await get()).settings.normalDaily;
		await patch("assistant/proactive", { preferences: "别处写的主动偏好" });
		fireEvent.click(plus);
		await waitFor(async () =>
			expect((await get()).settings).toMatchObject({
				normalDaily: before + 1,
				preferences: "别处写的主动偏好",
			}),
		);
	});

	it("Bot 身份：改名字不动别处写的 persona", async () => {
		mountBot();
		const name = await waitFor(() => {
			const el = screen.getByLabelText(T("identity.name"));
			expect(el).toBeEnabled();
			return el;
		});
		const own = await elsewhere<{ duties?: string }>("GET", `bots/${BOT}`);
		await elsewhere("PUT", `bots/${BOT}/identity`, {
			name: "研究员",
			...(own.duties ? { duties: own.duties } : {}),
			persona: "别处写的 persona",
		});
		fireEvent.change(name, { target: { value: "新名字" } });
		fireEvent.blur(name);
		await waitFor(async () =>
			expect(await elsewhere("GET", `bots/${BOT}`)).toMatchObject({
				name: "新名字",
				persona: "别处写的 persona",
			}),
		);
	});

	it("选区快捷动作：删一条不抹掉别处改过的提示词与新加的", async () => {
		const path = "settings/selection-actions";
		await elsewhere("PUT", path, {
			actions: [
				{ id: "aaaaaaaa", name: "甲", prompt: "甲的提示词" },
				{ id: "bbbbbbbb", name: "乙", prompt: "乙的提示词" },
			],
		});
		mount(<SelectionActionsSettings />);
		await screen.findByText("甲");
		await elsewhere("PUT", path, {
			actions: [
				{ id: "aaaaaaaa", name: "甲", prompt: "甲的提示词" },
				{ id: "bbbbbbbb", name: "乙", prompt: "乙改过的长提示词" },
				{ id: "cccccccc", name: "丙", prompt: "别处新加的" },
			],
		});
		fireEvent.click(
			screen.getAllByRole("button", {
				name: T("selectionActions.more"),
			})[0] as HTMLElement,
		);
		fireEvent.click(
			await screen.findByRole("menuitem", { name: T("common.delete") }),
		);
		await answerConfirm(true);
		await waitFor(async () =>
			expect(await elsewhere("GET", path)).toEqual({
				actions: [
					{ id: "bbbbbbbb", name: "乙", prompt: "乙改过的长提示词" },
					{ id: "cccccccc", name: "丙", prompt: "别处新加的" },
				],
			}),
		);
	});

	it("选区快捷动作：只改名称，不把别处改过的提示词写回旧的", async () => {
		const path = "settings/selection-actions";
		await elsewhere("PUT", path, {
			actions: [{ id: "aaaaaaaa", name: "甲", prompt: "甲的提示词" }],
		});
		mount(<SelectionActionsSettings />);
		await screen.findByText("甲");
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("selectionActions.more") }),
		);
		fireEvent.click(
			await screen.findByRole("menuitem", { name: i18n.t("common.edit") }),
		);
		await elsewhere("PUT", path, {
			actions: [{ id: "aaaaaaaa", name: "甲", prompt: "别处改过的提示词" }],
		});
		fireEvent.change(screen.getByLabelText(i18n.t("selectionActions.name")), {
			target: { value: "新名字" },
		});
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("common.save") }),
		);
		await waitFor(async () =>
			expect(await elsewhere("GET", path)).toEqual({
				actions: [
					{ id: "aaaaaaaa", name: "新名字", prompt: "别处改过的提示词" },
				],
			}),
		);
	});

	it("助手记忆：存名字不把别处关掉的开关又打开", async () => {
		const path = "owner-memory/settings";
		await elsewhere("PUT", path, { enabled: true, ownerNames: ["甲", "乙"] });
		const settings = await elsewhere<Schemas["OwnerMemorySettings"]>(
			"GET",
			path,
		);
		mount(<OwnerSettingsCard settings={settings} />);
		await elsewhere("PUT", path, { enabled: false, ownerNames: ["甲", "乙"] });
		fireEvent.click(
			screen.getByRole("button", {
				name: i18n.t("memoryPage.owner.settings.removeName", { name: "乙" }),
			}),
		);
		fireEvent.click(
			screen.getByRole("button", {
				name: i18n.t("memoryPage.owner.settings.saveNames"),
			}),
		);
		await waitFor(async () =>
			expect(await elsewhere("GET", path)).toMatchObject({
				enabled: false,
				ownerNames: ["甲"],
			}),
		);
	});
});
