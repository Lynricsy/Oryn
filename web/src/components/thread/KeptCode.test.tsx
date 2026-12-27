import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
import type { Schemas } from "../../api/client";
import "../../i18n";
import { MockKeptCode } from "../../mock/kept-code";
import { InfoLayers } from "./info-parts";
import {
	KeptCodeBanner,
	KeptCodeDialog,
	KeptCodeNote,
	KeptCodeRow,
} from "./KeptCode";

const T = "T-kept-code";
let calls: string[] = [];

/** 用 mock 控制面作答；`edit` 改写清单（表现 mock 没有的情形）。 */
function mount(
	scene: string | null,
	node: React.ReactNode,
	edit: (d: Schemas["KeptCode"]) => void = () => {},
) {
	if (scene) localStorage.setItem("oryn.mock.keptCode", scene);
	const mock = new MockKeptCode();
	calls = [];
	vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
		const req = new Request(input, init);
		const { pathname } = new URL(req.url);
		const body = req.method === "POST" ? await req.text() : undefined;
		if (req.method !== "GET")
			calls.push(`${req.method} ${pathname.split("/").at(-1)} ${body ?? ""}`);
		const res = await mock.handle(
			req.method,
			pathname.replace("/api/v1/", ""),
			async () => JSON.parse(body ?? ""),
		);
		if (!res) return new Response("{}");
		if (req.method !== "GET") return res;
		const data = await res.json();
		edit(data);
		return Response.json(data);
	});
	return render(
		<QueryClientProvider client={new QueryClient()}>
			<InfoLayers resetKey="t" label="信息" compact={false}>
				{node}
			</InfoLayers>
		</QueryClientProvider>,
	);
}

afterEach(() => {
	vi.restoreAllMocks();
	localStorage.clear();
});

test("全部放回后写明来自哪一轮、放回了多少，关掉后不再提示", async () => {
	const first = mount("back", <KeptCodeBanner threadId={T} />);
	const banner = await screen.findByTestId("kept-code-banner");
	expect(banner).toHaveTextContent("没推送的代码已放回");
	expect(banner).toHaveTextContent("把登录页的表单校验改成实时提示");
	expect(banner).toHaveTextContent("2 个提交、2 个文件");
	await userEvent.click(within(banner).getByRole("button", { name: "查看" }));
	const item = await screen.findByTestId("kept-code-repo");
	expect(item).toHaveTextContent("src/login.css");
	expect(within(item).queryByRole("button", { name: "放回" })).toBeNull();
	first.unmount();

	mount("back", <KeptCodeBanner threadId={T} />);
	await userEvent.click(
		within(await screen.findByTestId("kept-code-banner")).getByRole("button", {
			name: "忽略",
		}),
	);
	expect(screen.queryByTestId("kept-code-banner")).toBeNull();
});

test("有冲突的能先看差异，再放进新分支；会丢内容的选项不出现", async () => {
	mount("choose", <KeptCodeBanner threadId={T} />);
	const banner = await screen.findByTestId("kept-code-banner");
	expect(banner).toHaveTextContent("有没推送的代码还没放回");
	expect(banner).toHaveTextContent("workspace/linked/site");
	await userEvent.click(within(banner).getByRole("button", { name: "去处理" }));
	const item = (await screen.findAllByTestId("kept-code-repo"))[1];
	if (!item) throw new Error("少了一个仓库");
	const box = within(item);
	expect(item).toHaveTextContent("两边都改过");
	expect(box.queryByRole("button", { name: "恢复成原来的样子" })).toBeNull();
	await userEvent.click(box.getByRole("button", { name: "查看差异" }));
	await waitFor(() =>
		expect(box.queryByRole("button", { name: "查看差异" })).toBeNull(),
	);
	await userEvent.click(box.getByRole("button", { name: "放进新分支" }));
	await waitFor(() =>
		expect(box.getByTestId("kept-code-state")).toHaveTextContent(
			"restored/feat/login",
		),
	);
	expect(calls).toEqual([
		'POST restore {"mode":"compare"}',
		'POST restore {"mode":"branch"}',
	]);
});

test("冲突没了时看差异只说可以放回，另点「放回」才执行", async () => {
	mount("cleared", <KeptCodeBanner threadId={T} />);
	await userEvent.click(await screen.findByRole("button", { name: "去处理" }));
	const item = (await screen.findAllByTestId("kept-code-repo"))[1];
	if (!item) throw new Error("少了一个仓库");
	const box = within(item);
	expect(box.queryByRole("button", { name: "放回" })).toBeNull();
	await userEvent.click(box.getByRole("button", { name: "查看差异" }));
	const putBack = await box.findByRole("button", { name: "放回" });
	const state = box.getByTestId("kept-code-state");
	expect(state).toHaveTextContent("现在可以放回");
	expect(box.getByRole("button", { name: "放进新分支" })).toBeEnabled();
	expect(calls).toEqual(['POST restore {"mode":"compare"}']);
	await userEvent.click(putBack);
	await waitFor(() => expect(state).toHaveTextContent("已放回"));
	expect(calls).toEqual([
		'POST restore {"mode":"compare"}',
		'POST restore {"mode":"auto"}',
	]);
});

test("放回被拒之后再看差异，不再显示上一次的错误", async () => {
	mount("cleared", <KeptCodeBanner threadId={T} />);
	await userEvent.click(await screen.findByRole("button", { name: "去处理" }));
	const item = (await screen.findAllByTestId("kept-code-repo"))[1];
	if (!item) throw new Error("少了一个仓库");
	const box = within(item);
	const busy = Response.json(
		{ code: "agent_working", message: "busy" },
		{ status: 409 },
	);
	vi.mocked(globalThis.fetch).mockResolvedValueOnce(busy);
	await userEvent.click(box.getByRole("button", { name: "放进新分支" }));
	await box.findByRole("alert");
	await userEvent.click(box.getByRole("button", { name: "查看差异" }));
	await box.findByRole("button", { name: "放回" });
	expect(box.queryByRole("alert")).toBeNull();
});

test("失败写明原因并能重试；依赖的提交取不到时不给没用的重试", async () => {
	const first = mount("failed", <KeptCodeBanner threadId={T} />);
	await userEvent.click(await screen.findByRole("button", { name: "去处理" }));
	const item = within(await screen.findByTestId("kept-code-repo"));
	await userEvent.click(item.getByRole("button", { name: "重试" }));
	await waitFor(() =>
		expect(item.getByTestId("kept-code-state")).toHaveTextContent("已放回"),
	);
	first.unmount();

	mount("base", <KeptCodeBanner threadId={T} />);
	await userEvent.click(await screen.findByRole("button", { name: "去处理" }));
	const stuck = await screen.findByTestId("kept-code-repo");
	expect(stuck).toHaveTextContent("远端已经取不到");
	expect(within(stuck).queryByRole("button", { name: "重试" })).toBeNull();
	expect(within(stuck).getByRole("button", { name: "删除" })).toBeVisible();
});

test("没存好时写明原因；没存的文件列出来", async () => {
	mount("disk_full", <KeptCodeRow threadId={T} />);
	expect(await screen.findByText("还没存好")).toBeVisible();
	await userEvent.click(screen.getByRole("button", { name: /没推送的代码/ }));
	expect(screen.getByText(/服务器的磁盘快满了/)).toBeVisible();
	await userEvent.click(screen.getByRole("button", { name: "查看" }));
	const item = await screen.findByTestId("kept-code-repo");
	await userEvent.click(within(item).getByText("2 项没有存"));
	expect(item).toHaveTextContent(".env 被 .gitignore 忽略");
});

test("环境丢失时：存过代码就不说没推送的代码没了", async () => {
	const first = mount(null, <KeptCodeNote threadId={T} />);
	const note = await screen.findByTestId("kept-code-note");
	expect(note).toHaveTextContent("把登录页的表单校验改成实时提示");
	expect(document.body).not.toHaveTextContent("没推送的提交和改动、");
	first.unmount();

	mount(null, <KeptCodeNote threadId={T} />, (d) => {
		d.repos = [];
	});
	expect(await screen.findByText(/没推送的提交和改动、/)).toBeVisible();
});

test("环境里已经没有的仓库：不催着处理，写明情况，可以放回", async () => {
	mount(
		"failed",
		<>
			<KeptCodeBanner threadId={T} />
			<KeptCodeDialog threadId={T} onClose={() => {}} />
		</>,
		(d) => {
			for (const r of d.repos) {
				r.gone = true;
				r.result = undefined;
			}
		},
	);
	const item = within(await screen.findByTestId("kept-code-repo"));
	expect(item.getByText(/原来的仓库已不在环境里/)).toBeVisible();
	expect(item.getByRole("button", { name: "放回" })).toBeVisible();
	expect(screen.queryByTestId("kept-code-banner")).toBeNull();
});
