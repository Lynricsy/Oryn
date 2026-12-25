/**
 * 多字段弹窗写到一半：点「取消」先问，后退也拦（登记为没保存）；没动过就直接关。走 mock 后端。
 * 规则本身见 `lib/dialog-draft.ts`，后退的拦截见 `components/layout/LeaveGuard.test.tsx`。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { type ReactNode, useState } from "react";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { LeaveGuard } from "../../components/layout/LeaveGuard";
import { CreateRoomDialog } from "../../components/room/RoomDialogs";
import { ScheduleDialog } from "../../components/schedule/ScheduleDialog";
import { SpaceDialog } from "../../components/space/SpaceDialog";
import { confirmStore } from "../../lib/confirm";
import { hasRegisteredUnsaved } from "../../lib/leave-page";
import { MockServer } from "../../mock/server";
import { answerConfirm } from "../../test/confirm";
import AccessTokensSettings from "./AccessTokensSettings";
import { HostDialog } from "./agent/ssh/HostDialog";
import BudgetSettings from "./BudgetSettings";
import GitHubSettings from "./GitHubSettings";
import McpServersSettings from "./McpServersSettings";
import { ProxyEditDialog } from "./ProxyEditDialog";

beforeEach(() => {
	const server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) =>
			(await server.handleFetch(new Request(input, init))) ??
			new Response(null, { status: 404 }),
	);
});
afterEach(() => vi.unstubAllGlobals());

function Where() {
	return <span data-testid="where">{useLocation().pathname}</span>;
}

/** 由调用方控制开合的弹窗。 */
function Opened({ of }: { of: (close: () => void) => ReactNode }): ReactNode {
	const [open, setOpen] = useState(true);
	return open && of(() => setOpen(false));
}

const noop = () => {};

it.each<[string, ReactNode, RegExp | null, string, boolean]>([
	[
		"SSH 主机",
		<Opened
			key="d"
			of={(close) => <HostDialog hosts={[]} onClose={close} onSaved={noop} />}
		/>,
		null,
		"名称",
		true,
	],
	[
		"出口代理",
		<Opened
			key="d"
			of={(close) => <ProxyEditDialog onClose={close} onSaved={noop} />}
		/>,
		null,
		"名字",
		true,
	],
	["访问令牌", <AccessTokensSettings key="d" />, /^新建$/, "名称", true],
	["预算", <BudgetSettings key="d" />, /编辑/, "预警线（%）", true],
	[
		"GitHub OAuth App",
		<GitHubSettings key="d" />,
		/^(编辑|配置)/,
		"Client Secret",
		true,
	],
	[
		"MCP 客户端",
		<McpServersSettings key="d" />,
		/的更多操作$/,
		"Client Secret",
		true,
	],
	// 这三个自己拦后退（`useBackGuard`）：后退只关弹窗、不换页
	[
		"新建房间",
		<Opened
			key="d"
			of={(close) => <CreateRoomDialog open onClose={close} />}
		/>,
		null,
		"话题",
		false,
	],
	[
		"新建空间",
		<Opened key="d" of={(close) => <SpaceDialog onClose={close} />} />,
		null,
		"目标",
		false,
	],
	[
		"定时",
		<Opened
			key="d"
			of={(close) => (
				<ScheduleDialog target={{ mode: "new_thread" }} onClose={close} />
			)}
		/>,
		null,
		"提示词",
		false,
	],
])(
	"%s：写到一半点取消先问，没动过直接关",
	async (_, page, opener, label, guarded) => {
		const mount = async () => {
			const view = render(
				<QueryClientProvider
					client={
						new QueryClient({ defaultOptions: { queries: { retry: false } } })
					}
				>
					<MemoryRouter>{page}</MemoryRouter>
				</QueryClientProvider>,
			);
			if (opener) {
				const button = await waitFor(() => {
					const found = screen.getAllByRole("button", { name: opener })[0];
					expect(found).toBeEnabled();
					return found as HTMLElement;
				});
				fireEvent.click(button);
			}
			// 藏在「…」菜单里的
			if (opener?.source.includes("更多操作"))
				fireEvent.click(await screen.findByRole("menuitem", { name: /登记/ }));
			return { view, dialog: await screen.findByRole("dialog") };
		};
		const cancel = (dialog: HTMLElement) =>
			fireEvent.click(within(dialog).getByRole("button", { name: "取消" }));

		const first = await mount();
		cancel(first.dialog);
		expect(confirmStore.getState().pending).toBeNull();
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		first.view.unmount();

		const { dialog } = await mount();
		const field = (
			await within(dialog).findAllByLabelText(
				new RegExp(`^${label.replace(/[()（）%]/g, ".")}`),
			)
		)[0] as HTMLInputElement;
		const typed = label.startsWith("预警线") ? "55" : "写到一半";
		fireEvent.change(field, { target: { value: typed } });
		expect(hasRegisteredUnsaved()).toBe(guarded);
		cancel(dialog);
		await answerConfirm(false);
		expect(field).toHaveValue(typed);
		expect(dialog).toBeInTheDocument();
		cancel(dialog);
		await answerConfirm(true);
		await waitFor(() => expect(dialog).not.toBeInTheDocument());
	},
);

it("新建房间：建好后直接进房间，不再问没保存", async () => {
	render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter>
				<LeaveGuard>
					<Where />
					<Opened of={(close) => <CreateRoomDialog open onClose={close} />} />
				</LeaveGuard>
			</MemoryRouter>
		</QueryClientProvider>,
	);
	const dialog = await screen.findByRole("dialog");
	const bots = await within(dialog).findAllByRole("checkbox");
	for (const b of bots.slice(0, 2)) fireEvent.click(b);
	fireEvent.click(within(dialog).getByRole("button", { name: "新建" }));
	await waitFor(() =>
		expect(screen.getByTestId("where").textContent).toMatch(/rooms\//),
	);
	expect(confirmStore.getState().pending).toBeNull();
});
