/**
 * ArtifactViewer：顶栏、观看登记、被拦截跳转的提示条、各空态与「在浏览器中打开」；Office 编辑按钮的显示条件、
 * 进入编辑器与「正在编辑器中编辑」提示条。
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
import { type ReactNode, useState } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import i18n from "../../i18n";
import { realtime } from "../../realtime/socket";
import { ArtifactViewer, safeBlockedUrl } from "./ArtifactViewer";
import { resetUnsentCommentsForTest } from "./unsent-comments";

const ID = "art_01JDNAWEB0000000000000000A";
const FRAME_URL = "https://a-abcdefghijklmnopqrstuvwxyz.example.test/";
const NOW = Date.now();

/** 带 `?v=1` 的整页查看器；`reopen` 相当于再次打开同一地址。 */
let reopen: () => void;
function Reopenable() {
	const [n, setN] = useState(0);
	reopen = () => setN((v) => v + 1);
	return (
		<ArtifactViewer
			artifactId={ID}
			variant="page"
			initialVersion={1}
			openedKey={String(n)}
		/>
	);
}

function artifact(
	patch: Partial<Schemas["Artifact"]> = {},
): Schemas["Artifact"] {
	return {
		id: ID,
		origin: "agent",
		kind: "web",
		title: "本周习惯打卡",
		version: 3,
		size: 100,
		pages: 1,
		createdAt: NOW - 60_000,
		updatedAt: NOW - 1000,
		...patch,
	};
}

let detail: Response | (() => Response);
let opened: string[];
// 能力里的 `office.edit`（配置了 Office 引擎）
let officeEdit: boolean;
// 提交评论时 POST 的锚点
let postedAnchors: { path: string; version?: number }[];

let client: QueryClient;

function wrap(node: ReactNode) {
	client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter>{node}</MemoryRouter>
		</QueryClientProvider>,
	);
}

beforeEach(() => {
	opened = [];
	postedAnchors = [];
	officeEdit = false;
	detail = () =>
		Response.json({
			artifact: artifact(),
			version: 3,
			head: 3,
			files: [],
			capabilities: [],
			threads: [],
		});
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			const path = new URL(req.url).pathname;
			if (path === `/api/v1/artifacts/${ID}` && req.method === "GET")
				return typeof detail === "function" ? detail() : detail;
			if (path === `/api/v1/artifacts/${ID}/design` && req.method === "GET")
				return Response.json({ design: false, autoNotes: true });
			if (path === `/api/v1/artifacts/${ID}/canvas` && req.method === "GET")
				return Response.json({
					version: 3,
					seq: 0,
					doc: {
						format: 2,
						design: { engine: 1, start: null },
						canvases: [{ id: "c1", name: "首页" }],
						pages: [
							{
								id: "p1",
								canvas: "c1",
								name: "登录",
								file: "dist/login.html",
								source: "src/frames/login.tsx",
								x: 0,
								y: 0,
								width: 390,
								height: 844,
							},
						],
						notes: [],
					},
				});
			if (path === `/api/v1/artifacts/${ID}/frames`)
				return Response.json(
					{ url: FRAME_URL, token: "t".repeat(26) },
					{ status: 201 },
				);
			if (path === `/api/v1/artifacts/${ID}/open-link`)
				return Response.json({ url: "https://a-top.example.test/" });
			if (path === `/api/v1/artifacts/${ID}/restore`)
				return Response.json(artifact());
			if (path === "/api/v1/artifacts/capabilities")
				return Response.json({
					frames: "host",
					render: false,
					sample: false,
					office: { edit: officeEdit, convert: officeEdit },
				});
			if (path === `/api/v1/artifacts/${ID}/office-sessions`)
				return Response.json(
					{
						sessionId: "aos_01JDNAWEB0000000000000000A",
						actionUrl:
							"https://office.example.test/browser/x/cool.html?WOPISrc=w",
						accessToken: "k".repeat(43),
						accessTokenTtl: NOW + 3_600_000,
					},
					{ status: 201 },
				);
			if (
				path === `/api/v1/artifacts/${ID}/comments` &&
				req.method === "POST"
			) {
				const sent: { anchor: { path: string } } = await req.json();
				postedAnchors.push(sent.anchor);
				return new Response(null, { status: 500 });
			}
			return new Response(null, { status: 204 });
		}),
	);
	vi.spyOn(window, "open").mockImplementation((url) => {
		opened.push(String(url));
		return null;
	});
});

afterEach(() => {
	resetUnsentCommentsForTest();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("ArtifactViewer", () => {
	describe("帧内跳到子页后的整页评论（WR1-08）", () => {
		// 挂载网页 artifact、进入评论模式；返回以帧的身份发消息的函数
		async function mountInComment() {
			const view = wrap(<ArtifactViewer artifactId={ID} variant="page" />);
			const frame = (await screen.findByTestId(
				"artifact-frame",
			)) as HTMLIFrameElement;
			await act(async () => {});
			const post = vi.fn();
			vi.spyOn(frame.contentWindow as Window, "postMessage").mockImplementation(
				post,
			);
			act(() => {
				frame.dispatchEvent(new Event("load"));
			});
			const channel = String(
				(
					post.mock.calls.map((c) => c[0]) as {
						kind: string;
						channel: string;
					}[]
				).find((m) => m.kind === "hello")?.channel,
			);
			fireEvent.click(screen.getByTestId("artifact-mode-comment"));
			const fromPage = (data: Record<string, unknown>) =>
				act(() => {
					window.dispatchEvent(
						new MessageEvent("message", {
							data: { v: 1, channel, ...data },
							source: frame.contentWindow,
						}),
					);
				});
			return { frame, fromPage, unmount: view.unmount };
		}

		// 在弹出的评论框里写一句并提交，返回 POST 的锚点路径
		async function submitComment(): Promise<string | undefined> {
			const box = await screen.findByTestId("comment-box");
			fireEvent.change(within(box).getByRole("textbox"), {
				target: { value: "这里" },
			});
			fireEvent.click(within(box).getByTestId("comment-submit"));
			await waitFor(() => expect(postedAnchors.length).toBeGreaterThan(0));
			return postedAnchors.at(-1)?.path;
		}

		it("评论写到一半退出评论模式：文字转到没发出的评论里；没写字的不留", async () => {
			const { fromPage } = await mountInComment();
			const open = () =>
				fromPage({ kind: "select", selection: null, at: { x: 10, y: 10 } });
			open();
			await screen.findByTestId("comment-box");
			fireEvent.click(screen.getByTestId("artifact-mode-comment"));
			expect(screen.queryByTestId("comment-box")).toBeNull();
			expect(screen.queryByTestId("comments-unsent")).toBeNull();

			fireEvent.click(screen.getByTestId("artifact-mode-comment"));
			open();
			fireEvent.change(
				within(await screen.findByTestId("comment-box")).getByRole("textbox"),
				{ target: { value: "写了一半的评论" } },
			);
			fireEvent.click(screen.getByTestId("artifact-mode-comment"));
			expect(screen.queryByTestId("comment-box")).toBeNull();
			expect(await screen.findByTestId("comments-unsent")).toHaveTextContent(
				"写了一半的评论",
			);
		});

		describe("写到一半，评论框跟着收起", () => {
			const li = {
				path: "index.html",
				src: 40,
				tag: "li",
				text: "第一条",
				textOnly: true,
				version: 3,
				style: {
					color: "#18181b",
					"background-color": "#00000000",
					"font-size": "28px",
					"font-weight": "700",
					"text-align": "left",
					padding: "0px",
					"border-radius": "0px",
				},
			};
			const field = async () =>
				within(await screen.findByTestId("comment-box")).getByRole("textbox");
			/** 对着第一条写了半句。 */
			async function writing() {
				const versions = [3, 2, 1].map((version) => ({
					version,
					createdAt: NOW - 60_000,
					author: "user",
					size: 10,
				}));
				const base = vi.mocked(fetch).getMockImplementation();
				vi.stubGlobal(
					"fetch",
					vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
						const url = input instanceof Request ? input.url : String(input);
						return url.includes("/versions")
							? Response.json({ versions })
							: (base?.(input, init) as Promise<Response>);
					}),
				);
				const opened = await mountInComment();
				opened.fromPage({ kind: "select", selection: li, at: { x: 9, y: 9 } });
				fireEvent.change(await field(), { target: { value: "写了一半" } });
				return opened;
			}

			it("去看旧版本：字列在外面；回到最新版本时框还对着原来的元素，接着写", async () => {
				await writing();
				fireEvent.click(screen.getByTestId("artifact-version"));
				await waitFor(() =>
					expect(
						document.querySelector('button[data-version="1"]'),
					).toBeTruthy(),
				);
				fireEvent.click(
					document.querySelector('button[data-version="1"]') as HTMLElement,
				);
				await screen.findByTestId("artifact-pinned");
				expect(screen.queryByTestId("comment-box")).toBeNull();
				expect(screen.getByTestId("comments-unsent")).toHaveTextContent(
					"写了一半",
				);
				fireEvent.click(screen.getByRole("button", { name: "回到最新" }));
				expect(await field()).toHaveValue("写了一半");
				expect(screen.queryByTestId("comments-unsent")).toBeNull();
				fireEvent.change(await field(), {
					target: { value: "写了一半，写完" },
				});
				fireEvent.click(screen.getByTestId("comment-submit"));
				await waitFor(() => expect(postedAnchors).toHaveLength(1));
				expect(postedAnchors[0]).toMatchObject({
					path: "index.html",
					version: 3,
					offset: 40,
					tag: "li",
				});
			});

			it("退出再进评论模式：接着写；这时点别的元素，原来的字不会写到它上面", async () => {
				const { fromPage } = await writing();
				fireEvent.click(screen.getByTestId("artifact-mode-comment"));
				fireEvent.click(screen.getByTestId("artifact-mode-comment"));
				expect(await field()).toHaveValue("写了一半");
				fromPage({
					kind: "select",
					selection: { ...li, src: 80, text: "第二条" },
					at: { x: 20, y: 20 },
				});
				expect(await field()).toHaveValue("");
				expect(screen.getByTestId("comments-unsent")).toHaveTextContent(
					"写了一半",
				);
			});

			it("查看器卸载（关面板、换 artifact、换页）再打开：字还在，进评论模式接着写", async () => {
				const view = await writing();
				view.unmount();
				wrap(<ArtifactViewer artifactId={ID} variant="panel" />);
				expect(await screen.findByTestId("comments-unsent")).toHaveTextContent(
					"写了一半",
				);
				fireEvent.click(await screen.findByTestId("artifact-mode-comment"));
				expect(await field()).toHaveValue("写了一半");
				expect(screen.queryByTestId("comments-unsent")).toBeNull();
			});

			it("后台重取失败：查看器照常显示，写着的评论不动", async () => {
				await writing();
				const box = await field();
				detail = () => new Response(null, { status: 502 });
				await act(() => client.invalidateQueries());
				expect(await screen.findByTestId("artifact-stale")).toBeVisible();
				expect(await field()).toBe(box);
				expect(box).toHaveValue("写了一半");
				expect(screen.getByTestId("artifact-frame")).toBeVisible();
			});

			it("artifact 在别处被删掉：字还能复制", async () => {
				await writing();
				detail = () =>
					Response.json({
						artifact: artifact({ deletedAt: NOW }),
						version: 3,
						head: 3,
						files: [],
						capabilities: [],
						threads: [],
					});
				await act(() => client.invalidateQueries());
				expect(await screen.findByTestId("comments-unsent")).toHaveTextContent(
					"写了一半",
				);
				expect(screen.queryByTestId("comment-box")).toBeNull();
			});
		});

		it("进入子页后直接点空白处：整页锚点的 path 是运行时报来的子页", async () => {
			const { fromPage } = await mountInComment();
			fromPage({
				kind: "select",
				selection: null,
				at: { x: 10, y: 10 },
				path: "sub.html",
			});
			expect(await submitComment()).toBe("sub.html");
		});

		it("先在子页选过元素、再回到入口点空白处：整页锚点不沿用子页路径", async () => {
			const { frame, fromPage } = await mountInComment();
			fromPage({
				kind: "select",
				selection: {
					path: "sub.html",
					src: 12,
					tag: "h1",
					text: "子页标题",
					textOnly: true,
					style: {
						color: "#18181b",
						"background-color": "#00000000",
						"font-size": "28px",
						"font-weight": "700",
						"text-align": "left",
						padding: "0px",
						"border-radius": "0px",
					},
				},
				at: { x: 5, y: 5 },
			});
			// 帧内跳回 index.html（iframe 重新 load），关掉评论框后点空白处
			fireEvent.keyDown(
				within(await screen.findByTestId("comment-box")).getByRole("textbox"),
				{ key: "Escape" },
			);
			act(() => {
				frame.dispatchEvent(new Event("load"));
			});
			fromPage({
				kind: "select",
				selection: null,
				at: { x: 10, y: 10 },
				path: "index.html",
			});
			expect(await submitComment()).toBe("index.html");
		});

		it("文档已有更新的版本、页面还没换：评论记在显示着的那一版上", async () => {
			detail = () =>
				Response.json({
					artifact: artifact({ type: "document" }),
					version: 3,
					head: 3,
					threads: [],
				});
			const { fromPage } = await mountInComment();
			fromPage({ kind: "ready", params: {}, path: "document.md", version: 2 });
			fromPage({
				kind: "anchor-pick",
				anchor: {
					page: null,
					x: null,
					y: null,
					range: null,
					block: 1,
					text: "这一段",
				},
				at: { x: 10, y: 10 },
			});
			await submitComment();
			expect(postedAnchors[0]?.version).toBe(2);
		});
	});

	it("顶栏显示标题与版本胶囊；挂载时观看、卸载时取消", async () => {
		const unwatch = vi.fn();
		const watch = vi
			.spyOn(realtime, "watchArtifact")
			.mockImplementation(() => unwatch);
		const view = wrap(
			<ArtifactViewer artifactId={ID} variant="page" onBack={vi.fn()} />,
		);
		await screen.findByText("本周习惯打卡");
		expect(screen.getByTestId("artifact-title")).toHaveTextContent(
			"本周习惯打卡",
		);
		expect(screen.getByTestId("artifact-version")).toHaveTextContent("v3");
		expect(watch).toHaveBeenCalledWith(ID, undefined);
		view.unmount();
		expect(unwatch).toHaveBeenCalled();
	});

	it("页面报告被拦截的跳转时显示提示条，可在浏览器中打开或关闭", async () => {
		wrap(<ArtifactViewer artifactId={ID} variant="panel" />);
		const frame = (await screen.findByTestId(
			"artifact-frame",
		)) as HTMLIFrameElement;
		// 挂载 FrameLink 的被动 effect 冲刷完再派发 load
		await act(async () => {});
		const post = vi.fn();
		vi.spyOn(frame.contentWindow as Window, "postMessage").mockImplementation(
			post,
		);
		act(() => {
			frame.dispatchEvent(new Event("load"));
		});
		const channel = String(
			(
				post.mock.calls.map((c) => c[0]) as { kind: string; channel: string }[]
			).find((m) => m.kind === "hello")?.channel,
		);
		act(() => {
			window.dispatchEvent(
				new MessageEvent("message", {
					data: {
						v: 1,
						channel,
						kind: "blocked",
						url: "https://example.com/a?b=1",
					},
					source: frame.contentWindow,
				}),
			);
		});
		const bar = await screen.findByTestId("artifact-blocked");
		expect(bar).toHaveTextContent(
			i18n.t("artifacts.viewer.blocked", { host: "example.com" }),
		);
		fireEvent.click(
			screen
				.getAllByRole("button", {
					name: i18n.t("artifacts.viewer.openInBrowser"),
				})
				.find((b) => bar.contains(b)) as HTMLElement,
		);
		expect(opened).toEqual(["https://example.com/a?b=1"]);
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("common.close") }),
		);
		expect(screen.queryByTestId("artifact-blocked")).toBeNull();
	});

	it("非 http(s) 的被拦截地址直接丢弃", () => {
		expect(safeBlockedUrl("javascript:alert(1)")).toBeNull();
		expect(safeBlockedUrl("data:text/html,x")).toBeNull();
		expect(safeBlockedUrl("not a url")).toBeNull();
		expect(safeBlockedUrl("https://example.com")).toBe("https://example.com/");
	});

	it("在浏览器中打开：先申请一次性地址再 window.open（noopener）", async () => {
		wrap(<ArtifactViewer artifactId={ID} variant="page" />);
		fireEvent.click(
			await screen.findByRole("button", {
				name: i18n.t("artifacts.viewer.openInBrowser"),
			}),
		);
		await waitFor(() =>
			expect(opened).toEqual(["https://a-top.example.test/"]),
		);
		expect(window.open).toHaveBeenCalledWith(
			"https://a-top.example.test/",
			"_blank",
			"noopener",
		);
	});

	it("不在了：显示 not_found 空态", async () => {
		detail = () =>
			Response.json(
				{ code: "not_found", message: "artifact 不存在" },
				{ status: 404 },
			);
		wrap(<ArtifactViewer artifactId={ID} variant="page" />);
		expect(
			await screen.findByText(i18n.t("artifacts.viewer.notFound")),
		).toBeVisible();
		expect(screen.queryByTestId("artifact-frame")).toBeNull();
	});

	it("在回收站里：显示剩余天数与恢复，不申请帧", async () => {
		detail = () =>
			Response.json({
				artifact: artifact({ deletedAt: NOW - 3 * 86_400_000 }),
				version: 3,
				head: 3,
				files: [],
				capabilities: [],
				threads: [],
			});
		wrap(<ArtifactViewer artifactId={ID} variant="page" />);
		expect(
			await screen.findByText(i18n.t("artifacts.viewer.deleted")),
		).toBeVisible();
		expect(
			screen.getByText(i18n.t("artifacts.viewer.deletedDays", { count: 27 })),
		).toBeVisible();
		expect(screen.queryByTestId("artifact-frame")).toBeNull();
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("artifacts.viewer.restore") }),
		);
		await waitFor(() =>
			expect(
				vi
					.mocked(fetch)
					.mock.calls.some(([input]) =>
						String(input instanceof Request ? input.url : input).endsWith(
							`/${ID}/restore`,
						),
					),
			).toBe(true),
		);
	});

	it("申请帧失败：显示错误与重试", async () => {
		const base = vi.mocked(fetch).getMockImplementation();
		vi.mocked(fetch).mockImplementation(async (input, init) => {
			const req =
				input instanceof Request ? input : new Request(String(input), init);
			if (req.url.endsWith("/frames"))
				return Response.json(
					{ code: "internal", message: "boom" },
					{ status: 500 },
				);
			return (base as typeof fetch)(input, init);
		});
		wrap(<ArtifactViewer artifactId={ID} variant="page" />);
		expect(
			await screen.findByTestId("artifact-viewer-error"),
		).toHaveTextContent(i18n.t("artifacts.viewer.failed"));
		expect(
			screen.getByRole("button", { name: i18n.t("artifacts.viewer.retry") }),
		).toBeVisible();
	});

	describe("手机（compact）", () => {
		let width: number;
		beforeEach(() => {
			width = window.innerWidth;
			window.innerWidth = 390;
		});
		afterEach(() => {
			window.innerWidth = width;
		});

		it("顶栏只留常用按钮：历史、重新加载、在浏览器中打开收进更多菜单，分享只有图标", async () => {
			wrap(<ArtifactViewer artifactId={ID} variant="page" onBack={vi.fn()} />);
			await screen.findByTestId("artifact-share");
			const bar = screen.getByRole("toolbar", {
				name: i18n.t("artifacts.viewer.toolbar"),
			});
			expect(screen.queryByTestId("artifact-history-toggle")).toBeNull();
			for (const name of [
				i18n.t("artifacts.viewer.reload"),
				i18n.t("artifacts.viewer.openInBrowser"),
			])
				expect(within(bar).queryByRole("button", { name })).toBeNull();
			const share = screen.getByTestId("artifact-share");
			expect(share).toHaveAccessibleName(i18n.t("artifacts.share.button"));
			expect(share).toHaveTextContent("");
			// 在浏览器中打开走更多菜单；移动壳里 window.open 恒回 null，不用它的返回值
			fireEvent.click(screen.getByTestId("artifact-menu"));
			fireEvent.click(
				screen.getByRole("menuitem", {
					name: i18n.t("artifacts.viewer.openInBrowser"),
				}),
			);
			await waitFor(() =>
				expect(opened).toEqual(["https://a-top.example.test/"]),
			);
			// 版本胶囊打开占满整页的侧栏，顶部是「页面 / 历史 / 评论」分段
			fireEvent.click(screen.getByTestId("artifact-version"));
			const tabs = screen.getByRole("tablist", {
				name: i18n.t("artifacts.history.segments"),
			});
			expect(
				within(tabs)
					.getAllByRole("tab")
					.map((t) => t.textContent),
			).toEqual([
				i18n.t("artifacts.history.segmentPage"),
				i18n.t("artifacts.comments.tabHistory"),
				i18n.t("artifacts.comments.tabComments"),
			]);
		});

		it("地址指定版本时先看该版本；回到最新后刷新版本列表不会再切回去", async () => {
			const base = vi.mocked(fetch).getMockImplementation();
			vi.mocked(fetch).mockImplementation(async (input, init) => {
				const url = input instanceof Request ? input.url : String(input);
				if (url.endsWith(`/api/v1/artifacts/${ID}/versions`))
					return Response.json({
						versions: [3, 2, 1].map((version) => ({
							version,
							createdAt: NOW - (4 - version) * 1000,
							authorLabel: "",
							size: 100,
							pages: 1,
						})),
					});
				return (base as typeof fetch)(input, init);
			});
			wrap(
				<ArtifactViewer artifactId={ID} variant="page" initialVersion={1} />,
			);
			await screen.findByTestId("artifact-pinned");
			fireEvent.click(
				screen.getByRole("button", {
					name: i18n.t("artifacts.history.backToLatest"),
				}),
			);
			fireEvent.click(screen.getByTestId("artifact-version"));
			await waitFor(() =>
				expect(document.querySelector('button[data-version="1"]')).toBeTruthy(),
			);
			expect(screen.queryByTestId("artifact-pinned")).toBeNull();
		});

		it("回到最新后再次打开同一版本：重新钉到那个版本（T48）", async () => {
			const base = vi.mocked(fetch).getMockImplementation();
			vi.mocked(fetch).mockImplementation(async (input, init) => {
				const url = input instanceof Request ? input.url : String(input);
				if (url.endsWith(`/api/v1/artifacts/${ID}/versions`))
					return Response.json({
						versions: [3, 2, 1].map((version) => ({
							version,
							createdAt: NOW - (4 - version) * 1000,
							authorLabel: "",
							size: 100,
							pages: 1,
						})),
					});
				return (base as typeof fetch)(input, init);
			});
			wrap(<Reopenable />);
			await screen.findByTestId("artifact-pinned");
			fireEvent.click(
				screen.getByRole("button", {
					name: i18n.t("artifacts.history.backToLatest"),
				}),
			);
			expect(screen.queryByTestId("artifact-pinned")).toBeNull();
			act(() => reopen());
			expect(screen.getByTestId("artifact-pinned")).toBeTruthy();
		});

		it("钉住历史版本后从更多菜单在浏览器中打开：open-link 申请的是所看版本（WR1-09）", async () => {
			const base = vi.mocked(fetch).getMockImplementation();
			const bodies: unknown[] = [];
			const frames: { version?: number }[] = [];
			vi.mocked(fetch).mockImplementation(async (input, init) => {
				const req =
					input instanceof Request
						? input
						: new Request(new URL(String(input), location.origin), init);
				const path = new URL(req.url).pathname;
				if (path === `/api/v1/artifacts/${ID}/versions`)
					return Response.json({
						versions: [3, 2, 1].map((version) => ({
							version,
							createdAt: NOW - (4 - version) * 1000,
							authorLabel: "",
							size: 100,
							pages: 1,
						})),
					});
				if (path === `/api/v1/artifacts/${ID}/open-link`)
					bodies.push(await req.clone().json());
				if (path === `/api/v1/artifacts/${ID}/frames`)
					frames.push(await req.clone().json());
				return (base as typeof fetch)(req);
			});
			wrap(<ArtifactViewer artifactId={ID} variant="page" onBack={vi.fn()} />);
			await screen.findByTestId("artifact-share");
			fireEvent.click(screen.getByTestId("artifact-version"));
			const v1 = await waitFor(() => {
				const b = document.querySelector('button[data-version="1"]');
				if (!(b instanceof HTMLButtonElement)) throw new Error("没有 v1 行");
				return b;
			});
			fireEvent.click(v1);
			// 确实钉住了 v1：帧按 v1 重新申请
			await waitFor(() => expect(frames.at(-1)?.version).toBe(1));
			fireEvent.click(screen.getByTestId("artifact-menu"));
			fireEvent.click(
				screen.getByRole("menuitem", {
					name: i18n.t("artifacts.viewer.openInBrowser"),
				}),
			);
			await waitFor(() => expect(opened).toHaveLength(1));
			expect(bodies).toEqual([{ version: 1 }]);
		});

		it("选择模式下选中元素：编辑面板是帧下方的底部抽屉，不占侧栏列", async () => {
			wrap(<ArtifactViewer artifactId={ID} variant="page" />);
			const frame = (await screen.findByTestId(
				"artifact-frame",
			)) as HTMLIFrameElement;
			await act(async () => {});
			const post = vi.fn();
			vi.spyOn(frame.contentWindow as Window, "postMessage").mockImplementation(
				post,
			);
			act(() => {
				frame.dispatchEvent(new Event("load"));
			});
			const channel = String(
				(
					post.mock.calls.map((c) => c[0]) as {
						kind: string;
						channel: string;
					}[]
				).find((m) => m.kind === "hello")?.channel,
			);
			fireEvent.click(screen.getByTestId("artifact-mode-select"));
			act(() => {
				window.dispatchEvent(
					new MessageEvent("message", {
						data: {
							v: 1,
							channel,
							kind: "select",
							selection: {
								path: "index.html",
								src: 12,
								tag: "h1",
								text: "本周习惯打卡",
								textOnly: true,
								style: {
									color: "#18181b",
									"background-color": "#00000000",
									"font-size": "28px",
									"font-weight": "700",
									"text-align": "left",
									padding: "0px",
									"border-radius": "0px",
								},
							},
						},
						source: frame.contentWindow,
					}),
				);
			});
			const drawer = await screen.findByTestId("artifact-edit-drawer");
			expect(drawer).toHaveAccessibleName(i18n.t("artifacts.edit.title"));
			expect(screen.queryByTestId("artifact-edit-side")).toBeNull();
		});
	});

	it("M29 K3：画布在右面板开启选择模式点选画框元素，通过 onSelection 回传带 loc 的锚点", async () => {
		detail = () =>
			Response.json({
				artifact: artifact({ kind: "canvas", title: "登录原型", pages: 1 }),
				version: 3,
				head: 3,
				files: [
					{ path: "canvas.json", size: 200, sha256: "a".repeat(64) },
					{ path: "dist/login.html", size: 256, sha256: "b".repeat(64) },
				],
				capabilities: [],
				threads: [],
			});
		const onSel = vi.fn();
		wrap(
			<ArtifactViewer
				artifactId={ID}
				variant="panel"
				onSelection={onSel}
				selectionHeld
			/>,
		);
		// 右面板顶栏出现选择按钮
		const selectBtn = await screen.findByTestId("artifact-mode-select");
		const overlay = await screen.findByTestId("canvas-overlay");
		const stage = overlay.parentElement as HTMLElement;
		vi.spyOn(stage, "getBoundingClientRect").mockReturnValue({
			left: 0,
			top: 0,
			right: 800,
			bottom: 600,
			width: 800,
			height: 600,
			x: 0,
			y: 0,
			toJSON: () => ({}),
		});
		const frame = (await screen.findByTestId(
			"canvas-frame",
		)) as HTMLIFrameElement;
		let channel = "";
		const posted: { kind?: string; src?: unknown }[] = [];
		vi.spyOn(frame.contentWindow as Window, "postMessage").mockImplementation(
			(msg: unknown) => {
				const m = msg as {
					kind?: string;
					channel?: string;
					src?: unknown;
					x?: number;
					y?: number;
				};
				posted.push(m);
				if (m.kind === "hello" && m.channel) channel = m.channel;
				if (m.kind === "select-pick" && channel) {
					window.dispatchEvent(
						new MessageEvent("message", {
							data: {
								v: 1,
								channel,
								kind: "select",
								at: { x: m.x ?? 40, y: m.y ?? 40 },
								selection: {
									path: "dist/login.html",
									src: null,
									loc: "src/frames/login.tsx:12:5",
									tag: "h1",
									text: "欢迎回来",
									textOnly: true,
									style: {
										color: "#18181b",
										"background-color": "#00000000",
										"font-size": "28px",
										"font-weight": "700",
										"text-align": "left",
										padding: "0px",
										"border-radius": "0px",
									},
								},
							},
							source: frame.contentWindow,
						}),
					);
				}
			},
		);
		act(() => {
			frame.dispatchEvent(new Event("load"));
		});
		fireEvent.click(selectBtn);
		// jsdom 中 clientWidth=0 时 cam=IDENTITY，唯一画框 p1 在 (0..390, 0..844)
		fireEvent.pointerDown(overlay, {
			button: 0,
			pointerId: 1,
			clientX: 100,
			clientY: 100,
		});
		fireEvent.pointerUp(overlay, {
			button: 0,
			pointerId: 1,
			clientX: 100,
			clientY: 100,
		});
		await waitFor(() =>
			expect(onSel).toHaveBeenLastCalledWith(
				expect.objectContaining({
					artifactId: ID,
					anchor: expect.objectContaining({
						path: "dist/login.html",
						loc: "src/frames/login.tsx:12:5",
						tag: "h1",
					}),
				}),
			),
		);
		// 画布选择元素只发给输入区，不弹 web 的直接编辑面板
		expect(screen.queryByTestId("artifact-edit-side")).toBeNull();
		expect(screen.queryByTestId("artifact-edit-drawer")).toBeNull();

		// 点击画框外空白（p1 宽 390，x=500 落在画框外）：清掉引用条并同步通知帧内清掉旧选中框
		posted.length = 0;
		fireEvent.pointerDown(overlay, {
			button: 0,
			pointerId: 1,
			clientX: 500,
			clientY: 100,
		});
		fireEvent.pointerUp(overlay, {
			button: 0,
			pointerId: 1,
			clientX: 500,
			clientY: 100,
		});
		await waitFor(() => expect(onSel).toHaveBeenLastCalledWith(null));
		expect(posted).toContainEqual(
			expect.objectContaining({ kind: "select-source", src: null }),
		);
	});

	describe("Office 编辑", () => {
		function officeDetail(type: "docx" | "pdf", editing = false) {
			const entry = type === "docx" ? "document.docx" : "document.pdf";
			detail = () =>
				Response.json({
					artifact: artifact({ kind: "document", type, title: "季度报告" }),
					version: 3,
					head: 3,
					files: [{ path: entry, size: 100, sha256: "a".repeat(64) }],
					capabilities: [],
					threads: [],
					...(editing ? { editing: true } : {}),
				});
		}

		it("没配引擎时没有「编辑」；配了引擎只有可编辑的 Office 类型有", async () => {
			officeDetail("docx");
			const first = wrap(<ArtifactViewer artifactId={ID} variant="page" />);
			await screen.findByTestId("artifact-mode-comment");
			await act(async () => {});
			expect(screen.queryByTestId("artifact-office-edit")).toBeNull();
			first.unmount();

			officeEdit = true;
			officeDetail("pdf");
			const second = wrap(<ArtifactViewer artifactId={ID} variant="page" />);
			await screen.findByTestId("artifact-mode-comment");
			await act(async () => {});
			expect(screen.queryByTestId("artifact-office-edit")).toBeNull();
			second.unmount();

			officeDetail("docx");
			wrap(<ArtifactViewer artifactId={ID} variant="page" />);
			expect(
				await screen.findByTestId("artifact-office-edit"),
			).toHaveTextContent(i18n.t("artifacts.office.edit"));
		});

		it("点「编辑」帧换成编辑器，评论模式按钮隐藏；没有提示条", async () => {
			vi.spyOn(HTMLFormElement.prototype, "submit").mockImplementation(
				() => undefined,
			);
			officeEdit = true;
			officeDetail("docx");
			wrap(<ArtifactViewer artifactId={ID} variant="page" />);
			fireEvent.click(await screen.findByTestId("artifact-office-edit"));
			expect(await screen.findByTestId("office-editor")).toBeInTheDocument();
			expect(screen.queryByTestId("artifact-frame")).toBeNull();
			expect(screen.queryByTestId("artifact-mode-comment")).toBeNull();
			expect(screen.queryByTestId("artifact-office-edit")).toBeNull();
			expect(screen.queryByTestId("artifact-office-editing")).toBeNull();
		});

		it("别处有编辑占用时显示「正在编辑器中编辑」提示条", async () => {
			officeDetail("docx", true);
			wrap(<ArtifactViewer artifactId={ID} variant="page" />);
			expect(
				await screen.findByTestId("artifact-office-editing"),
			).toHaveTextContent(i18n.t("artifacts.office.editingElsewhere"));
		});
	});
});
