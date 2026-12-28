/**
 * 本轮改动卡：清单与撤回同一份数据、拿不到快照时照实说、旧的一轮收成一行、撤回只开清单不直接动文件。
 */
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
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Entry, Orb, Thread } from "../../api/client";
import { qk } from "../../api/queries";
import i18n from "../../i18n";
import {
	handleOrbFetch,
	resetOrbFs,
	seedBashSnapshot,
	seedLargeSnapshot,
	seedLinkedRepo,
	seedReviewSnapshot,
} from "../../mock/orbfs";
import type { JsonRecord } from "../../state/message-builder";
import { getThreadStore, indexStore } from "../../state/stores";
import type { TranscriptItem } from "../../state/transcript";
import { uiStore, useUi } from "../../state/ui";
import {
	TranscriptContext,
	type TranscriptContextValue,
} from "../transcript/context";
import { Transcript } from "../transcript/Transcript";
import { TurnFoldSlotContext } from "../transcript/TurnFoldLine";
import { TurnTailContext } from "../transcript/turn-tail";
import { runChangesSlot } from "./RunChangesChip";
import { TurnChangesCard } from "./TurnChangesCard";
import TurnReview from "./TurnReview";

const t = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(k as "common.save", o);
const ORB = "orb-card00000000000000000001";
const T = "T-turn-card";

let sent: string[];
/** 卡片的展开状态按轮次记着，各用例的轮次不能重名。 */
let U1 = "";
let turnNo = 0;
let override: ((url: URL) => Response | null) | null;
const reply = (body: unknown, status = 200) =>
	new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});

/** 只替换快照接口的应答，轮次列表照常。 */
const handleSnapshot = (body: unknown) => {
	override = (u) =>
		u.pathname.endsWith("/git/snapshot-diff") ? reply(body) : null;
};

beforeEach(() => {
	vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(4000);
	vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(900);
	resetOrbFs();
	sent = [];
	U1 = `U1-${++turnNo}`;
	override = null;
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			const url = new URL(req.url);
			sent.push(`${req.method} ${url.pathname.replace(/^.*\/git\//, "")}`);
			return override?.(url) ?? (await handleOrbFetch(req)) ?? reply({}, 404);
		}),
	);
});
afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	act(() => {
		uiStore.setState({ runReview: {} });
		getThreadStore(T).setState({
			entries: [],
			orb: undefined,
			thread: undefined,
		});
		indexStore.setState({ threads: {} });
	});
});

let seq = 0;
const messageEntry = (entryId: string, message: JsonRecord): Entry =>
	({
		seq: ++seq,
		file: "main.jsonl",
		entryId,
		type: "message",
		ts: 1_000,
		payload: { type: "message", id: entryId, message },
	}) as unknown as Entry;

const user = (id: string) =>
	messageEntry(id, {
		role: "user",
		timestamp: 0,
		content: [{ type: "text", text: "改" }],
	});
const calls = (id: string, name: string, args: JsonRecord) =>
	messageEntry(id, {
		role: "assistant",
		timestamp: 1,
		content: [{ type: "toolCall", id: `call-${id}`, name, arguments: args }],
	});
const result = (id: string, details: JsonRecord) =>
	messageEntry(`${id}-r`, {
		role: "toolResult",
		toolCallId: `call-${id}`,
		timestamp: 2,
		content: [{ type: "text", text: "" }],
		details,
		isError: false,
	});
const answer = (id: string) =>
	messageEntry(id, {
		role: "assistant",
		timestamp: 3,
		completedAt: 4,
		stopReason: "stop",
		content: [{ type: "text", text: "好了" }],
	});

/** 按顺序接成一条分支。 */
const chain = (entries: Entry[]): Entry[] =>
	entries.map((e, i) => ({ ...e, parentId: entries[i - 1]?.entryId }));

/** 只用 bash 改文件的一轮：连着两条用户消息，快照记在第一条名下。 */
const bashTurn = () => [
	user(U1),
	user("U1b"),
	calls("A1", "bash", { command: "sed -i s/3/5/ options.ts" }),
	result("A1", { exitCode: 0 }),
	answer("A1z"),
];
const editTurn = () => [
	user("U2"),
	calls("A2", "edit", { path: "a.ts" }),
	result("A2", { path: "a.ts", op: "update", diff: "-2|v0\n+2|v1" }),
	answer("A2z"),
];

function Harness({ entries }: { entries: Entry[] }) {
	const msg = (e: Entry) => e.payload.message as JsonRecord;
	const ctx: TranscriptContextValue = {
		threadId: T,
		toolResults: new Map(
			entries
				.filter((e) => msg(e).role === "toolResult")
				.map((e) => [String(msg(e).toolCallId), msg(e)]),
		),
		liveTools: {},
		subagents: {},
		openSubagent: () => {},
		forkFrom: () => {},
		rewindTo: () => {},
		labelEntry: () => {},
	};
	const items = entries
		.filter((e) => msg(e).role !== "toolResult")
		.map(
			(e): TranscriptItem => ({
				kind: "message",
				key: `e${e.seq}`,
				seq: e.seq,
				entryId: e.entryId,
				message: msg(e),
				live: false,
			}),
		);
	return (
		<TranscriptContext.Provider value={ctx}>
			<TurnFoldSlotContext.Provider value={runChangesSlot}>
				<TurnTailContext.Provider value={TurnChangesCard}>
					<Transcript items={items} />
				</TurnTailContext.Provider>
			</TurnFoldSlotContext.Provider>
			<Panel />
		</TranscriptContext.Provider>
	);
}

/** 右栏 Changes 标签里的宿主。 */
function Panel() {
	const review = useUi((s) => s.runReview[T]);
	return review ? (
		<TurnReview key={review.key} threadId={T} review={review} />
	) : null;
}

function mount(
	entries: Entry[],
	{
		orb = { id: ORB, state: "ready", stateChangedAt: 1 } as unknown as Orb,
		linked = false,
	}: { orb?: Orb | null; linked?: boolean } = {},
) {
	getThreadStore(T).setState({
		entries: chain(entries),
		orb: orb ?? undefined,
	});
	if (linked) {
		seedLinkedRepo(ORB, "oryn-core");
		indexStore.setState({
			threads: {
				[T]: {
					id: T,
					linkedRepos: [{ mountName: "oryn-core", state: "ready" }],
				} as unknown as Thread,
			},
		});
	}
	const client = new QueryClient({
		defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY } },
	});
	client.setQueryData(qk.agentIdentity, {});
	client.setQueryData(qk.userIdentity, {});
	client.setQueryData(qk.gitIdentity, {});
	return render(
		<QueryClientProvider client={client}>
			<Harness entries={entries} />
		</QueryClientProvider>,
	);
}

const cards = () => [
	...document.querySelectorAll<HTMLElement>('[data-turn-changes="card"]'),
];
const card = async (source: string) => {
	await waitFor(() => expect(cards()[0]?.dataset.source).toBe(source));
	return cards()[0] as HTMLElement;
};
const files = (root: HTMLElement) =>
	[...root.querySelectorAll<HTMLElement>("[data-card-file]")].map(
		(b) => b.dataset.cardFile,
	);
const button = (root: HTMLElement, key: string) =>
	within(root).queryByRole("button", { name: t(key) });
const readTurn = () => [
	user("U3"),
	calls("A3", "read", { path: "a.ts" }),
	result("A3", {}),
	answer("A3z"),
];

describe("与折叠行合在一起", () => {
	it("停下后文件名、改动次数只在卡片里，折叠行写做了什么；没写意图的也不退回文件名", async () => {
		for (const args of [{ path: "a.ts", i: "改版本号" }, { path: "a.ts" }]) {
			const id = args.i ? "F1" : "F2";
			seedReviewSnapshot(ORB, id, 2);
			const { unmount } = mount([
				user(id),
				calls("A2", "edit", args),
				result("A2", { path: "a.ts", op: "update", diff: "-2|v0\n+2|v1" }),
				answer("A2z"),
			]);
			expect((await card("snapshot")).textContent).toContain("a.ts");
			const fold = document.querySelector("[data-turn-fold]");
			expect(fold).not.toBeNull();
			expect(fold?.textContent).not.toContain("a.ts");
			expect(document.querySelector("[data-run-changes]")).toBeNull();
			if (args.i) expect(fold).toHaveTextContent(args.i);
			unmount();
		}
	});
});

describe("说完又动起来", () => {
	it("卡片还在时，折叠行不写回文件名和文件数", async () => {
		seedReviewSnapshot(ORB, "F3", 2);
		mount([
			user("F3"),
			calls("A5", "edit", { path: "a.ts", i: "改版本号" }),
			result("A5", { path: "a.ts", op: "update", diff: "-2|v0\n+2|v1" }),
			answer("A5z"),
			calls("A6", "read", { path: "b.ts" }),
		]);
		act(() =>
			indexStore.setState({
				threads: { [T]: { id: T, state: "working" } as unknown as Thread },
			}),
		);
		await waitFor(() =>
			expect(document.querySelector('[data-turn-fold="live"]')).not.toBeNull(),
		);
		expect((await card("snapshot")).textContent).toContain("a.ts");
		expect(
			document.querySelector('[data-turn-fold="live"]'),
		).not.toHaveTextContent("a.ts");
		expect(document.querySelector("[data-run-changes]")).toBeNull();
	});
});

describe("清单", () => {
	it("文件与行数取快照：命令改的也列出，与 agent 改的分开；行数是净改动", async () => {
		seedReviewSnapshot(ORB, "U2", 1);
		getThreadStore(T).setState({
			thread: { id: T, cwd: "/home/user/workspace/repo" } as unknown as Thread,
		});
		mount([
			user("U2"),
			calls("A2", "edit", { path: "web/src/review/a.ts" }),
			result("A2", {
				path: "web/src/review/a.ts",
				op: "update",
				diff: "-2|v0\n+2|v1",
			}),
			answer("A2z"),
		]);
		const c = await card("snapshot");
		expect(files(c)[0]).toBe("web/src/review/a.ts");
		expect(files(c)).toContain("web/src/review/build.txt");
		expect(c).toHaveTextContent(t("turnUndo.group.other"));
		expect(
			c.querySelector('[data-card-file="web/src/review/build.txt"]'),
		).toHaveTextContent(`${t("turnCard.added")}+1`);
	});

	it("agent 改的是另一个工作树里的同名文件：不算它改了这里的", async () => {
		seedBashSnapshot(ORB, U1);
		getThreadStore(T).setState({
			thread: { id: T, cwd: "/home/user/workspace/repo" } as unknown as Thread,
		});
		const path = "/home/user/workspace/other/web/src/review/options.ts";
		mount([
			user(U1),
			calls("A1", "edit", { path }),
			result("A1", { path, op: "update", diff: "-1|x\n+1|y" }),
			answer("A1z"),
		]);
		const c = await card("snapshot");
		expect(files(c)).toEqual(["web/src/review/options.ts"]);
		expect(c).toHaveTextContent(t("turnUndo.unsure"));
	});

	it("agent 用命令改的不标「可能不是 agent 改的」；没有记录的分开列并标明", async () => {
		const change = (path: string, additions: number) => ({
			path,
			status: "modified",
			additions,
			deletions: 0,
			binary: false,
			staged: "none",
		});
		seedBashSnapshot(ORB, U1);
		handleSnapshot({
			available: true,
			files: [change("other.ts", 9), change("byCommand.ts", 1)],
			byAgent: ["byCommand.ts"],
			truncated: false,
		});
		mount(bashTurn());
		const c = await card("snapshot");
		expect(files(c)).toEqual(["byCommand.ts", "other.ts"]);
		expect(c).toHaveTextContent(t("turnUndo.group.other"));
		handleSnapshot({
			available: true,
			files: [change("byCommand.ts", 1)],
			byAgent: ["byCommand.ts"],
			truncated: false,
		});
		cleanup();
		U1 += "b";
		seedBashSnapshot(ORB, U1);
		mount(bashTurn());
		const only = await card("snapshot");
		expect(files(only)).toEqual(["byCommand.ts"]);
		expect(only).not.toHaveTextContent(t("turnUndo.unsure"));
		expect(only).not.toHaveTextContent(t("turnUndo.group.other"));
	});

	it("关联仓库里的也算，写明是哪个仓库；卡片与回看数字一致，线程上没挂着它也一样", async () => {
		seedLinkedRepo(ORB, "oryn-core");
		seedReviewSnapshot(ORB, "U2", 1);
		mount(editTurn());
		const c = await card("snapshot");
		await waitFor(() =>
			expect(c).toHaveTextContent(t("turnCard.changed", { count: 5 })),
		);
		fireEvent.click(c.querySelector("[data-card-more]") as HTMLElement);
		expect(
			c.querySelector('[data-card-file="src/session.ts"]'),
		).toHaveTextContent("oryn-core · src/session.ts");
		fireEvent.click(button(c, "turnCard.review") as HTMLElement);
		await screen.findByRole("region", { name: "oryn-core" });
		expect(
			screen.getByText(t("diffStack.at", { n: 1, count: 5 })),
		).toBeInTheDocument();
	});

	it("只有命令改过文件的一轮也有卡", async () => {
		seedBashSnapshot(ORB, U1);
		mount(bashTurn());
		expect(files(await card("snapshot"))).toEqual([
			"web/src/review/options.ts",
		]);
	});

	it("没动文件的一轮不出现", async () => {
		handleSnapshot({ available: true, files: [], truncated: false });
		mount(readTurn());
		await waitFor(() => expect(sent).toContain("GET snapshot-diff"));
		await waitFor(() =>
			expect(document.querySelector("[data-turn-changes]")).toBeNull(),
		);
	});

	it("没有快照：按编辑记录列，写明缺什么，不写行数，也不给撤回", async () => {
		handleSnapshot({ available: false, reason: "timeout" });
		mount(editTurn());
		const c = await card("records");
		expect(files(c)).toEqual(["a.ts"]);
		expect(c).toHaveTextContent(t("turnCard.edited", { count: 1 }));
		expect(c).toHaveTextContent(t("turnCard.noCompare"));
		expect(c.textContent).not.toMatch(/\+\d/);
		expect(button(c, "turnUndo.open")).toBeNull();
		expect(button(c, "turnCard.review")).toBeEnabled();
	});

	it("几十个文件：先列 3 个，展开到 8 个，其余到回看里看", async () => {
		seedLargeSnapshot(ORB, U1);
		mount(bashTurn());
		const c = await card("snapshot");
		expect(files(c)).toHaveLength(3);
		fireEvent.click(c.querySelector("[data-card-more]") as HTMLElement);
		expect(files(c)).toHaveLength(8);
		fireEvent.click(within(c).getByText(t("turnCard.seeAll", { count: 34 })));
		expect(uiStore.getState().runReview[T]?.turn).toBe(U1);
	});

	it("点文件就地看代码，点「在改动面板看」带着这个文件打开回看", async () => {
		seedBashSnapshot(ORB, U1);
		mount(bashTurn());
		const c = await card("snapshot");
		fireEvent.click(c.querySelector("[data-card-file]") as HTMLElement);
		await waitFor(() => expect(c).toHaveTextContent("limit: 5"));
		fireEvent.click(button(c, "turnCard.openInReview") as HTMLElement);
		expect(uiStore.getState().runReview[T]?.file?.path).toBe(
			"web/src/review/options.ts",
		);
	});
});

describe("前面几轮", () => {
	it("收成一行，不去取这一轮的文件列表；点开恢复成卡", async () => {
		seedBashSnapshot(ORB, U1);
		mount([...bashTurn(), user("U4"), answer("A4z")]);
		const line = await waitFor(() => {
			const el = document.querySelector<HTMLElement>(
				'[data-turn-changes="line"]',
			);
			expect(el).toHaveTextContent(t("turnCard.changed", { count: 1 }));
			return el as HTMLElement;
		});
		expect(cards()).toEqual([]);
		expect(sent).not.toContain("GET snapshot-diff");
		fireEvent.click(line);
		expect(files(await card("snapshot"))).toHaveLength(1);
	});

	it("改过又改了名的文件只写新名", async () => {
		mount([
			user("U5"),
			calls("A5", "edit", { path: "b.ts" }),
			result("A5", { path: "b.ts", op: "update", diff: "-2|v0\n+2|v1" }),
			calls("A6", "edit", { path: "b.ts" }),
			result("A6", {
				path: "c.ts",
				sourcePath: "b.ts",
				move: "c.ts",
				op: "update",
				diff: "-3|v0\n+3|v1",
			}),
			answer("A6z"),
			user("U6"),
			answer("A7z"),
		]);
		const line = await waitFor(() => {
			const el = document.querySelector('[data-turn-changes="line"]');
			expect(el).not.toBeNull();
			return el as HTMLElement;
		});
		expect(line).toHaveTextContent("c.ts");
		expect(line).not.toHaveTextContent("b.ts");
	});
});

describe("撤回", () => {
	it("只打开撤回清单，不直接改文件；撤过之后改成恢复", async () => {
		seedBashSnapshot(ORB, U1);
		mount(bashTurn());
		let c = await card("snapshot");
		await waitFor(() => expect(button(c, "turnUndo.open")).toBeEnabled());
		fireEvent.click(button(c, "turnUndo.open") as HTMLElement);
		expect(uiStore.getState().runReview[T]?.undo).toEqual([U1]);
		expect(sent).not.toContain("POST turn-undo");
		const submit = await screen.findByRole("button", {
			name: t("turnUndo.submit", { count: 1 }),
		});
		await waitFor(() => expect(submit).toBeEnabled());
		fireEvent.click(submit);
		await waitFor(() => expect(sent).toContain("POST turn-undo"));
		c = await card("snapshot");
		await waitFor(() =>
			expect(c).toHaveTextContent(t("turnUndo.chip", { count: 1 })),
		);
		expect(button(c, "turnUndo.open")).toBeNull();
		// 都撤完了，回看底部也不再留「撤回…」
		fireEvent.click(button(c, "turnCard.review") as HTMLElement);
		await screen.findByTestId("diff-rows");
		expect(button(document.body, "turnUndo.open")).toBeNull();
		fireEvent.click(button(c, "turnUndo.restore") as HTMLElement);
		await waitFor(() =>
			expect(c).toHaveTextContent(t("turnCard.changed", { count: 1 })),
		);
		expect(button(c, "turnUndo.open")).toBeInTheDocument();
	});

	it("整轮不能撤：按钮停用，写明原因", async () => {
		seedBashSnapshot(ORB, U1);
		override = (u) =>
			u.pathname.endsWith("/git/turns")
				? reply({
						turns: [
							{
								turn: U1,
								at: "2026-12-26T00:00:00Z",
								repos: [{ files: 1, reason: "resumed" }],
							},
						],
						undos: [],
					})
				: null;
		mount(bashTurn());
		const c = await card("snapshot");
		const why = t("turnUndo.reason.resumed");
		await waitFor(() =>
			expect(c).toHaveTextContent(t("turnCard.cannot", { reason: why })),
		);
		const undo = button(c, "turnUndo.open");
		fireEvent.click(undo as HTMLElement);
		expect(uiStore.getState().runReview[T]).toBeUndefined();
	});

	it("agent 又动起来：卡留在原处，写明在跑，撤回停用", async () => {
		seedBashSnapshot(ORB, U1);
		getThreadStore(T).setState({
			thread: { id: T, state: "working" } as unknown as Thread,
		});
		mount([
			...bashTurn(),
			calls("A5", "bash", { command: "ls" }),
			result("A5", { exitCode: 0 }),
		]);
		const c = await card("snapshot");
		expect(cards()).toHaveLength(1);
		expect(c).toHaveTextContent(t("turnCard.running"));
		fireEvent.click(button(c, "turnUndo.open") as HTMLElement);
		expect(uiStore.getState().runReview[T]).toBeUndefined();
	});
});
