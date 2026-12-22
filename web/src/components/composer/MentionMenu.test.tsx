/**
 * `@` 提及调色板的交互：线程里向 Core 要候选并插入占位；过期（防抖 / 在途）查询的结果不可选；
 * 空查询时 Tab 轮换作用域、Backspace 退回不限；目录选中后继续浏览；首页只有 Chat（按将要新建的对话问控制面）与
 * Secrets（含「新建密钥…」）；Esc 只关菜单。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import i18n from "../../i18n";
import { GLYPH } from "../../lib/composer-glyphs";
import type { MentionTokenSpec } from "../../lib/composer-tokens";
import { indexStore } from "../../state/stores";
import { type NewThreadMention, useMentionMenu } from "./MentionMenu";

const { cmd, getSecrets, getMentionable } = vi.hoisted(() => ({
	cmd: vi.fn(),
	getSecrets: vi.fn(),
	getMentionable: vi.fn(),
}));
vi.mock("../../realtime/socket", () => ({
	realtime: { cmd: (...args: unknown[]) => cmd(...args) },
}));
vi.mock("../../api/client", () => ({
	api: {
		GET: (path: string, ...args: unknown[]) =>
			path.endsWith("/mentionable-threads")
				? getMentionable(path, ...args)
				: getSecrets(path, ...args),
	},
	unwrap: async (p: Promise<{ data: unknown }>) => (await p).data,
}));

const T = "T-0193a1b2-0000-7000-8000-00000000me01";

type Inserted = {
	token: MentionTokenSpec;
	range: { start: number; end: number };
};

function Harness({
	threadId,
	newThread,
	space,
	initial,
	onInsert,
	onCreateSecret,
}: {
	threadId?: string;
	newThread?: NewThreadMention;
	space?: boolean;
	initial: string;
	onInsert: (i: Inserted) => void;
	onCreateSecret?: (hint?: string) => void;
}) {
	const [state, setState] = useState({ text: initial, caret: initial.length });
	const replace = (start: number, end: number, s: string) =>
		setState(({ text }) => ({
			text: text.slice(0, start) + s + text.slice(end),
			caret: start + s.length,
		}));
	const mention = useMentionMenu({
		threadId,
		newThread,
		space,
		projectId: "prj_1",
		text: state.text,
		caret: state.caret,
		insertToken: (token, range) => {
			onInsert({ token, range });
			replace(range.start, range.end, `${token.glyph}${token.label} `);
		},
		replaceRange: replace,
		onCreateSecret,
	});
	return (
		<div className="relative">
			<textarea
				aria-label="input"
				value={state.text}
				onChange={(e) =>
					setState({
						text: e.target.value,
						caret: e.target.selectionStart ?? e.target.value.length,
					})
				}
				onKeyDown={(e) => {
					mention.onKeyDown(e);
				}}
			/>
			{mention.element}
		</div>
	);
}

function setup(props: Omit<Parameters<typeof Harness>[0], "onInsert">) {
	const onInsert = vi.fn<(i: Inserted) => void>();
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	render(
		<QueryClientProvider client={client}>
			<Harness {...props} onInsert={onInsert} />
		</QueryClientProvider>,
	);
	const input = screen.getByLabelText("input") as HTMLTextAreaElement;
	const type = (text: string) =>
		fireEvent.change(input, {
			target: { value: text, selectionStart: text.length },
		});
	const key = (k: string, init: Partial<KeyboardEventInit> = {}) =>
		fireEvent.keyDown(input, { key: k, ...init });
	return { input, onInsert, type, key };
}

const items = (...values: [string, string, string?][]) => ({
	items: values.map(([group, value, label]) => ({
		group,
		value,
		label: label ?? value,
	})),
});

beforeEach(async () => {
	await i18n.changeLanguage("zh-CN");
	cmd.mockReset();
	getSecrets.mockReset();
	getMentionable.mockReset();
	getMentionable.mockResolvedValue({ data: { threadIds: [] } });
	getSecrets.mockResolvedValue({
		data: {
			secrets: [
				{
					id: "github-token",
					scope: "global",
					label: "GitHub token",
					length: 40,
					createdAt: 1,
					updatedAt: 2,
				},
			],
		},
	});
});
afterEach(() => vi.useRealTimers());

const option = (key: string) =>
	document.querySelector<HTMLElement>(`[data-mention="${key}"]`);

describe("useMentionMenu（线程）", () => {
	it("向 Core 要当前 token 的候选，Enter 把 @查询 换成文件占位", async () => {
		cmd.mockResolvedValue(items(["files", "@src/app.ts ", "app.ts"]));
		const { onInsert, type, key, input } = setup({ threadId: T, initial: "" });
		type("看 @app");
		await waitFor(() =>
			expect(option("files:@src/app.ts ")?.getAttribute("aria-selected")).toBe(
				"true",
			),
		);
		expect(cmd).toHaveBeenCalledWith(T, {
			type: "get_mention_candidates",
			token: "@app",
		});
		key("Enter");
		expect(onInsert).toHaveBeenCalledWith({
			token: {
				kind: "mention",
				glyph: GLYPH.mentionFile,
				label: "src/app.ts",
				value: "@src/app.ts",
				category: "files",
			},
			range: { start: 2, end: 6 },
		});
		expect(input.value).toBe(`看 ${GLYPH.mentionFile}src/app.ts `);
		expect(screen.queryByTestId("mention-menu")).toBeNull();
	});

	it("上一次查询的结果在新查询返回前不可选", async () => {
		// tsconfig 的 lib 没有 Promise.withResolvers，只能用构造器拿到 resolve
		let release: (v: unknown) => void = () => undefined;
		const pendingApp = new Promise((r) => {
			release = r;
		});
		cmd.mockImplementation((_t: string, f: { token: string }) =>
			f.token === "@ap"
				? Promise.resolve(items(["files", "@ap.ts ", "ap.ts"]))
				: pendingApp,
		);
		const { onInsert, type, key } = setup({ threadId: T, initial: "" });
		type("@ap");
		await waitFor(() => expect(option("files:@ap.ts ")).not.toBeNull());
		type("@app");
		// 防抖中与请求在途时：旧结果变淡、不可选，Enter 被吞掉
		key("Enter");
		expect(option("files:@ap.ts ")?.getAttribute("aria-disabled")).toBe("true");
		await waitFor(() =>
			expect(cmd).toHaveBeenCalledWith(T, {
				type: "get_mention_candidates",
				token: "@app",
			}),
		);
		key("Enter");
		key("Tab");
		expect(onInsert).not.toHaveBeenCalled();
		await act(async () => release(items(["files", "@app.ts ", "app.ts"])));
		await waitFor(() =>
			expect(option("files:@app.ts ")?.getAttribute("aria-disabled")).toBe(
				"false",
			),
		);
		key("Enter");
		expect(onInsert.mock.calls[0]?.[0].token.value).toBe("@app.ts");
	});

	it("空查询时 Tab 轮换作用域并改写记号，Backspace 退回不限", async () => {
		cmd.mockResolvedValue(items(["files", "@a.ts ", "a.ts"]));
		const { input, type, key } = setup({ threadId: T, initial: "" });
		type("@");
		await screen.findByTestId("mention-menu");
		const selected = () =>
			document
				.querySelector('[role=tab][aria-selected="true"]')
				?.getAttribute("data-scope");
		expect(selected()).toBeUndefined();
		key("Tab");
		expect(input.value).toBe("@");
		expect(selected()).toBe("files");
		key("Tab");
		expect(input.value).toBe("@m:");
		expect(selected()).toBe("models");
		key("Tab", { shiftKey: true });
		expect(input.value).toBe("@");
		expect(selected()).toBe("files");
		key("Tab", { shiftKey: true });
		expect(input.value).toBe("@s:");
		key("Backspace");
		expect(input.value).toBe("@");
		expect(selected()).toBeUndefined();
		// 有输入后 Tab 不再切作用域
		type("@a");
		await waitFor(() =>
			expect(option("files:@a.ts ")?.getAttribute("aria-disabled")).toBe(
				"false",
			),
		);
		key("Tab");
		expect(input.value).toBe(`${GLYPH.mentionFile}a.ts `);
	});

	it("锁定的作用域带 lock（Files 有输入时、Git 是 vcs），并按 group 兜底过滤；不限作用域不带", async () => {
		// 模拟旧版 Core：忽略 lock、照样混排
		cmd.mockResolvedValue(
			items(["files", "@ab.ts ", "ab.ts"], ["models", "^x/ab ", "x/ab"]),
		);
		const { type, key } = setup({ threadId: T, initial: "" });
		const lastFrame = () => cmd.mock.lastCall?.[1];
		type("@ab");
		await waitFor(() => expect(option("models:^x/ab ")).not.toBeNull());
		expect(lastFrame()).toEqual({
			type: "get_mention_candidates",
			token: "@ab",
		});
		type("@");
		await screen.findByTestId("mention-menu");
		// 钉在 Files 但还没输入：裸 `@` 不带
		key("Tab");
		await waitFor(() =>
			expect(lastFrame()).toEqual({
				type: "get_mention_candidates",
				token: "@",
			}),
		);
		type("@ab");
		await waitFor(() =>
			expect(lastFrame()).toEqual({
				type: "get_mention_candidates",
				token: "@ab",
				lock: "files",
			}),
		);
		await waitFor(() =>
			expect(option("files:@ab.ts ")?.getAttribute("aria-disabled")).toBe(
				"false",
			),
		);
		expect(option("models:^x/ab ")).toBeNull();
		// 其它作用域空查询也带
		type("@m:");
		await waitFor(() =>
			expect(lastFrame()).toEqual({
				type: "get_mention_candidates",
				token: "@m:",
				lock: "models",
			}),
		);
		type("@git:ma");
		await waitFor(() =>
			expect(lastFrame()).toEqual({
				type: "get_mention_candidates",
				token: "@git:ma",
				lock: "vcs",
			}),
		);
		// Secrets 不走 Core
		const calls = cmd.mock.calls.length;
		type("@s:");
		await waitFor(() =>
			expect(option("secrets:@s:github-token")).not.toBeNull(),
		);
		expect(cmd.mock.calls.length).toBe(calls);
	});

	it("目录候选不插占位，把查询换成目录继续浏览；跳转行切作用域", async () => {
		cmd.mockImplementation((_t: string, f: { token: string }) =>
			Promise.resolve(
				f.token === "@sr"
					? items(["files", "@src/", "src/"], ["models", "@m:", "Models"])
					: items(),
			),
		);
		const { input, onInsert, type, key } = setup({ threadId: T, initial: "" });
		type("@sr");
		await waitFor(() =>
			expect(option("files:@src/")?.getAttribute("aria-disabled")).toBe(
				"false",
			),
		);
		key("Enter");
		expect(input.value).toBe("@src/");
		expect(onInsert).not.toHaveBeenCalled();
		await waitFor(() =>
			expect(cmd).toHaveBeenCalledWith(T, {
				type: "get_mention_candidates",
				token: "@src/",
			}),
		);
		type("@sr");
		await waitFor(() =>
			expect(option("models:@m:")?.getAttribute("aria-disabled")).toBe("false"),
		);
		key("ArrowDown");
		key("Enter");
		expect(input.value).toBe("@m:");
	});

	it("Esc 只关菜单，文本再变化后重新打开", async () => {
		cmd.mockResolvedValue(items());
		const { input, type, key } = setup({ threadId: T, initial: "" });
		type("@x");
		await screen.findByTestId("mention-menu");
		key("Escape");
		expect(screen.queryByTestId("mention-menu")).toBeNull();
		expect(input.value).toBe("@x");
		type("@xy");
		expect(screen.getByTestId("mention-menu")).toBeTruthy();
	});

	it("线程作用域列控制面给的线程（不问 Core），Enter 插入 thread://<id> 占位；没有可提及的线程时写明", async () => {
		const sib = "T-0193a1b2-0000-7000-8000-000000000a01";
		const thread = (id: string, extra: Partial<Thread>): Thread => ({
			id,
			title: id,
			titleSource: "user",
			state: "idle",
			stateChangedAt: 1,
			pinned: false,
			labels: [],
			unread: false,
			createdAt: 1,
			updatedAt: 1,
			...extra,
		});
		indexStore.setState({
			threads: {
				[T]: thread(T, { projectId: "prj_1" }),
				[sib]: thread(sib, { projectId: "prj_1", title: "修复登录重定向" }),
				"T-other": thread("T-other", { projectId: "prj_2", title: "修复别的" }),
				"T-old": thread("T-old", {
					projectId: "prj_1",
					title: "修复旧的",
					archivedAt: 5,
				}),
			},
		});
		// 控制面只给同项目的；刚归档的线程索引里已标记，跳过
		getMentionable.mockResolvedValue({ data: { threadIds: [sib, "T-old"] } });
		const { onInsert, type, key } = setup({ threadId: T, initial: "" });
		type("@chat:修复");
		await waitFor(() =>
			expect(
				option(`chat:thread://${sib}`)?.getAttribute("aria-selected"),
			).toBe("true"),
		);
		expect(option("chat:thread://T-other")).toBeNull();
		expect(option("chat:thread://T-old")).toBeNull();
		expect(cmd).not.toHaveBeenCalled();
		// 标题过滤交给服务端（在条数上限之前），所以带上查询
		expect(getMentionable).toHaveBeenCalledWith(
			"/api/v1/threads/{id}/mentionable-threads",
			{ params: { path: { id: T }, query: { q: "修复" } } },
		);
		key("Enter");
		expect(onInsert).toHaveBeenCalledWith({
			token: {
				kind: "mention",
				glyph: GLYPH.session,
				label: "修复登录重定向",
				value: `thread://${sib}`,
				category: "chat",
			},
			range: { start: 0, end: 8 },
		});

		indexStore.setState({
			threads: { [T]: thread(T, { projectId: "prj_1" }) },
		});
		type("@chat:");
		expect(await screen.findByText(i18n.t("mentions.noThreads"))).toBeTruthy();
	});

	it("集成作用域没有资源时写明只能引用资源", async () => {
		cmd.mockResolvedValue(items());
		const { type } = setup({ threadId: T, initial: "" });
		type("@int:");
		expect(
			await screen.findByText(i18n.t("mentions.noMcpResources")),
		).toBeTruthy();
		type("@int:abc");
		expect(await screen.findByText(i18n.t("mentions.empty"))).toBeTruthy();
	});

	it("Space 协调对话：从不问 Core；裸 @ 与 @查询 列能提及的线程；Tab 只在 Chat 与 Secrets 间轮换；显式写其它作用域时写明不可用", async () => {
		const sib = "T-0193a1b2-0000-7000-8000-000000000a02";
		indexStore.setState({
			threads: {
				[sib]: {
					id: sib,
					title: "同项目的线程",
					titleSource: "user",
					state: "idle",
					stateChangedAt: 1,
					pinned: false,
					labels: [],
					unread: false,
					createdAt: 1,
					updatedAt: 1,
				},
			},
		});
		getMentionable.mockResolvedValue({ data: { threadIds: [sib] } });
		cmd.mockResolvedValue(items());
		const { input, type, key } = setup({
			threadId: T,
			initial: "",
			space: true,
		});
		type("@");
		await waitFor(() =>
			expect(
				option(`chat:thread://${sib}`)?.getAttribute("aria-selected"),
			).toBe("true"),
		);
		type("@同项");
		await waitFor(() => expect(option(`chat:thread://${sib}`)).toBeTruthy());
		type("@");

		// 不限 → Chat → Secrets → （跳过 Files / Models）Chat
		const tabs = ["@chat:", "@s:", "@chat:"];
		for (const want of tabs) {
			key("Tab");
			expect(input.value).toBe(want);
		}

		for (const scoped of ["@m:", "@git:"]) {
			type(scoped);
			expect(
				await screen.findByText(i18n.t("mentions.notInSpace")),
			).toBeTruthy();
		}
		expect(cmd).not.toHaveBeenCalled();
	});
});

describe("useMentionMenu（首页）", () => {
	it("Chat 按将要新建的对话问控制面：Tab 先进 Chat，选中插入 thread://<id> 占位；Files 等仍要进入线程", async () => {
		const sib = "T-0193a1b2-0000-7000-8000-000000000b01";
		indexStore.setState({
			threads: {
				[sib]: {
					id: sib,
					title: "修复登录重定向",
					titleSource: "user",
					state: "idle",
					stateChangedAt: 1,
					pinned: false,
					labels: [],
					unread: false,
					createdAt: 1,
					updatedAt: 1,
				},
			},
		});
		getMentionable.mockResolvedValue({ data: { threadIds: [sib] } });
		const { input, onInsert, type, key } = setup({
			initial: "",
			newThread: {
				target: "work",
				projectId: "prj_1",
				linkedProjectIds: ["prj_core"],
			},
		});
		type("@");
		await screen.findByTestId("mention-menu");
		key("Tab");
		expect(input.value).toBe("@chat:");
		key("Tab");
		expect(input.value).toBe("@s:");
		type("@chat:修复");
		await waitFor(() =>
			expect(
				option(`chat:thread://${sib}`)?.getAttribute("aria-selected"),
			).toBe("true"),
		);
		expect(getMentionable).toHaveBeenCalledWith("/api/v1/mentionable-threads", {
			params: {
				query: {
					target: "work",
					projectId: "prj_1",
					linkedProjectId: ["prj_core"],
					q: "修复",
				},
			},
		});
		key("Enter");
		expect(onInsert).toHaveBeenCalledWith({
			token: {
				kind: "mention",
				glyph: GLYPH.session,
				label: "修复登录重定向",
				value: `thread://${sib}`,
				category: "chat",
			},
			range: { start: 0, end: 8 },
		});
		type("@");
		await screen.findByTestId("mention-menu");
		fireEvent.mouseDown(
			document.querySelector('[role=tab][data-scope="files"]') as Element,
		);
		expect(screen.getByText("进入线程后可用")).toBeTruthy();
		expect(cmd).not.toHaveBeenCalled();
	});

	it("发给全局助手时按助手的对话取候选", async () => {
		const { type } = setup({ initial: "", newThread: { target: "assistant" } });
		type("@chat:");
		expect(await screen.findByText(i18n.t("mentions.noThreads"))).toBeTruthy();
		expect(getMentionable).toHaveBeenCalledWith("/api/v1/mentionable-threads", {
			params: { query: { target: "assistant" } },
		});
	});

	it("没有将要新建的对话时只有 Secrets 可用：Tab 直接进 Secrets，点其它作用域提示进入线程后可用，不调 Core", async () => {
		const { input, type, key } = setup({ initial: "" });
		type("@");
		await screen.findByTestId("mention-menu");
		key("Tab");
		expect(input.value).toBe("@s:");
		fireEvent.mouseDown(
			document.querySelector('[role=tab][data-scope="models"]') as Element,
		);
		expect(input.value).toBe("@m:");
		expect(screen.getByText("进入线程后可用")).toBeTruthy();
		expect(cmd).not.toHaveBeenCalled();
	});

	it("Secrets：顶部「新建密钥…」删掉 @s:查询 并回调名字提示；选中密钥插入 @s:<id> 占位", async () => {
		const onCreateSecret = vi.fn();
		const { input, onInsert, type, key } = setup({
			initial: "",
			onCreateSecret,
		});
		type("token @s:git");
		await waitFor(() =>
			expect(
				option("secrets:@s:github-token")?.getAttribute("aria-disabled"),
			).toBe("false"),
		);
		expect(getSecrets).toHaveBeenCalledWith("/api/v1/chat-secrets", {
			params: { query: { projectId: "prj_1" } },
		});
		expect(screen.getByText("将“git”作为名字新建密钥…")).toBeTruthy();
		key("ArrowDown");
		key("Enter");
		expect(onInsert).toHaveBeenCalledWith({
			token: {
				kind: "mention",
				glyph: GLYPH.secret,
				label: "github-token",
				value: "@s:github-token",
				category: "secrets",
			},
			range: { start: 6, end: 12 },
		});
		type("again @s:");
		await waitFor(() =>
			expect(option("create-secret")?.getAttribute("aria-selected")).toBe(
				"true",
			),
		);
		key("Enter");
		expect(onCreateSecret).toHaveBeenCalledWith(undefined);
		expect(input.value).toBe("again ");
		expect(cmd).not.toHaveBeenCalled();
	});
});
