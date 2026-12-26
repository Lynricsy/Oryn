/**
 * 弹窗里的长文不丢（`lib/dialog-draft.ts`），逐个走真实弹窗与 mock 后端：
 * - 写了没保存时 Esc、遮罩、右上角关闭与「取消」都先问，取消后原文还在；组字中的 Esc 不关也不问；
 * - 保存在途又改过：成功后弹窗不关、新字还在、仍算没保存，再保存写到同一条上；没再改过就关。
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
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useAssistantMcpServers } from "../api/assistant-queries";
import { useBoxes } from "../api/box-queries";
import { useBrowserProfiles } from "../api/queries";
import { useRoom } from "../api/room-queries";
import { BotNotesDialog } from "../components/assistant/BotNotesDialog";
import { FollowUpsDialog } from "../components/assistant/FollowUpsDialog";
import { McpAccessDialog } from "../components/assistant/McpAccessDialog";
import { McpResearchToolsDialog } from "../components/assistant/McpResearchToolsDialog";
import {
	ScheduleDialog as BoxScheduleDialog,
	RenameBoxDialog,
} from "../components/boxes/BoxDialogs";
import { ProfileManageDialog } from "../components/desktop/ProfileManageDialog";
import { ProjectTodoList } from "../components/project-todos/ProjectTodoList";
import { RoomBoardDialog } from "../components/room/RoomBoard";
import {
	CreateRoomDialog,
	RoomMembersDialog,
	RoomRenameDialog,
} from "../components/room/RoomDialogs";
import { ScheduleDialog } from "../components/schedule/ScheduleDialog";
import { TextFileDialog } from "../components/settings/agent-config-ui";
import ComposerPhrasesSettings from "../components/settings/ComposerPhrasesSettings";
import { EntryFilesDialog } from "../components/settings/EntryFilesDialog";
import SelectionActionsSettings from "../components/settings/SelectionActionsSettings";
import { SpaceDialog } from "../components/space/SpaceDialog";
import { SpaceNotes } from "../components/space/SpaceNotes";
import { WorkItemCreateDialog } from "../components/workitems/WorkItemCreateDialog";
import { WorkItemDialog } from "../components/workitems/WorkItemDialog";
import i18n from "../i18n";
import {
	threads as fixtureThreads,
	M9_IDS,
	M46_IDS,
	projects,
} from "../mock/fixtures";
import { MockServer } from "../mock/server";
import { M49_ITEM_IDS } from "../mock/workitems";
import { TriggerDialog } from "../pages/projects/GitHubTriggers";
import SkillsPage from "../pages/settings/agent/SkillsPage";
import SubagentsPage from "../pages/settings/agent/SubagentsPage";
import { KeyDialog } from "../pages/settings/agent/ssh/KeysCard";
import BotsSettings from "../pages/settings/BotsSettings";
import NotificationsSettings from "../pages/settings/NotificationsSettings";
import { ProactiveDialog } from "../pages/settings/ProactiveDialog";
import { clearKeptDrafts } from "../state/kept-drafts";
import { indexStore } from "../state/stores";
import { confirmStore, settleConfirm } from "./confirm";
import {
	hasUnsavedInput,
	installEditTracking,
	losesOnUnload,
} from "./leave-page";

vi.mock("../components/editor/CodeEditor", () => ({
	default: ({
		value,
		path,
		onChange,
	}: {
		value: string;
		path: string;
		onChange?(v: string): void;
	}) => (
		<textarea
			aria-label={`editor:${path}`}
			value={value}
			onChange={(e) => onChange?.(e.target.value)}
		/>
	),
}));

interface Write {
	method: string;
	path: string;
	body: unknown;
	/** 放行：交给 mock 后端处理 */
	release(): void;
}

let server: MockServer;
let writes: Write[];
let off: () => void;

beforeEach(() => {
	server = new MockServer();
	writes = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), "http://x"), init);
			const path = decodeURIComponent(new URL(req.url).pathname);
			if (req.method !== "GET" && !path.endsWith("/preview")) {
				const text = await req.clone().text();
				await new Promise<void>((release) =>
					writes.push({ method: req.method, path, body: text, release }),
				);
			}
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
	indexStore.getState().setAll(
		fixtureThreads.filter((t) => !t.archivedAt),
		1,
	);
	off = installEditTracking();
});

afterEach(() => {
	act(() => settleConfirm(false));
	clearKeptDrafts();
	off();
	vi.unstubAllGlobals();
	indexStore.getState().setAll([], 0);
});

function Where(): ReactNode {
	return <span data-testid="where">{useLocation().pathname}</span>;
}

function mount(node: ReactNode) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/here"]}>
				{node}
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** 单独的对话框：关闭就卸载，同真实的宿主。 */
function Host({ children }: { children: (close: () => void) => ReactNode }) {
	const [open, setOpen] = useState(true);
	return open ? children(() => setOpen(false)) : <p>已关闭</p>;
}

function BotNotes(): ReactNode {
	const [draft, setDraft] = useState<string | null>(null);
	return (
		<BotNotesDialog
			botId="bot_primary"
			draft={draft}
			onDraft={setDraft}
			onClose={() => {}}
		/>
	);
}

function Board({ onClose }: { onClose: () => void }): ReactNode {
	const room = useRoom(M46_IDS.launch).data;
	return (
		room && (
			<RoomBoardDialog room={room} open onClose={onClose} nameOf={String} />
		)
	);
}

const type = (el: HTMLElement, value: string) =>
	fireEvent.change(el, { target: { value } });
const dialog = () => screen.getByRole("dialog");
const button = (name: string) => within(dialog()).getByRole("button", { name });
const press = async (name: string) => {
	await waitFor(() => expect(button(name)).toBeEnabled());
	fireEvent.click(button(name));
};
const esc = (init: KeyboardEventInit = {}) =>
	fireEvent.keyDown(document.activeElement ?? document.body, {
		key: "Escape",
		...init,
	});
const clickNew = async (name: string) => {
	const first = () => screen.getAllByRole("button", { name })[0] as Element;
	await waitFor(() => expect(first()).toBeEnabled());
	fireEvent.click(first());
};

interface Case {
	name: string;
	node: () => ReactNode;
	/** 打开到能写长文为止，填好其他必填项 */
	open?: () => Promise<unknown>;
	/** 长文那一栏 */
	field: () => Promise<HTMLElement>;
	save: string;
	/** 第一次保存之后按钮的字（新建变成保存） */
	again?: string;
	/** 存好也不关的对话框 */
	stays?: boolean;
	/** 第二次写到哪里 */
	second: RegExp;
}

const label = (text: string | RegExp) => async () =>
	within(await screen.findByRole("dialog")).findByLabelText<HTMLElement>(text);
const fill = async (text: string | RegExp, value: string) =>
	type(await label(text)(), value);
const editor = async () =>
	within(dialog()).findByRole("textbox", { name: /^editor:/ });

const CASES: Case[] = [
	{
		name: "新建技能",
		node: () => <SkillsPage />,
		open: async () => {
			await clickNew("新建");
			await fill(/^名称/, "notes");
			await fill(/^描述/, "记笔记");
		},
		field: editor,
		save: "创建",
		again: "保存",
		second: /^PUT .*\/skills\/notes\/SKILL\.md$/,
	},
	{
		name: "新建子 agent",
		node: () => <SubagentsPage />,
		open: async () => {
			await clickNew("新建");
			await fill(/^名称/, "scribe");
			await fill(/^描述/, "记笔记");
		},
		field: editor,
		save: "创建",
		again: "保存",
		second: /^PUT .*\/agents\/scribe\.md$/,
	},
	{
		name: "提示词文件",
		node: () => (
			<Host>
				{(close) => (
					<TextFileDialog path="NEW.md" title="NEW.md" onClose={close} />
				)}
			</Host>
		),
		field: editor,
		save: "保存",
		second: /^PUT .*\/NEW\.md$/,
	},
	{
		name: "选区快捷动作",
		node: () => <SelectionActionsSettings />,
		open: async () => {
			await clickNew("添加动作");
			await fill("名称", "润色");
		},
		field: label(/^提示词/),
		save: "保存",
		second: /^PUT .*\/selection-actions$/,
	},
	{
		name: "常用语",
		node: () => <ComposerPhrasesSettings />,
		open: () => clickNew("添加常用语"),
		field: label(/^内容/),
		save: "保存",
		second: /^PATCH .*\/composer\/phrases\/[^/]+$/,
	},
	{
		name: "新建 Bot",
		node: () => <BotsSettings />,
		open: async () => {
			await clickNew("新建 Bot");
			await fill(/^名字|^名称/, "写手");
		},
		field: label(/^persona/i),
		save: "新建",
		again: "保存",
		second: /^PUT .*\/bots\/[^/]+\/identity$/,
	},
	{
		name: "主动偏好",
		node: () => <Host>{(close) => <ProactiveDialog onClose={close} />}</Host>,
		field: label("主动偏好"),
		save: "保存",
		stays: true,
		second: /^PATCH .*\/assistant\/proactive$/,
	},
	{
		name: "新建事项",
		node: () => (
			<Host>
				{(close) => (
					<WorkItemCreateDialog
						botId="bot_primary"
						onClose={close}
						onCreated={close}
					/>
				)}
			</Host>
		),
		// 标题那一栏的标签里先是图标按钮
		open: async () =>
			type(
				within(await screen.findByRole("dialog")).getByPlaceholderText(
					i18n.t("workItems.create.titlePlaceholder"),
				),
				"写周报",
			),
		field: label(/^说明/),
		save: "新建",
		again: "保存",
		second: /^PATCH .*\/work-items\/\d+$/,
	},
	{
		name: "新建跟进",
		node: () => <Host>{(close) => <FollowUpsDialog onClose={close} />}</Host>,
		open: () => fill(/^标题/, "发布日期"),
		field: label(/^要查什么/),
		save: "添加",
		stays: true,
		second: /^PATCH .*\/research\/topics\/[^/]+$/,
	},
	{
		name: "房间白板",
		node: () => <Host>{(close) => <Board onClose={close} />}</Host>,
		open: async () => clickNew("编辑"),
		field: label("白板正文"),
		save: "保存",
		stays: true,
		second: /^PUT .*\/rooms\/[^/]+\/board$/,
	},
	{
		name: "GitHub 触发规则",
		node: () => (
			<Host>
				{(close) => (
					<TriggerDialog projectId={projects[0]?.id ?? ""} onClose={close} />
				)}
			</Host>
		),
		open: async () => {
			await fill(/^名称/, "分诊");
			await fill(/^标签/, "bug");
		},
		field: label(/^提示词/),
		save: "保存",
		second: /^PATCH .*\/github\/triggers\/[^/]+$/,
	},
	{
		name: "新建 Space",
		node: () => <Host>{(close) => <SpaceDialog onClose={close} />}</Host>,
		open: () => fill(/^名称/, "发版"),
		field: label(/^目标/),
		save: "创建",
		again: "保存",
		second: /^PATCH .*\/spaces\/[^/]+$/,
	},
	{
		name: "新建定时",
		node: () => (
			<Host>
				{(close) => (
					<ScheduleDialog target={{ mode: "new_thread" }} onClose={close} />
				)}
			</Host>
		),
		open: () => fill(/^名称/, "晨报"),
		field: label(/^提示词/),
		save: "保存",
		second: /^PUT .*\/schedules\/[^/]+$/,
	},
];

const asked = () => confirmStore.getState().pending !== null;

describe.each(CASES)("$name", (c) => {
	const start = async () => {
		mount(c.node());
		await c.open?.();
		const el = await c.field();
		type(el, "第一段写了很久");
		return el;
	};

	it("没保存就关先问；取消后原文还在，组字中的 Esc 不关也不问", async () => {
		const el = await start();
		el.focus();
		esc({ isComposing: true });
		esc({ keyCode: 229 });
		expect(asked()).toBe(false);
		// Esc、遮罩与右上角两个「关闭」
		const ways = [
			() => esc(),
			...screen
				.getAllByRole("button", { name: "关闭" })
				.map((b) => () => fireEvent.click(b)),
		];
		expect(ways.length).toBeGreaterThanOrEqual(3);
		for (const close of ways) {
			act(close);
			expect(asked()).toBe(true);
			await act(async () => settleConfirm(false));
			expect(await c.field()).toHaveValue("第一段写了很久");
		}
		act(() => ways.at(-1)?.());
		await act(async () => settleConfirm(true));
		expect(screen.queryByRole("dialog")).toBeNull();
	});

	it("保存在途又改过：成功后不关、新字还在并仍算没保存；再保存写到同一条上", async () => {
		await start();
		await press(c.save);
		await waitFor(() => expect(writes).toHaveLength(1));
		type(await c.field(), "第一段写了很久，又补了一句");
		await act(async () => writes[0]?.release());
		await waitFor(() => expect(button(c.again ?? c.save)).toBeEnabled());
		expect(await c.field()).toHaveValue("第一段写了很久，又补了一句");
		expect(hasUnsavedInput()).toBe(true);
		expect(screen.getByTestId("where")).toHaveTextContent("/here");
		act(() => {
			esc();
		});
		expect(asked()).toBe(true);
		await act(async () => settleConfirm(false));

		await press(c.again ?? c.save);
		await waitFor(() => expect(writes.length).toBeGreaterThan(1));
		const last = writes.at(-1) as Write;
		expect(`${last.method} ${last.path}`).toMatch(c.second);
		expect(last.body).toContain("又补了一句");
		await act(async () => last.release());
		if (!c.stays)
			await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		await waitFor(() => expect(hasUnsavedInput()).toBe(false));
	});
});

it("事项对话框：编辑与评论没提交时关闭先问；在途又改过的留在编辑里", async () => {
	mount(
		<Host>
			{(close) => (
				<WorkItemDialog
					itemRef={String(M49_ITEM_IDS.release)}
					onClose={close}
				/>
			)}
		</Host>,
	);
	await clickNew("编辑");
	const note = label(/^说明/);
	type(await note(), "写了很久的说明");
	esc();
	expect(asked()).toBe(true);
	await act(async () => settleConfirm(false));
	await press("保存");
	await waitFor(() => expect(writes).toHaveLength(1));
	type(await note(), "写了很久的说明，又补了一句");
	await act(async () => writes[0]?.release());
	await waitFor(() => expect(button("保存")).toBeEnabled());
	expect(await note()).toHaveValue("写了很久的说明，又补了一句");
	await press("保存");
	await waitFor(() => expect(writes).toHaveLength(2));
	await act(async () => writes[1]?.release());
	await waitFor(() =>
		expect(within(dialog()).queryByRole("button", { name: "保存" })).toBeNull(),
	);
	type(await label("评论")(), "写了一半的评论");
	esc();
	expect(asked()).toBe(true);
});

it("研究可用工具（手填名单）：没保存就关先问，在途又改过不关", async () => {
	mount(
		<Host>
			{(close) => <McpResearchToolsDialog server="legacy" onClose={close} />}
		</Host>,
	);
	const names = label("工具名（每行一个）");
	type(await names(), "search");
	esc();
	expect(asked()).toBe(true);
	await act(async () => settleConfirm(false));
	await press("保存");
	await waitFor(() => expect(writes).toHaveLength(1));
	type(await names(), "search\nfetch");
	await act(async () => writes[0]?.release());
	await waitFor(() => expect(button("保存")).toBeEnabled());
	expect(await names()).toHaveValue("search\nfetch");
});

it("导入 SSH 私钥：填了一半关闭先问", async () => {
	mount(<Host>{(close) => <KeyDialog mode="import" onClose={close} />}</Host>);
	await fill("私钥", "写了一半");
	esc();
	expect(asked()).toBe(true);
});

it("渠道：新建在途又改过不关，再保存改的是刚建的那个", async () => {
	mount(<NotificationsSettings />);
	await clickNew("添加渠道");
	fireEvent.click(await screen.findByRole("menuitem", { name: /Webhook/ }));
	await fill(/^URL|^地址/, "https://example.com/hook");
	await press("创建");
	await waitFor(() => expect(writes).toHaveLength(1));
	await fill(/^名称/, "值班通知");
	await act(async () => writes[0]?.release());
	await press("保存");
	await waitFor(() => expect(writes).toHaveLength(2));
	expect(writes[1]).toMatchObject({
		method: "PATCH",
		body: expect.stringContaining("值班通知"),
	});
	await act(async () => writes[1]?.release());
	await waitFor(() => expect(screen.queryByLabelText("URL")).toBeNull());
});

it.each([
	{
		name: "Bot 备忘",
		node: () => <BotNotes />,
		field: label("备忘"),
	},
	{
		name: "Space 笔记",
		node: () => <SpaceNotes spaceId={M9_IDS.space} />,
		open: async () =>
			fireEvent.click(
				within(await screen.findByTestId("space-owner-notes")).getByRole(
					"button",
				),
			),
		field: label("我的笔记"),
	},
])("$name（草稿另存在页面上）：保存在途又改过的留着", async (c) => {
	mount(c.node());
	await c.open?.();
	type(await c.field(), "第一段");
	await press("保存");
	await waitFor(() => expect(writes).toHaveLength(1));
	type(await c.field(), "第一段，又补了一句");
	await act(async () => writes[0]?.release());
	await waitFor(() => expect(button("保存")).toBeEnabled());
	expect(await c.field()).toHaveValue("第一段，又补了一句");
	await press("保存");
	await waitFor(() => expect(writes).toHaveLength(2));
	expect(writes[1]?.body).toContain("又补了一句");
	await act(async () => writes[1]?.release());
});

it("迟到的保存不关后来打开的另一个弹窗", async () => {
	mount(<SelectionActionsSettings />);
	await clickNew("添加动作");
	await fill("名称", "甲");
	await fill(/^提示词/, "第一条");
	await press("保存");
	await waitFor(() => expect(writes).toHaveLength(1));
	await press("取消");
	expect(asked()).toBe(true);
	await act(async () => settleConfirm(true));
	expect(screen.queryByRole("dialog")).toBeNull();
	// 列表上的写入还在途时「新增」禁用；放行前后打开的都不该被关掉
	act(() => writes[0]?.release());
	await clickNew("添加动作");
	await fill("名称", "乙");
	await act(async () => new Promise((r) => setTimeout(r, 20)));
	expect(await label("名称")()).toHaveValue("乙");
});

it("技能的附属文件：有草稿时关闭先问；保存在途改的字留着，从刚存下的内容接着改", async () => {
	mount(
		<Host>
			{(close) => (
				<EntryFilesDialog
					title="笔记"
					root="skills/notes"
					main="skills/notes/SKILL.md"
					onClose={close}
				/>
			)}
		</Host>,
	);
	await fill("新建文件的相对路径", "a.md");
	await press("添加");
	type(await editor(), "正文");
	await press("保存");
	await waitFor(() => expect(writes).toHaveLength(1));
	type(await editor(), "正文，又补了一句");
	await act(async () => writes[0]?.release());
	await waitFor(() => expect(button("保存")).toBeEnabled());
	expect(await editor()).toHaveValue("正文，又补了一句");
	act(() => {
		esc();
	});
	expect(asked()).toBe(true);
	await act(async () => settleConfirm(false));
	await press("保存");
	await waitFor(() => expect(writes).toHaveLength(2));
	await act(async () => writes[1]?.release());
	await waitFor(() => expect(hasUnsavedInput()).toBe(false));
	act(() => {
		esc();
	});
	expect(asked()).toBe(false);
	expect(screen.queryByRole("dialog")).toBeNull();
});

/** 同真实的宿主：列表更新后弹窗拿到新的那份。 */
function Small({
	kind,
	onClose,
}: {
	kind: "box" | "hours" | "profile" | "members" | "room" | "mcp";
	onClose: () => void;
}): ReactNode {
	const box = useBoxes().data?.boxes.find((b) =>
		b.apps.every((a) => !a.deploying),
	);
	const profile = useBrowserProfiles().data?.profiles.find((p) => !p.holder);
	const room = useRoom(M46_IDS.launch).data;
	const mcp = useAssistantMcpServers().data?.servers.find(
		(s) => s.usable && !s.workersLocked,
	);
	if (!box || !profile || !room || !mcp) return null;
	switch (kind) {
		case "box":
			return <RenameBoxDialog box={box} onClose={onClose} />;
		case "hours":
			return <BoxScheduleDialog box={box} onClose={onClose} />;
		case "profile":
			return <ProfileManageDialog profile={profile} onClose={onClose} />;
		case "members":
			return <RoomMembersDialog room={room} open onClose={onClose} />;
		case "room":
			return <RoomRenameDialog room={room} open onClose={onClose} />;
		case "mcp":
			return <McpAccessDialog server={mcp} botsOff={false} onClose={onClose} />;
	}
}

const textEdit =
	(name: string | RegExp, first: string, then: string) => async () => {
		const field = label(name);
		type(await field(), first);
		return {
			change: async () => type(await field(), then),
			kept: async () => expect(await field()).toHaveValue(then),
		};
	};
const checkEdit = (role: "checkbox" | "switch", at: number) => async () => {
	const box = () => within(dialog()).getAllByRole(role)[at] as HTMLInputElement;
	await waitFor(() => expect(box()).toBeEnabled());
	const was = box().checked;
	fireEvent.click(box());
	return {
		change: async () => {
			fireEvent.click(box());
		},
		kept: async () => expect(box().checked).toBe(was),
	};
};

it.each([
	["Box 改名", "box", textEdit(/^名字/, "web-one", "web-two")],
	["Box 运行时段", "hours", textEdit("开机", "09:10", "09:20")],
	["浏览器 Profile", "profile", textEdit("名字", "甲", "甲乙")],
	["房间成员", "members", checkEdit("checkbox", 0)],
	["房间改名", "room", textEdit("房间名", "发布", "发布组")],
	["MCP 使用范围", "mcp", checkEdit("switch", 0)],
] as const)(
	"%s：保存在途又改过就不关，改的还在；没再改过就关",
	async (_, kind, edit) => {
		mount(<Host>{(close) => <Small kind={kind} onClose={close} />}</Host>);
		await screen.findByRole("dialog");
		const { change, kept } = await edit();
		await press("保存");
		await waitFor(() => expect(writes).toHaveLength(1));
		await change();
		await act(async () => writes[0]?.release());
		await waitFor(() => expect(button("保存")).toBeEnabled());
		await kept();
		expect(within(dialog()).queryByRole("alert")).toBeNull();
		await press("保存");
		await waitFor(() => expect(writes).toHaveLength(2));
		await act(async () => writes[1]?.release());
		expect(await screen.findByText("已关闭")).toBeInTheDocument();
	},
);

it("MCP 使用范围：保存「所有 Bot」途中切回指定的，原来的名单还在", async () => {
	for (const access of Object.values(server.assistant.mcpAccess))
		access.bots = ["bot_primary"];
	mount(<Host>{(close) => <Small kind="mcp" onClose={close} />}</Host>);
	await screen.findByRole("dialog");
	const pick = async (key: "botsAllOption" | "botsSomeOption") =>
		fireEvent.click(
			await within(dialog()).findByLabelText(
				i18n.t(`assistantSettings.mcpAccess.${key}`),
			),
		);
	const picked = () =>
		within(dialog())
			.queryAllByRole<HTMLInputElement>("checkbox")
			.filter((b) => b.checked).length;
	await waitFor(() => expect(picked()).toBe(1));
	await pick("botsAllOption");
	await press("保存");
	await waitFor(() => expect(writes).toHaveLength(1));
	await pick("botsSomeOption");
	await act(async () => writes[0]?.release());
	await waitFor(() => expect(button("保存")).toBeEnabled());
	expect(picked()).toBe(1);
	await press("保存");
	await waitFor(() => expect(writes).toHaveLength(2));
	expect(writes[1]?.body).toContain('"bots":["bot_primary"]');
	await act(async () => writes[1]?.release());
});

it("新建房间：等结果期间不能再改", async () => {
	mount(<CreateRoomDialog open onClose={() => {}} />);
	await waitFor(() =>
		expect(
			within(dialog()).getAllByRole("checkbox").length,
		).toBeGreaterThanOrEqual(2),
	);
	for (const at of [0, 1])
		fireEvent.click(
			within(dialog()).getAllByRole("checkbox")[at] as HTMLElement,
		);
	const form = screen.getByTestId("room-create");
	expect(form).not.toHaveAttribute("inert");
	await press("新建");
	await waitFor(() => expect(form).toHaveAttribute("inert"));
	await waitFor(() => expect(writes).toHaveLength(1));
	await act(async () => writes[0]?.release());
});

it.each([
	{
		name: "添加待办",
		node: () => (
			<ProjectTodoList
				projectId={projects[0]?.id ?? ""}
				readOnly={false}
				variant="card"
			/>
		),
		open: async () => {
			// 留着草稿时直接就是输入框
			await waitFor(() =>
				expect(
					screen.queryByRole("textbox", { name: /添加待办/ }) ??
						screen.queryByRole("button", { name: /添加待办/ }),
				).not.toBeNull(),
			);
			const add = screen.queryByRole("button", { name: /添加待办/ });
			if (add) fireEvent.click(add);
		},
		field: () => screen.queryByRole("textbox", { name: /添加待办/ }),
		submit: (el: HTMLElement) => fireEvent.keyDown(el, { key: "Enter" }),
	},
	{
		name: "Space 笔记",
		node: () => <SpaceNotes spaceId={M9_IDS.space} />,
		open: async () =>
			void fireEvent.click(
				within(await screen.findByTestId("space-owner-notes")).getByRole(
					"button",
				),
			),
		field: () => screen.queryByRole("textbox", { name: "我的笔记" }),
		submit: () => fireEvent.click(button("保存")),
	},
])("$name：提交途中离开，成功后草稿清掉；没成功的留着", async (c) => {
	const go = async (text: string) => {
		const view = mount(c.node());
		if (!c.field()) await c.open();
		await waitFor(() => expect(c.field()).not.toBeNull());
		const el = c.field() as HTMLElement;
		const shown = (el as HTMLTextAreaElement).value;
		if (text) {
			type(el, text);
			const n = writes.length;
			c.submit(el);
			await waitFor(() => expect(writes).toHaveLength(n + 1));
		}
		view.unmount();
		return shown;
	};
	await go("写好的一段");
	expect(losesOnUnload()).toBe(true);
	await act(async () => writes[0]?.release());
	await waitFor(() => expect(losesOnUnload()).toBe(false));
	const online = server.handleFetch.bind(server);
	vi.spyOn(server, "handleFetch").mockImplementation(async (req) =>
		req.method === "GET" ? online(req) : new Response(null, { status: 502 }),
	);
	await go("没发出去的一段");
	await act(async () => writes[1]?.release());
	expect(await go("")).toBe("没发出去的一段");
});
