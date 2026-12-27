/**
 * 仓库子页（M24 阶段 ②）：对 mock 后端渲染。提交页宽屏左列表右详情、窄屏只有详情；详情里展开文件出 diff；
 * 分支页带「默认」；文件页列目录、文件用只读的 FileViewer；改 ref 写进 `?ref=`；镜像不可读时只有一条说明。
 * Git LFS：能预览的带说明、超过预览上限的只能下载（download=1）、取对象失败的有原因与重试。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { projects } from "../../../mock/fixtures";
import { MockServer } from "../../../mock/server";
import { Where } from "../projects-test-kit";
import { BranchesPage } from "./BranchesPage";
import { commitHeading, splitTrailers } from "./CommitLead";
import { CommitsPage } from "./CommitsPage";
import { FilesPage } from "./FilesPage";
import { barMax, TagsPage } from "./TagsPage";

const download = vi.hoisted(() => vi.fn());
vi.mock("../../../lib/artifacts/download", () => ({ downloadUrl: download }));

const ORYN = projects[0]?.id ?? "";
const CORE = projects[1]?.id ?? "";

let server: MockServer;
/** 发给 mock 后端的请求地址 */
let urls: URL[];

beforeEach(() => {
	window.innerWidth = 1280;
	// 连成一页的改动按可见高度挂行，jsdom 里没有高度
	vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(600);
	server = new MockServer();
	urls = [];
	download.mockReset();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			urls.push(new URL(req.url));
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	window.innerWidth = 1024;
});

function mount(path: string) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route
						path="/projects/:projectId/commits"
						element={<CommitsPage />}
					/>
					<Route
						path="/projects/:projectId/commits/:sha"
						element={<CommitsPage />}
					/>
					<Route
						path="/projects/:projectId/branches"
						element={<BranchesPage />}
					/>
					<Route path="/projects/:projectId/tags" element={<TagsPage />} />
					<Route path="/projects/:projectId/files/*" element={<FilesPage />} />
				</Routes>
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** mock 仓库基线上的提交（新到旧）。 */
async function mainCommits(): Promise<{ sha: string; subject: string }[]> {
	const res = await server.handleFetch(
		new Request(
			new URL(`/api/v1/projects/${ORYN}/repo/commits`, location.origin),
		),
	);
	const body: { commits: { sha: string; subject: string }[] } =
		await res?.json();
	return body.commits;
}

it("只拿走说明末尾的署名行，正文里的同样写法不动", () => {
	const text = "格式：\n```\nCo-authored-by: 示例\n```\n改完了";
	expect(
		splitTrailers(
			`${text}\n\nCo-authored-by: A <a@x>\nSigned-off-by: B <b@x>\n`,
		),
	).toEqual({ text, people: ["A <a@x>", "B <b@x>"] });
});

describe("提交子页", () => {
	it("宽屏：列表与详情同时在，选中的行高亮", async () => {
		const [head] = await mainCommits();
		mount(`/projects/${ORYN}/commits/${head?.sha}`);
		const detail = await screen.findByTestId("repo-commit-detail");
		expect(
			await within(detail).findByRole("heading", { name: head?.subject }),
		).toBeInTheDocument();
		const list = await screen.findByTestId("repo-commit-list");
		expect(within(list).getAllByTestId("repo-commit-row")).toHaveLength(7);
		expect(
			within(list).getByRole("link", { current: "page" }),
		).toHaveTextContent(head?.subject ?? "");
		expect(
			within(detail).queryByRole("button", { name: "返回" }),
		).not.toBeInTheDocument();
	});

	it("?path= 只列改过它的提交，去掉后回到全部", async () => {
		mount(`/projects/${ORYN}/commits?ref=main&path=README.md`);
		const some = await screen.findAllByTestId("repo-commit-row");
		expect(some.length).toBeLessThan((await mainCommits()).length);
		fireEvent.click(screen.getByRole("button", { name: "看全部提交" }));
		await waitFor(() =>
			expect(screen.getAllByTestId("repo-commit-row").length).toBeGreaterThan(
				some.length,
			),
		);
	});

	it("宽屏没选提交时右侧是最新一条；点行进详情，链接保留 ?ref=", async () => {
		mount(`/projects/${ORYN}/commits?ref=feature%2Frepo-browser`);
		const rows = await screen.findAllByTestId("repo-commit-row");
		expect(rows).toHaveLength(8);
		expect(
			within(rows[0] as HTMLElement).getByRole("link", { current: "page" }),
		).toBeInTheDocument();
		expect(await screen.findByTestId("repo-commit-detail")).toBeInTheDocument();
		const first = rows[1] as HTMLElement;
		fireEvent.click(within(first).getAllByRole("link")[0] as HTMLElement);
		await waitFor(() =>
			expect(screen.getByTestId("where").textContent).toBe(
				`/projects/${ORYN}/commits/${first.dataset.sha}?ref=feature%2Frepo-browser`,
			),
		);
		expect(await screen.findByTestId("repo-commit-detail")).toBeInTheDocument();
	});

	it("有 role 的提交写 role 的名字并链到线程；只看这个 role 时列表与地址都跟着变", async () => {
		mount(`/projects/${ORYN}/commits`);
		const all = await screen.findAllByTestId("repo-commit-row");
		const mine = all.filter((r) =>
			within(r).queryByRole("link", { name: "思考" }),
		);
		expect(mine.length).toBeGreaterThan(0);
		expect(mine.length).toBeLessThan(all.length);
		expect(
			within(mine[0] as HTMLElement)
				.getByRole("link", { name: "思考" })
				.getAttribute("href"),
		).toMatch(/^\/t\/T-/);
		fireEvent.click(await screen.findByRole("button", { name: "只看 思考" }));
		await waitFor(() =>
			expect(screen.getAllByTestId("repo-commit-row")).toHaveLength(
				mine.length,
			),
		);
		expect(screen.getByTestId("where").textContent).toBe(
			`/projects/${ORYN}/commits?who=role%3Aslow`,
		);
	});

	it("搜索：找不到时说没有找到", async () => {
		mount(`/projects/${ORYN}/commits`);
		await screen.findAllByTestId("repo-commit-row");
		fireEvent.change(screen.getByTestId("repo-find"), {
			target: { value: "zzz-nothing" },
		});
		expect(await screen.findByText("没有找到")).toBeInTheDocument();
	});

	it("窄屏只有详情，页头的「提交」回到列表", async () => {
		window.innerWidth = 390;
		const [head] = await mainCommits();
		mount(`/projects/${ORYN}/commits/${head?.sha}`);
		const detail = await screen.findByTestId("repo-commit-detail");
		expect(screen.queryByTestId("repo-commit-list")).not.toBeInTheDocument();
		expect(detail).toBeInTheDocument();
		fireEvent.click(screen.getByRole("link", { name: "提交" }));
		await waitFor(() =>
			expect(screen.getByTestId("where").textContent).toBe(
				`/projects/${ORYN}/commits`,
			),
		);
		expect(await screen.findByTestId("repo-commit-list")).toBeInTheDocument();
		expect(screen.queryByTestId("repo-commit-detail")).not.toBeInTheDocument();
	});

	it("详情：正文、关联线程、父提交；文件默认展开出 diff，点标题收起", async () => {
		const commits = await mainCommits();
		const at = commits.findIndex(
			(x) => x.subject === "lib: greet world when the name is empty",
		);
		const c = commits[at];
		mount(`/projects/${ORYN}/commits/${c?.sha}`);
		const detail = await screen.findByTestId("repo-commit-detail");
		expect(
			await within(detail).findByText(/顺手 trim 掉首尾空白/),
		).toBeInTheDocument();
		expect(within(detail).getByTestId("repo-commit-thread")).toHaveAttribute(
			"title",
			"由该线程推送",
		);
		const parent = commits[at + 1];
		expect(
			within(detail).getByRole("link", { name: parent?.sha.slice(0, 7) }),
		).toHaveAttribute("href", `/projects/${ORYN}/commits/${parent?.sha}`);
		await waitFor(() =>
			expect(detail.querySelector("[data-row]")).not.toBeNull(),
		);
		fireEvent.click(
			within(detail).getByRole("button", { expanded: true }) as HTMLElement,
		);
		expect(detail.querySelector("[data-row]")).toBeNull();
	});

	it("右边写的是谁做的，和左边列表选中的那行一致", async () => {
		mount(`/projects/${ORYN}/commits`);
		const rows = await screen.findAllByTestId("repo-commit-row");
		const row = rows.find((x) =>
			within(x).queryByRole("link", { name: "思考" }),
		) as HTMLElement;
		fireEvent.click(within(row).getAllByRole("link")[0] as HTMLElement);
		await waitFor(() =>
			expect(screen.getByTestId("repo-commit-who")).toHaveTextContent("思考"),
		);
	});

	it("没有改动文件的提交：标题照常在，写明没有改动", async () => {
		const [head] = await mainCommits();
		const handle = server.handleFetch.bind(server);
		vi.spyOn(server, "handleFetch").mockImplementation(async (req) => {
			const res = await handle(req);
			if (!res || !new URL(req.url).pathname.endsWith(`/commits/${head?.sha}`))
				return res;
			return Response.json({
				...(await res.json()),
				files: [],
				additions: 0,
				deletions: 0,
			});
		});
		mount(`/projects/${ORYN}/commits/${head?.sha}`);
		expect(await screen.findByText("没有改动文件")).toBeInTheDocument();
		expect(
			screen.getByRole("heading", { name: head?.subject }),
		).toBeInTheDocument();
	});

	it("ref 选择写进 ?ref=", async () => {
		mount(`/projects/${ORYN}/commits`);
		fireEvent.click(await screen.findByTestId("repo-ref-picker"));
		fireEvent.click(await screen.findByRole("menuitem", { name: /标签/ }));
		fireEvent.click(
			await screen.findByRole("menuitemradio", { name: "v0.1.0" }),
		);
		await waitFor(() =>
			expect(screen.getByTestId("where").textContent).toBe(
				`/projects/${ORYN}/commits?ref=v0.1.0`,
			),
		);
		expect(await screen.findAllByTestId("repo-commit-row")).toHaveLength(6);
	});
});

describe("版本横条的满格", () => {
	it.each([
		["相差不到两倍时等比到最大", [200, 126, 2], 200],
		["特别大的一版封顶，第二名占八成", [1148, 129, 3], 161.25],
		["只有一版", [5], 5],
		["都没有提交", [0, 0], 1],
	])("%s", (_, counts, want) => {
		expect(barMax(counts)).toBe(want);
	});
});

describe("提交详情的标题", () => {
	it.each([
		[
			"Merge pull request #604 from acme/switch",
			"feat(web): 💄 开关换成宽滑块",
			{ title: "开关换成宽滑块", pull: 604, body: "" },
		],
		[
			"merge(web): 🔀 提问卡点得到 (#601)",
			"fix(web): 🐛 提问卡点得到\n\n补一句",
			{ title: "提问卡点得到", pull: 601, body: "补一句" },
		],
		[
			"Merge pull request #9 from acme/x",
			"",
			{ title: "Merge pull request #9 from acme/x", pull: 9, body: "" },
		],
		["lib: greet", "顺手 trim", { title: "lib: greet", body: "顺手 trim" }],
	])("%s", (subject, body, want) => {
		expect(commitHeading(subject, body)).toEqual(want);
	});
});

describe("分支与标签子页", () => {
	it("分支：默认分支第一并带「默认」，文件入口带 ?ref=", async () => {
		mount(`/projects/${ORYN}/branches`);
		const rows = await screen.findAllByTestId("repo-branch");
		expect(rows.map((r) => r.dataset.ref)).toEqual([
			"main",
			"feature/repo-browser",
		]);
		expect(
			within(rows[0] as HTMLElement).getByText("默认"),
		).toBeInTheDocument();
		expect(
			within(rows[1] as HTMLElement).queryByText("默认"),
		).not.toBeInTheDocument();
		expect(
			within(rows[1] as HTMLElement).getByRole("link", {
				name: "feature/repo-browser 的文件",
			}),
		).toHaveAttribute(
			"href",
			`/projects/${ORYN}/files?ref=feature%2Frepo-browser`,
		);
		expect(
			within(screen.getByTestId("repo-nav")).getByRole("link", {
				name: /^分支/,
				current: "page",
			}),
		).toBeInTheDocument();
	});

	it("分支：卡上写检查、领先落后与 PR；?show= 只看一类", async () => {
		mount(`/projects/${ORYN}/branches?show=open`);
		const card = await screen.findByTestId("repo-branch");
		expect(card.dataset.ref).toBe("feature/repo-browser");
		expect(within(card).getByText("检查中 4/7")).toBeInTheDocument();
		expect(
			within(card).getByRole("img", { name: /^比 main 多 1 个、/ }),
		).toBeInTheDocument();
		expect(within(card).getByRole("link", { name: "#12" })).toHaveAttribute(
			"target",
			"_blank",
		);
		fireEvent.click(screen.getByRole("button", { name: "已结束" }));
		expect(await screen.findByText("没有找到")).toBeInTheDocument();
		expect(screen.queryByTestId("repo-branch")).not.toBeInTheDocument();
	});

	it("标签：默认打开最近一版，左边另有还没发布的", async () => {
		mount(`/projects/${ORYN}/tags`);
		const list = await screen.findByTestId("repo-versions");
		expect(
			within(list)
				.getAllByRole("button")
				.map((b) => b.dataset.version),
		).toEqual(["HEAD", "v0.1.0"]);
		const detail = await screen.findByTestId("repo-version");
		expect(
			within(detail).getByRole("heading", { name: "v0.1.0" }),
		).toBeInTheDocument();
		expect(
			within(detail).getByRole("link", { name: "看文件" }),
		).toHaveAttribute("href", `/projects/${ORYN}/files?ref=v0.1.0`);
		fireEvent.click(
			await within(detail).findByRole("button", { name: "发布说明" }),
		);
		expect(
			await within(detail).findByText("能跟人打招呼了"),
		).toBeInTheDocument();
		fireEvent.click(within(list).getByRole("button", { name: /未发布/ }));
		expect(await screen.findByText("v0.1.0 之后")).toBeInTheDocument();
	});

	it("标签：窄屏先是列表，点开是详情，返回回到列表", async () => {
		window.innerWidth = 390;
		mount(`/projects/${ORYN}/tags`);
		const list = await screen.findByTestId("repo-versions");
		expect(screen.queryByTestId("repo-version")).not.toBeInTheDocument();
		fireEvent.click(within(list).getByRole("button", { name: /v0.1.0/ }));
		const detail = await screen.findByTestId("repo-version");
		expect(screen.queryByTestId("repo-versions")).not.toBeInTheDocument();
		fireEvent.click(within(detail).getByRole("button", { name: "返回" }));
		expect(await screen.findByTestId("repo-versions")).toBeInTheDocument();
	});

	it("镜像不可读时只有一条说明", async () => {
		mount(`/projects/${CORE}/branches`);
		expect(await screen.findByTestId("repo-unavailable")).toHaveTextContent(
			"凭据被拒绝",
		);
		expect(screen.queryByTestId("repo-nav")).not.toBeInTheDocument();
	});
});

describe("文件子页", () => {
	it("目录：列出子项，路径导航各段可点", async () => {
		mount(`/projects/${ORYN}/files/docs?ref=main`);
		const entries = await screen.findAllByTestId("repo-entry");
		expect(entries.map((e) => e.dataset.path)).toContain("docs/guide.md");
		const nav = screen.getByTestId("repo-path");
		expect(within(nav).getByRole("link", { name: "Oryn" })).toHaveAttribute(
			"href",
			`/projects/${ORYN}/files?ref=main`,
		);
		expect(
			within(nav).getByRole("link", { name: "docs", current: "page" }),
		).toBeInTheDocument();
	});

	it("根目录没有路径导航，表头是最近一次提交，下面接着 README", async () => {
		mount(`/projects/${ORYN}/files`);
		expect(await screen.findByTestId("repo-head-commit")).toBeInTheDocument();
		expect(await screen.findByTestId("project-readme")).toBeInTheDocument();
		expect(screen.queryByTestId("repo-path")).not.toBeInTheDocument();
		expect(screen.queryByRole("tree")).not.toBeInTheDocument();
	});

	it("打开文件才出现文件树，各级目录已展开；在树里点别的文件就换过去", async () => {
		mount(`/projects/${ORYN}/files/docs/guide.md?ref=main`);
		const tree = await screen.findByRole("tree");
		expect(
			await within(tree).findByRole("treeitem", { name: /guide\.md/ }),
		).toHaveAttribute("aria-selected", "true");
		fireEvent.click(within(tree).getByRole("treeitem", { name: /README\.md/ }));
		await waitFor(() =>
			expect(screen.getByTestId("where").textContent).toBe(
				`/projects/${ORYN}/files/README.md?ref=main`,
			),
		);
	});

	it("历史：列出改过这个文件的提交，行链接带着路径", async () => {
		mount(`/projects/${ORYN}/files/README.md?ref=main`);
		fireEvent.click(await screen.findByRole("button", { name: "历史" }));
		const rows = await screen.findAllByTestId("repo-commit-row");
		expect(screen.getByTestId("where").textContent).toContain("view=history");
		expect(rows.length).toBeLessThan((await mainCommits()).length);
		expect(
			within(rows[0] as HTMLElement).getAllByRole("link")[0],
		).toHaveAttribute(
			"href",
			`/projects/${ORYN}/commits/${rows[0]?.dataset.sha}?ref=main&path=README.md`,
		);
	});

	it("找文件：按名字在整个仓库里找，回车打开第一个", async () => {
		mount(`/projects/${ORYN}/files`);
		const input = await screen.findByTestId("repo-find");
		fireEvent.change(input, { target: { value: "guide" } });
		const hits = await screen.findByTestId("repo-file-hits");
		expect(within(hits).getAllByRole("link")[0]).toHaveAttribute(
			"href",
			`/projects/${ORYN}/files/docs/guide.md?ref=main`,
		);
		fireEvent.keyDown(input, { key: "Enter" });
		await waitFor(() =>
			expect(screen.getByTestId("where").textContent).toBe(
				`/projects/${ORYN}/files/docs/guide.md?ref=main`,
			),
		);
		expect(input).toHaveValue("");
	});

	it("这个版本里没有的路径：说明并能回到根目录", async () => {
		mount(`/projects/${ORYN}/files/nope/gone.go?ref=main`);
		expect(await screen.findByText("这个版本里没有它")).toBeInTheDocument();
		expect(screen.getByRole("link", { name: "回到根目录" })).toHaveAttribute(
			"href",
			`/projects/${ORYN}/files?ref=main`,
		);
	});

	it("文件：只读的 FileViewer，没有保存按钮；Markdown 的相对链接与图片按文件所在目录解析", async () => {
		mount(`/projects/${ORYN}/files/README.md`);
		const viewer = await screen.findByTestId("file-viewer");
		expect(await within(viewer).findByText("README.md")).toBeInTheDocument();
		expect(
			within(viewer).queryByRole("button", { name: /保存/ }),
		).not.toBeInTheDocument();
		expect(
			await within(viewer).findByRole("link", { name: "指南" }),
		).toHaveAttribute("href", `/projects/${ORYN}/files/docs/guide.md?ref=main`);
		expect(within(viewer).getByRole("img", { name: "架构图" })).toHaveAttribute(
			"src",
			`/api/v1/projects/${ORYN}/repo/blob?ref=main&path=docs%2Fdiagram.svg`,
		);
	});

	it("改 ref 留在同一路径", async () => {
		mount(`/projects/${ORYN}/files/src`);
		await screen.findAllByTestId("repo-entry");
		fireEvent.click(screen.getByTestId("repo-ref-picker"));
		fireEvent.click(await screen.findByRole("menuitem", { name: /分支/ }));
		fireEvent.click(
			await screen.findByRole("menuitemradio", {
				name: "feature/repo-browser",
			}),
		);
		await waitFor(() =>
			expect(screen.getByTestId("where").textContent).toBe(
				`/projects/${ORYN}/files/src?ref=feature%2Frepo-browser`,
			),
		);
	});
});

describe("文件子页 · Git LFS", () => {
	it("目录：docs 下有 media，media 里的 LFS 文件带「LFS」徽标", async () => {
		mount(`/projects/${ORYN}/files/docs`);
		const entries = await screen.findAllByTestId("repo-entry");
		expect(entries.map((e) => e.dataset.path)).toContain("docs/media");
		cleanup();
		mount(`/projects/${ORYN}/files/docs/media`);
		const media = await screen.findAllByTestId("repo-entry");
		expect(media.map((e) => e.dataset.path)).toEqual([
			"docs/media/banner.svg",
			"docs/media/missing.psd",
			"docs/media/walkthrough.mp4",
		]);
		for (const e of media)
			expect(within(e).getByTitle("由 Git LFS 存储")).toHaveTextContent("LFS");
	});

	it("能预览的 LFS 文件：上方写明由 Git LFS 存储，下面照常预览", async () => {
		mount(`/projects/${ORYN}/files/docs/media/banner.svg`);
		expect(await screen.findByTestId("repo-lfs-note")).toHaveTextContent(
			/由 Git LFS 存储 · \d/,
		);
		expect(screen.getByTestId("file-viewer")).toBeInTheDocument();
	});

	it("超过预览上限：只有下载按钮，地址带 download=1", async () => {
		mount(`/projects/${ORYN}/files/docs/media/walkthrough.mp4`);
		const large = await screen.findByTestId("repo-lfs-large");
		expect(large).toHaveTextContent("文件过大，不在浏览器中预览");
		expect(screen.queryByTestId("file-viewer")).not.toBeInTheDocument();
		fireEvent.click(within(large).getByRole("button", { name: /下载（/ }));
		expect(download).toHaveBeenCalledTimes(1);
		expect(download.mock.calls[0]?.[0]).toMatch(/download=1$/);
		expect(download.mock.calls[0]?.[1]).toBe("walkthrough.mp4");
	});

	it("取对象失败：写原因，重试会重新请求目录树", async () => {
		mount(`/projects/${ORYN}/files/docs/media/missing.psd`);
		const failed = await screen.findByTestId("repo-lfs-error");
		expect(failed).toHaveTextContent("找不到这个 LFS 对象");
		expect(screen.queryByTestId("file-viewer")).not.toBeInTheDocument();
		const trees = () =>
			urls.filter((u) => u.pathname.endsWith("/repo/tree")).length;
		const before = trees();
		fireEvent.click(within(failed).getByRole("button", { name: "重试" }));
		await waitFor(() => expect(trees()).toBe(before + 1));
	});
});
