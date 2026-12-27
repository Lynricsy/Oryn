/**
 * 设置 → Bots（M44）：列表（主 Bot 标「主」）、新建（名字必填；M49 起建好后直接进它的主线，超过 20 个时的提醒走轻提示）、归档前确认并说明后果、
 * 已归档的折叠组里取消归档、详情里改身份走 `PUT bots/{id}/identity`、电脑卡改绑定走 `PUT bots/{id}/computer/binding`。
 * M45：电脑卡的浏览器 Profile 走 `PUT | DELETE bots/{id}/computer/profile`（被别的屏独占时说明并可改为只读借用），
 * 共享电脑说明分屏不是隔离，不用电脑时不显示。走 mock 后端（`MockBots`）。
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
import {
	MemoryRouter,
	type NavigateFunction,
	Route,
	Routes,
	useLocation,
	useNavigate,
} from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ConfirmHost } from "../../components/ui/ConfirmHost";
import * as download from "../../lib/artifacts/download";
import { hasUnsavedInput } from "../../lib/leave-page";
import { MOCK_CHARACTER_ID } from "../../mock/characters";
import { BROWSER_PROFILE_IDS, M44_IDS, M46_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { toastsStore } from "../../state/toasts";
import { pickOption } from "../../test/select";
import BotsSettings from "./BotsSettings";

let server: MockServer;
let calls: { method: string; path: string; body?: unknown }[];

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
	vi.restoreAllMocks();
	toastsStore.setState({ toasts: [] });
});

let go: NavigateFunction;

function Where() {
	go = useNavigate();
	return <span data-testid="where">{useLocation().pathname}</span>;
}

function mount(path = "/settings/bots") {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route path="/settings/bots" element={<BotsSettings />} />
					<Route path="/settings/bots/:botId" element={<BotsSettings />} />
					<Route path="*" element={null} />
				</Routes>
				<Where />
			</MemoryRouter>
			<ConfirmHost />
		</QueryClientProvider>,
	);
}

const row = (id: string) =>
	document.querySelector(`[data-bot-row="${id}"]`)?.closest("li") ?? null;

describe("设置 → Bots", () => {
	it("列出未归档的 Bot：主 Bot 在前并标「主」、不能归档；专职 Bot 带头衔与归档按钮", async () => {
		mount();
		await waitFor(() => expect(row(M44_IDS.researcher)).not.toBeNull());
		const primary = row(M44_IDS.primary) as HTMLElement;
		expect(primary).toHaveTextContent("全局助手");
		expect(primary).toHaveTextContent("主");
		expect(within(primary).queryByRole("button", { name: /归档/ })).toBeNull();
		const r = row(M44_IDS.researcher) as HTMLElement;
		expect(r).toHaveTextContent("研究员");
		expect(r).toHaveTextContent("论文与资料调研");
		expect(
			within(r).getByRole("button", { name: "归档「研究员」" }),
		).toBeInTheDocument();
	});

	it("身份卡：工作内容改了没存算没保存，存下或改回后不算", async () => {
		mount(`/settings/bots/${M44_IDS.researcher}`);
		const duties = await screen.findByLabelText("工作内容");
		await waitFor(() => expect(duties).toBeEnabled());
		const saved = (duties as HTMLTextAreaElement).value;
		fireEvent.change(duties, { target: { value: "写到一半" } });
		expect(hasUnsavedInput()).toBe(true);
		fireEvent.change(duties, { target: { value: saved } });
		expect(hasUnsavedInput()).toBe(false);
		fireEvent.change(duties, { target: { value: "新的工作内容" } });
		fireEvent.click(screen.getByRole("button", { name: /保存.*工作内容/ }));
		await waitFor(() => expect(hasUnsavedInput()).toBe(false));
		expect(duties).toHaveValue("新的工作内容");
	});

	it("新建：名字必填；建好后直接进它的主线（M49），新 Bot 带首轮", async () => {
		mount();
		await waitFor(() => expect(row(M44_IDS.researcher)).not.toBeNull());
		fireEvent.click(screen.getByRole("button", { name: "新建 Bot" }));
		const dialog = await screen.findByRole("dialog", { name: "新建 Bot" });
		const create = within(dialog).getByRole("button", { name: "新建" });
		expect(create).toBeDisabled();
		fireEvent.change(within(dialog).getByLabelText("名字"), {
			target: { value: " 周报员 " },
		});
		fireEvent.change(within(dialog).getByLabelText("头衔"), {
			target: { value: "每周汇总" },
		});
		const duties = within(dialog).getByLabelText("工作内容");
		fireEvent.change(duties, { target: { value: "字".repeat(30001) } });
		expect(create).toBeDisabled();
		fireEvent.change(duties, { target: { value: " 每周五整理进展 " } });
		fireEvent.change(within(dialog).getByLabelText("说话风格"), {
			target: { value: "简洁直接" },
		});
		fireEvent.click(create);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(calls.find((c) => c.method === "POST")).toEqual({
			method: "POST",
			path: "/api/v1/bots",
			body: {
				name: "周报员",
				title: "每周汇总",
				duties: "每周五整理进展",
				persona: "简洁直接",
			},
		});
		const bot = server.bots.activeBots().find((b) => b.name === "周报员");
		expect(bot?.firstRun).toBe(true);
		expect(bot?.duties).toBe("每周五整理进展");
		// 路由更新是 transition，可能比对话框关闭晚一次提交
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent(
				`/assistant/b/${bot?.id}`,
			),
		);
		expect(toastsStore.getState().toasts).toEqual([]);
	});

	it("新建：选着的角色在别处删掉了，说明原因，填的还在，换一个就能建", async () => {
		mount();
		await waitFor(() => expect(row(M44_IDS.researcher)).not.toBeNull());
		fireEvent.click(screen.getByRole("button", { name: "新建 Bot" }));
		const dialog = await screen.findByRole("dialog", { name: "新建 Bot" });
		fireEvent.change(within(dialog).getByLabelText("名字"), {
			target: { value: "周报员" },
		});
		fireEvent.click(
			await within(dialog).findByRole("button", { name: "耳机水獭" }),
		);
		server.characters.handle(
			`characters/${MOCK_CHARACTER_ID}`,
			"DELETE",
			new URLSearchParams(),
		);
		const create = within(dialog).getByRole("button", { name: "新建" });
		fireEvent.click(create);
		expect(await within(dialog).findByRole("alert")).toHaveTextContent(
			"选着的角色已经被删除，换一个头像就能保存",
		);
		expect(within(dialog).getByLabelText("名字")).toHaveValue("周报员");
		await waitFor(() =>
			expect(
				within(dialog).queryByRole("button", { name: "耳机水獭" }),
			).toBeNull(),
		);
		fireEvent.click(within(dialog).getByRole("button", { name: "猫头鹰" }));
		await waitFor(() => expect(create).toBeEnabled());
		fireEvent.click(create);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(
			server.bots.activeBots().find((b) => b.name === "周报员"),
		).toMatchObject({ avatarCharacter: "owl" });
	});

	it("超过 20 个专职 Bot：照样新建，响应里的提醒用轻提示显示", async () => {
		for (let i = 0; i < 20; i++)
			await server.handleFetch(
				new Request("http://x/api/v1/bots", {
					method: "POST",
					body: JSON.stringify({ name: `Bot ${i}` }),
				}),
			);
		mount();
		await waitFor(() => expect(row(M44_IDS.researcher)).not.toBeNull());
		fireEvent.click(screen.getByRole("button", { name: "新建 Bot" }));
		const dialog = await screen.findByRole("dialog", { name: "新建 Bot" });
		fireEvent.change(within(dialog).getByLabelText("名字"), {
			target: { value: "第 23 个" },
		});
		fireEvent.click(within(dialog).getByRole("button", { name: "新建" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		// mock 里本来有研究员与写手（M46；运维已归档），再加 20 个和这一个
		expect(toastsStore.getState().toasts.map((x) => x.text)).toEqual([
			expect.stringContaining("已有 23 个专职 Bot"),
		]);
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent("/assistant/b/"),
		);
	});

	it("归档直接做、不弹确认，提示里能撤销；撤销后回到列表", async () => {
		toastsStore.setState({ toasts: [] });
		mount();
		await waitFor(() => expect(row(M44_IDS.researcher)).not.toBeNull());
		const sent = (action: string) =>
			calls.filter(
				(c) =>
					c.method === "POST" &&
					c.path === `/api/v1/bots/${M44_IDS.researcher}/${action}`,
			).length;
		fireEvent.click(
			within(row(M44_IDS.researcher) as HTMLElement).getByRole("button", {
				name: "归档「研究员」",
			}),
		);
		await waitFor(() => expect(sent("archive")).toBe(1));
		expect(screen.queryByRole("dialog")).toBeNull();
		// mock 里的运维本来就已归档（M46 房间夹具）
		expect(await screen.findByText("已归档（2）")).toBeInTheDocument();
		await waitFor(() => expect(toastsStore.getState().toasts).toHaveLength(1));
		const [toast] = toastsStore.getState().toasts;
		expect(toast?.text).toContain("研究员");
		act(() => toast?.action?.run());
		await waitFor(() => expect(sent("unarchive")).toBe(1));
		await waitFor(() => expect(screen.queryByText("已归档（2）")).toBeNull());
	});

	it("详情：改名字走 PUT bots/{id}/identity，带回头衔、persona 与头像", async () => {
		mount(`/settings/bots/${M44_IDS.researcher}`);
		const scope = await screen.findByTestId("identity-assistant");
		const name = within(scope).getByLabelText("名字");
		await waitFor(() => expect(name).toHaveValue("研究员"));
		fireEvent.change(name, { target: { value: "论文研究员" } });
		fireEvent.blur(name);
		await waitFor(() =>
			expect(calls.filter((c) => c.method === "PUT")).toHaveLength(1),
		);
		const put = calls.find((c) => c.method === "PUT");
		expect(put?.path).toBe(`/api/v1/bots/${M44_IDS.researcher}/identity`);
		expect(put?.body).toMatchObject({
			name: "论文研究员",
			title: "论文与资料调研",
			avatarIcon: "🔬",
		});
		await waitFor(() =>
			expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
				"论文研究员",
			),
		);
		// 技能与备忘都按这个 Bot 取
		expect(
			await screen.findByText(`b${M44_IDS.researcherShort}-arxiv-digest`),
		).toBeInTheDocument();
		expect(
			await screen.findByDisplayValue(/主人更关心评测方法/),
		).toBeInTheDocument();
	});

	it("详情：改到一半换到另一个 Bot，草稿与删除确认都不带过去，保存只写新 Bot 自己的内容", async () => {
		mount(`/settings/bots/${M44_IDS.researcher}`);
		const card = () => within(screen.getByTestId("identity-assistant"));
		await waitFor(() =>
			expect(card().getByLabelText("名字")).toHaveValue("研究员"),
		);
		fireEvent.change(card().getByLabelText("工作内容"), {
			target: { value: "给研究员写的工作内容" },
		});
		fireEvent.click(
			await screen.findByRole("button", {
				name: `删除技能 b${M44_IDS.researcherShort}-arxiv-digest`,
			}),
		);
		expect(screen.getByRole("dialog")).toBeInTheDocument();

		act(() => void go(`/settings/bots/${M44_IDS.primary}`));
		await waitFor(() =>
			expect(card().getByLabelText("工作内容")).toBeEnabled(),
		);
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(card().getByLabelText("工作内容")).not.toHaveValue(
			"给研究员写的工作内容",
		);
		fireEvent.change(card().getByLabelText("工作内容"), {
			target: { value: "给全局助手写的" },
		});
		fireEvent.click(card().getByRole("button", { name: "保存工作内容" }));
		await waitFor(() =>
			expect(calls.filter((c) => c.method !== "GET")).toMatchObject([
				{
					method: "PUT",
					path: `/api/v1/bots/${M44_IDS.primary}/identity`,
					body: { duties: "给全局助手写的" },
				},
			]),
		);
	});

	it("详情：勾了「含记忆」再换到另一个 Bot，导出的是新 Bot 且不带记忆", async () => {
		const exports: string[] = [];
		const handle = server.handleFetch.bind(server);
		vi.spyOn(server, "handleFetch").mockImplementation(async (req) => {
			const u = new URL(req.url);
			if (u.pathname.endsWith("/export")) exports.push(u.pathname + u.search);
			return handle(req);
		});
		const saved = vi
			.spyOn(download, "downloadBlob")
			.mockImplementation(() => {});
		const memory = () => screen.findByRole("checkbox", { name: "含记忆" });
		const run = () =>
			fireEvent.click(screen.getByRole("button", { name: "导出" }));
		const heading = (name: string) =>
			waitFor(() =>
				expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
					name,
				),
			);
		// 两个都是专职 Bot（主 Bot 从不带记忆，会掩盖串值）；先看过写手，换回去时已在缓存里，导出卡不会因加载而卸载
		mount(`/settings/bots/${M46_IDS.writer}`);
		await memory();
		act(() => void go(`/settings/bots/${M44_IDS.researcher}`));
		await heading("研究员");
		fireEvent.click(await memory());
		run();
		await waitFor(() => expect(saved).toHaveBeenCalledTimes(1));

		act(() => void go(`/settings/bots/${M46_IDS.writer}`));
		await heading("写手");
		expect(await memory()).not.toBeChecked();
		run();
		await waitFor(() => expect(saved).toHaveBeenCalledTimes(2));
		expect(exports).toEqual([
			`/api/v1/bots/${M44_IDS.researcher}/export?memory=1`,
			`/api/v1/bots/${M46_IDS.writer}/export`,
		]);
	});

	it("详情：保存工作内容带回名字、头衔与 persona，再改名字不丢工作内容", async () => {
		mount(`/settings/bots/${M44_IDS.researcher}`);
		const card = within(await screen.findByTestId("identity-assistant"));
		const name = card.getByLabelText("名字");
		await waitFor(() => expect(name).toHaveValue("研究员"));
		const duties = card.getByLabelText("工作内容");
		fireEvent.change(duties, {
			target: { value: "  每周整理新论文\n列出评测方法  " },
		});
		fireEvent.click(card.getByRole("button", { name: "保存工作内容" }));
		const identity = {
			name: "研究员",
			title: "论文与资料调研",
			duties: "每周整理新论文\n列出评测方法",
			persona: "用简洁的语言说明推荐理由。",
		};
		await waitFor(() => expect(duties).toHaveValue(identity.duties));
		fireEvent.change(name, { target: { value: "论文助手" } });
		fireEvent.blur(name);
		await waitFor(() =>
			expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
				"论文助手",
			),
		);
		const writes = calls.filter(
			(c) =>
				c.method === "PUT" &&
				c.path === `/api/v1/bots/${M44_IDS.researcher}/identity`,
		);
		expect(writes).toMatchObject([
			{ body: identity },
			{ body: { ...identity, name: "论文助手" } },
		]);
	});

	it("详情的电脑卡：显示绑定与状态；改成「它自己的电脑」先确认并新建一台，改回共享时显示 note，改成不用电脑后链接消失", async () => {
		mount(`/settings/bots/${M44_IDS.researcher}`);
		const card = await screen.findByTestId("bot-computer");
		const choice = (c: string) =>
			card.querySelector<HTMLInputElement>(
				`[data-computer-choice="${c}"] input`,
			) as HTMLInputElement;
		await waitFor(() => expect(choice("shared")).toBeChecked());
		expect(await screen.findByText("还没有启动")).toBeInTheDocument();

		// 自己的电脑：先确认，取消不发请求
		fireEvent.click(choice("own"));
		let confirm = await screen.findByRole("dialog", {
			name: "给「研究员」一台自己的电脑？",
		});
		fireEvent.click(within(confirm).getByRole("button", { name: "取消" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		const binds = () =>
			calls.filter(
				(c) =>
					c.method === "PUT" &&
					c.path === `/api/v1/bots/${M44_IDS.researcher}/computer/binding`,
			);
		expect(binds()).toHaveLength(0);
		fireEvent.click(choice("own"));
		confirm = await screen.findByRole("dialog", {
			name: "给「研究员」一台自己的电脑？",
		});
		fireEvent.click(within(confirm).getByRole("button", { name: "给它一台" }));
		await waitFor(() => expect(binds()).toHaveLength(1));
		expect(binds()[0]?.body).toEqual({ binding: "own" });
		await waitFor(() => expect(choice("own")).toBeChecked());
		expect(await screen.findByText("就绪")).toBeInTheDocument();
		expect(screen.getByRole("link", { name: "打开" })).toHaveAttribute(
			"href",
			`/assistant/b/${M44_IDS.researcher}/computer`,
		);

		// 改回共享：原来的独立电脑没删，显示 note
		fireEvent.click(choice("shared"));
		await waitFor(() => expect(binds()).toHaveLength(2));
		expect(
			await screen.findByText(/原来的独立电脑没有删除/),
		).toBeInTheDocument();

		// 不用电脑：不再链到电脑页
		fireEvent.click(choice("none"));
		await waitFor(() => expect(binds()).toHaveLength(3));
		expect(await screen.findByText("这个 Bot 不用电脑")).toBeInTheDocument();
		expect(screen.queryByRole("link", { name: "打开" })).toBeNull();
		expect(
			screen.queryByRole("combobox", { name: "浏览器 Profile" }),
		).toBeNull();
	});

	it("详情的电脑卡：浏览器 Profile 选择调 PUT / DELETE bots/{id}/computer/profile，被别的屏独占时可改为只读借用", async () => {
		mount(`/settings/bots/${M44_IDS.researcher}`);
		const select = await screen.findByRole("combobox", {
			name: "浏览器 Profile",
		});
		expect(screen.getByTestId("bot-screen-isolation")).toHaveTextContent(
			"和其它 Bot 共用文件、进程和网络",
		);
		const path = `/api/v1/bots/${M44_IDS.researcher}/computer/profile`;
		const sent = () =>
			calls
				.filter((c) => c.path === path)
				.map((c) => (c.body ? [c.method, c.body] : [c.method]));

		// 工作账号被另一台 orb 独占：说明持有者，改为只读借用
		await waitFor(() => expect(select).not.toBeDisabled());
		pickOption(select, /工作账号/);
		expect(await screen.findByText(/正被另一块屏独占/)).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "改为只读借用" }));
		await waitFor(() =>
			expect(sent()).toEqual([
				["PUT", { profileId: BROWSER_PROFILE_IDS.work, mode: "exclusive" }],
				["PUT", { profileId: BROWSER_PROFILE_IDS.work, mode: "readonly" }],
			]),
		);
		const mode = (m: string) =>
			document.querySelector<HTMLInputElement>(
				`[data-profile-mode="${m}"] input`,
			) as HTMLInputElement;
		await waitFor(() => expect(mode("readonly")).toBeChecked());

		// 换成空闲的 Profile（沿用只读），再改成独占
		pickOption(
			screen.getByRole("combobox", { name: "浏览器 Profile" }),
			/淘宝采购/,
		);
		await waitFor(() => expect(sent()).toHaveLength(3));
		await waitFor(() => expect(mode("readonly")).toBeChecked());
		fireEvent.click(mode("exclusive"));
		await waitFor(() =>
			expect(sent().slice(2)).toEqual([
				["PUT", { profileId: BROWSER_PROFILE_IDS.shop, mode: "readonly" }],
				["PUT", { profileId: BROWSER_PROFILE_IDS.shop, mode: "exclusive" }],
			]),
		);
		await waitFor(() => expect(mode("exclusive")).toBeChecked());

		// 不借用：归还
		pickOption(
			screen.getByRole("combobox", { name: "浏览器 Profile" }),
			"不借用",
		);
		await waitFor(() => expect(sent().at(-1)).toEqual(["DELETE"]));
		await waitFor(() => expect(mode("exclusive")).toBeNull());
	});
});
