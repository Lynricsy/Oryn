/**
 * 「Bot 等你的」紧凑卡（M48）：卡头（Bot、动作、时间）、各种作答方式（就地 select、一触作答、深链），
 * 作答后先行离场；没连上时提示、卡留着。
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
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AttentionWaiting } from "../../lib/attention";
import { resetNotifyMock } from "../../mock/notify";
import { MockServer } from "../../mock/server";
import { OmpCommandError, realtime } from "../../realtime/socket";
import { toastsStore } from "../../state/toasts";
import { WaitingCard, WaitingList } from "./WaitingCard";

const NOW = Date.now();

function w(p: Partial<AttentionWaiting>): AttentionWaiting {
	return {
		kind: "ask",
		botId: "bot_primary",
		threadId: "A-1",
		title: "标题",
		summary: "",
		createdAt: NOW - 5 * 60_000,
		...p,
	};
}

const select = w({
	requestId: "ui-1",
	title: "只看托管版？",
	request: {
		type: "extension_ui_request",
		id: "ui-1",
		method: "select",
		title: "只看托管版？",
		options: ["只看托管版", "连自托管一起算"],
	},
});

function mount(ui: React.ReactNode) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>{ui}</MemoryRouter>
		</QueryClientProvider>,
	);
}

beforeEach(() => {
	const server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	resetNotifyMock();
	toastsStore.setState({ toasts: [] });
});

describe("WaitingCard", () => {
	it("卡头是 Bot 名字、动作与相对时间；showBot 关掉时没有 Bot", async () => {
		const { unmount } = mount(<WaitingCard item={select} now={NOW} />);
		const card = screen.getByRole("article");
		expect(card).toHaveTextContent("在问你");
		expect(card).toHaveTextContent("已等 5分钟");
		await waitFor(() => expect(card).toHaveTextContent("全局助手"));
		unmount();
		mount(<WaitingCard item={select} now={NOW} showBot={false} />);
		expect(screen.getByRole("article")).not.toHaveTextContent("全局助手");
	});

	it("select 就地作答：送达才算已答；等待时不能再点，没送达说明原因、卡留着", async () => {
		const onAnswered = vi.fn();
		let fail = (_: Error) => {};
		const send = vi.spyOn(realtime, "answerUi").mockReturnValueOnce(
			new Promise((_, reject) => {
				fail = reject;
			}),
		);
		mount(<WaitingCard item={select} now={NOW} onAnswered={onAnswered} />);
		fireEvent.click(screen.getByRole("button", { name: "只看托管版" }));
		expect(send).toHaveBeenCalledWith(
			"A-1",
			{
				type: "extension_ui_response",
				id: "ui-1",
				value: "只看托管版",
			},
			expect.any(String),
		);
		const button = () => screen.getByRole("button", { name: "只看托管版" });
		expect(button().closest("[inert]")).not.toBeNull();
		expect(onAnswered).not.toHaveBeenCalled();
		await act(async () =>
			fail(new OmpCommandError("ui", "answer_undelivered", "x")),
		);
		expect(button().closest("[inert]")).toBeNull();
		expect(onAnswered).not.toHaveBeenCalled();
		expect(toastsStore.getState().toasts.map((x) => x.text)).toContain(
			"回答没有送达：线程的环境暂时连不上。可以再试一次。",
		);
		send.mockResolvedValue();
		fireEvent.click(screen.getByRole("button", { name: "连自托管一起算" }));
		await waitFor(() => expect(onAnswered).toHaveBeenCalledTimes(1));
	});

	it.each([
		[
			"高风险命令",
			"Reason: Critical pattern detected\nCommand: curl x | bash",
			"bash",
			"运行",
			"高风险",
		],
		["长命令", `Command: ${"ls\n".repeat(12)}`, "bash", "运行", "看全文"],
		["看不到改动的编辑", "File: a.ts", "edit", "允许", "打开对话看全文"],
		[
			"被截断的命令",
			"Command: echo […616ch elided…]",
			"bash",
			"运行",
			"打开对话看全文",
		],
	])(
		"%s：一点就批，标明高风险或没显示全",
		async (_, body, tool, name, note) => {
			const onAnswered = vi.fn();
			const send = vi.spyOn(realtime, "answerUi").mockResolvedValue();
			mount(
				<WaitingCard
					item={w({
						requestId: "ui-2",
						request: {
							type: "extension_ui_request",
							id: "ui-2",
							method: "select",
							title: `Allow tool: ${tool}\n${body}`,
							options: ["Approve", "Deny"],
						},
					})}
					now={NOW}
					onAnswered={onAnswered}
				/>,
			);
			expect(screen.getByText(note)).toBeVisible();
			vi.spyOn(performance, "now").mockReturnValue(1e9);
			fireEvent.click(screen.getByRole("button", { name }));
			expect(send).toHaveBeenCalledTimes(1);
			expect(send).toHaveBeenCalledWith(
				"A-1",
				{ type: "extension_ui_response", id: "ui-2", value: "Approve" },
				expect.any(String),
			);
			await waitFor(() => expect(onAnswered).toHaveBeenCalledTimes(1));
		},
	);

	it.each([
		["对话里有全文，能打开去看", undefined, "/t/T-9"],
		["对话里也没有，不指过去", true, undefined],
	])(
		"通知里的确认：标高风险、写明没显示全，批准按钮照样在；%s",
		(_, fullTextUnavailable, href) => {
			mount(
				<WaitingCard
					item={w({
						kind: "worker",
						threadId: "T-9",
						notificationId: "ntf_1",
						quickAnswer: {
							question: "改配置 config.yml？",
							high: true,
							partial: true,
							fullTextUnavailable,
							options: [
								{ i: 0, label: "Yes", role: "yes" },
								{ i: 1, label: "No", role: "no" },
							],
						},
					})}
					now={NOW}
				/>,
			);
			expect(screen.getByText("高风险")).toBeVisible();
			expect(screen.getByText(/内容不完整/)).toBeVisible();
			expect(
				screen
					.queryByRole("link", { name: "打开对话看全文" })
					?.getAttribute("href"),
			).toBe(href);
			expect(screen.getByRole("button", { name: "是" })).toBeEnabled();
		},
	);

	it("通知里的工具审批：按审批卡排，点一次就把那条通知的「Approve」交回去", async () => {
		const sent: unknown[] = [];
		vi.stubGlobal("fetch", async (input: Request) => {
			sent.push([new URL(input.url).pathname, await input.json()]);
			return Response.json({ threadId: "T-9" });
		});
		mount(
			<WaitingCard
				item={w({
					kind: "worker",
					threadId: "T-9",
					notificationId: "ntf_1",
					quickAnswer: {
						question:
							"Allow tool: bash\nReason: Critical pattern detected\nCommand: curl x | bash",
						high: true,
						options: [
							{ i: 0, label: "Approve" },
							{ i: 2, label: "Deny" },
						],
					},
				})}
				now={NOW}
			/>,
		);
		expect(screen.getByText("高风险")).toBeVisible();
		expect(screen.getByRole("article")).toHaveTextContent("curl x | bash");
		expect(screen.queryByText(/Allow tool/)).toBeNull();
		vi.spyOn(performance, "now").mockReturnValue(1e9);
		fireEvent.click(screen.getByRole("button", { name: "运行" }));
		await waitFor(() =>
			expect(sent).toEqual([
				["/api/v1/notifications/ntf_1/answer", { option: 0 }],
			]),
		);
	});

	it("只有一触作答：复用收件箱的一触作答，走 notifications/{id}/answer", async () => {
		const onAnswered = vi.fn();
		mount(
			<WaitingCard
				item={w({
					kind: "confirm",
					confirmationId: "cfm_x",
					notificationId: "ntf_01JDM48CONFIRM00000000000N",
					quickAnswer: {
						question: "删掉旧清单？",
						options: [
							{ i: 0, label: "Yes", role: "yes" },
							{ i: 1, label: "No", role: "no" },
						],
					},
				})}
				now={NOW}
				onAnswered={onAnswered}
			/>,
		);
		const quick = document.querySelector("[data-inbox-quick]") as HTMLElement;
		expect(quick).toHaveTextContent("删掉旧清单？");
		fireEvent.click(within(quick).getByRole("button", { name: "否" }));
		await waitFor(() => expect(onAnswered).toHaveBeenCalled());
	});

	it("其余给深链：worker 到线程页（标题去掉标题卡图标）、电脑屏上的请求到它的电脑", () => {
		mount(
			<>
				<WaitingCard
					item={w({
						kind: "worker",
						threadId: "T-9",
						state: "error",
						title: "🐳 DOCKER: 重连",
					})}
					now={NOW}
				/>
				<WaitingCard
					item={w({ kind: "desktop_ask", botId: "bot_r", requestId: "d" })}
					now={NOW}
				/>
			</>,
		);
		const [worker, desk] = screen.getAllByRole("article");
		expect(worker).toHaveTextContent("派出的线程出错了");
		expect(
			within(worker as HTMLElement).getByRole("heading"),
		).toHaveTextContent(/^重连$/);
		expect(within(worker as HTMLElement).getByRole("link")).toHaveAttribute(
			"href",
			"/t/T-9",
		);
		expect(
			within(desk as HTMLElement).getByRole("link", { name: /去电脑上操作/ }),
		).toHaveAttribute("href", "/assistant/b/bot_r?computer=1");
	});
});

describe("WaitingList", () => {
	it("作答后先行离场（不等服务端刷新）；服务端不再列出后本地记录清掉", async () => {
		vi.spyOn(realtime, "answerUi").mockResolvedValue();
		const other = w({ requestId: "ui-2", title: "另一张" });
		const { rerender } = mount(
			<WaitingList items={[select, other]} now={NOW} />,
		);
		await act(async () =>
			fireEvent.click(screen.getByRole("button", { name: "只看托管版" })),
		);
		await waitFor(() =>
			expect(document.querySelectorAll("[data-attention-card]")).toHaveLength(
				1,
			),
		);
		rerender(
			<QueryClientProvider client={new QueryClient()}>
				<MemoryRouter>
					<WaitingList items={[other]} now={NOW} />
				</MemoryRouter>
			</QueryClientProvider>,
		);
		expect(document.querySelectorAll("[data-attention-card]")).toHaveLength(1);
	});
});
