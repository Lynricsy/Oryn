import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Entry, Orb } from "../../api/client";
import i18n from "../../i18n";
import { AssetUrlContext } from "../../lib/asset-urls";
import { installContextMenu } from "../../lib/context-menu/dispatch";
import { tokenPillClass } from "../../lib/token-style";
import { getThreadStore, indexStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { Markdown } from "../markdown/Markdown";
import { type Fleet, FleetContext } from "../transcript/fleet";
import { ContextMenuHost } from "../ui/ContextMenu";
import { atomsBefore, EMPTY_ATOMS } from "./atoms";
import { type EmbedEnv, markdownEmbeds } from "./index";

const T = "T-embeds-0001";
const ORB = "orb-embeds-0001";
const SHA = "a".repeat(64);
const t = i18n.t.bind(i18n);

let posts: { path: string; body: unknown }[] = [];
let resolveReply: (refs: string[]) => unknown = (refs) =>
	refs.map((ref) => ({ ref, kind: "thread", status: "unavailable" }));
/** `GET /api/v1/work-items/{n}` 的应答（没有的编号 404）。 */
let workItems: Record<string, unknown> = {};
/** orb 上存在的文件（`fs/stat` 的应答，其余 404）。 */
let orbFiles: string[] = [];

beforeEach(() => {
	posts = [];
	workItems = {};
	orbFiles = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			const url = new URL(req.url);
			const body =
				req.method === "POST"
					? JSON.parse(await req.clone().text())
					: undefined;
			posts.push({ path: url.pathname, body });
			if (url.pathname.endsWith("/refs/resolve"))
				return Response.json({
					refs: resolveReply((body as { refs: string[] }).refs),
				});
			const statted = url.searchParams.get("path") ?? "";
			if (url.pathname.endsWith("/fs/stat") && orbFiles.includes(statted))
				return Response.json({
					name: statted.slice(statted.lastIndexOf("/") + 1),
					type: "file",
					size: 3,
				});
			const item = /^\/api\/v1\/work-items\/(\d+)$/.exec(url.pathname);
			if (item?.[1] && workItems[item[1]])
				return Response.json(workItems[item[1]]);
			return Response.json(
				{ code: "not_found", message: "x" },
				{ status: 404 },
			);
		}),
	);
	act(() => {
		getThreadStore(T)
			.getState()
			.patchLocal({
				orb: { id: ORB, state: "ready", stateChangedAt: 1 } as Orb,
			});
	});
});

afterEach(() => {
	vi.unstubAllGlobals();
});

function env(patch: Partial<EmbedEnv> = {}): EmbedEnv {
	return {
		threadId: T,
		cwd: "/home/user/repo",
		readOnly: false,
		snapshots: [],
		atoms: EMPTY_ATOMS,
		...patch,
	};
}

function wrap(node: ReactNode): ReactNode {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return (
		<QueryClientProvider client={client}>
			<MemoryRouter>{node}</MemoryRouter>
		</QueryClientProvider>
	);
}

describe("EmbedMedia", () => {
	it("房间里的视频放不了：给文件库下载，不给作者线程的文件面板", () => {
		const url = "/api/v1/assistant/files/afl_1/content";
		const { container } = render(
			wrap(
				<Markdown
					text="![片段](~/library/shared/afl_1/a.mov)"
					embeds={markdownEmbeds(
						env({ libraryOnly: true, libraryUrl: () => url }),
					)}
				/>,
			),
		);
		fireEvent.error(container.querySelector("video") as HTMLVideoElement);
		expect(container.querySelector("a[download]")).toHaveAttribute("href", url);
		expect(
			screen.queryByRole("button", { name: t("embed.openInFiles") }),
		).toBeNull();
	});

	it("快照优先：target 与原文精确相等时用 blob 地址，不活读", () => {
		const e = env({
			snapshots: [
				{ target: "out/chart.png", sha256: SHA, size: 10, mime: "image/png" },
			],
		});
		const { container } = render(
			wrap(
				<Markdown embeds={markdownEmbeds(e)} text={"![图表](out/chart.png)"} />,
			),
		);
		expect(container.querySelector("img")?.getAttribute("src")).toBe(
			`/api/v1/blobs/${SHA}`,
		);
		expect(posts).toEqual([]);
	});

	it("分享页的竖屏快照只取公开封面，保留查询参数，按封面的宽高比显示", () => {
		const image = vi.spyOn(HTMLImageElement.prototype, "src", "set");
		const e = env({
			readOnly: true,
			snapshots: [
				{ target: "/tmp/a.webm", sha256: SHA, size: 10, mime: "video/webm" },
			],
		});
		const { container } = render(
			<AssetUrlContext.Provider
				value={{
					blob: (sha) => `/api/v1/public/shares/abc/blobs/${sha}?v=1`,
					attachment: () => null,
					library: () => null,
					favicon: () => null,
				}}
			>
				{wrap(
					<Markdown embeds={markdownEmbeds(e)} text={"![录屏](/tmp/a.webm)"} />,
				)}
			</AssetUrlContext.Provider>,
		);
		const video = container.querySelector("video");
		const src = `/api/v1/public/shares/abc/blobs/${SHA}`;
		expect(video).toHaveAttribute("src", `${src}?v=1`);
		const poster = image.mock.contexts[0] as HTMLImageElement;
		image.mockRestore();
		expect(poster).toHaveAttribute("src", `${src}/poster?v=1`);
		Object.defineProperties(poster, {
			naturalWidth: { value: 360 },
			naturalHeight: { value: 640 },
		});
		fireEvent.load(poster);
		expect(video).toHaveAttribute("poster", `${src}/poster?v=1`);
		expect(video).toHaveAttribute("preload", "none");
		expect(video).toHaveStyle({ aspectRatio: "0.5625" });
	});

	it.each(["ready", "stopped", "frozen"] as const)(
		"环境 %s：预览只用后台地址，不改变原视频，也不为冻结环境探测文件",
		(state) => {
			getThreadStore(T)
				.getState()
				.patchLocal({
					orb: { id: ORB, state, stateChangedAt: 2 } as Orb,
				});
			const load = vi.spyOn(HTMLMediaElement.prototype, "src", "set");
			try {
				const { container } = render(
					wrap(
						<Markdown
							embeds={markdownEmbeds(env())}
							text={`![片段](${state === "frozen" ? "a%20b" : "a"}.mp4)`}
						/>,
					),
				);
				const video = container.querySelector("video");
				expect(video).toHaveAttribute("preload", "none");
				const src = video?.getAttribute("src") ?? "";
				expect(src).toContain(`/api/v1/orbs/${ORB}/fs/file?`);
				expect(src).not.toContain("bg=");
				if (state === "frozen") {
					expect(load).not.toHaveBeenCalled();
					expect(posts).toEqual([]);
				} else {
					const url = new URL(load.mock.calls[0]?.[0] ?? "", location.origin);
					expect(url.searchParams.get("bg")).toBe("1");
					expect(url.searchParams.has("offline")).toBe(state === "stopped");
					expect(url.searchParams.get("path")).toBe("/home/user/repo/a.mp4");
				}
			} finally {
				load.mockRestore();
			}
		},
	);

	it("外站视频提示浏览器显示首帧，不覆盖指定片段或请求站内封面", () => {
		const src = "https://example.org/foo.mp4?q=1";
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env())}
					text={`![预览](${src})\n\n![片段](${src}#t=20,30)`}
				/>,
			),
		);
		const [preview, clip] = container.querySelectorAll("video");
		expect(preview).toHaveAttribute("src", `${src}#t=0.001`);
		expect(clip).toHaveAttribute("src", `${src}#t=20,30`);
		expect(preview).not.toHaveAttribute("poster");
		expect(posts).toEqual([]);
	});

	it("Space 协调者的回复：快照照常显示，没有快照的媒体都是同一句说明，不请求、不写路径", () => {
		const e = env({
			libraryOnly: true,
			snapshots: [
				{
					target: "~/library/shared/afl_1/a.png",
					sha256: SHA,
					size: 1,
					mime: "image/png",
				},
			],
		});
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(e)}
					text={
						"![有](~/library/shared/afl_1/a.png)\n\n![](~/library/threads/T-other/afl_2/secret.png)\n\n![](/no/such.png)\n\n![录屏](out/clip.mp4)\n\n[文件](~/library/threads/T-other/afl_2/x.png)"
					}
				/>,
			),
		);
		expect(
			[...container.querySelectorAll("img, video, audio")].map((n) =>
				n.getAttribute("src"),
			),
		).toEqual([`/api/v1/blobs/${SHA}`]);
		const notes = [
			...container.querySelectorAll('[data-embed-media="blocked"]'),
		];
		expect(notes).toHaveLength(4);
		// 别的对话的文件与不存在的文件看不出区别
		expect(notes[0]?.outerHTML).toBe(notes[1]?.outerHTML);
		for (const n of notes)
			expect(n.outerHTML).not.toMatch(/library\/|secret|such/);
		expect(posts).toEqual([]);
	});

	it("Space 协调者发的普通文件：能下载；文件没了时写明原因、不写路径", () => {
		const dir = "~/library/threads/T-1";
		const snap = (name: string, mime: string) => ({
			target: `${dir}/afl_1/${name}`,
			sha256: SHA,
			size: 2048,
			mime,
		});
		const e = env({
			libraryOnly: true,
			snapshots: [snap("报告 #1.pdf", "application/octet-stream")],
		});
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(e)}
					text={`[报告](<${dir}/afl_1/报告 #1.pdf>)\n\n旧的 [清单](<${dir}/afl_2/gone.csv>) 没了`}
				/>,
			),
		);
		expect(container.querySelector("img, video, audio, iframe")).toBeNull();
		expect(
			[...container.querySelectorAll("a[download]")].map((a) => [
				a.getAttribute("href"),
				a.getAttribute("download"),
			]),
		).toEqual([[`/api/v1/blobs/${SHA}`, "报告 #1.pdf"]]);
		expect(container.textContent).toContain(
			`清单${t("embed.libraryOnlyNote")}`,
		);
		expect(container.innerHTML).not.toContain("gone.csv");
		expect(posts).toEqual([]);
	});

	it("文件库里的文件点「预览」看内容，对话框里能下载，关掉回到正文", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn(async () => new Response("# 合成标题\n\n正文", { status: 206 })),
		);
		const target = "~/library/threads/T-1/afl_1/说明.md";
		const e = env({
			libraryOnly: true,
			snapshots: [
				{ target, sha256: SHA, size: 30, mime: "application/octet-stream" },
			],
		});
		render(
			wrap(<Markdown embeds={markdownEmbeds(e)} text={`[说明](${target})`} />),
		);
		fireEvent.click(screen.getByRole("button", { name: t("embed.preview") }));
		const dialog = await screen.findByRole("dialog");
		expect(
			await within(dialog).findByRole("heading", { name: "合成标题" }),
		).not.toBeNull();
		const link = within(dialog).getByRole("link", {
			name: t("embed.download"),
		});
		expect(link.getAttribute("href")).toBe(`/api/v1/blobs/${SHA}`);
		expect(link.getAttribute("download")).toBe("说明.md");
		fireEvent.click(
			within(dialog).getByRole("button", { name: t("common.close") }),
		);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
	});

	it("取自工作线程的文件标出来源线程、可点开；主人自己传的不标", () => {
		const snap = (name: string, mime: string, sourceThreadId?: string) => ({
			target: `~/library/threads/T-1/afl_1/${name}`,
			sha256: SHA,
			size: 2048,
			mime,
			...(sourceThreadId ? { sourceThreadId } : {}),
		});
		const e = env({
			libraryOnly: true,
			snapshots: [
				snap("shot.png", "image/png", "T-src"),
				snap("log.txt", "application/octet-stream", "T-src"),
				snap("mine.png", "image/png"),
			],
		});
		indexStore.setState({
			threads: { "T-src": { id: "T-src", title: "修侧栏" } as never },
		});
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(e)}
					text={[
						"![a](~/library/threads/T-1/afl_1/shot.png)",
						"[b](~/library/threads/T-1/afl_1/log.txt)",
						"![c](~/library/threads/T-1/afl_1/mine.png)",
					].join("\n\n")}
				/>,
			),
		);
		const notes = [...container.querySelectorAll("[data-embed-source] a")];
		expect(notes.map((a) => [a.textContent, a.getAttribute("href")])).toEqual([
			["修侧栏", "/t/T-src"],
			["修侧栏", "/t/T-src"],
		]);
		expect(container.querySelectorAll("img")).toHaveLength(2);
		indexStore.setState({ threads: {} });
	});

	it("文件库里的文件显示登记的名字：名字里就有 %20 的照样显示，链接编码过的显示空格", async () => {
		const a = `afl_${"A".repeat(26)}`;
		const b = `afl_${"B".repeat(26)}`;
		vi.stubGlobal(
			"fetch",
			vi.fn(async () =>
				Response.json({
					files: [
						{ id: a, name: "raw%20name.mp4" },
						{ id: b, name: "raw name.mp4" },
					],
				}),
			),
		);
		for (const [id, name] of [
			[a, "raw%20name.mp4"],
			[b, "raw name.mp4"],
		] as const) {
			const target = `~/library/shared/${id}/raw%20name.mp4`;
			const snap = { target, sha256: SHA, size: 30, mime: "video/mp4" };
			// 有快照（Bot 主线、Space 对话）与没有快照（房间、白板）
			for (const e of [
				env({ libraryOnly: true, snapshots: [snap] }),
				env({ libraryOnly: true, libraryUrl: () => "/file" }),
			]) {
				const { container, unmount } = render(
					wrap(
						<Markdown
							embeds={markdownEmbeds(e)}
							text={`![](${target})\n\n见 [](${target})`}
						/>,
					),
				);
				await waitFor(() =>
					expect(
						container.querySelector(".md-embed-caption")?.textContent,
					).toBe(name),
				);
				const pill = container.querySelector("a[download]");
				expect(pill?.textContent).toContain(name);
				expect(pill).toHaveAttribute("download", name);
				unmount();
			}
		}
	});

	it("线程页与分享页：没写说明的媒体按快照记下的文件名显示，写了说明的用说明，旧快照照旧", () => {
		for (const readOnly of [false, true])
			for (const [name, alt, shown] of [
				["c%20d.mp4", "", "c%20d.mp4"],
				["c d.mp4", "", "c d.mp4"],
				[undefined, "", "c d.mp4"],
				["c%20d.mp4", "演示", "演示"],
			] as const) {
				const target = "out/c%20d.mp4";
				const snap = { target, sha256: SHA, size: 3, mime: "video/mp4", name };
				vi.mocked(fetch).mockClear();
				const { container, unmount } = render(
					wrap(
						<Markdown
							embeds={markdownEmbeds(env({ readOnly, snapshots: [snap] }))}
							text={`![${alt}](${target})`}
						/>,
					),
				);
				expect(container.querySelector(".md-embed-caption")?.textContent).toBe(
					shown,
				);
				expect(fetch).not.toHaveBeenCalled();
				unmount();
			}
	});

	it("正文图片在灯箱与右键菜单里下载时用真实文件名，标题仍用说明", () => {
		const saved: string[] = [];
		const off = installContextMenu();
		const click = vi
			.spyOn(HTMLAnchorElement.prototype, "click")
			.mockImplementation(function (this: HTMLAnchorElement) {
				saved.push(this.download);
			});
		const target = "out/c%20d.png";
		for (const [name, alt] of [
			["c%20d.png", "季度图"],
			["c d.png", ""],
		] as const) {
			const snap = { target, sha256: SHA, size: 3, mime: "image/png", name };
			const { container, unmount } = render(
				wrap(
					<Markdown
						embeds={markdownEmbeds(env({ snapshots: [snap] }))}
						text={`![${alt}](${target})`}
					/>,
				),
			);
			const menu = render(<ContextMenuHost />);
			const img = container.querySelector("img") as HTMLElement;
			fireEvent.contextMenu(img);
			fireEvent.click(
				screen.getByRole("menuitem", { name: t("contextMenu.downloadImage") }),
			);
			menu.unmount();
			fireEvent.click(img);
			const dialog = screen.getByRole("dialog");
			expect(dialog.textContent).toContain(alt || name);
			fireEvent.click(
				within(dialog).getByRole("button", {
					name: t("image.lightbox.download"),
				}),
			);
			unmount();
		}
		expect(saved).toEqual(["c%20d.png", "c%20d.png", "c d.png", "c d.png"]);
		click.mockRestore();
		off();
	});

	it("流式中的段、没有快照也没有读取地址的文件库引用：不查文件库", async () => {
		const id = `afl_${"A".repeat(26)}`;
		const target = `~/library/shared/${id}/raw%20name.pdf`;
		const snap = { target, sha256: SHA, size: 30, mime: "application/pdf" };
		const text = `见 [](${target})`;
		vi.mocked(fetch).mockClear();
		render(
			wrap(
				<>
					<Markdown
						embeds={markdownEmbeds(env({ libraryOnly: true }))}
						text={text}
					/>
					<Markdown
						embeds={markdownEmbeds(
							env({ libraryOnly: true, snapshots: [snap] }),
						)}
						text={text}
						streaming
					/>
				</>,
			),
		);
		// 请求在挂载之后异步发出
		await act(() => new Promise<void>((done) => setTimeout(done, 20)));
		expect(fetch).not.toHaveBeenCalled();
	});

	it("没有快照时回落到活读线程 orb 上的文件（相对路径按会话工作目录）", () => {
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env())}
					text={"![图表](out/chart.png)"}
				/>,
			),
		);
		const src = container.querySelector("img")?.getAttribute("src") ?? "";
		expect(src).toContain(`/api/v1/orbs/${ORB}/fs/file?`);
		expect(new URL(src, location.origin).searchParams.get("path")).toBe(
			"/home/user/repo/out/chart.png",
		);
	});

	it("没有快照也读不到（分享页 / 没有 orb）时是不可用占位：文件名，悬停看路径", () => {
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env({ readOnly: true }))}
					text={"![图表](out/chart.png)"}
				/>,
			),
		);
		expect(container.querySelector("img")).toBeNull();
		const ph = container.querySelector('[data-embed-media="missing"]');
		expect(ph?.textContent).toContain("chart.png");
		expect(ph?.getAttribute("title")).toContain("out/chart.png");
		expect(posts).toEqual([]);
	});

	it("流式中还在长的段不挂载媒体，只显示占位", () => {
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env())}
					streaming
					text={"![图表](out/chart.png)"}
				/>,
			),
		);
		expect(container.querySelector("img")).toBeNull();
		expect(
			container.querySelector('[data-embed-media="missing"]'),
		).not.toBeNull();
	});
});

describe("FileRef", () => {
	it("句中是药丸（文字优先），独占一段是卡片（打开、下载）", () => {
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env())}
					text={
						"改了 [入口](src/main.ts) 这个文件\n\n[README.md](/home/user/repo/README.md)"
					}
				/>,
			),
		);
		const [pill, card] = container.querySelectorAll('[data-embed-ref="file"]');
		expect(pill?.textContent).toContain("入口");
		expect(pill?.getAttribute("title")).toBe("/home/user/repo/src/main.ts");
		expect(card?.textContent).toContain("README.md");
		expect(screen.getByRole("button", { name: /打开|Open/ })).toBeTruthy();
		expect(
			screen.getByRole("link", { name: /README\.md/ }).getAttribute("href"),
		).toContain(encodeURIComponent("/home/user/repo/README.md"));
	});

	// [链接目标, orb 上的文件名]：按 URL 解码一次；名字里本来就有这些字符时照字面打开
	it.each([
		["out/兰音Reine%20-%20MV.pdf", "兰音Reine - MV.pdf"],
		["out/raw%2520name.pdf", "raw%20name.pdf"],
		["out/raw%20name.pdf", "raw%20name.pdf"],
		["out/100%.pdf", "100%.pdf"],
		["out/a%23b%3Fc.pdf", "a#b?c.pdf"],
		["out/第1集#2.pdf", "第1集#2.pdf"],
		["out/v1.5#2?.pdf", "v1.5#2?.pdf"],
	])("文件名带特殊字符的链接打开与下载真实的文件：%s", async (target, name) => {
		const path = `/home/user/repo/out/${name}`;
		orbFiles = [path];
		const openFile = vi.fn();
		const original = uiStore.getState().openFile;
		uiStore.setState({ openFile });
		try {
			render(
				wrap(
					<Markdown
						embeds={markdownEmbeds(env())}
						text={`[报告](${target})`}
					/>,
				),
			);
			await waitFor(() => {
				const href = screen
					.getByRole("link", { name: /下载|Download/ })
					.getAttribute("href");
				expect(
					new URL(href ?? "", location.origin).searchParams.get("path"),
				).toBe(path);
			});
			fireEvent.click(screen.getByRole("button", { name: /打开|Open/ }));
			expect(openFile).toHaveBeenCalledWith(T, path);
			expect(screen.getByText(name)).toBeTruthy();
		} finally {
			uiStore.setState({ openFile: original });
		}
	});

	it("内嵌视频的地址带空格编码时读解码后的文件；没有这个文件时照字面找", async () => {
		orbFiles = ["/home/user/repo/a b.mp4", "/home/user/repo/c%20d.mp4"];
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env())}
					text={"![一](a%20b.mp4)\n\n![二](c%20d.mp4)"}
				/>,
			),
		);
		await waitFor(() =>
			expect(container.querySelectorAll("video")).toHaveLength(2),
		);
		expect(
			[...container.querySelectorAll("video")].map((v) =>
				new URL(v.src).searchParams.get("path"),
			),
		).toEqual(orbFiles);
	});

	it("链到本地图片的链接：表格格子 / 独占一段内嵌预览，句中仍是药丸", () => {
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env())}
					text={
						"| 场景 | 说明 |\n|---|---|\n| [计划审批](docs/a.png) | 斜杠命令 |\n\n[全景](docs/b.png)\n\n见 [截图](docs/c.png) 这张"
					}
				/>,
			),
		);
		const paths = [...container.querySelectorAll("img")].map((img) =>
			new URL(img.getAttribute("src") ?? "", location.origin).searchParams.get(
				"path",
			),
		);
		expect(paths).toEqual([
			"/home/user/repo/docs/a.png",
			"/home/user/repo/docs/b.png",
		]);
		expect(container.querySelector("td img")?.getAttribute("alt")).toBe(
			"计划审批",
		);
		const refs = container.querySelectorAll('[data-embed-ref="file"]');
		expect(refs).toHaveLength(1);
		expect(refs[0]?.textContent).toContain("截图");
	});

	it("分享页没有快照时独占一段的图片链接仍是文件引用，不发请求", () => {
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env({ readOnly: true }))}
					text={"[全景](docs/b.png)"}
				/>,
			),
		);
		expect(container.querySelector("img")).toBeNull();
		expect(container.querySelector('[data-embed-ref="file"]')).not.toBeNull();
		expect(posts).toEqual([]);
	});
});

describe("CoreRef", () => {
	it("agent:// 与 session:// 同 @ 提及：句中是药丸，独占一段是卡片", () => {
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env())}
					text={
						"交给 [探路](agent://Explorer) 去查了\n\n<agent://Explorer>\n\n见 [上次](session://abc123)"
					}
				/>,
			),
		);
		const refs = container.querySelectorAll('[data-embed-ref="core"]');
		expect(refs).toHaveLength(3);
		const [pill, card, session] = refs;
		expect(pill?.textContent).toContain("探路");
		expect(pill?.getAttribute("title")).toBe("agent://Explorer");
		expect(pill?.classList.contains("md-ref-card")).toBe(false);
		expect(card?.classList.contains("md-ref-card")).toBe(true);
		expect(card?.textContent).toContain("Explorer");
		expect(session?.textContent).toContain("上次");
	});
});

describe("LocationRef / ProcRef", () => {
	it("文件位置（反引号里的与正文里成词的）点开在文件面板跳到该行；链接、代码块、版本号与网址里的不算", () => {
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env())}
					text={
						"改在 `src/a.ts:42` 与 web/b.tsx:7-9，见 [x](src/c.ts:1)\n\n版本 v1.2:3、https://h.io:8080/x、foo:12\n\n```\nsrc/d.ts:5\n```"
					}
				/>,
			),
		);
		const chips = [
			...container.querySelectorAll('[data-embed-ref="location"]'),
		];
		// 与同一文件的文件引用同款药丸：标签是文件名 + 行号部分，悬停看完整路径与「打开到该行」
		expect(
			chips.map((c) => [c.tagName, c.lastElementChild?.textContent]),
		).toEqual([
			["BUTTON", "a.ts:42"],
			["BUTTON", "b.tsx:7-9"],
		]);
		expect(chips[1]?.getAttribute("title")).toBe(
			"/home/user/repo/web/b.tsx\n在文件中打开第 7 行",
		);
		expect(chips[1]?.className).toContain(tokenPillClass("file"));
		act(() => (chips[1] as HTMLButtonElement).click());
		expect(uiStore.getState().fileSel[T]).toMatchObject({
			path: "/home/user/repo/web/b.tsx",
			line: 7,
		});
	});

	it("分享页与流式中的段：位置同样式、不可点", () => {
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env({ readOnly: true }))}
					text="见 src/a.ts:3"
				/>,
			),
		);
		const chip = container.querySelector('[data-embed-ref="location"]');
		expect(chip?.tagName).toBe("SPAN");
		expect(chip?.lastElementChild?.textContent).toBe("a.ts:3");
		expect(chip?.getAttribute("title")).toBe("/home/user/repo/src/a.ts");
	});

	it("裸写的 agent:// / proc://：线程认得的名字是带状态的芯片，认不出时同提及药丸", () => {
		const fleet: Fleet = {
			items: new Map([
				["Explorer", { kind: "agent", runs: [{ status: "running" }] }],
			]),
			open: vi.fn(),
		};
		render(
			wrap(
				<FleetContext.Provider value={fleet}>
					<Markdown
						embeds={markdownEmbeds(env())}
						text="交给 agent://Explorer，另一个 proc://Ghost 已停"
					/>
				</FleetContext.Provider>,
			),
		);
		const chip = screen.getByTestId("fleet-chip");
		expect(chip.dataset.status).toBe("running");
		act(() => chip.click());
		expect(fleet.open).toHaveBeenCalledWith("Explorer", "agent", {
			status: "running",
		});
		expect(screen.getByTitle("agent://Ghost").textContent).toContain("Ghost");
	});
});

describe("ObjectRef", () => {
	it("分享页不发 resolve：只显示 agent 写的文字，autolink 显示 kind/id，不可点", async () => {
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env({ readOnly: true }))}
					text={
						"见 [那个线程](oryn://thread/T-abc) 与 <oryn://artifact/art_01X>"
					}
				/>,
			),
		);
		await act(async () => {
			await new Promise((r) => setTimeout(r, 10));
		});
		expect(posts).toEqual([]);
		const texts = [...container.querySelectorAll(".md-ref-text")].map(
			(el) => el.textContent,
		);
		expect(texts).toEqual(["那个线程", "artifact/art_01X"]);
		expect(container.querySelector("a")).toBeNull();
	});

	it("同一条消息里的引用合并成一次请求；unavailable 显示删除线的不可点药丸", async () => {
		resolveReply = (refs) =>
			refs.map((ref) => ({ ref, kind: "thread", status: "unavailable" }));
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env())}
					text={"[甲](oryn://thread/T-a) 和 [乙](oryn://project/current)"}
				/>,
			),
		);
		await waitFor(() =>
			expect(container.querySelectorAll(".line-through")).toHaveLength(2),
		);
		const resolves = posts.filter((p) => p.path.endsWith("/refs/resolve"));
		expect(resolves).toEqual([
			{
				path: `/api/v1/threads/${T}/refs/resolve`,
				body: { refs: ["oryn://thread/T-a", "oryn://project/current"] },
			},
		]);
		const pill = container.querySelector('[data-embed-ref="oryn-thread"]');
		expect(pill?.getAttribute("title")).toBe(t("embed.refUnavailable"));
		expect(pill?.tagName).toBe("SPAN");
		expect(container.querySelector("a")).toBeNull();
	});

	it("Space 对话里的不可用引用在标签后写明，不靠悬停；别的对话不变", async () => {
		resolveReply = (refs) =>
			refs.map((ref) => ({ ref, kind: "thread", status: "unavailable" }));
		const text = "旧的 [截图对比](oryn://thread/T-gone) 已经删了";
		for (const kind of ["space", "assistant", "work"] as const) {
			indexStore.setState({ threads: { [T]: { id: T, kind } as never } });
			const { container, unmount } = render(
				wrap(<Markdown embeds={markdownEmbeds(env())} text={text} />),
			);
			await waitFor(() =>
				expect(container.querySelector(".line-through")?.textContent).toBe(
					"截图对比",
				),
			);
			expect(
				container.textContent?.includes(t("embed.unavailableNote")),
				kind,
			).toBe(kind === "space");
			unmount();
		}
		indexStore.setState({ threads: {} });
	});

	it("解析成功：链接文字优先，按 href 站内跳转", async () => {
		resolveReply = (refs) =>
			refs.map((ref) => ({
				ref,
				kind: "box",
				status: "ok",
				id: "web-1",
				title: "web-1",
				href: "/boxes/web-1",
			}));
		render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env())}
					text={"部署在 [生产机](oryn://box/web-1) 上"}
				/>,
			),
		);
		const link = await screen.findByRole("link", { name: "生产机" });
		expect(link.getAttribute("href")).toBe("/boxes/web-1");
	});

	it("事项引用是 chip：标题与状态取读到的事项、带事项图标；旧的 /items/N 链接同样成 chip", async () => {
		resolveReply = (refs) =>
			refs.map((ref) => ({
				ref,
				kind: "item",
				status: "ok",
				title: "旧标题",
				href: "/items/36",
			}));
		workItems["36"] = {
			id: "wit_36",
			number: 36,
			botId: "bot_primary",
			title: "修复 fork 快照",
			icon: "\u{F0463}",
			description: "",
			doneMeans: "",
			status: "waiting",
			version: 3,
			lastEventId: 1,
			othersLastEventId: 1,
			createdBy: "bot",
			createdAt: Date.now(),
			updatedAt: Date.now(),
			lastActivityAt: Date.now(),
			links: [],
			openWork: [],
			needsYou: false,
			waitingOn: [],
		};
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env())}
					text={
						"进度在 [#36 旧标题](oryn://item/36)，另见 [#37 别的](/items/37)。"
					}
				/>,
			),
		);
		const chip = await waitFor(() => {
			const el = container.querySelector('[data-work-item-chip="36"]');
			expect(el?.getAttribute("data-status")).toBe("waiting");
			return el as HTMLElement;
		});
		expect(chip.getAttribute("href")).toBe("/items/36");
		expect(chip.textContent).toContain("#36");
		expect(chip.textContent).toContain("修复 fork 快照");
		expect(chip.querySelector('[data-glyph="\u{F0463}"]')).not.toBeNull();
		expect(
			chip.querySelector(
				`[role="img"][aria-label="${t("workItems.status.waiting")}"]`,
			),
		).not.toBeNull();
		// 读不到的事项：链接文字作标题，没有状态图标，仍是站内 chip
		const old = container.querySelector('[data-work-item-chip="37"]');
		expect(old?.getAttribute("href")).toBe("/items/37");
		expect(old?.textContent).toContain("别的");
		expect(old?.querySelector('[role="img"]')).toBeNull();
		expect(container.querySelector("a[target]")).toBeNull();
	});

	it("线程 chip 带标题卡图标，标题去掉卡片前缀", async () => {
		resolveReply = (refs) =>
			refs.map((ref) => ({
				ref,
				kind: "thread",
				status: "ok",
				id: "T-a",
				title: "\u{F0463} FIX: 修复快照",
				state: "idle",
				href: "/t/T-a",
			}));
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(env())}
					text={"已开线程：<oryn://thread/T-a>"}
				/>,
			),
		);
		const chip = await waitFor(() => {
			const el = container.querySelector('[data-thread-chip="T-a"]');
			expect(el).not.toBeNull();
			return el as HTMLElement;
		});
		expect(chip.querySelector('[data-glyph="\u{F0463}"]')).not.toBeNull();
		expect(chip.textContent).toBe("修复快照");
	});
});

describe("AtomRef", () => {
	const entries = [
		{
			seq: 1,
			file: "s.jsonl",
			entryId: "u1",
			type: "message",
			payload: {
				type: "message",
				message: {
					role: "user",
					content: [
						{ type: "text", text: "看图" },
						{ type: "image", data: "iVBORw0KGgo=", mimeType: "image/png" },
					],
					richText: [
						"看图 ",
						{ type: "image", n: 1, ref: 1 },
						{ type: "secret", id: "github-token", n: 2 },
					],
				},
			},
		},
		{
			seq: 2,
			file: "s.jsonl",
			entryId: "a1",
			type: "message",
			payload: { type: "message", message: { role: "assistant", content: [] } },
		},
	] as unknown as Entry[];

	it("按之前的用户消息对号：IMG 独占一段内嵌原图，SEC 只显示名字，找不到的原样显示文字", () => {
		const e = env({ atoms: atomsBefore(entries, "a1") });
		const { container } = render(
			wrap(
				<Markdown
					embeds={markdownEmbeds(e)}
					text={"$$IMG1$$\n\n密钥 $$SEC2$$ 与 $$IMG9$$"}
				/>,
			),
		);
		expect(container.querySelector("img")?.getAttribute("src")).toBe(
			"data:image/png;base64,iVBORw0KGgo=",
		);
		const secret = container.querySelector('[data-token="secret"]');
		expect(secret?.textContent).toContain("github-token");
		expect(secret?.querySelector("[data-raw]")?.textContent).toBe("$$SEC2$$");
		expect(container.querySelector("[data-atom-missing]")?.textContent).toBe(
			"$$IMG9$$",
		);
		expect(container.querySelector(".katex")).toBeNull();
	});

	it("只看该条目之前的用户消息", () => {
		expect(atomsBefore(entries, "u1").size).toBe(0);
		expect([...atomsBefore(entries, "a1").keys()].sort()).toEqual([
			"IMG1",
			"SEC2",
		]);
	});
});
