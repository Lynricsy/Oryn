/**
 * 信息面板「关联仓库」（M53）的中途挂载：线程在自己的 orb 上且主项目有没挂的可用关联时，展开后有「挂载」按钮，
 * 只列可挂的关联，选中即 `POST threads/{id}/linked-repos`；Runner 线程与没有可挂关联、也没有挂载的线程不渲染。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb, Schemas, Thread } from "../../api/client";
import i18n from "../../i18n";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import type { ThreadViewState } from "../../state/thread-reducer";
import { uiStore } from "../../state/ui";
import { InfoLayers } from "./info-parts";
import { LinkedReposSection } from "./LinkedReposSection";

const T = "T-linked";
const PROJECT = "prj_main";

const link = (
	id: string,
	mountName: string,
	available = true,
): Schemas["ProjectLink"] => ({
	projectId: PROJECT,
	linkedProjectId: id,
	linkedProjectName: `${mountName} project`,
	mountName,
	autoMount: false,
	note: "",
	available,
});

const LINKS = [
	link("prj_core", "core"),
	link("prj_docs", "docs"),
	link("prj_old", "old", false),
];

let posts: { path: string; body: unknown }[];
let mountStatus: number;

function setup(orb: Partial<Orb>, linkedRepos: Schemas["LinkedRepo"][] = []) {
	posts = [];
	const fullOrb = { id: "orb-l", state: "ready", ...orb } as Orb;
	const thread = {
		id: T,
		kind: "work",
		orbId: fullOrb.id,
		projectId: PROJECT,
		...(linkedRepos.length > 0 ? { linkedRepos } : {}),
	} as Thread;
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: Request) => {
			const p = new URL(input.url).pathname;
			if (p === `/api/v1/projects/${PROJECT}/links`)
				return Response.json({ links: LINKS, linkedBy: [] });
			if (
				p === `/api/v1/threads/${T}/linked-repos` &&
				input.method === "POST"
			) {
				const body = await input.json();
				posts.push({ path: p, body });
				if (mountStatus !== 202)
					return Response.json(
						{
							code: "mount_limit",
							message: "this orb already mounts 8 linked repositories",
						},
						{ status: mountStatus },
					);
				return Response.json(
					{
						projectId: body.projectId,
						projectName: "docs project",
						mountName: "docs",
						state: "pending",
					},
					{ status: 202 },
				);
			}
			return new Response(null, { status: 404 });
		}),
	);
	getThreadStore(T)
		.getState()
		.patchLocal({
			agentStatus: "ready",
			thread,
			orb: fullOrb,
		} as unknown as Partial<ThreadViewState>);
	return render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<InfoLayers resetKey="t" label="信息" compact={false}>
				<LinkedReposSection threadId={T} />
			</InfoLayers>
		</QueryClientProvider>,
	);
}

beforeEach(() => {
	i18n.changeLanguage("zh-CN");
	resetThreadStores();
	uiStore.setState({ collapsedCards: {} });
	mountStatus = 202;
});

afterEach(() => vi.unstubAllGlobals());

const expand = async () =>
	fireEvent.click(
		await screen.findByRole("button", { name: /^(关联仓库|core)/ }),
	);

describe("LinkedReposSection 中途挂载", () => {
	it("只列没挂的可用关联，选中即请求挂载并收起列表", async () => {
		setup({ kind: "orb" }, [
			{
				projectId: "prj_core",
				projectName: "core project",
				mountName: "core",
				state: "ready",
			},
		]);
		await expand();
		const picker = await screen.findByTestId("linked-mount");
		const options = within(picker).getAllByRole("button");
		expect(options.map((b) => b.textContent)).toEqual(["docsdocs project"]);
		fireEvent.click(options[0] as HTMLElement);
		await waitFor(() =>
			expect(posts).toEqual([
				{
					path: `/api/v1/threads/${T}/linked-repos`,
					body: { projectId: "prj_docs" },
				},
			]),
		);
	});

	it("只有一个且没有别的可挂：名字和状态直接写在行上，点不开；失败了能点开看原因", async () => {
		const one = (over: Partial<Schemas["LinkedRepo"]>) =>
			setup({ kind: "orb", box: true }, [
				{
					projectId: "prj_core",
					projectName: "core project",
					mountName: "core",
					state: "ready",
					...over,
				},
			]);
		const { unmount } = one({});
		expect(screen.getByTestId("info-linked-repos")).toHaveTextContent(
			"core就绪",
		);
		expect(screen.queryByRole("button")).toBeNull();
		unmount();
		one({ state: "failed", error: "repository not found" });
		await expand();
		expect(screen.getByText(/repository not found/)).toBeVisible();
	});

	it("挂了两个以上：可挂的收在右上角「挂载」里", async () => {
		setup({ kind: "orb" }, [
			{
				projectId: "prj_core",
				projectName: "core project",
				mountName: "core",
				state: "ready",
			},
			{
				projectId: "prj_x",
				projectName: "x project",
				mountName: "x",
				state: "ready",
			},
		]);
		fireEvent.click(await screen.findByRole("button", { name: /^关联仓库/ }));
		const plus = await screen.findByRole("button", { name: "挂载" });
		expect(screen.queryByTestId("linked-mount")).toBeNull();
		fireEvent.click(plus);
		expect(screen.getByTestId("linked-mount")).toBeVisible();
	});

	it("没有挂载时也渲染（可挂）；服务端拒绝时显示原因，列表保留", async () => {
		mountStatus = 409;
		setup({ kind: "orb" });
		await expand();
		const picker = await screen.findByTestId("linked-mount");
		expect(within(picker).getAllByRole("button")).toHaveLength(2);
		fireEvent.click(within(picker).getByRole("button", { name: /core/ }));
		expect(
			await within(picker).findByText(/already mounts 8 linked repositories/),
		).toBeInTheDocument();
		expect(screen.getByTestId("linked-mount")).toBeInTheDocument();
	});

	it("Runner 与 box 上的线程不能挂载：没有挂载时整行不渲染，也不查关联", async () => {
		for (const orb of [
			{ kind: "runner" },
			{ kind: "orb", box: true },
		] as Partial<Orb>[]) {
			const { container, unmount } = setup(orb);
			expect(container.querySelector(".rail-under")).toBeEmptyDOMElement();
			expect(vi.mocked(fetch)).not.toHaveBeenCalled();
			unmount();
			resetThreadStores();
		}
	});
});
