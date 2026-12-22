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
import { handleOrbFetch, resetOrbFs, seedLinkedRepo } from "../../mock/orbfs";
import {
	getComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import { resetReviewDrafts, reviewKey } from "../../state/review-drafts";
import { getThreadStore, indexStore } from "../../state/stores";
import { pickOption } from "../../test/select";
import { ContextMenuHost } from "../ui/ContextMenu";
import ChangesPanel, { POLL_MS } from "./ChangesPanel";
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
