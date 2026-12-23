/**
 * 改动面板的审阅（T03 / T14 / T04）：按 T60「两仓各评一处，再选一处删除行」走一遍——主仓库与关联仓库各写一条私有评论、
 * 精确引用一行删除行、交给 agent；已看与 diff 哈希；草稿按仓库 / 范围隔离；全程只请求 orb 的 git 接口（不碰 GitHub）。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render as rtlRender,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import type { ReactElement, ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb, Thread } from "../../api/client";
import { qk } from "../../api/queries";
import i18n from "../../i18n";
import { installContextMenu } from "../../lib/context-menu/dispatch";
import { closeContextMenu } from "../../lib/context-menu/store";
import { textHash } from "../../lib/text-hash";
import {
	handleOrbFetch,
	resetOrbFs,
	seedBashSnapshot,
	seedLinkedRepo,
} from "../../mock/orbfs";
import {
	getComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import {
	getReviewDraft,
	resetReviewDrafts,
	reviewKey,
	setFileSeen,
} from "../../state/review-drafts";
import { getThreadStore, indexStore } from "../../state/stores";
import { pickOption } from "../../test/select";
import { ContextMenuHost } from "../ui/ContextMenu";
import ChangesPanel, { POLL_MS } from "./ChangesPanel";
import { setDiffSplit } from "./diff-view";
import { FileDiff } from "./FileDiff";
import { changesRootKey } from "./git";

vi.mock("../../state/terminals", () => ({
	terminalHub: { onExit: vi.fn(() => () => {}) },
}));

const t = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(k as "common.save", o);

const ORB = "orb-rev000000000000000000001";
const RPC = "packages/coding-agent/src/modes/rpc/rpc-mode.ts";
let urls: URL[];
let override: ((url: URL) => Response | null) | null;
let off: () => void;

function render(ui: ReactElement) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	qc.setQueryData(qk.projects, { projects: [] });
	const wrapper = ({ children }: { children: ReactNode }) => (
		<QueryClientProvider client={qc}>{children}</QueryClientProvider>
	);
	return rtlRender(
		<>
			<ContextMenuHost />
			{ui}
		</>,
		{ wrapper },
	);
}

beforeEach(() => {
	vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(600);
	resetOrbFs();
	localStorage.clear();
	resetReviewDrafts();
	resetComposerDrafts();
	urls = [];
	override = null;
	off = installContextMenu();
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			const url = new URL(req.url);
			urls.push(url);
			return (
				override?.(url) ??
				(await handleOrbFetch(req)) ??
				new Response(null, { status: 404 })
			);
		}),
	);
});

afterEach(() => {
	off();
	act(() => setDiffSplit(false));
	act(() => closeContextMenu());
	document.getSelection()?.removeAllRanges();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

/** 让线程带一个就绪的关联仓库 oryn-core（面板第一行出现仓库选择）。 */
function withLinked(threadId: string) {
	seedLinkedRepo(ORB, "oryn-core");
	indexStore.setState((s) => ({
		threads: {
			...s.threads,
			[threadId]: {
				id: threadId,
				linkedRepos: [
					{
						projectId: "P-core",
						projectName: "oryn-core",
						mountName: "oryn-core",
						repo: "Lynricsy/oryn-core",
						state: "ready",
					},
				],
			} as unknown as Thread,
		},
	}));
}

const filesList = () =>
	screen.findByRole("list", { name: t("changes.files") }, { timeout: 5000 });

/** 打开某个文件的 diff，返回第 `row` 行（`data-row`）。 */
async function openRow(path: string, row: number): Promise<HTMLElement> {
	const list = await filesList();
	fireEvent.click(within(list).getAllByTitle(path)[0] as HTMLElement);
	const rows = await screen.findByTestId("diff-rows");
	await waitFor(() =>
		expect(rows.querySelector(`[data-row="${row}"]`)).not.toBeNull(),
	);
	return rows.querySelector(`[data-row="${row}"]`) as HTMLElement;
}

function menuItem(name: string): HTMLElement {
	return within(screen.getByTestId("context-menu")).getByRole("menuitem", {
		name,
	});
}

/** 右键某一行 → 评论这一行 → 写正文 → 保存。 */
function commentOn(row: HTMLElement, body: string) {
	act(() => {
		fireEvent.contextMenu(row, { clientX: 5, clientY: 5 });
	});
	fireEvent.click(menuItem(t("review.addComment")));
	fireEvent.change(
		screen.getByRole("textbox", { name: t("review.bodyLabel") }),
		{
			target: { value: body },
		},
	);
	fireEvent.click(screen.getByRole("button", { name: t("common.save") }));
}

/** 选中某一行的文字后在上面右键。 */
function selectAndOpenMenu(row: HTMLElement) {
	const text = row.firstChild as Text;
	const range = document.createRange();
	range.setStart(text, 0);
	range.setEnd(text, text.length);
	const sel = document.getSelection();
	sel?.removeAllRanges();
	sel?.addRange(range);
	act(() => {
		fireEvent.contextMenu(row, { clientX: 5, clientY: 5 });
	});
}

const commentList = () => screen.queryByRole("list", { name: /^评论（\d+）$/ });
const progress = () => screen.getByTestId("review-progress");
const seenButton = (path: string) =>
	screen.getByRole("button", { name: t("review.seenFile", { path }) });
/** 线程主仓库「全部改动」视图落盘的已看记录。 */
const storedSeen = (threadId: string): Record<string, unknown> =>
	JSON.parse(
		localStorage.getItem(reviewKey({ threadId, scope: { scope: "all" } })) ??
			"{}",
	).fileSeen ?? {};
const repoFileUrl = (path: string) =>
	`${location.origin}/api/v1/orbs/${ORB}/fs/file?path=~/workspace/repo/${path}`;
/** 模拟 agent 改写仓库里的文件（mock 的 contentVersion 随之变化，夹具 patch 不变）。 */
async function writeRepoFile(path: string, body: BodyInit) {
	const res = await handleOrbFetch(
		new Request(repoFileUrl(path), { method: "PUT", body }),
	);
	expect(res?.ok).toBe(true);
}
const progressText = (seen: number) =>
	t("review.progress", {
		seen,
		total: document.querySelectorAll("li[data-change-path]").length,
	});

describe("改动面板的审阅", () => {
	it("T60：主仓库与关联仓库各评一处，精确引用一行删除行，交给 agent 汇总；不请求 GitHub", async () => {
		const T = "T-rev-t60";
		withLinked(T);
		render(<ChangesPanel threadId={T} orbId={ORB} />);

		commentOn(await openRow("src/main.ts", 6), "主仓库：greet 的参数从配置读");
		expect(
			within(commentList() as HTMLElement).getByText(
				"主仓库：greet 的参数从配置读",
			),
		).toBeInTheDocument();
		expect(
			screen.getByRole("button", {
				name: t("review.handoff.button", { n: 1 }),
			}),
		).toBeInTheDocument();

		// 换到关联仓库：主仓库的评论不在这个视图里
		pickOption(
			screen.getByRole("combobox", { name: t("changes.repo.label") }),
			/^oryn-core/,
		);
		const del = await openRow(RPC, 5);
		expect(commentList()).toBeNull();
		commentOn(del, "别删 ok 字段");

		// 选中删除行 → 请改这里：带挂载名、路径、旧行号与 @@ 头，只放进输入框
		selectAndOpenMenu(del);
		fireEvent.click(menuItem(t("review.changeHere")));
		expect(getComposerDraft(T).insert?.text).toBe(
			[
				`${t("review.quote.changeDiff")}\`${RPC}\` ${t("review.quote.old", { range: "1" })}${t("review.quote.repo", { repo: "oryn-core" })}`,
				"```diff",
				"@@ -1,1 +0,0 @@",
				"-\treturn { ok: true };",
				"```",
			].join("\n"),
		);

		fireEvent.click(
			screen.getByRole("button", {
				name: t("review.handoff.button", { n: 2 }),
			}),
		);
		await waitFor(() =>
			expect(getComposerDraft(T).insert?.text).toContain(
				t("review.handoff.title", { n: 2 }),
			),
		);
		const handoff = getComposerDraft(T).insert?.text ?? "";
		expect(handoff).toContain(
			t("review.handoff.repo", { repo: t("review.repoMain") }),
		);
		expect(handoff).toContain(t("review.handoff.repo", { repo: "oryn-core" }));
		expect(handoff).toContain(`### \`${RPC}\``);
		expect(handoff).toContain(
			`- @@ -1 @@ ${t("review.side.oldLine", { line: 1 })}`,
		);
		expect(handoff).toContain("别删 ok 字段");
		expect(handoff).toContain("### `src/main.ts`");
		expect(handoff).toContain(
			`- @@ +1 @@ ${t("review.side.newLine", { line: 1 })}`,
		);
		// 交付后没有待交付的评论
		await waitFor(() =>
			expect(screen.queryByRole("button", { name: /^交给 agent/ })).toBeNull(),
		);
		expect(urls.length).toBeGreaterThan(0);
		expect(
			urls.filter(
				(u) =>
					u.origin !== location.origin ||
					!u.pathname.startsWith(`/api/v1/orbs/${ORB}/git/`),
			),
		).toEqual([]);
	}, 20_000);

	it("切范围、切基线后看不到原视图的评论，切回来原样恢复", async () => {
		render(<ChangesPanel threadId="T-rev-iso" orbId={ORB} />);
		commentOn(await openRow("src/main.ts", 6), "只属于全部改动");
		const badge = () => screen.queryByTitle(t("review.commentCount", { n: 1 }));
		expect(badge()).not.toBeNull();
		const picker = screen.getByRole("combobox", {
			name: t("changes.scope.label"),
		});
		pickOption(picker, t("changes.scope.uncommitted"));
		await waitFor(() => expect(screen.queryByText("files.ts")).toBeNull());
		expect(badge()).toBeNull();
		pickOption(picker, /^全部改动/);
		await waitFor(() => expect(badge()).not.toBeNull());

		pickOption(picker, t("changes.scope.compareBranch"));
		fireEvent.change(await screen.findByRole("textbox"), {
			target: { value: "release/1.0" },
		});
		fireEvent.click(
			screen.getByRole("button", { name: t("changes.base.apply") }),
		);
		await waitFor(() =>
			expect(urls.at(-1)?.searchParams.get("base") ?? "release/1.0").toBe(
				"release/1.0",
			),
		);
		await waitFor(() => expect(badge()).toBeNull());
		fireEvent.click(
			screen.getByRole("button", { name: t("changes.base.reset") }),
		);
		await waitFor(() => expect(badge()).not.toBeNull());
	});

	it("已看：记下内容版本；手动刷新时内容不变保留，同行数换内容即取消；下一个未审跳到未看的文件", async () => {
		const T = "T-rev-seen";
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await filesList();
		expect(progress()).toHaveTextContent(progressText(0));
		fireEvent.click(seenButton("src/util.ts"));
		await waitFor(() => expect(progress()).toHaveTextContent(progressText(1)));
		expect(seenButton("src/util.ts")).toHaveAttribute("data-seen", "");
		expect(storedSeen(T)["src/util.ts"]).toEqual({
			v: expect.any(String),
		});

		// 前台刷新：内容没变，仍然已看
		const refresh = screen.getByRole("button", { name: t("changes.refresh") });
		const statuses = () =>
			urls.filter((u) => u.pathname.endsWith("/git/status")).length;
		let before = statuses();
		fireEvent.click(refresh);
		await waitFor(() => expect(statuses()).toBe(before + 1));
		expect(progress()).toHaveTextContent(progressText(1));

		// agent 又改了这个文件（行数不变，diff 的增删行数与夹具 patch 都没变）：版本变了即取消已看
		await writeRepoFile(
			"src/util.ts",
			'export function greet(name: string): string {\n\treturn "hi, " + name;\n}\n',
		);
		before = statuses();
		fireEvent.click(refresh);
		await waitFor(() => expect(statuses()).toBe(before + 1));
		await waitFor(() => expect(progress()).toHaveTextContent(progressText(0)));

		// 下一个未审：从头选中第一个未看的文件
		fireEvent.click(screen.getByRole("button", { name: t("review.next") }));
		const first = document.querySelector("li[data-change-path]");
		expect(first?.querySelector("button[aria-current='true']")).not.toBeNull();
	});

	it("二进制同路径同大小换内容：手动刷新即取消已看", async () => {
		render(<ChangesPanel threadId="T-rev-bin" orbId={ORB} />);
		await filesList();
		fireEvent.click(seenButton("data.bin"));
		await waitFor(() =>
			expect(seenButton("data.bin")).toHaveAttribute("data-seen", ""),
		);
		const res = await handleOrbFetch(new Request(repoFileUrl("data.bin")));
		const data = new Uint8Array(await (res as Response).arrayBuffer());
		// 同大小：只翻转一个字节
		data[1] = (data[1] ?? 0) ^ 1;
		await writeRepoFile("data.bin", data);
		fireEvent.click(screen.getByRole("button", { name: t("changes.refresh") }));
		await waitFor(() =>
			expect(seenButton("data.bin")).not.toHaveAttribute("data-seen"),
		);
	});

	it("后台轮询：未打开的文本文件同行数换内容即取消已看（不用拉 diff），内容不变保留", async () => {
		const T = "T-rev-poll";
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await filesList();
		fireEvent.click(seenButton("src/util.ts"));
		await waitFor(() => expect(progress()).toHaveTextContent(progressText(1)));
		vi.useFakeTimers();
		try {
			act(() => {
				getThreadStore(T)
					.getState()
					.patchLocal({ orb: { id: ORB, state: "ready" } as Orb });
			});
			const poll = async () => {
				const n = urls.length;
				await act(async () => {
					await vi.advanceTimersByTimeAsync(POLL_MS);
				});
				const fresh = urls.slice(n);
				expect(
					fresh.some(
						(u) =>
							u.pathname.endsWith("/git/status") &&
							u.searchParams.get("bg") === "true",
					),
				).toBe(true);
				return fresh;
			};
			await poll();
			expect(progress()).toHaveTextContent(progressText(1));

			await writeRepoFile(
				"src/util.ts",
				'export function greet(name: string): string {\n\treturn "yo, " + name;\n}\n',
			);
			const fresh = await poll();
			expect(progress()).toHaveTextContent(progressText(0));
			expect(fresh.some((u) => u.pathname.endsWith("/git/diff"))).toBe(false);
		} finally {
			vi.useRealTimers();
		}
	});

	it("拿不到内容版本的文件：已看只在本次会话有效、按钮注明，不写 localStorage，重新加载后消失", async () => {
		const T = "T-rev-temp";
		const view = render(<ChangesPanel threadId={T} orbId={ORB} />);
		await filesList();
		// 删除的文件没有 contentVersion
		fireEvent.click(seenButton("legacy.txt"));
		await waitFor(() =>
			expect(seenButton("legacy.txt")).toHaveAttribute("data-seen", "temp"),
		);
		expect(seenButton("legacy.txt")).toHaveAttribute(
			"title",
			t("review.seenTempHint", { path: "legacy.txt" }),
		);
		expect(progress()).toHaveTextContent(progressText(1));
		expect(storedSeen(T)).toEqual({});

		view.unmount();
		resetReviewDrafts();
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await filesList();
		expect(seenButton("legacy.txt")).not.toHaveAttribute("data-seen");
	});

	it("重命名文件：在删除行写的评论交给 agent 时按重命名前路径重拉 diff，不会过期", async () => {
		const T = "T-rev-rename";
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		commentOn(await openRow("docs/guide.md", 5), "标题别改");
		fireEvent.click(
			screen.getByRole("button", {
				name: t("review.handoff.button", { n: 1 }),
			}),
		);
		await waitFor(() =>
			expect(getComposerDraft(T).insert?.text).toContain(
				t("review.handoff.title", { n: 1 }),
			),
		);
		const handoff = getComposerDraft(T).insert?.text ?? "";
		expect(handoff).toContain("### `docs/guide.md`");
		expect(handoff).toContain(
			`- @@ -1 @@ ${t("review.side.oldLine", { line: 1 })}`,
		);
		expect(handoff).toContain("标题别改");
		const last = urls.findLast(
			(u) =>
				u.pathname.endsWith("/git/diff") &&
				u.searchParams.get("path") === "docs/guide.md",
		);
		expect(last?.searchParams.get("oldPath")).toBe("docs/old-guide.md");
	});

	it("两个目录下的同名文件：精确引用与交给 agent 的分组都写出目录", async () => {
		const T = "T-rev-roots";
		const ROOT = "/home/user/workspace/repo";
		const dirLabel = t("review.repoDir", { root: ROOT });
		localStorage.setItem(changesRootKey(T), ROOT);
		const first = render(<ChangesPanel threadId={T} orbId={ORB} />);
		const row = await openRow("src/main.ts", 6);
		commentOn(row, "选定目录里的评论");
		selectAndOpenMenu(row);
		fireEvent.click(menuItem(t("review.changeHere")));
		expect(getComposerDraft(T).insert?.text.split("\n")[0]).toContain(
			t("review.quote.repo", { repo: dirLabel }),
		);
		first.unmount();

		localStorage.removeItem(changesRootKey(T));
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		commentOn(await openRow("src/main.ts", 6), "工作目录里的评论");
		fireEvent.click(
			screen.getByRole("button", {
				name: t("review.handoff.button", { n: 2 }),
			}),
		);
		await waitFor(() =>
			expect(getComposerDraft(T).insert?.text).toContain(
				t("review.handoff.title", { n: 2 }),
			),
		);
		const handoff = getComposerDraft(T).insert?.text ?? "";
		const headers = handoff
			.split("\n")
			.filter((l) => l.startsWith(t("review.handoff.repo", { repo: "" })));
		expect(headers.sort()).toEqual(
			[
				t("review.handoff.repo", { repo: t("review.repoMain") }),
				t("review.handoff.repo", { repo: dirLabel }),
			].sort(),
		);
	});
});

/** 60 行上下文、两删三增的文件（mock 的「回看命令」夹具），第 8～9 行为删除、10～12 行为新增。 */
const LONG = "web/src/review/options.ts";
const diffUrls = () => urls.filter((u) => u.pathname.endsWith("/git/diff"));
const row = (n: number) =>
	screen
		.getByTestId("diff-rows")
		.querySelector(`[data-row="${n}"]`) as HTMLElement;
const expandButtons = () =>
	screen.queryAllByRole("button", {
		name: t("changes.diff.expand", { n: 20 }),
	});
async function expandOnce() {
	fireEvent.click(expandButtons()[0] as HTMLElement);
	await waitFor(() => expect(row(7)).toHaveTextContent("option40 "));
}

describe("并排显示", () => {
	beforeEach(() => seedBashSnapshot(ORB, "unused"));

	/** 右键某行「请改这里」插进输入框的文本。 */
	function quoteOf(threadId: string, el: HTMLElement): string | undefined {
		act(() => {
			fireEvent.contextMenu(el, { clientX: 5, clientY: 5 });
		});
		fireEvent.click(menuItem(t("review.changeHere")));
		return getComposerDraft(threadId).insert?.text;
	}

	it("开关记在本机；同一行的精确引用与评论位置和单栏一致，单词级高亮两种排版都有", async () => {
		const T = "T-split";
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await openRow(LONG, 8);
		const targets = [7, 8, 9, 10, 12, 13];
		const single = targets.map((n) => quoteOf(T, row(n)));
		const words = () =>
			Array.from(
				screen.getByTestId("diff-rows").querySelectorAll(".tv-diff-word"),
			).map((e) => e.textContent);
		const marked = words();
		expect(marked).toEqual(expect.arrayContaining(["3", "5", "500", "800"]));

		fireEvent.click(
			screen.getByRole("button", { name: t("changes.diff.split") }),
		);
		expect(localStorage.getItem("oryn.diff.split")).toBe("1");
		const cells = Array.from(
			screen.getByTestId("diff-rows").querySelectorAll('[data-side="old"]'),
		).filter((e) => e.getAttribute("data-row") === "8");
		expect(cells).toHaveLength(1);
		// 删除行与它对应的新增行在同一显示行的左右两格
		expect(
			(cells[0] as HTMLElement).parentElement
				?.querySelector('[data-side="new"]')
				?.getAttribute("data-row"),
		).toBe("10");
		expect(row(8)).toHaveAttribute("data-no", "61 −");
		expect(row(10)).toHaveAttribute("data-no", "61 +");
		expect(targets.map((n) => quoteOf(T, row(n)))).toEqual(single);
		expect(words().toSorted()).toEqual(marked.toSorted());

		commentOn(row(9), "旧侧的超时");
		expect(
			within(commentList() as HTMLElement).getByText(
				t("review.side.oldLine", { line: 62 }),
			),
		).toBeInTheDocument();
		expect(row(9)).toHaveAttribute("data-comment");
		expect(row(8)).not.toHaveAttribute("data-comment");
	});

	/** 从一侧的格子按下拖选到 `end`，在起点上右键。 */
	function dragSelect(
		from: HTMLElement,
		end: { node: Node; offset: number },
	): void {
		fireEvent.pointerDown(from, { button: 0 });
		const range = document.createRange();
		range.setStart(from.firstChild as Text, 0);
		range.setEnd(end.node, end.offset);
		const sel = document.getSelection();
		sel?.removeAllRanges();
		sel?.addRange(range);
		act(() => {
			fireEvent.contextMenu(from, { clientX: 5, clientY: 5 });
		});
	}
	const cell = (n: number, side: "old" | "new") =>
		screen
			.getByTestId("diff-rows")
			.querySelector(`[data-row="${n}"][data-side="${side}"]`) as HTMLElement;
	const contentEnd = (el: HTMLElement) => ({
		node: el as Node,
		offset: el.childNodes.length,
	});

	it("从一侧跨行拖选：引用与评论只含那一侧选中的行，选区停在别的格子边界上也不多带", async () => {
		const T = "T-split-drag";
		setDiffSplit(true);
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await openRow(LONG, 8);
		const explain = () => {
			fireEvent.click(menuItem(t("review.explainHere")));
			return getComposerDraft(T).insert?.text.split("\n");
		};

		// 右侧新 60–61：旧 61、62 在左栏，没有选中
		dragSelect(cell(7, "new"), contentEnd(cell(10, "new")));
		const right = explain();
		expect(right?.[2]).toBe("@@ -60,1 +60,2 @@");
		expect(right?.slice(3, -1).map((l) => l[0])).toEqual([" ", "+"]);

		// 右侧新 62–63，终点停在下一行左栏格子的开头：右栏两行都在，下一行的上下文不算
		dragSelect(cell(11, "new"), { node: cell(13, "old"), offset: 0 });
		const adds = explain();
		expect(adds?.[2]).toBe("@@ -62,0 +62,2 @@");
		expect(adds?.slice(3, -1).map((l) => l[0])).toEqual(["+", "+"]);

		// 左侧旧 61–62
		dragSelect(cell(8, "old"), contentEnd(cell(9, "old")));
		const left = explain();
		expect(left?.[2]).toBe("@@ -61,2 +60,0 @@");
		expect(left?.slice(3, -1).map((l) => l[0])).toEqual(["-", "-"]);

		// 评论锚在这一侧选中的最后一行
		dragSelect(cell(7, "old"), contentEnd(cell(9, "old")));
		fireEvent.click(menuItem(t("review.addComment")));
		fireEvent.change(
			screen.getByRole("textbox", { name: t("review.bodyLabel") }),
			{ target: { value: "左栏的评论" } },
		);
		fireEvent.click(screen.getByRole("button", { name: t("common.save") }));
		expect(
			within(commentList() as HTMLElement).getByText(
				t("review.side.oldLine", { line: 62 }),
			),
		).toBeInTheDocument();
	});

	it("从一侧拖选到改动后的上下文行：评论锚在这一侧的行号，引用原文也取这一侧", async () => {
		const T = "T-split-context";
		setDiffSplit(true);
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await openRow(LONG, 8);
		const comment = (body: string) => {
			fireEvent.click(menuItem(t("review.addComment")));
			fireEvent.change(
				screen.getByRole("textbox", { name: t("review.bodyLabel") }),
				{ target: { value: body } },
			);
			fireEvent.click(screen.getByRole("button", { name: t("common.save") }));
			return getReviewDraft(
				reviewKey({ threadId: T, scope: { scope: "all" } }),
			).comments.find((c) => c.body === body);
		};

		// 第 13 行是两侧共有的上下文：旧 63 / 新 64
		dragSelect(cell(8, "old"), contentEnd(cell(13, "old")));
		const left = comment("左栏");
		expect(left).toMatchObject({ side: "old", line: 63 });
		expect(left?.quote).toContain("timeout = 30_000");
		expect(left?.quote).not.toContain("timeout = 45_000");
		expect(cell(13, "old")).toHaveAttribute("data-comment");
		expect(cell(13, "new")).not.toHaveAttribute("data-comment");

		dragSelect(cell(10, "new"), contentEnd(cell(13, "new")));
		const right = comment("右栏");
		expect(right).toMatchObject({ side: "new", line: 64 });
		expect(right?.quote).toContain("timeout = 45_000");
		expect(right?.quote).not.toContain("timeout = 30_000");
		expect(cell(13, "new")).toHaveAttribute("data-comment");
	});

	it("行高按实际字号量出：大字号下每行更高，展开后的滚动补偿也按它算", async () => {
		// 大字号档：13.5px 字号的 1.5 倍行高
		vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(20);
		render(<ChangesPanel threadId="T-scale" orbId={ORB} />);
		await openRow(LONG, 8);
		expect(row(8).style.height).toBe("20px");
		expect(row(8).style.lineHeight).toBe("20px");
		await expandOnce();
		expect(
			screen.getByTestId("diff-rows").closest(".overflow-auto")?.scrollTop,
		).toBe(400);
	});

	it("区域太窄时强制单栏，也不显示开关；本机的选择不变", async () => {
		vi.stubGlobal(
			"ResizeObserver",
			class {
				observe() {}
				unobserve() {}
				disconnect() {}
			},
		);
		vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
			width: 390,
			height: 600,
			top: 0,
			left: 0,
			right: 390,
			bottom: 600,
			x: 0,
			y: 0,
			toJSON: () => ({}),
		});
		setDiffSplit(true);
		render(<ChangesPanel threadId="T-split-narrow" orbId={ORB} />);
		await openRow(LONG, 8);
		expect(
			screen.queryByRole("button", { name: t("changes.diff.split") }),
		).toBeNull();
		expect(
			screen.getByTestId("diff-rows").querySelector("[data-side]"),
		).toBeNull();
		expect(localStorage.getItem("oryn.diff.split")).toBe("1");
	});
});

describe("展开上下文", () => {
	beforeEach(() => seedBashSnapshot(ORB, "unused"));

	it("每次多 20 行重新请求，已有评论与已看不受影响；展开出来的行上写的评论在重新打开、交给 agent 后仍能定位", async () => {
		const T = "T-expand";
		const { unmount } = render(<ChangesPanel threadId={T} orbId={ORB} />);
		await openRow(LONG, 8);
		expect(expandButtons()).toHaveLength(2);
		fireEvent.click(
			screen.getAllByRole("button", {
				name: t("review.seenFile", { path: LONG }),
			})[0] as HTMLElement,
		);
		await waitFor(() => expect(storedSeen(T)).toHaveProperty([LONG]));
		commentOn(row(10), "重试次数读配置");
		await expandOnce();
		expect(diffUrls().at(-1)?.searchParams.get("context")).toBe("23");
		expect(row(30)).toHaveAttribute("data-comment");
		// 上方多出 20 行 × 18px：滚动位置跟着走，正在看的那几行留在原处
		expect(
			screen.getByTestId("diff-rows").closest(".overflow-auto")?.scrollTop,
		).toBe(360);
		expect(storedSeen(T)).toHaveProperty([LONG]);

		commentOn(row(7), "展开出来的行");
		const lines = () =>
			within(commentList() as HTMLElement)
				.getAllByRole("listitem")
				.map((li) => [
					li.dataset.status,
					li.querySelector("button")?.textContent,
				]);
		const expected = [
			["open", t("review.side.newLine", { line: 40 })],
			["open", t("review.side.newLine", { line: 61 })],
		];
		expect(lines()).toEqual(expected);

		// 重新打开：从 localStorage 读回，按需要的行数拉 diff，两条都还在原行
		unmount();
		resetReviewDrafts();
		urls = [];
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await openRow(LONG, 30);
		expect(diffUrls()[0]?.searchParams.get("context")).toBe("23");
		expect(lines()).toEqual(expected);
		expect(row(7)).toHaveAttribute("data-comment");

		fireEvent.click(
			screen.getByRole("button", {
				name: t("review.handoff.button", { n: 2 }),
			}),
		);
		await waitFor(() =>
			expect(getComposerDraft(T).insert?.text).toContain(
				t("review.handoff.title", { n: 2 }),
			),
		);
		expect(getComposerDraft(T).insert?.text).toContain("@@ +40 @@");
	}, 20_000);

	it("只能按 patch 哈希判断的「已看」：展开后的 patch 不同也不取消", async () => {
		const key = reviewKey({ threadId: "T-hash", scope: { scope: "all" } });
		const patch = "@@ -9,2 +9,2 @@\n l9\n-l10\n+x10\n";
		setFileSeen(key, "a.ts", { h: textHash(patch), temp: true });
		render(
			<FileDiff
				target={{ orbId: ORB, threadId: "T-hash", scope: { scope: "all" } }}
				file={{
					path: "a.ts",
					status: "modified",
					staged: "none",
					binary: false,
				}}
				refresh={{ n: 0, bg: false }}
				review={{ key, repo: "r", onComment: () => {} }}
				source={{
					key: "s",
					repo: "r",
					load: async (_f, _s, context) => ({
						path: "a.ts",
						kind: "text",
						truncated: false,
						patch: context ? "@@ -8,3 +8,3 @@\n l8\n l9\n-l10\n+x10\n" : patch,
					}),
				}}
			/>,
		);
		await waitFor(() => expect(expandButtons()).toHaveLength(1));
		fireEvent.click(expandButtons()[0] as HTMLElement);
		await screen.findByText("l8");
		expect(getReviewDraft(key).fileSeen).toHaveProperty(["a.ts"]);
	});

	it("展开失败：保留原来的 diff，可以再试", async () => {
		render(<ChangesPanel threadId="T-expand-fail" orbId={ORB} />);
		await openRow(LONG, 8);
		override = (url) =>
			url.searchParams.get("context") === "23"
				? new Response(JSON.stringify({ code: "git_failed", message: "x" }), {
						status: 500,
						headers: { "Content-Type": "application/json" },
					})
				: null;
		fireEvent.click(expandButtons()[0] as HTMLElement);
		await waitFor(() =>
			expect(diffUrls().at(-1)?.searchParams.get("context")).toBe("23"),
		);
		await waitFor(() => expect(expandButtons()[0]).toBeEnabled());
		expect(row(8)).toHaveTextContent("limit: 3");
		override = null;
		await expandOnce();
	});
});
