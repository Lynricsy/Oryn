/**
 * 行评论（T04）不丢、找得到：文件因 agent 提交 / 还原离开改动列表后，正在写的正文留着、已保存的仍能查看 / 复制 / 删除 /
 * 交给 agent；换线程、刷新页面后能接着写；本机存储写不进去时不当作已保存。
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
import {
	handleOrbFetch,
	resetOrbFs,
	seedLinkedRepo,
	settleRepoFile,
} from "../../mock/orbfs";
import {
	getComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import {
	type ReviewComment,
	type ReviewView,
	reviewKey,
} from "../../state/review-drafts";
import { getThreadStore, indexStore } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { pickOption } from "../../test/select";
import { ConfirmHost } from "../ui/ConfirmHost";
import { ContextMenuHost } from "../ui/ContextMenu";
import ChangesPanel, { POLL_MS } from "./ChangesPanel";
import { setDiffSplit } from "./diff-view";

vi.mock("../../state/terminals", () => ({
	terminalHub: { onExit: vi.fn(() => () => {}) },
}));

const t = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(k as "common.save", o);

const ORB = "orb-unsaved0000000000000001";
const MAIN = "src/main.ts";
/** `src/main.ts` 新侧第 1 行的引用原文（夹具 patch 里新侧的前三行）。 */
const QUOTE = '\tconsole.log(greet("oryn"));\n}\n';
const ALL = { scope: "all" } as const;
const UNCOMMITTED = { scope: "uncommitted" } as const;

let off: () => void;
let override: ((url: URL) => Response | null) | null;

function render(ui: ReactElement) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	qc.setQueryData(qk.projects, { projects: [] });
	const wrapper = ({ children }: { children: ReactNode }) => (
		<QueryClientProvider client={qc}>{children}</QueryClientProvider>
	);
	return rtlRender(
		<>
			<ContextMenuHost />
			<ConfirmHost />
			{ui}
		</>,
		{ wrapper },
	);
}

/** 模拟重新打开页面：内存缓存全部作废，只剩 localStorage。 */
const reloadPage = () =>
	act(() => {
		window.dispatchEvent(new StorageEvent("storage", { key: null }));
	});

beforeEach(() => {
	vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(600);
	resetOrbFs();
	localStorage.clear();
	setDiffSplit(false);
	reloadPage();
	resetComposerDrafts();
	override = null;
	off = installContextMenu();
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			return (
				override?.(new URL(req.url)) ??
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
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	toastsStore.setState({ toasts: [] });
});

const button = (name: string) => screen.getByRole("button", { name });
const editor = () =>
	screen.queryByRole("textbox", {
		name: t("review.bodyLabel"),
	}) as HTMLTextAreaElement | null;
const write = (body: string) =>
	fireEvent.change(editor() as HTMLTextAreaElement, {
		target: { value: body },
	});
const listed = (path: string) =>
	document.querySelector(`li[data-change-path="${path}"]`);
/** 某个视图落盘的评论。 */
const stored = (view: ReviewView): ReviewComment[] =>
	JSON.parse(localStorage.getItem(reviewKey(view)) ?? "{}").comments ?? [];
const handoffText = (threadId: string) =>
	getComposerDraft(threadId).insert?.text ?? "";

async function pickUncommitted() {
	pickOption(
		screen.getByRole("combobox", { name: t("changes.scope.label") }),
		t("changes.scope.uncommitted"),
	);
	// 「未提交」里没有已提交的文件
	await waitFor(() => expect(listed("src/files.ts")).toBeNull());
}

/** 打开文件、右键第 6 行（新侧第 1 行）→「评论这一行」。 */
async function startComment(path = MAIN, row = 6) {
	await waitFor(() => expect(listed(path)).not.toBeNull());
	fireEvent.click(
		listed(path)?.querySelector("button[aria-current]") as HTMLElement,
	);
	const at = () =>
		screen
			.queryByTestId("diff-rows")
			?.querySelector(`[data-row="${row}"]`) as HTMLElement;
	await waitFor(() => expect(at()).toBeTruthy());
	act(() => {
		fireEvent.contextMenu(at(), { clientX: 5, clientY: 5 });
	});
	fireEvent.click(
		within(screen.getByTestId("context-menu")).getByRole("menuitem", {
			name: t("review.addComment"),
		}),
	);
}

const save = () => fireEvent.click(button(t("common.save")));

/** 每 10 秒一次的后台刷新，走两轮。 */
async function backgroundRefresh(threadId: string) {
	vi.useFakeTimers();
	try {
		act(() => {
			getThreadStore(threadId)
				.getState()
				.patchLocal({ orb: { id: ORB, state: "ready" } as Orb });
		});
		await act(async () => {
			await vi.advanceTimersByTimeAsync(POLL_MS * 2);
		});
		act(() => {
			getThreadStore(threadId)
				.getState()
				.patchLocal({ orb: { id: ORB, state: "frozen" } as unknown as Orb });
		});
	} finally {
		vi.useRealTimers();
	}
}

async function handOff(threadId: string, n: number): Promise<string> {
	fireEvent.click(button(t("review.handoff.button", { n })));
	await waitFor(() =>
		expect(handoffText(threadId)).toContain(t("review.handoff.title", { n })),
	);
	return handoffText(threadId);
}

/** 一条交付文本：位置行 + 引用 + 正文。 */
const item = (at: string, quote: string, body: string) =>
	[
		`- ${at}`,
		"  ```",
		...quote.split("\n").map((l) => `  ${l}`),
		"  ```",
		`  ${t("review.handoff.comment")}${body}`,
	].join("\n");
const located = () => `@@ +1 @@ ${t("review.side.newLine", { line: 1 })}`;
const moved = () =>
	t("review.handoff.moved", {
		at: t("review.side.newLine", { line: 1 }),
	});

describe.each([
	{ scope: UNCOMMITTED, how: "commit", gone: true, split: false },
	{ scope: UNCOMMITTED, how: "restore", gone: true, split: true },
	{ scope: ALL, how: "commit", gone: false, split: true },
	{ scope: ALL, how: "restore", gone: true, split: false },
] as const)(
	"$scope.scope 范围，agent $how 了文件（并排 $split）",
	({ scope, how, gone, split }) => {
		const T = `T-un-${scope.scope}-${how}`;
		const open = async () => {
			setDiffSplit(split);
			const view = render(<ChangesPanel threadId={T} orbId={ORB} />);
			await waitFor(() => expect(listed(MAIN)).not.toBeNull());
			if (scope === UNCOMMITTED) await pickUncommitted();
			return view;
		};

		it("写到一半：评论框、正文与焦点都不变，保存后按原文交给 agent", async () => {
			await open();
			await startComment();
			write("写到一半");
			const box = editor();
			expect(box).toHaveFocus();
			act(() => settleRepoFile(ORB, MAIN, how));
			await backgroundRefresh(T);
			expect(listed(MAIN) === null).toBe(gone);
			expect(editor()).toBe(box);
			expect(box).toHaveValue("写到一半");
			expect(box).toHaveFocus();

			write("写到一半，写完了");
			save();
			expect(editor()).toBeNull();
			expect(stored({ threadId: T, scope })).toMatchObject([
				{ path: MAIN, line: 1, quote: QUOTE, body: "写到一半，写完了" },
			]);
			const text = await handOff(T, 1);
			expect(text).toContain(`### \`${MAIN}\``);
			expect(text).toContain(
				item(gone ? moved() : located(), QUOTE, "写到一半，写完了"),
			);
			expect(text.includes("@@")).toBe(!gone);
		});

		it("已保存的：在「评论」里看得到来源、原文与正文，能复制、能交给 agent、能删除", async () => {
			const copied = vi.fn(async (_text: string) => {});
			vi.stubGlobal("navigator", {
				...navigator,
				clipboard: { writeText: copied },
			});
			await open();
			await startComment();
			write("参数从配置读");
			save();
			act(() => settleRepoFile(ORB, MAIN, how));
			await backgroundRefresh(T);
			expect(listed(MAIN) === null).toBe(gone);

			fireEvent.click(button(t("review.comments", { n: 1 })));
			const dialog = screen.getByRole("dialog", {
				name: t("review.overview.title"),
			});
			expect(dialog).toHaveTextContent(
				`${t("review.repoMain")} · ${
					scope === ALL
						? t("changes.scope.all")
						: t("review.handoff.uncommitted")
				}`,
			);
			const li = within(
				within(dialog).getByRole("list", { name: MAIN }),
			).getByRole("listitem");
			// 打开时按当前 diff 核对过位置
			await waitFor(() =>
				expect(li).toHaveAttribute("data-status", gone ? "stale" : "open"),
			);
			expect(li).toHaveTextContent("参数从配置读");
			expect(li.querySelector("pre")?.textContent).toBe(QUOTE);
			fireEvent.click(
				within(li).getByRole("button", { name: t("common.copy") }),
			);
			await waitFor(() => expect(copied).toHaveBeenCalled());
			expect(copied.mock.calls[0]?.[0]).toContain(
				item(gone ? moved() : located(), QUOTE, "参数从配置读"),
			);

			fireEvent.click(
				within(dialog).getByRole("button", {
					name: t("review.handoff.button", { n: 1 }),
				}),
			);
			await waitFor(() =>
				expect(handoffText(T)).toContain(
					item(gone ? moved() : located(), QUOTE, "参数从配置读"),
				),
			);

			// 交付后仍找得到，删掉才没有
			await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
			fireEvent.click(button(t("review.comments", { n: 1 })));
			const again = screen.getByRole("dialog");
			expect(again).toHaveTextContent(t("review.status.sent"));
			fireEvent.click(
				within(again).getByRole("button", { name: t("review.remove") }),
			);
			expect(again).toHaveTextContent(t("review.overview.empty"));
			expect(stored({ threadId: T, scope })).toEqual([]);
		});
	},
);

describe("没写完的评论接着写", () => {
	it("切走线程（或关掉面板）再回来、刷新页面：不抢焦点，按钮里接着写；存回原来的范围，不串到别的范围", async () => {
		const T = "T-un-resume";
		const first = render(<ChangesPanel threadId={T} orbId={ORB} />);
		await waitFor(() => expect(listed(MAIN)).not.toBeNull());
		await pickUncommitted();
		await startComment();
		write("未提交范围里的半句");
		first.unmount();

		// 别的线程看不到
		const other = render(<ChangesPanel threadId="T-un-other" orbId={ORB} />);
		await waitFor(() => expect(listed(MAIN)).not.toBeNull());
		expect(
			screen.queryByRole("button", {
				name: t("review.unsaved.resume", { n: 1 }),
			}),
		).toBeNull();
		other.unmount();

		reloadPage();
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await waitFor(() => expect(listed(MAIN)).not.toBeNull());
		expect(editor()).toBeNull();
		fireEvent.click(button(t("review.unsaved.resume", { n: 1 })));
		expect(editor()).toHaveValue("未提交范围里的半句");
		write("未提交范围里的整句");
		save();
		expect(stored({ threadId: T, scope: UNCOMMITTED })).toMatchObject([
			{ body: "未提交范围里的整句", quote: QUOTE },
		]);
		expect(stored({ threadId: T, scope: ALL })).toEqual([]);
		expect(
			screen.queryByRole("button", {
				name: t("review.unsaved.resume", { n: 1 }),
			}),
		).toBeNull();
	});

	it("改已有评论改到一半：原评论不变，回来接着改，保存后还是那一条", async () => {
		const T = "T-un-edit";
		const first = render(<ChangesPanel threadId={T} orbId={ORB} />);
		await startComment();
		write("原来的意见");
		save();
		fireEvent.click(button(t("review.edit")));
		expect(editor()).toHaveValue("原来的意见");
		write("原来的意见，改到一半");
		first.unmount();
		reloadPage();
		act(() => settleRepoFile(ORB, MAIN, "restore"));

		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await waitFor(() => expect(listed("src/util.ts")).not.toBeNull());
		const id = stored({ threadId: T, scope: ALL })[0]?.id;
		expect(stored({ threadId: T, scope: ALL })[0]?.body).toBe("原来的意见");
		fireEvent.click(button(t("review.unsaved.resume", { n: 1 })));
		write("改完的意见");
		save();
		expect(stored({ threadId: T, scope: ALL })).toMatchObject([
			{ id, body: "改完的意见" },
		]);
	});

	it("写的时候关联仓库掉出就绪列表、面板退回主仓库：评论框还在，存进关联仓库", async () => {
		const T = "T-un-repo";
		const setLinked = (state: "ready" | "failed") =>
			indexStore.setState((s) => ({
				threads: {
					...s.threads,
					[T]: {
						id: T,
						linkedRepos: [
							{
								projectId: "P-core",
								projectName: "oryn-core",
								mountName: "oryn-core",
								repo: "Lynricsy/oryn-core",
								state,
							},
						],
					} as unknown as Thread,
				},
			}));
		seedLinkedRepo(ORB, "oryn-core");
		setLinked("ready");
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		pickOption(
			screen.getByRole("combobox", { name: t("changes.repo.label") }),
			/^oryn-core/,
		);
		await startComment("notes/session-seq.md", 5);
		write("关联仓库的半句");
		act(() => setLinked("failed"));
		await waitFor(() => expect(listed(MAIN)).not.toBeNull());
		expect(editor()).toHaveValue("关联仓库的半句");
		save();
		expect(
			stored({ threadId: T, mount: "oryn-core", scope: ALL }),
		).toMatchObject([{ path: "notes/session-seq.md", body: "关联仓库的半句" }]);
		expect(stored({ threadId: T, scope: ALL })).toEqual([]);
		const text = await handOff(T, 1);
		expect(text).toContain(t("review.handoff.repo", { repo: "oryn-core" }));
	});

	it("在同一行再点「评论这一行」接着原来的写；多条没写完时到「全部评论」里挑或放弃", async () => {
		const T = "T-un-many";
		const reopen = () => render(<ChangesPanel threadId={T} orbId={ORB} />);
		let view = reopen();
		await startComment();
		write("第一条");
		view.unmount();
		view = reopen();
		await startComment();
		expect(editor()).toHaveValue("第一条");
		view.unmount();
		view = reopen();
		await startComment("src/util.ts", 7);
		expect(editor()).toHaveValue("");
		write("第二条");
		act(() => settleRepoFile(ORB, "src/util.ts", "restore"));
		view.unmount();
		reloadPage();
		reopen();
		fireEvent.click(
			await screen.findByRole("button", {
				name: t("review.unsaved.resume", { n: 2 }),
			}),
		);
		const rows = () =>
			Array.from(
				screen
					.getByRole("dialog", { name: t("review.overview.title") })
					.querySelectorAll<HTMLElement>("li[data-unsaved-comment]"),
			);
		expect(rows().map((r) => r.lastElementChild?.textContent)).toEqual([
			"第一条",
			"第二条",
		]);
		fireEvent.click(
			within(rows()[0] as HTMLElement).getByRole("button", {
				name: t("review.unsaved.discard"),
			}),
		);
		fireEvent.click(
			within(
				screen.getByRole("dialog", { name: t("review.unsaved.discardTitle") }),
			).getByRole("button", { name: t("review.unsaved.discard") }),
		);
		await waitFor(() => expect(rows()).toHaveLength(1));
		fireEvent.click(
			within(rows()[0] as HTMLElement).getByRole("button", {
				name: t("review.unsaved.continue"),
			}),
		);
		expect(editor()).toHaveValue("第二条");
	});
});

describe("取消与输入法", () => {
	const discardDialog = () =>
		screen.queryByRole("dialog", { name: t("review.unsaved.discardTitle") });
	const unsavedKeys = () =>
		Object.keys(localStorage).filter((k) =>
			k.startsWith("oryn.review-unsaved."),
		);

	it("没写内容直接关；写过的先问，不放弃就留着，确认后丢弃", async () => {
		render(<ChangesPanel threadId="T-un-cancel" orbId={ORB} />);
		await startComment();
		fireEvent.keyDown(window, { key: "Escape" });
		await waitFor(() => expect(editor()).toBeNull());
		expect(discardDialog()).toBeNull();

		await startComment();
		write("改主意了");
		fireEvent.keyDown(window, { key: "Escape" });
		await waitFor(() => expect(discardDialog()).not.toBeNull());
		fireEvent.click(
			within(discardDialog() as HTMLElement).getByRole("button", {
				name: t("common.cancel"),
			}),
		);
		await waitFor(() => expect(discardDialog()).toBeNull());
		expect(editor()).toHaveValue("改主意了");

		fireEvent.click(button(t("common.cancel")));
		await waitFor(() => expect(discardDialog()).not.toBeNull());
		fireEvent.click(
			within(discardDialog() as HTMLElement).getByRole("button", {
				name: t("review.unsaved.discard"),
			}),
		);
		await waitFor(() => expect(editor()).toBeNull());
		expect(unsavedKeys()).toEqual([]);
	});

	it("组字中的 Esc 与 Ctrl+Enter 交给输入法，不关也不保存", async () => {
		const T = "T-un-ime";
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await startComment();
		const box = editor() as HTMLTextAreaElement;
		fireEvent.compositionStart(box);
		write("ping");
		fireEvent.keyDown(box, { key: "Escape", isComposing: true });
		fireEvent.keyDown(box, { key: "Enter", ctrlKey: true, isComposing: true });
		expect(discardDialog()).toBeNull();
		expect(editor()).toBe(box);
		expect(stored({ threadId: T, scope: ALL })).toEqual([]);
		fireEvent.compositionEnd(box);
		write("评");
		fireEvent.keyDown(box, { key: "Enter", ctrlKey: true });
		expect(stored({ threadId: T, scope: ALL })).toMatchObject([{ body: "评" }]);
	});
});

describe("本机存储写不进去", () => {
	const full = () =>
		vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
			throw new DOMException("full", "QuotaExceededError");
		});
	const leaving = () => {
		const e = new Event("beforeunload", { cancelable: true });
		window.dispatchEvent(e);
		return e.defaultPrevented;
	};

	it("保存失败：提示、评论框和正文留着、不出现在评论里；空间腾出来后再存成功", async () => {
		const T = "T-un-quota";
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await startComment();
		const quota = full();
		write("存不下的意见");
		expect(screen.getByRole("alert")).toHaveTextContent(
			t("review.store.draftFailed"),
		);
		expect(leaving()).toBe(true);
		save();
		expect(screen.getByRole("alert")).toHaveTextContent(
			t("review.store.saveFailed"),
		);
		expect(editor()).toHaveValue("存不下的意见");
		expect(
			screen.queryByRole("button", { name: t("review.comments", { n: 1 }) }),
		).toBeNull();

		quota.mockRestore();
		save();
		expect(editor()).toBeNull();
		expect(stored({ threadId: T, scope: ALL })).toMatchObject([
			{ body: "存不下的意见" },
		]);
		expect(leaving()).toBe(false);
	});

	it("标为已处理没写进去：提示，状态不变；交付没记下来也说明", async () => {
		const T = "T-un-quota-ops";
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await startComment();
		write("一条意见");
		save();
		full();
		fireEvent.click(button(t("review.markDone")));
		const toasts = () => toastsStore.getState().toasts.map((x) => x.text);
		expect(toasts()).toContain(t("review.store.changeFailed"));
		expect(button(t("review.handoff.button", { n: 1 }))).toBeInTheDocument();
		await handOff(T, 1);
		await waitFor(() =>
			expect(toasts()).toContain(t("review.store.sentFailed", { n: 1 })),
		);
		// 这次会话里记得已交付，不会再交一遍
		expect(
			screen.queryByRole("button", {
				name: t("review.handoff.button", { n: 1 }),
			}),
		).toBeNull();
	});
});

describe("已保存的评论", () => {
	const old = (id: string, over: Partial<ReviewComment>): ReviewComment => ({
		id,
		path: "gone.ts",
		side: "old",
		line: 7,
		quote: "legacy()",
		body: id,
		status: "open",
		createdAt: 1,
		...over,
	});
	const seed = (view: ReviewView, comments: ReviewComment[]) =>
		localStorage.setItem(
			reviewKey(view),
			JSON.stringify({ fileSeen: {}, comments }),
		);

	it("升级前存的数据照常可读：已过期、没交付过的也列出并交付；各仓库 / 范围 / 基线分开写明", async () => {
		const T = "T-un-old";
		const base: ReviewView = { threadId: T, scope: ALL };
		seed(base, [old("过期的意见", { status: "stale" })]);
		seed({ ...base, base: "release/1.0" }, [old("基线的意见", {})]);
		seed({ ...base, mount: "oryn-core", scope: UNCOMMITTED }, [
			old("关联仓库的意见", {}),
			old("已处理的意见", { status: "done" }),
			old("交付过的意见", { sentAt: 5 }),
		]);
		reloadPage();
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await waitFor(() => expect(listed(MAIN)).not.toBeNull());
		fireEvent.click(button(t("review.comments", { n: 5 })));
		const dialog = screen.getByRole("dialog");
		expect(
			within(dialog)
				.getAllByRole("heading", { level: 3 })
				.map((h) => h.textContent)
				.sort(),
		).toEqual(
			[
				`主仓库 · ${t("changes.scope.all")}`,
				`主仓库 · ${t("changes.scope.all")} · ${t("review.handoff.base", { base: "release/1.0" })}`,
				`oryn-core · ${t("review.handoff.uncommitted")}`,
			].sort(),
		);
		fireEvent.click(
			within(dialog).getByRole("button", {
				name: t("review.handoff.button", { n: 3 }),
			}),
		);
		await waitFor(() =>
			expect(handoffText(T)).toContain(t("review.handoff.title", { n: 3 })),
		);
		const text = handoffText(T);
		for (const body of ["过期的意见", "基线的意见", "关联仓库的意见"])
			expect(text).toContain(
				item(
					t("review.handoff.moved", {
						at: t("review.side.oldLine", { line: 7 }),
					}),
					"legacy()",
					body,
				),
			);
		expect(text).not.toContain("已处理的意见");
		expect(text).not.toContain("交付过的意见");
		expect(text).not.toContain("@@");
	});

	it("交付时拿不到当前改动：写明位置可能已变化，不当作当前行号", async () => {
		const T = "T-un-offline";
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await startComment();
		write("核对不了");
		save();
		override = (url) =>
			url.pathname.endsWith("/git/status")
				? new Response(JSON.stringify({ code: "git_failed", message: "x" }), {
						status: 500,
						headers: { "Content-Type": "application/json" },
					})
				: null;
		const text = await handOff(T, 1);
		expect(text).toContain(item(moved(), QUOTE, "核对不了"));
		expect(text).not.toContain("@@");
	});

	it("orb 已删除：仍能打开评论、交给 agent", async () => {
		const T = "T-un-orb";
		seed({ threadId: T, scope: ALL }, [old("留下的意见", {})]);
		reloadPage();
		render(<ChangesPanel threadId={T} />);
		expect(screen.getByText(t("changes.orbDeleted"))).toBeInTheDocument();
		fireEvent.click(button(t("review.comments", { n: 1 })));
		expect(screen.getByRole("dialog")).toHaveTextContent("留下的意见");
		fireEvent.click(
			within(screen.getByRole("dialog")).getByRole("button", {
				name: t("review.handoff.button", { n: 1 }),
			}),
		);
		await waitFor(() => expect(handoffText(T)).toContain("留下的意见"));
	});

	/** 让 `src/main.ts` 的 diff 换成给定的新侧内容（`+` 开头为新增行，其余为上下文）。 */
	function serveMain(lines: () => string[]) {
		override = (url) => {
			if (
				!url.pathname.endsWith("/git/diff") ||
				url.searchParams.get("path") !== MAIN
			)
				return null;
			const body = lines();
			const olds = body.filter((l) => l.startsWith(" ")).length;
			return new Response(
				JSON.stringify({
					path: MAIN,
					kind: "text",
					truncated: false,
					patch: [`@@ -1,${olds} +1,${body.length} @@`, ...body, ""].join("\n"),
				}),
				{ headers: { "Content-Type": "application/json" } },
			);
		};
	}
	const markedRows = () =>
		Array.from(
			screen.getByTestId("diff-rows").querySelectorAll("[data-comment]"),
		).map((e) => e.textContent);
	const toasts = () => toastsStore.getState().toasts.map((x) => x.text);

	it.each([
		{
			name: "只改了相邻行",
			now: [" a1", "+B!", "+target", " c1", " d1"],
			line: 3,
		},
		{
			name: "上面插了行",
			now: ["+n1", "+n2", "+n3", " a1", " b1", "+target", " c1", " d1"],
			line: 6,
		},
	])(
		"写的时候 agent $name：保存后标在那一行，按现在的行号与原文交付",
		async ({ now, line }) => {
			const T = `T-un-near-${line}`;
			let body = [" a1", " b1", "+target", " c1", " d1"];
			serveMain(() => body);
			render(<ChangesPanel threadId={T} orbId={ORB} />);
			await startComment(MAIN, 3);
			write("改这一行");
			body = now;
			await backgroundRefresh(T);
			save();
			await waitFor(() => expect(markedRows()).toEqual(["+target"]));
			expect(stored({ threadId: T, scope: ALL })).toMatchObject([
				{ line, status: "open" },
			]);
			const quote = now
				.slice(line - 3, line + 2)
				.map((l) => l.slice(1))
				.join("\n");
			expect(await handOff(T, 1)).toContain(
				item(
					`@@ +${line} @@ ${t("review.side.newLine", { line })}`,
					quote,
					"改这一行",
				),
			);
			expect(toasts()).toContain(t("review.handoff.done", { n: 1 }));
		},
	);

	it("分不清是哪处的标过期：界面说明有几条，仍按原文交付；清空输入框后能再交付一次", async () => {
		const T = "T-un-ambiguous";
		const block = [" a1", " b1", "+target", " c1", " d1"];
		let body = [...block, "+between", ...block];
		serveMain(() => body);
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await startComment(MAIN, 3);
		write("第一段的");
		save();
		await waitFor(() => expect(markedRows()).toEqual(["+target"]));
		body = ["+n1", ...body];
		await backgroundRefresh(T);
		expect(markedRows()).toEqual([]);
		fireEvent.click(button(t("review.comments", { n: 1 })));
		const notice = await screen.findByText(
			t("review.overview.moved", { n: 1 }),
		);
		expect(notice).toBeInTheDocument();
		fireEvent.click(
			within(screen.getByRole("dialog")).getByRole("button", {
				name: t("review.handoff.button", { n: 1 }),
			}),
		);
		const text = item(
			t("review.handoff.moved", {
				at: t("review.side.newLine", { line: 3 }),
			}),
			"a1\nb1\ntarget\nc1\nd1",
			"第一段的",
		);
		await waitFor(() => expect(handoffText(T)).toContain(text));
		expect(toasts()).toContain(
			t("review.handoff.doneMoved", { n: 1, moved: 1 }),
		);

		act(() => resetComposerDrafts());
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		fireEvent.click(button(t("review.comments", { n: 1 })));
		fireEvent.click(button(t("review.handoff.again", { n: 1 })));
		await waitFor(() => expect(handoffText(T)).toContain(text));
	});

	it("跳到评论后换文件：新文件从头显示", async () => {
		const T = "T-un-jump";
		vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(
			10_000,
		);
		// 两个文件都足够长：新文件太短时跳转会被钳到开头，看不出来
		override = (url) => {
			const path = url.searchParams.get("path");
			if (!url.pathname.endsWith("/git/diff")) return null;
			const rows = Array.from({ length: 200 }, (_, i) => `+${path} ${i + 1}`);
			return new Response(
				JSON.stringify({
					path,
					kind: "text",
					truncated: false,
					patch: ["@@ -0,0 +1,200 @@", ...rows, ""].join("\n"),
				}),
				{ headers: { "Content-Type": "application/json" } },
			);
		};
		render(<ChangesPanel threadId={T} orbId={ORB} />);
		await startComment(MAIN, 40);
		write("第 40 行");
		save();
		const scroller = () =>
			screen
				.getByTestId("diff-rows")
				.closest(".overflow-auto") as HTMLElement & { scrollTo: unknown };
		const jumps = vi.fn();
		scroller().scrollTo = jumps;
		fireEvent.click(screen.getByTitle(t("review.jump")));
		const far = () => jumps.mock.calls.filter(([to]) => to?.top > 0);
		await waitFor(() => expect(far()).not.toEqual([]));
		jumps.mockClear();
		fireEvent.click(
			listed("src/util.ts")?.querySelector(
				"button[aria-current]",
			) as HTMLElement,
		);
		await waitFor(() =>
			expect(screen.getByTestId("diff-rows")).toHaveTextContent(
				"src/util.ts 1",
			),
		);
		expect(far()).toEqual([]);
	});
});
