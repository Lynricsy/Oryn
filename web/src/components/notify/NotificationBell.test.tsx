import { fireEvent, render, screen, within } from "@testing-library/react";
import {
	MemoryRouter,
	Route,
	Routes,
	useLocation,
	useNavigationType,
} from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
	type AppNotification,
	notificationsStore,
} from "../../state/notifications";
import { KIND_ICON, kindIcon, NotificationBell } from "./NotificationBell";
import { NotificationToasts } from "./NotificationToasts";

const TID = "T-0193a1b2-0000-7000-8000-0000000000b1";

function note(p: Partial<AppNotification>): AppNotification {
	return {
		id: "ntf_1",
		kind: "done",
		threadId: TID,
		title: "重构重连",
		body: "测试全部通过",
		url: `/t/${TID}`,
		createdAt: Date.now() - 60_000,
		deliveries: [],
		...p,
	};
}

function Where() {
	const { pathname, state } = useLocation();
	return (
		<span
			data-testid="where"
			data-intent={state?.orynIntent}
			data-action={useNavigationType()}
		>
			{pathname}
		</span>
	);
}

let posts: unknown[];

beforeEach(() => {
	posts = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			posts.push(await req.json());
			return new Response(null, { status: 204 });
		}),
	);
	notificationsStore.setState({
		items: [
			note({ id: "a" }),
			note({
				id: "b",
				kind: "input",
				threadId: "T-x",
				url: "/t/T-x",
				title: "待答",
				body: "",
			}),
			note({
				id: "c",
				kind: "error",
				readAt: 1,
				title: "旧的出错",
				body: "exit 1",
			}),
		],
		unread: 2,
		toasts: [],
	});
});

afterEach(() => {
	vi.unstubAllGlobals();
});

function mount(path = "/") {
	render(
		<MemoryRouter initialEntries={[path]}>
			<NotificationBell />
			<NotificationToasts />
			<Routes>
				<Route path="*" element={<Where />} />
			</Routes>
		</MemoryRouter>,
	);
}

describe("NotificationBell", () => {
	it("有未读时名字里带条数、标红点但不写数字；全部已读后去掉", async () => {
		mount();
		expect(
			screen.getByRole("button", { name: "通知（2 条未读）" }),
		).toBeInTheDocument();
		expect(screen.queryByText("2")).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "通知（2 条未读）" }));
		fireEvent.click(screen.getByRole("button", { name: "全部已读" }));
		expect(screen.getByRole("button", { name: "通知" })).toBeInTheDocument();
		await vi.waitFor(() => expect(posts).toEqual([{}]));
	});

	it("打开列表：图标、标题、正文（空正文用缺省文案）；点一条跳到线程并标该线程已读", async () => {
		mount();
		fireEvent.click(screen.getByRole("button", { name: /^通知/ }));
		const dialog = screen.getByRole("dialog", { name: "通知" });
		expect(within(dialog).getByText("测试全部通过")).toBeInTheDocument();
		expect(within(dialog).getByText("等待你的回答")).toBeInTheDocument();
		expect(within(dialog).getByLabelText("需要输入")).toBeInTheDocument();
		expect(within(dialog).getAllByLabelText("未读")).toHaveLength(2);
		fireEvent.click(within(dialog).getByText("重构重连"));
		expect(screen.getByTestId("where")).toHaveTextContent(`/t/${TID}`);
		expect(screen.getByTestId("where")).toHaveAttribute("data-intent", "true");
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(notificationsStore.getState().unread).toBe(1);
		await vi.waitFor(() => expect(posts).toEqual([{ threadId: TID }]));
	});

	it("同页点击通知气泡：显示最新内容，不堆叠历史，关闭气泡并标线程已读", async () => {
		notificationsStore.setState({ toasts: [note({ id: "a" })] });
		mount(`/t/${TID}`);
		fireEvent.click(screen.getByText("重构重连"));
		const where = screen.getByTestId("where");
		expect(where).toHaveTextContent(`/t/${TID}`);
		expect(where).toHaveAttribute("data-intent", "true");
		expect(where).toHaveAttribute("data-action", "REPLACE");
		expect(screen.queryByRole("status")).toBeNull();
		await vi.waitFor(() => expect(posts).toEqual([{ threadId: TID }]));
	});

	it("点已读的通知只跳转，不再发已读请求", () => {
		mount();
		fireEvent.click(screen.getByRole("button", { name: /^通知/ }));
		fireEvent.click(screen.getByText("旧的出错"));
		expect(screen.getByTestId("where")).toHaveTextContent(`/t/${TID}`);
		expect(posts).toEqual([]);
	});

	it("出错的通知正文放得下原因，不截成一行；其余仍是一行", () => {
		const long =
			'acme/widgets#7 有 1 条没送进来：@alice: "stop"。没查到写的人有没有写权限。';
		notificationsStore.setState({
			items: [note({ id: "e", kind: "error", body: long }), note({ id: "d" })],
			unread: 2,
			toasts: [],
		});
		mount();
		fireEvent.click(screen.getByRole("button", { name: /^通知/ }));
		const dialog = screen.getByRole("dialog", { name: "通知" });
		expect(within(dialog).getByText(long)).toHaveClass("line-clamp-3");
		expect(within(dialog).getByText("测试全部通过")).toHaveClass("truncate");
	});

	it("没有通知时显示空态", () => {
		notificationsStore.setState({ items: [], unread: 0 });
		mount();
		fireEvent.click(screen.getByRole("button", { name: "通知" }));
		expect(screen.getByText("还没有通知")).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "全部已读" })).toBeDisabled();
	});

	it("预算通知（无线程）：图标与标题；点击跳统计页，只按 id 标这一条（不再全部已读）", async () => {
		notificationsStore.setState({
			items: [
				note({
					id: "ntf_budget",
					kind: "budget",
					threadId: undefined,
					url: "/stats/usage",
					title: "Daily budget exceeded",
					body: "$10.20 of $10.00 spent (2026-11-15, UTC).",
				}),
				note({ id: "a" }),
			],
			unread: 2,
			toasts: [],
		});
		mount();
		fireEvent.click(screen.getByRole("button", { name: /^通知/ }));
		const dialog = screen.getByRole("dialog", { name: "通知" });
		expect(within(dialog).getByLabelText("预算告警")).toBeInTheDocument();
		fireEvent.click(within(dialog).getByText("Daily budget exceeded"));
		expect(screen.getByTestId("where")).toHaveTextContent("/stats/usage");
		await vi.waitFor(() => expect(posts).toEqual([{ id: "ntf_budget" }]));
		const s = notificationsStore.getState();
		expect(s.unread).toBe(1);
		expect(s.items.find((n) => n.id === "a")?.readAt).toBeUndefined();
	});

	it.each([
		["/settings/git#github-agent", "连接 Agent 账号"],
		["/settings/git?reauth=agent#github-agent", "重新授权 Agent 账号"],
	])("Agent 账号不可用的通知带按钮，点了到账号那一行：%s", (url, name) => {
		notificationsStore.setState({
			items: [
				note({ id: "ntf_agent", kind: "error", threadId: undefined, url }),
			],
			unread: 1,
			toasts: [],
		});
		mount();
		fireEvent.click(screen.getByRole("button", { name: /^通知/ }));
		fireEvent.click(screen.getByRole("button", { name }));
		expect(screen.getByTestId("where")).toHaveTextContent("/settings/git");
	});

	it("kindIcon：budget 用 chart；不认识的 kind 回落到 error 的图标", () => {
		expect(kindIcon("budget")).toEqual({
			icon: "chart",
			className: "text-warn",
		});
		expect(kindIcon("whatever")).toBe(KIND_ICON.error);
	});
});
