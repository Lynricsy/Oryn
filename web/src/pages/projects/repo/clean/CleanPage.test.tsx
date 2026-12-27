/** 清理分支：对 mock 后端走完勾选、确认、逐个删、部分没删成、重试、恢复；从别处跳来只勾那一个；没权限与没问到 GitHub。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../../../api/client";
import { projects } from "../../../../mock/fixtures";
import { MockServer } from "../../../../mock/server";
import { Where } from "../../projects-test-kit";
import { BranchesPage } from "../BranchesPage";

type List = Schemas["ProjectRepoCleanup"];

const ORYN = projects[0]?.id ?? "";
let patch: (v: List) => List;
let sent: unknown[];
/** 仓库只剩默认分支 */
let alone: boolean;

beforeEach(() => {
	patch = (v) => v;
	sent = [];
	alone = false;
	const mock = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = new Request(
				input instanceof Request
					? input
					: new URL(String(input), location.origin),
				init,
			);
			const own = new URL(req.url).pathname.endsWith("/repo/cleanup");
			if (own && req.method === "POST") sent.push(await req.clone().json());
			const res =
				(await mock.handleFetch(req)) ?? new Response(null, { status: 404 });
			if (alone && new URL(req.url).pathname.endsWith("/repo/branches")) {
				const all = (await res.json()) as Schemas["ProjectRepoBranchList"];
				return Response.json({ ...all, branches: all.branches.slice(0, 1) });
			}
			return own && req.method === "GET"
				? Response.json(patch((await res.json()) as List))
				: res;
		},
	);
});
afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
});

function mount(at: string): QueryClient {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter initialEntries={[`/projects/${ORYN}/${at}`]}>
				<Routes>
					<Route
						path="/projects/:projectId/branches"
						element={<BranchesPage />}
					/>
					<Route path="*" element={null} />
				</Routes>
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	return client;
}

const rows = () => screen.findAllByTestId("clean-row");
const names = (list: HTMLElement[]) => list.map((r) => r.dataset.ref ?? "");
const boxes = async () =>
	(await rows()).map((r) => within(r).getByRole("checkbox"));

describe("清理分支", () => {
	it("去掉不想删的再删：只删勾着的，没删成的写原因，重试与恢复都真的生效", async () => {
		mount("branches");
		fireEvent.click(await screen.findByTestId("clean-open"));
		const all = names(await rows());
		const [first] = await boxes();
		if (first) fireEvent.click(first);
		fireEvent.click(screen.getByTestId("clean-delete"));

		const list = await screen.findByTestId("clean-confirm-list");
		expect(names(within(list).getAllByTestId("clean-row"))).toEqual(
			all.slice(1),
		);
		expect(sent).toEqual([]);
		fireEvent.click(screen.getByTestId("clean-confirm"));
		await screen.findByRole("progressbar");
		expect(
			(sent[0] as { branches: { name: string }[] }).branches.map((b) => b.name),
		).toEqual(all.slice(1));

		const left = await screen.findByRole(
			"region",
			{ name: "没删" },
			{ timeout: 5000 },
		);
		// 能重试的归一组、按钮在组标题上，原因不在每行重复；零散的写在行尾
		const again = within(left).getByRole("region", { name: "GitHub 没有回应" });
		const inGroup = within(again).getAllByTestId("clean-row");
		expect(inGroup).toHaveLength(2);
		for (const row of inGroup)
			expect(row).not.toHaveTextContent("GitHub 没有回应");
		expect(within(again).getByTestId("clean-retry")).toBeVisible();
		const loose = within(left)
			.getAllByTestId("clean-row")
			.filter((row) => !inGroup.includes(row));
		expect(loose[0]).toHaveTextContent("刚有了新提交，跳过了");
		expect(loose[1]).toHaveTextContent("GitHub 的规则不让删");

		fireEvent.click(screen.getByTestId("clean-retry"));
		await waitFor(() => expect(sent).toHaveLength(2));
		await waitFor(
			() =>
				expect(
					within(screen.getByRole("region", { name: "没删" })).getAllByTestId(
						"clean-row",
					),
				).toHaveLength(2),
			{ timeout: 5000 },
		);

		const deleted = screen.getByRole("region", { name: "已删除" });
		const [one, two] = within(deleted).getAllByRole("button", { name: "恢复" });
		if (one) fireEvent.click(one);
		await within(deleted).findByText("已恢复");
		if (two) fireEvent.click(two);
		await within(deleted).findByText("已经有同名的分支");
		// 同名的还在时再试也没用
		expect(
			within(deleted).queryByRole("button", { name: "重试" }),
		).not.toBeInTheDocument();

		// 恢复的回到名单里，但不预先勾上；没删成的还在、仍勾着
		fireEvent.click(screen.getByRole("button", { name: "返回分支" }));
		await waitFor(async () => expect(names(await rows())).toContain(all[1]));
		for (const row of await rows())
			if (row.dataset.ref === all[1])
				expect(within(row).getByRole("checkbox")).not.toBeChecked();
			else expect(within(row).getByRole("checkbox")).toBeChecked();
	});

	it("从别处跳来：只勾那一个；还不能清理的写明原因，一个也不勾", async () => {
		mount("branches?clean=1");
		const name = names(await rows())[2] ?? "";
		cleanup();
		mount(`branches?clean=1&branch=${encodeURIComponent(name)}`);
		const on = (await rows()).filter(
			(r) => (within(r).getByRole("checkbox") as HTMLInputElement).checked,
		);
		expect(names(on)).toEqual([name]);
		cleanup();
		mount("branches?clean=1&branch=feature%2Frepo-browser");
		await screen.findByText("feature/repo-browser 还不能清理：有线程在用");
		for (const box of await boxes()) expect(box).not.toBeChecked();
		expect(screen.getByTestId("clean-delete")).toBeDisabled();
	});

	it("搜索时全选只管搜到的，按钮说明还有没显示的", async () => {
		mount("branches?clean=1");
		const [target = ""] = names(await rows());
		const total = (await rows()).length;
		fireEvent.change(screen.getByTestId("repo-find"), {
			target: { value: target },
		});
		expect(names(await rows())).toEqual([target]);
		expect(
			screen.getByText(new RegExp(`没显示的 ${total - 1} 个`)),
		).toBeVisible();
	});

	it("确认框开着时名单变了：只删看过的那些", async () => {
		let hide = true;
		patch = (v) => ({
			...v,
			branches: hide ? v.branches.slice(1) : v.branches,
		});
		const client = mount("branches?clean=1");
		const seen = names(await rows());
		fireEvent.click(screen.getByTestId("clean-delete"));
		const list = await screen.findByTestId("clean-confirm-list");
		hide = false;
		await act(() => client.invalidateQueries());
		await waitFor(() =>
			expect(screen.getAllByTestId("clean-row").length).toBeGreaterThan(
				seen.length * 2,
			),
		);
		expect(names(within(list).getAllByTestId("clean-row"))).toEqual(seen);
		fireEvent.click(screen.getByTestId("clean-confirm"));
		await waitFor(() => expect(sent).toHaveLength(1));
		expect(
			(sent[0] as { branches: { name: string }[] }).branches.map((b) => b.name),
		).toEqual(seen);
	});

	it("只剩默认分支：清理过的仍能进去恢复，没清理过的不出现入口", async () => {
		alone = true;
		mount("branches");
		await screen.findAllByTestId("repo-branch");
		await act(() => new Promise((r) => setTimeout(r, 50)));
		expect(screen.queryByTestId("clean-open")).toBeNull();
		cleanup();
		patch = (v) => ({ ...v, branches: [], kept: [], history: true });
		mount("branches");
		fireEvent.click(await screen.findByTestId("clean-open"));
		await screen.findByText("没有可以清理的分支");
	});

	it("账号没有写权限：看得到名单，没有勾选和删除，能换账号", async () => {
		patch = (v) => ({ ...v, canDelete: false });
		mount("branches?clean=1");
		await rows();
		expect(screen.queryByRole("checkbox")).toBeNull();
		expect(screen.queryByTestId("clean-delete")).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "换个账号" }));
		expect(screen.getByTestId("where")).toHaveTextContent("/settings/git");
	});

	it("没问到 GitHub：不列名单，能重试；没连账号的去连接", async () => {
		const issue = (reason: "timeout" | "not_connected") => {
			patch = (v) => ({ ...v, branches: [], kept: [], issue: { reason } });
		};
		issue("timeout");
		mount("branches?clean=1");
		const retry = await screen.findByRole("button", { name: "重试" });
		expect(screen.queryAllByTestId("clean-row")).toEqual([]);
		patch = (v) => v;
		fireEvent.click(retry);
		await rows();
		cleanup();
		issue("not_connected");
		mount("branches?clean=1");
		await screen.findByRole("button", { name: "去连接" });
	});
});
