/** 手机首页的待处理：选一个就答的就地答；审批和长问题点开弹窗再看；最多三件；列表刚变过时不接点击；没有就不占地方。 */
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
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { attentionKeys } from "../../api/attention-queries";
import type { Schemas, Thread } from "../../api/client";
import i18n from "../../i18n";
import { notificationsStore } from "../../state/notifications";
import { indexStore } from "../../state/stores";
import { HomeWaiting } from "./HomeWaiting";
import { closeQuickAnswer, QuickAnswerHost } from "./QuickAnswerOverlay";
import { answeredStore } from "./waiting-queue";

const NOW = Date.now();
type Quick = Schemas["NotificationQuickAnswer"];

function th(
	id: string,
	waitedMin: number,
	patch: Partial<Thread> = {},
): Thread {
	return {
		id,
		title: `线程 ${id}`,
		titleSource: "auto",
		state: "awaiting_input",
		stateChangedAt: NOW - waitedMin * 60_000,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: NOW - 3_600_000,
		updatedAt: NOW,
		...patch,
	};
}
const ASK: Quick = {
	question: "放哪里？",
	ask: true,
	options: [
		{ i: 0, label: "SQLite" },
		{ i: 1, label: "Redis" },
	],
};
const APPROVE: Quick = {
	question: "Allow tool: bash\nCommand: rm -rf build",
	options: [
		{ i: 0, label: "Approve" },
		{ i: 1, label: "Deny" },
	],
};
const note = (threadId: string, waitedMin: number, quickAnswer: Quick) =>
	({
		id: `n-${threadId}`,
		kind: "input",
		threadId,
		title: threadId,
		body: quickAnswer.question,
		url: `/t/${threadId}`,
		createdAt: NOW - waitedMin * 60_000,
		deliveries: [],
		quickAnswer,
	}) satisfies Schemas["Notification"];

let answers: { id: string; option: unknown }[] = [];
let clock = 0;
beforeEach(() => {
	answers = [];
	clock = 10_000;
	vi.spyOn(performance, "now").mockImplementation(() => clock);
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			const m = /notifications\/([^/]+)\/answer$/.exec(req.url);
			if (!m) return Response.json({ code: "not_found" }, { status: 404 });
			answers.push({ id: m[1] as string, ...(await req.json()) });
			return new Response(null, { status: 204 });
		}),
	);
});
afterEach(() => {
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
	indexStore.setState({ threads: {} });
	notificationsStore.setState({ items: [] });
	answeredStore.setState(new Set(), true);
});

function show(
	threads: Thread[],
	items: Schemas["Notification"][],
	waiting: Schemas["AttentionWaiting"][] = [],
) {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	if (waiting.length)
		client.setQueryData(attentionKeys.of(undefined), {
			waiting,
		});
	indexStore.setState({
		threads: Object.fromEntries(threads.map((t) => [t.id, t])),
	});
	notificationsStore.setState({ items });
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<HomeWaiting />
				<QuickAnswerHost />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}
const rows = () => screen.getAllByRole("listitem");
const REVIEW = "看内容";

it("普通提问就地回答，答完写一句再收起；审批这里没有允许按钮，点开弹窗从这一件看起", async () => {
	show([th("a", 9), th("b", 5)], [note("a", 9, ASK), note("b", 5, APPROVE)]);
	const [ask, approve] = rows() as [HTMLElement, HTMLElement];
	expect(approve.querySelector('[data-approval="approve"]')).toBeNull();
	expect(approve).toHaveTextContent("rm -rf build");
	await act(async () => {
		fireEvent.click(within(ask).getByRole("button", { name: /^Redis/ }));
	});
	expect(answers).toEqual([{ id: "n-a", option: 1 }]);
	expect(rows()[0]).toHaveTextContent("你选了：Redis");
	await waitFor(() => expect(rows()).toHaveLength(1), { timeout: 3000 });
	clock += 1000;
	fireEvent.click(screen.getByRole("button", { name: REVIEW }));
	expect(
		document
			.querySelector("[data-quick-card]")
			?.getAttribute("data-quick-card"),
	).toBe("thread:b");
	act(() => closeQuickAnswer());
});

it("别处答掉最后一件，这一块收起，不等线程状态跟上", async () => {
	const { container } = show([th("a", 9)], [note("a", 9, ASK)]);
	expect(rows()).toHaveLength(1);
	act(() => notificationsStore.getState().onResolved(["n-a"], NOW));
	await waitFor(() =>
		expect(container.querySelector("[data-home-waiting]")).toBeNull(),
	);
});

it("很长的问题、带是否角色的确认都不在这里答", () => {
	show(
		[th("a", 9), th("b", 5)],
		[
			note("a", 9, { ...ASK, question: "长".repeat(200) }),
			note("b", 5, {
				...ASK,
				options: [
					{ i: 0, label: "Yes", role: "yes" },
					{ i: 1, label: "No", role: "no" },
				],
			}),
		],
	);
	expect(screen.getByRole("button", { name: "去回答" })).toBeVisible();
	expect(screen.getByRole("button", { name: REVIEW })).toBeVisible();
	expect(screen.queryByRole("button", { name: /^SQLite/ })).toBeNull();
});

it("几题连着问：写第一题和共几题", () => {
	show(
		[th("a", 9)],
		[
			{
				...note("a", 9, ASK),
				quickAnswer: undefined,
				request: {
					type: "extension_ui_request",
					id: "ui-1",
					method: "ask",
					questions: [
						{ id: "x", question: "缓存放哪一层？", options: [] },
						{ id: "y", question: "多久过期？", options: [] },
					],
				},
			} as Schemas["Notification"],
		],
	);
	expect(rows()[0]).toHaveTextContent("缓存放哪一层？");
	expect(rows()[0]).toHaveTextContent("共 2 题");
});

it("最多三件：等得最久的在前，未读的出错排在后面，其余去收件箱", () => {
	const failed = (id: string, unread: boolean) =>
		th(id, 60, { state: "error", unread });
	show(
		[
			th("a", 3),
			th("b", 8),
			failed("e1", true),
			failed("e2", true),
			failed("old", false),
		],
		[note("a", 3, ASK), note("b", 8, ASK)],
	);
	const all = rows();
	expect(all).toHaveLength(3);
	expect(all[0]).toHaveTextContent("线程 b");
	expect(all[1]).toHaveTextContent("线程 a");
	expect(all[2]).toHaveTextContent("线程 e1");
	expect(
		screen.getByRole("link", {
			name: i18n.t("attention.home.all"),
		}),
	).toHaveAttribute("href", "/inbox");
});

it("上一件刚在别处答掉、按钮换了位置：这一下不算数", async () => {
	show([th("a", 9), th("b", 5)], [note("a", 9, ASK), note("b", 5, ASK)]);
	act(() => notificationsStore.getState().onResolved(["n-a"], NOW));
	const redis = () =>
		screen.getAllByRole("button", { name: /^Redis/ }).at(-1) as HTMLElement;
	await act(async () => {
		fireEvent.click(redis());
	});
	expect(answers).toEqual([]);
	clock += 1000;
	await act(async () => {
		fireEvent.click(redis());
	});
	expect(answers).toEqual([{ id: "n-b", option: 1 }]);
});

it("没有待处理时什么都不显示", () => {
	const { container } = show([th("a", 1, { state: "idle" })], []);
	expect(container).toBeEmptyDOMElement();
});

it("助手的确认卡按卡面写，不露出控制面的英文标题和说明；认不出的卡写原标题", () => {
	const confirm = (id: string, card?: object) =>
		({
			kind: "confirm",
			botId: "bot_primary",
			threadId: "T-main",
			confirmationId: id,
			title: "Create schedule “检查”?",
			summary: "The assistant wants to create the schedule.",
			createdAt: NOW,
			// 有一触作答时，问题也是那段英文
			notificationId: `n-${id}`,
			quickAnswer: {
				question: "Create schedule “检查”?\nThe assistant wants to…",
				options: [
					{ i: 0, label: "Yes", role: "yes" },
					{ i: 1, label: "No", role: "no" },
				],
			},
			request: {
				type: "extension_ui_request",
				id,
				method: "confirm",
				title: "Create schedule “检查”?",
				message: "The assistant wants to create the schedule.",
				...(card ? { oryn: { action: "schedule", card } } : {}),
			},
		}) as unknown as Schemas["AttentionWaiting"];
	show(
		[],
		[],
		[
			confirm("cfm_a", { kind: "schedule_create", object: "检查", facts: [] }),
			confirm("cfm_b"),
		],
	);
	const [known, unknown] = rows();
	expect(known).toHaveTextContent(
		i18n.t("assistant.card.kind.schedule_create", { object: "检查" }),
	);
	expect(known).not.toHaveTextContent(/Create schedule|The assistant wants/);
	expect(within(known as HTMLElement).getByText(REVIEW)).toBeInTheDocument();
	expect(unknown).toHaveTextContent("Create schedule “检查”?");
});
