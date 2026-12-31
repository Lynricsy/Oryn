/** 清理分支：对 mock 后端走完勾选、确认、逐个删、部分没删成、重试、恢复；从别处跳来只勾那一个；没有线程记录的单独一组；没权限与没问到 GitHub。 */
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
/** 名单里带上没有线程记录的那一组 */
let withLoose: boolean;
/** 取名单时先等它 */
let gate: Promise<void> | undefined;
/** 清理记录换成这个 */
let log:
	| (() =>
			| Schemas["ProjectRepoCleanupLog"]
			| Promise<Schemas["ProjectRepoCleanupLog"]>)
	| undefined;

beforeEach(() => {
	patch = (v) => v;
	sent = [];
	alone = false;
	withLoose = false;
	gate = undefined;
	log = undefined;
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
			if (log && new URL(req.url).pathname.endsWith("/repo/cleanup/log"))
				return Response.json(await log());
			const res =
				(await mock.handleFetch(req)) ?? new Response(null, { status: 404 });
			if (alone && new URL(req.url).pathname.endsWith("/repo/branches")) {
				const all = (await res.json()) as Schemas["ProjectRepoBranchList"];
				return Response.json({ ...all, branches: all.branches.slice(0, 1) });
			}
			if (!own || req.method !== "GET") return res;
			await gate;
			const list = (await res.json()) as List;
			return Response.json(patch(withLoose ? list : { ...list, noThread: [] }));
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

	const loose = async () => within(await screen.findByTestId("clean-loose"));
	const isOn = (row: HTMLElement) =>
		(within(row).getByRole("checkbox") as HTMLInputElement).checked;

	it("没有线程记录的：默认不勾，两个全选互不影响，删时逐个写明，恢复后仍不勾", async () => {
		withLoose = true;
		mount("branches?clean=1");
		const group = await loose();
		const mine = () =>
			screen
				.getAllByTestId("clean-row")
				.filter((x) => !screen.getByTestId("clean-loose").contains(x));
		const theirs = () => group.getAllByTestId("clean-row");
		const total = mine().length;
		const [one = ""] = names(theirs());
		expect(theirs()).toHaveLength(3);
		expect(mine().every(isOn)).toBe(true);
		expect(theirs().some(isOn)).toBe(false);
		expect(screen.getByTestId("clean-delete")).toHaveTextContent(
			`删除 ${total} 个分支`,
		);

		const [all, own] = screen.getAllByLabelText("全选");
		if (!all || !own) throw new Error("应有两个全选");
		fireEvent.click(all);
		expect([...mine(), ...theirs()].some(isOn)).toBe(false);
		expect(screen.getByTestId("clean-delete")).toBeDisabled();
		fireEvent.click(own);
		expect(theirs().every(isOn)).toBe(true);
		expect(mine().some(isOn)).toBe(false);
		fireEvent.click(own);
		fireEvent.click(all);
		expect(mine().every(isOn)).toBe(true);
		expect(theirs().some(isOn)).toBe(false);

		fireEvent.click(all);
		for (const row of [mine()[0], theirs()[0]])
			if (row) fireEvent.click(within(row).getByRole("checkbox"));
		const first = names(mine())[0];
		fireEvent.click(screen.getByTestId("clean-delete"));
		const list = await screen.findByTestId("clean-confirm-list");
		expect(list).toHaveTextContent("没有线程记录 1");
		fireEvent.click(screen.getByTestId("clean-confirm"));
		await waitFor(() => expect(sent).toHaveLength(1));
		expect(sent[0]).toEqual({
			branches: [
				{ name: first, sha: expect.any(String) },
				{ name: one, sha: expect.any(String), noThread: true },
			],
		});
	});

	it("没有线程记录的删掉后能恢复，回到原来那组、不勾", async () => {
		withLoose = true;
		mount("branches?clean=1");
		fireEvent.click(await screen.findByLabelText(/^legacy\//));
		const [all] = screen.getAllByLabelText("全选");
		if (all) fireEvent.click(all);
		fireEvent.click(screen.getByTestId("clean-delete"));
		fireEvent.click(await screen.findByTestId("clean-confirm"));
		const deleted = within(
			await screen.findByRole("region", { name: "已删除" }, { timeout: 5000 }),
		);
		const [name = ""] = names(deleted.getAllByTestId("clean-row"));
		expect(name).toMatch(/^legacy\//);
		fireEvent.click(deleted.getByRole("button", { name: "恢复" }));
		await deleted.findByText("已恢复");
		fireEvent.click(screen.getByRole("button", { name: "返回分支" }));
		expect(
			await (await loose()).findByLabelText(name, undefined, { timeout: 3000 }),
		).not.toBeChecked();
	});

	it("勾着的分支换到「没有线程记录」、或又有了新提交：原来的勾不算数", async () => {
		withLoose = true;
		let now: (v: List) => List = (v) => v;
		patch = (v) => now(v);
		const client = mount("branches?clean=1");
		const [first = ""] = names(await rows());
		const [all] = await screen.findAllByLabelText("全选");
		if (all) {
			fireEvent.click(all);
			fireEvent.click(all);
		}
		fireEvent.click((await loose()).getByLabelText(/^legacy\//));
		const mine = (await rows()).filter(isOn).length;
		now = (v) => {
			const [b, ...rest] = v.branches;
			const next = v.noThread.map((x) => ({
				...x,
				branch: {
					...x.branch,
					commit: { ...x.branch.commit, sha: "f".repeat(40) },
				},
			}));
			return { ...v, branches: rest, noThread: b ? [b, ...next] : next };
		};
		await act(() => client.invalidateQueries());
		const moved = await (await loose()).findByLabelText(first);
		expect(moved).not.toBeChecked();
		expect((await loose()).getByLabelText(/^legacy\//)).not.toBeChecked();
		expect(screen.getByTestId("clean-delete")).toHaveTextContent(
			`删除 ${mine - 2} 个分支`,
		);
	});

	it("没有线程记录的很多时先收着；勾着又收起来的算没显示；搜索能搜到，也能按提交人搜", async () => {
		withLoose = true;
		patch = (v) => {
			const [b] = v.noThread;
			if (!b) return v;
			const many = Array.from({ length: 40 }, (_, i) => ({
				...b,
				branch: {
					...b.branch,
					name: `legacy/${i}`,
					commit: {
						...b.branch.commit,
						authorName: i === 7 ? "小满" : "Lynricsy",
					},
				},
			}));
			return { ...v, noThread: many };
		};
		mount("branches?clean=1");
		const group = await loose();
		const toggle = group.getByRole("button", { name: /没有线程记录 ?40/ });
		expect(toggle).toHaveAttribute("aria-expanded", "false");
		expect(group.queryByTestId("clean-row")).toBeNull();
		fireEvent.click(toggle);
		fireEvent.click(group.getByLabelText("legacy/3"));
		expect(screen.queryByText(/没显示的/)).toBeNull();
		fireEvent.click(toggle);
		expect(screen.getByText(/没显示的 1 个/)).toBeVisible();

		const search = (value: string) =>
			fireEvent.change(screen.getByTestId("repo-find"), { target: { value } });
		search("legacy/31");
		expect(names(await rows())).toEqual(["legacy/31"]);
		search("小满");
		expect(names(await rows())).toEqual(["legacy/7"]);
	});

	it("从别处跳到没有线程记录的那个：定位到它，但不替主人勾；只有这一组时直接摊开", async () => {
		withLoose = true;
		mount("branches?clean=1");
		const name =
			names((await loose()).getAllByTestId("clean-row"))[1] ?? "没有";
		cleanup();
		mount(`branches?clean=1&branch=${encodeURIComponent(name)}`);
		expect(await (await loose()).findByLabelText(name)).not.toBeChecked();
		expect(screen.queryByText(/还不能清理|没找到/)).toBeNull();
		expect(screen.getByTestId("clean-delete")).toBeDisabled();
		cleanup();
		patch = (v) => ({
			...v,
			branches: [],
			noThread: Array.from({ length: 9 }, (_, i) => ({
				...(v.noThread[0] as List["noThread"][number]),
				branch: {
					...(v.noThread[0] as List["noThread"][number]).branch,
					name: `legacy/${i}`,
				},
			})),
		});
		mount("branches?clean=1");
		expect(await rows()).toHaveLength(9);
	});

	/** 点「重试」，看到在查之后再放行 */
	const retryWith = async (next: (v: List) => List) => {
		let resolve = () => {};
		gate = new Promise((r) => {
			resolve = r;
		});
		patch = next;
		const button = screen.getByRole("button", { name: "重试" });
		fireEvent.click(button);
		await waitFor(() => expect(button).toHaveAttribute("aria-busy", "true"));
		await act(async () => resolve());
		gate = undefined;
	};
	const unsure = (v: List, ...more: string[]): List => ({
		...v,
		kept: [
			{ reason: "unsure", branches: more.map((name) => ({ name })) },
			...v.kept,
		],
	});

	it("查不出线程、一个都不能清：写没查出来，不写「没有可以清理的」；重试还是失败就留在原处，查出来就列名单", async () => {
		const failed = (v: List) => unsure({ ...v, branches: [] }, "feat/a");
		patch = failed;
		mount("branches?clean=1");
		await screen.findByText("没查到哪些分支还在用");
		expect(screen.queryByText("没有可以清理的分支")).toBeNull();
		await retryWith(failed);
		await waitFor(() =>
			expect(screen.getByRole("button", { name: "重试" })).not.toHaveAttribute(
				"aria-busy",
				"true",
			),
		);
		expect(screen.getByText("没查到哪些分支还在用")).toBeVisible();
		await retryWith((v) => v);
		expect((await rows()).length).toBeGreaterThan(0);
		expect(screen.queryByText("没查到哪些分支还在用")).toBeNull();
	});

	it("只有一部分没查出来：能清的照常列，「说不准」旁边能重试，勾选不丢", async () => {
		patch = (v) => unsure(v, "feat/a", "feat/b");
		mount("branches?clean=1");
		const [first = ""] = names(await rows());
		fireEvent.click(screen.getByLabelText(first));
		const kept = within(screen.getByTestId("clean-kept"));
		expect(kept.getByText("说不准有没有线程在用")).toBeVisible();
		expect(kept.getAllByRole("button", { name: "重试" })).toHaveLength(1);
		await retryWith((v) => v);
		await waitFor(() =>
			expect(screen.queryByText("说不准有没有线程在用")).toBeNull(),
		);
		expect(screen.queryByRole("button", { name: "重试" })).toBeNull();
		expect(screen.getByLabelText(first)).not.toBeChecked();
	});

	it("归档的线程不知道推没推完、旧记录不全：不当成没查出来，不给重试，能点到那条线程", async () => {
		patch = (v) => ({
			...v,
			branches: [],
			kept: [
				{
					reason: "archived",
					branches: [
						{ name: "feat/old", thread: { id: "T-old", title: "旧线程" } },
					],
				},
				{ reason: "incomplete", branches: [{ name: "feat/lost" }] },
			],
		});
		mount("branches?clean=1");
		await screen.findByText("没有可以清理的分支");
		expect(screen.queryByText("没查到哪些分支还在用")).toBeNull();
		expect(screen.queryByRole("button", { name: "重试" })).toBeNull();
		expect(screen.getByText("归档的线程可能还有没推的")).toBeVisible();
		expect(screen.getByText("以前的线程记录不全")).toBeVisible();
		expect(screen.getByText("feat/lost")).toBeVisible();
		expect(screen.queryByRole("checkbox")).toBeNull();
		expect(screen.getByRole("link", { name: "旧线程" })).toHaveAttribute(
			"href",
			"/t/T-old",
		);
	});

	it("查名单时才发现同名的分支没了：没收到推送也重新给出「恢复」", async () => {
		let list: List | undefined;
		let gone = false;
		log = () => ({
			running: false,
			items: (list?.branches ?? []).slice(0, 1).map(({ branch }) => ({
				id: 1,
				run: "r",
				at: 1,
				branch,
				outcome: "done" as const,
				restored: false,
				...(!gone && { restoreIssue: "exists" as const }),
			})),
		});
		patch = (v) => {
			list = v;
			return v;
		};
		const client = mount("branches?clean=1");
		await rows();
		fireEvent.click(await screen.findByTestId("clean-history"));
		await screen.findByText("已经有同名的分支");
		expect(screen.queryByRole("button", { name: "恢复" })).toBeNull();
		patch = (v) => {
			gone = true;
			return v;
		};
		await act(() =>
			client.refetchQueries({ queryKey: ["projectRepo", ORYN, "cleanup"] }),
		);
		expect(await screen.findByRole("button", { name: "恢复" })).toBeVisible();
	});

	it("刚打开页面：记录的第一次请求比名单先发、后到，旧结果也不会留下来", async () => {
		let list: List | undefined;
		patch = (v) => {
			list = v;
			return v;
		};
		const item = (issue: boolean) => ({
			running: false,
			items: (list?.branches ?? []).slice(0, 1).map(({ branch }) => ({
				id: 1,
				run: "r",
				at: 1,
				branch,
				outcome: "done" as const,
				...(issue && { restoreIssue: "exists" as const }),
			})),
		});
		let first: (() => void) | undefined;
		log = () =>
			first
				? item(false)
				: new Promise((done) => {
						first = () => done(item(true));
					});
		mount("branches?clean=1");
		await rows();
		await act(async () => {
			first?.();
			await new Promise((r) => setTimeout(r, 50));
		});
		fireEvent.click(await screen.findByTestId("clean-history"));
		expect(await screen.findByRole("button", { name: "恢复" })).toBeVisible();
		expect(screen.queryByText("已经有同名的分支")).toBeNull();
	});

	it("留下的直接列出来，不用点开；一组太多时先露五个，点一下全部露出来", async () => {
		const many = Array.from({ length: 8 }, (_, i) => ({ name: `wip/${i}` }));
		patch = (v) => ({
			...v,
			kept: [
				{ reason: "open", branches: [{ name: "feat/open" }] },
				{ reason: "unmerged", branches: many },
			],
		});
		mount("branches?clean=1");
		const kept = within(await screen.findByTestId("clean-kept"));
		expect(kept.getByText("feat/open")).toBeVisible();
		expect(kept.getAllByRole("button")).toHaveLength(1);
		expect(kept.queryByText("wip/5")).toBeNull();
		fireEvent.click(kept.getByRole("button", { name: "再看 3 个" }));
		expect(kept.getByText("wip/7")).toBeVisible();
		expect(kept.queryByRole("button")).toBeNull();
	});

	it("真的没有可清的：才写没有可以清理的分支，不给重试", async () => {
		patch = (v) => ({ ...v, branches: [] });
		mount("branches?clean=1");
		await screen.findByText("没有可以清理的分支");
		expect(screen.queryByRole("button", { name: "重试" })).toBeNull();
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
