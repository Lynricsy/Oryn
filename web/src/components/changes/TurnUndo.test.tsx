/**
 * 撤回清单：默认勾哪些、撤不了的不给勾、只提交选中的；清单过期时一个都不当作成功、重新核对；
 * 有线程在跑时不能撤；撤回之后能恢复。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Entry, Orb, Schemas as S, Thread } from "../../api/client";
import i18n from "../../i18n";
import { getComposerDraft } from "../../state/composer-drafts";
import { getThreadStore, indexStore } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { uiStore, useUi } from "../../state/ui";
import { RewindNotice } from "../thread/RewindNotice";
import { TurnList } from "./TurnList";
import TurnReview from "./TurnReview";

const t = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(k as "common.save", o);
const T = "T-undo";
const ORB = "orb-undo";
const ROOT = "/home/user/workspace/repo";

const item = (
	path: string,
	more: Partial<Omit<S["TurnUndoItem"], "file">> = {},
): S["TurnUndoItem"] => ({
	file: { path, action: "modify", paths: [path], turns: ["u2"] },
	status: "ready",
	merged: false,
	saved: false,
	end: "e",
	...more,
});

let items: S["TurnUndoItem"][];
let mixed: boolean;
let undos: S["TurnUndoRecord"][];
let turnRepos: S["GitTurnRepo"][];
let token: string;
let calls: { path: string; body: Record<string, unknown> }[];
let hold: Promise<void> | null;
let held: string;
let listFails: boolean;
let snapshot: S["GitSnapshotDiff"];
let kept: S["TurnUndoRestoreResult"]["kept"];
let refuse: { status: number; code: string } | null;

const reply = (body: unknown, status = 200) =>
	new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});

function respond(path: string, body: Record<string, unknown>): Response {
	switch (path) {
		case "turns":
			if (listFails) return reply({ code: "orb_busy", message: "x" }, 503);
			return reply({ turns: [{ turn: "u2", repos: turnRepos }], undos });
		case "turn-undo/preview":
			if (!token) return reply({ code: "orb_busy", message: "x" }, 503);
			return reply({
				token,
				repos: [
					{
						root: ROOT,
						unavailable: [],
						mixed,
						items,
						now: "n",
						target: "t",
					},
				],
			});
		case "turn-undo": {
			if (refuse)
				return reply({ code: refuse.code, message: "x" }, refuse.status);
			const [sel] = body.select as { paths: string[] }[];
			const rec = {
				id: "r1",
				at: 1,
				turns: body.turns as string[],
				repos: [
					{
						files: items
							.map((x) => x.file)
							.filter((f) => sel?.paths.includes(f.path)),
					},
				],
			};
			undos = [rec];
			return reply(rec);
		}
		case "turn-undo/restore":
			undos = undos.filter((u) => u.id !== body.id);
			return reply({ restored: 1, kept });
		default:
			return reply(snapshot);
	}
}

let seq = 0;
const message = (
	entryId: string,
	parentId: string | null,
	msg: Record<string, unknown>,
): Entry =>
	({
		seq: ++seq,
		file: "main.jsonl",
		entryId,
		parentId,
		type: "message",
		ts: seq,
		payload: { type: "message", id: entryId, message: msg },
	}) as unknown as Entry;
const text = (s: string) => [{ type: "text", text: s }];

beforeEach(() => {
	items = [item("edited.ts"), item("made.txt")];
	mixed = false;
	undos = [];
	turnRepos = [{ files: 2 }];
	token = "one";
	calls = [];
	refuse = null;
	hold = null;
	held = "turn-undo";
	listFails = false;
	snapshot = { available: false, reason: "missing" };
	kept = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			const path = new URL(req.url).pathname.split("/git/")[1] ?? "";
			const body = req.method === "POST" ? await req.json() : {};
			calls.push({ path, body });
			if (path === held) await hold;
			return respond(path, body);
		}),
	);
	seq = 0;
	getThreadStore(T).setState({
		thread: undefined,
		orb: {
			id: ORB,
			state: "ready",
			stateChangedAt: 1,
			features: ["git", "turn-undo"],
		} as unknown as Orb,
		entries: [
			message("u1", null, { role: "user", content: text("先看看") }),
			message("a1", "u1", { role: "assistant", content: text("看了") }),
			message("u2", "a1", { role: "user", content: text("改一下") }),
			message("a2", "u2", {
				role: "assistant",
				content: [
					{
						type: "toolCall",
						id: "c1",
						name: "edit",
						arguments: { input: "[edited.ts]\nPUT 1.=1:\n+x" },
					},
				],
			}),
			message("r2", "a2", {
				role: "toolResult",
				toolCallId: "c1",
				content: text("ok"),
				details: { path: `${ROOT}/edited.ts`, diff: "-1|a\n+1|x" },
			}),
		],
		leafEntryId: "r2",
	});
	thread("idle");
});
afterEach(() => {
	vi.unstubAllGlobals();
	act(() => {
		uiStore.setState({ runReview: {}, rewound: {} });
		toastsStore.setState({ toasts: [] });
	});
});
const toasts = () => toastsStore.getState().toasts.map((x) => x.text);

const thread = (state: string) =>
	act(() =>
		indexStore.setState({
			threads: { [T]: { id: T, orbId: ORB, state } as unknown as Thread },
		}),
	);

function Panel() {
	const review = useUi((s) => s.runReview[T]);
	return review ? (
		<TurnReview key={review.key} threadId={T} review={review} />
	) : null;
}
function open() {
	act(() => uiStore.getState().openTurnUndo(T, ["u2"]));
	return render(
		<QueryClientProvider client={new QueryClient()}>
			<Panel />
		</QueryClientProvider>,
	);
}
const box = (path: string) => screen.findByRole("checkbox", { name: path });
const submit = (count: number) =>
	screen.findByRole("button", { name: t("turnUndo.submit", { count }) });
/** 已经知道撤不了的「撤回…」 */
const blockedUndo = () =>
	screen.findByRole("button", { name: t("turnUndo.open"), expanded: false });
const sent = () => calls.filter((c) => c.path === "turn-undo");

it("默认全勾；取消的不提交", async () => {
	open();
	expect(await box("edited.ts")).toBeChecked();
	expect(await box("made.txt")).toBeChecked();
	// 手机上没有悬停提示：不是 agent 改的这层意思、只撤一部分的后果都要直接看得到
	expect(screen.getByText(t("turnUndo.unsure"))).toBeInTheDocument();
	expect(screen.queryByText(t("turnUndo.partial"))).toBeNull();
	fireEvent.click(await box("made.txt"));
	expect(screen.getByText(t("turnUndo.partial"))).toBeInTheDocument();
	fireEvent.click(await submit(1));
	await waitFor(() => expect(sent()).toHaveLength(1));
	expect(sent()[0]?.body).toEqual({
		turns: ["u2"],
		token: "one",
		select: [{ paths: ["edited.ts"] }],
	});
});

it("说不准是谁改的时候，没有编辑记录的默认不勾", async () => {
	mixed = true;
	open();
	expect(await box("edited.ts")).toBeChecked();
	expect(await box("made.txt")).not.toBeChecked();
	expect(screen.getByText(t("turnUndo.group.mixed"))).toBeInTheDocument();
	expect(await submit(1)).toBeEnabled();
});

it("agent 用命令改的算 agent 改的：有别人在改时照样勾上", async () => {
	mixed = true;
	items = [
		{ ...item("made.txt"), byAgent: true },
		{ ...item("other.txt"), byAgent: false },
	];
	open();
	expect(await box("made.txt")).toBeChecked();
	expect(await box("other.txt")).not.toBeChecked();
});

it("一起撤几轮：只看真改动了这个文件的轮次有没有编辑记录", async () => {
	mixed = true;
	const other = item("edited.ts");
	other.file.turns = ["u1"]; // 用编辑工具改它的是 u2，这处净改动却是 u1 里来的
	items = [other];
	act(() => uiStore.getState().openTurnUndo(T, ["u1", "u2"]));
	render(
		<QueryClientProvider client={new QueryClient()}>
			<Panel />
		</QueryClientProvider>,
	);
	expect(await box("edited.ts")).not.toBeChecked();
});

it("同一次编辑里关联仓库的同名文件改成了、主仓库的没改成：主仓库那个不算 agent 编辑过", async () => {
	mixed = true;
	const linked = "/home/user/workspace/linked/core/edited.ts";
	act(() =>
		getThreadStore(T).setState((s) => ({
			thread: { id: T, cwd: ROOT } as unknown as Thread,
			entries: s.entries.map((e) =>
				e.entryId === "a2"
					? message("a2", "u2", {
							role: "assistant",
							content: [
								{
									type: "toolCall",
									id: "c1",
									name: "apply_patch",
									arguments: {
										input: `*** Begin Patch\n*** Update File: edited.ts\n*** Update File: ${linked}\n*** End Patch`,
									},
								},
							],
						})
					: e.entryId === "r2"
						? message("r2", "a2", {
								role: "toolResult",
								toolCallId: "c1",
								content: text("ok"),
								details: {
									perFileResults: [
										{ path: `${ROOT}/edited.ts`, isError: true },
										{ path: linked, diff: "-1|a\n+1|x" },
									],
								},
							})
						: e,
			),
		})),
	);
	open();
	expect(await box("edited.ts")).not.toBeChecked();
});

it("几个路径绑成一项时全部写出来", async () => {
	const swap = item("a/one");
	swap.file = {
		...swap.file,
		oldPath: "a",
		action: "rename",
		paths: ["a", "a/one", "a/two"],
	};
	items = [swap];
	open();
	expect(await screen.findByText(/a\/two/)).toBeInTheDocument();
});

it("过期之后重取失败：不拿旧清单继续", async () => {
	open();
	await submit(2);
	refuse = { status: 409, code: "turn_undo_stale" };
	token = "";
	fireEvent.click(await submit(2));
	expect(await screen.findByText(t("turnUndo.staleOnly"))).toBeInTheDocument();
	expect(await submit(2)).toBeDisabled();
	expect(screen.queryByRole("checkbox")).toBeNull();
});

it("写入期间不能改勾选、不能取消", async () => {
	let resolve = () => {};
	hold = new Promise((r) => {
		resolve = r;
	});
	open();
	fireEvent.click(await submit(2));
	expect(await box("edited.ts")).toBeDisabled();
	expect(
		screen
			.getAllByRole("button", { name: t("common.cancel") })
			.every((b) => (b as HTMLButtonElement).disabled),
	).toBe(true);
	resolve();
	await waitFor(() => expect(screen.queryByRole("checkbox")).toBeNull());
});

it("核对工作区期间，撤回按钮显示正在等", async () => {
	let resolve = () => {};
	hold = new Promise((r) => {
		resolve = r;
	});
	held = "turn-undo/preview";
	open();
	expect(await submit(0)).toHaveAttribute("aria-busy", "true");
	resolve();
	const go = await submit(2);
	expect(go).toBeEnabled();
	expect(go).not.toHaveAttribute("aria-busy", "true");
});

it("面板开着时撤回：结果只在卡片里说；全部恢复也不弹提示", async () => {
	open();
	fireEvent.click(await submit(2));
	fireEvent.click(
		await screen.findByRole("button", { name: t("turnUndo.restore") }),
	);
	await waitFor(() =>
		expect(
			screen.queryByRole("button", { name: t("turnUndo.restore") }),
		).toBeNull(),
	);
	expect(calls.some((c) => c.path === "turn-undo/restore")).toBe(true);
	expect(toasts()).toEqual([]);
});

it("写入期间关了面板：完成时弹提示，从提示里也能恢复", async () => {
	let resolve = () => {};
	hold = new Promise((r) => {
		resolve = r;
	});
	const { unmount } = open();
	fireEvent.click(await submit(2));
	await waitFor(() => expect(sent()).toHaveLength(1));
	unmount();
	resolve();
	await waitFor(() =>
		expect(toasts()).toEqual([t("turnUndo.done", { count: 2 })]),
	);
	toastsStore.getState().toasts[0]?.action?.run();
	await waitFor(() =>
		expect(toasts()).toContain(t("turnUndo.restored", { count: 1 })),
	);
});

it("各轮列表读不到、出不来结果卡片：面板开着也弹提示", async () => {
	listFails = true;
	open();
	fireEvent.click(await submit(2));
	await waitFor(() =>
		expect(toasts()).toEqual([t("turnUndo.done", { count: 2 })]),
	);
});

it("恢复时有文件没动：弹提示说明", async () => {
	kept = [{ paths: ["made.txt"] }];
	open();
	fireEvent.click(await submit(2));
	fireEvent.click(
		await screen.findByRole("button", { name: t("turnUndo.restore") }),
	);
	await waitFor(() =>
		expect(toasts()).toEqual([
			t("turnUndo.restoredSome", { count: 1, left: 1 }),
		]),
	);
});

it("一起选了几轮、只撤了其中一轮的文件：别的轮次不标、不给恢复", async () => {
	undos = [
		{
			id: "r9",
			at: 1,
			turns: ["u1", "u2"],
			repos: [{ files: [item("edited.ts").file] }],
		},
	];
	act(() =>
		uiStore.getState().openRunReview(T, {
			key: "u1",
			turn: "u1",
			run: { files: [], edits: 0, sig: "" },
		}),
	);
	const client = new QueryClient();
	render(
		<QueryClientProvider client={client}>
			<Panel />
		</QueryClientProvider>,
	);
	await waitFor(() => expect(calls.some((c) => c.path === "turns")).toBe(true));
	await waitFor(() => expect(client.isFetching()).toBe(0));
	expect(
		screen.queryByRole("button", { name: t("turnUndo.restore") }),
	).toBeNull();
});

it("撤不了的没有勾选框，也不会提交", async () => {
	items = [
		item("edited.ts", { status: "conflict" }),
		item("lib", { status: "blocked", reason: "submodule" }),
		item("made.txt"),
	];
	open();
	await box("made.txt");
	expect(screen.getAllByRole("checkbox")).toHaveLength(1);
	expect(screen.getByText(t("turnUndo.conflict"))).toBeInTheDocument();
	fireEvent.click(await submit(1));
	await waitFor(() => expect(sent()).toHaveLength(1));
	expect(sent()[0]?.body.select).toEqual([{ paths: ["made.txt"] }]);
});

it("清单过期：说明没写任何文件，换上新清单请主人重看，不自动重发", async () => {
	open();
	await submit(2);
	refuse = { status: 409, code: "turn_undo_stale" };
	token = "two";
	items = [item("edited.ts", { status: "conflict" }), item("made.txt")];
	fireEvent.click(await submit(2));
	expect(await screen.findByText(t("turnUndo.stale"))).toBeInTheDocument();
	refuse = null;
	fireEvent.click(await submit(1));
	await waitFor(() => expect(sent()).toHaveLength(2));
	expect(sent()[1]?.body).toMatchObject({
		token: "two",
		select: [{ paths: ["made.txt"] }],
	});
});

it("同一环境里有线程在跑：不核对也不能撤，停下后自动可用", async () => {
	thread("working");
	open();
	expect(await screen.findAllByText(t("turnUndo.block.busy"))).not.toEqual([]);
	expect(calls.some((c) => c.path === "turn-undo/preview")).toBe(false);
	thread("idle");
	expect(await submit(2)).toBeEnabled();
	thread("working");
	expect(await submit(2)).toBeDisabled();
});

it("撤回之后在这一轮的回看里恢复", async () => {
	undos = [
		{
			id: "r9",
			at: 1,
			turns: ["u2"],
			repos: [{ files: [item("edited.ts").file] }],
		},
	];
	act(() =>
		uiStore.getState().openRunReview(T, {
			key: "u2",
			turn: "u2",
			run: { files: [], edits: 0, sig: "" },
		}),
	);
	render(
		<QueryClientProvider client={new QueryClient()}>
			<Panel />
		</QueryClientProvider>,
	);
	fireEvent.click(
		await screen.findByRole("button", { name: t("turnUndo.restore") }),
	);
	await waitFor(() =>
		expect(
			screen.queryByRole("button", { name: t("turnUndo.restore") }),
		).toBeNull(),
	);
	expect(calls.find((c) => c.path === "turn-undo/restore")?.body).toEqual({
		id: "r9",
	});
});

it("两份撤回：恢复其中一份时另一份不能点，有了结果再放开", async () => {
	const record = (id: string) => ({
		id,
		at: 1,
		turns: ["u2"],
		repos: [{ files: [item(`${id}.ts`).file] }],
	});
	undos = [record("a"), record("b")];
	let release = () => {};
	hold = new Promise((done) => {
		release = done;
	});
	held = "turn-undo/restore";
	act(() =>
		uiStore.getState().openRunReview(T, {
			key: "u2",
			turn: "u2",
			run: { files: [], edits: 0, sig: "" },
		}),
	);
	render(
		<QueryClientProvider client={new QueryClient()}>
			<Panel />
		</QueryClientProvider>,
	);
	const buttons = () =>
		screen.getAllByRole("button", { name: t("turnUndo.restore") });
	await waitFor(() => expect(buttons()).toHaveLength(2));
	fireEvent.click(buttons()[0] as HTMLElement);
	await waitFor(() => expect(buttons()[1]).toBeDisabled());
	fireEvent.click(buttons()[1] as HTMLElement);
	fireEvent.click(buttons()[0] as HTMLElement);
	await act(async () => release());
	await waitFor(() => expect(buttons()).toHaveLength(1));
	await waitFor(() => expect(buttons()[0]).toBeEnabled());
	expect(calls.filter((c) => c.path === "turn-undo/restore")).toEqual([
		expect.objectContaining({ body: { id: "a" } }),
	]);
});

it("这一轮切换过代码：按钮留着，点了说原因，可以把话放进输入框让 agent 来做", async () => {
	turnRepos = [{ files: 6, reason: "head_moved" }];
	act(() =>
		uiStore.getState().openRunReview(T, {
			key: "u2",
			turn: "u2",
			run: { files: [], edits: 0, sig: "" },
		}),
	);
	render(
		<QueryClientProvider client={new QueryClient()}>
			<Panel />
		</QueryClientProvider>,
	);
	fireEvent.click(await blockedUndo());
	await screen.findByText(t("turnUndo.reason.head_moved"));
	expect(uiStore.getState().runReview[T]?.undo).toBeUndefined();
	fireEvent.click(screen.getByRole("button", { name: t("turnUndo.ask") }));
	expect(JSON.stringify(getComposerDraft(T))).toContain("改一下");
	expect(sent()).toEqual([]);
});

it("结论后又动过文件的一轮：点撤回时说明撤不了，收尾时没改过文件的也说", async () => {
	turnRepos = [{ files: 0, reason: "resumed" }];
	act(() =>
		uiStore.getState().openRunReview(T, {
			key: "u2",
			turn: "u2",
			run: { files: [], edits: 0, sig: "" },
		}),
	);
	snapshot = { available: true, files: [], truncated: false };
	render(
		<QueryClientProvider client={new QueryClient()}>
			<Panel />
		</QueryClientProvider>,
	);
	fireEvent.click(await blockedUndo());
	await screen.findByText(t("turnUndo.reason.resumed"));
	expect(uiStore.getState().runReview[T]?.undo).toBeUndefined();
	expect(screen.getByRole("button", { name: t("turnUndo.ask") })).toBeEnabled();
});

it("撤了一部分才在文件上标「已撤回」；整轮都撤了只留一句和「恢复」", async () => {
	const height = vi
		.spyOn(HTMLElement.prototype, "clientHeight", "get")
		.mockReturnValue(600);
	const file = (path: string) => ({
		path,
		status: "modified" as const,
		additions: 1,
		deletions: 1,
		binary: false,
		staged: "none" as const,
	});
	snapshot = {
		available: true,
		files: [file("edited.ts"), file("made.txt")],
		truncated: false,
	};
	const rec = (...paths: string[]) => ({
		id: "r9",
		at: 1,
		turns: ["u2"],
		repos: [{ files: paths.map((p) => item(p).file) }],
	});
	const show = async (count: number) => {
		act(() =>
			uiStore.getState().openRunReview(T, {
				key: "u2",
				turn: "u2",
				run: { files: [], edits: 0, sig: "" },
			}),
		);
		const view = render(
			<QueryClientProvider client={new QueryClient()}>
				<Panel />
			</QueryClientProvider>,
		);
		await screen.findByRole("button", { name: t("turnUndo.restore") });
		expect(document.body.textContent).toContain(
			t("turnUndo.undoneAt", { count, time: "" }).trim(),
		);
		expect(screen.queryByText(t("turnUndo.showFiles"))).toBeNull();
		return view;
	};
	const marked = () =>
		[...document.querySelectorAll("[data-stack-head]")]
			.filter((h) => h.textContent?.includes(t("turnUndo.undone")))
			.map((h) => h.getAttribute("data-stack-head"));
	undos = [rec("edited.ts")];
	const some = await show(1);
	await waitFor(() => expect(marked()).toEqual(["edited.ts"]));
	expect(
		screen.getByRole("button", { name: t("turnUndo.open") }),
	).toBeVisible();
	some.unmount();
	turnRepos = [{ files: 2 }];
	undos = [rec("edited.ts", "made.txt")];
	await show(2);
	await waitFor(() =>
		expect(document.querySelectorAll("[data-stack-head]")).toHaveLength(2),
	);
	expect(marked()).toEqual([]);
	height.mockRestore();
	expect(screen.queryByRole("button", { name: t("turnUndo.open") })).toBeNull();
});

it("按轮查看：离开的一轮撤了一部分还能接着撤，全撤了就不再请主人撤", async () => {
	act(() => getThreadStore(T).setState({ leafEntryId: "a1" }));
	const undone = (...paths: string[]): S["TurnUndoRecord"] => ({
		id: "r9",
		at: 1,
		turns: ["u2"],
		repos: [{ files: paths.map((p) => item(p).file) }],
	});
	const list = () =>
		render(
			<QueryClientProvider client={new QueryClient()}>
				<TurnList threadId={T} />
			</QueryClientProvider>,
		);
	const more = () =>
		screen.queryByRole("button", {
			name: t("turnUndo.openMany", { count: 1 }),
		});
	undos = [undone("edited.ts")];
	const { unmount } = list();
	expect(
		await screen.findByText(t("turnUndo.done", { count: 1 })),
	).toBeInTheDocument();
	expect(more()).toBeInTheDocument();
	unmount();
	// 手动改回去又撤了一次的，还是只算一个
	undos = [undone("edited.ts"), { ...undone("edited.ts"), id: "r8" }];
	const twice = list();
	expect(
		await screen.findByText(t("turnUndo.done", { count: 1 })),
	).toBeInTheDocument();
	expect(more()).toBeInTheDocument();
	twice.unmount();
	undos = [undone("edited.ts", "made.txt")];
	const all = list();
	expect(await screen.findByText(t("turnUndo.undone"))).toBeInTheDocument();
	expect(more()).toBeNull();
	all.unmount();
	// 文件换成了目录：绑成一项，里面每个路径都算
	turnRepos = [{ files: 3 }];
	const file = { ...item("a").file, paths: ["a", "a/one", "a/two"] };
	undos = [{ ...undone(), repos: [{ files: [file] }] }];
	list();
	expect(await screen.findByText(t("turnUndo.undone"))).toBeInTheDocument();
	expect(more()).toBeNull();
});

it("回退之后的说明条：指向离开的几轮；主人再发消息就收起", async () => {
	act(() => {
		getThreadStore(T).setState({ leafEntryId: "a1", lastSeq: seq });
		uiStore.getState().setRewound(T, { turns: ["u2"], seq });
	});
	render(
		<QueryClientProvider client={new QueryClient()}>
			<RewindNotice threadId={T} />
		</QueryClientProvider>,
	);
	fireEvent.click(
		await screen.findByRole("button", { name: t("turnUndo.review") }),
	);
	expect(uiStore.getState().runReview[T]?.undo).toEqual(["u2"]);
	act(() =>
		getThreadStore(T).setState((s) => ({
			entries: [
				...s.entries,
				message("u3", "a1", { role: "user", content: text("换个做法") }),
			],
			leafEntryId: "u3",
		})),
	);
	expect(screen.queryByTestId("rewind-notice")).toBeNull();
});

it("撤销回退之后不再说文件没有动", async () => {
	act(() => {
		getThreadStore(T).setState({ leafEntryId: "a1" });
		uiStore.getState().setRewound(T, { turns: ["u2"], seq });
	});
	render(
		<QueryClientProvider client={new QueryClient()}>
			<RewindNotice threadId={T} />
		</QueryClientProvider>,
	);
	await screen.findByTestId("rewind-notice");
	act(() => getThreadStore(T).setState({ leafEntryId: "r2" }));
	expect(screen.queryByTestId("rewind-notice")).toBeNull();
});

it("离开的那一轮已经全撤回了：不再请主人去撤", async () => {
	undos = [
		{
			id: "r9",
			at: 1,
			turns: ["u2"],
			repos: [{ files: [item("edited.ts").file, item("made.txt").file] }],
		},
	];
	act(() => {
		getThreadStore(T).setState({ leafEntryId: "a1" });
		uiStore.getState().setRewound(T, { turns: ["u2"], seq });
	});
	const client = new QueryClient();
	render(
		<QueryClientProvider client={client}>
			<RewindNotice threadId={T} />
		</QueryClientProvider>,
	);
	await waitFor(() => expect(calls.some((c) => c.path === "turns")).toBe(true));
	await waitFor(() => expect(client.isFetching()).toBe(0));
	expect(screen.queryByTestId("rewind-notice")).toBeNull();
});
