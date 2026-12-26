/**
 * 本轮完整对比（T02 第二阶段）：从回合菜单打开（不依赖改动芯片）、按仓库列出首尾快照的差异、
 * 不可用时禁用开关并写明原因、退回工具改动记录。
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
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Entry, Orb, Thread } from "../../api/client";
import { qk } from "../../api/queries";
import i18n from "../../i18n";
import {
	handleOrbFetch,
	resetOrbFs,
	seedBashSnapshot,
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
	TurnMenuContext,
} from "../transcript/context";
import { Transcript } from "../transcript/Transcript";
import { TurnFoldSlotContext } from "../transcript/TurnFoldLine";
import type { GitSnapshotReason } from "./git";
import { runChangesSlot } from "./RunChangesChip";
import TurnReview from "./TurnReview";
import {
	SNAPSHOT_POLL_MS,
	turnReviewOf,
	useTurnReviewMenu,
} from "./turn-snapshot";

/** 只替换快照接口的应答，轮次列表照常。 */
const snapshotReply = (reason: string) => (u: URL) =>
	u.pathname.endsWith("/git/snapshot-diff")
		? reply({ available: false, reason })
		: null;
const t = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(k as "common.save", o);
const ORB = "orb-turn00000000000000000001";
const T = "T-turn-review";
const OPTIONS = "web/src/review/options.ts";

let urls: URL[];
let override: ((url: URL) => Response | null) | null;
const snapshotUrls = () =>
	urls.filter((u) => u.pathname.endsWith("/git/snapshot-diff"));
const reply = (body: unknown, status = 200) =>
	new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});

beforeEach(() => {
	vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(4000);
	vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(900);
	resetOrbFs();
	urls = [];
	override = null;
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			const url = new URL(req.url);
			urls.push(url);
			return override?.(url) ?? (await handleOrbFetch(req)) ?? reply({}, 404);
		}),
	);
});
afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	act(() => {
		uiStore.setState({ runReview: {} });
		getThreadStore(T).setState({ entries: [], orb: undefined, running: false });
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
		content: [{ type: "text", text: "好了" }],
	});

/** 按顺序接成一条分支。 */
const chain = (entries: Entry[]): Entry[] =>
	entries.map((e, i) => ({ ...e, parentId: entries[i - 1]?.entryId }));

/** 只用 bash 改文件的一轮：连着两条用户消息，快照记在第一条名下。 */
const bashTurn = () => [
	user("U1"),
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
	const menu = useTurnReviewMenu(T, true);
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
				<TurnMenuContext.Provider value={menu}>
					<Transcript items={items} />
				</TurnMenuContext.Provider>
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

const entryItem = () =>
	screen.queryByRole("menuitem", { name: t("runReview.compare.toggle") });
/** 打开第 `n` 个回合脚注的「⋯」菜单。 */
function openTurnMenu(answerId: string) {
	const row = document.querySelector(
		`[data-entry-id="${answerId}"]`,
	) as HTMLElement;
	fireEvent.click(
		within(row).getByRole("button", { name: t("transcript.messageActions") }),
	);
}
const toggle = () =>
	screen.findByRole("switch", { name: t("runReview.compare.toggle") });

describe("回合菜单里的完整对比", () => {
	it("只用 bash 改文件的一轮：没有改动芯片，仍能从菜单打开并看到该改动；打开前不请求快照", async () => {
		mount(bashTurn());
		seedBashSnapshot(ORB, "U1");
		expect(document.querySelector("[data-run-changes]")).toBeNull();
		openTurnMenu("A1z");
		expect(snapshotUrls()).toEqual([]);
		fireEvent.click(entryItem() as HTMLElement);

		const rows = await screen.findByTestId("diff-rows");
		await waitFor(() => expect(rows).toHaveTextContent("limit: 5"));
		expect(await toggle()).toBeChecked();
		expect(document.querySelector("[data-snapshot-file]")).toHaveAttribute(
			"data-snapshot-file",
			OPTIONS,
		);
		// 连续的用户消息取第一条；全程不读当前工作区的 diff
		expect(snapshotUrls().map((u) => u.searchParams.get("turn"))).toEqual([
			"U1",
			"U1",
		]);
		expect(urls.some((u) => u.pathname.endsWith("/git/diff"))).toBe(false);

		// 完整对比同样能展开上下文
		fireEvent.click(
			screen.getAllByRole("button", {
				name: t("changes.diff.expand", { n: 20 }),
			})[0] as HTMLElement,
		);
		await waitFor(() =>
			expect(snapshotUrls().at(-1)?.searchParams.get("context")).toBe("23"),
		);
	});

	it("没有 orb、或 runner 没有 Git 时没有入口；进行中的回合没有，结束后才有", () => {
		const { unmount } = mount(bashTurn(), { orb: null });
		openTurnMenu("A1z");
		expect(entryItem()).toBeNull();
		unmount();

		const runner = mount(bashTurn(), {
			orb: {
				id: ORB,
				kind: "runner",
				features: ["fs"],
				state: "ready",
				stateChangedAt: 1,
			} as unknown as Orb,
		});
		openTurnMenu("A1z");
		expect(entryItem()).toBeNull();
		runner.unmount();

		getThreadStore(T).setState({ running: true });
		mount([...bashTurn(), ...editTurn()]);
		openTurnMenu("A2z");
		expect(entryItem()).toBeNull();
		act(() => getThreadStore(T).setState({ running: false }));
		expect(entryItem()).not.toBeNull();
	});

	it("主仓库与关联仓库分组列出，都能看 diff；某个仓库不可用只影响它自己", async () => {
		mount(editTurn(), { linked: true });
		seedReviewSnapshot(ORB, "U2", 1);
		openTurnMenu("A2z");
		fireEvent.click(entryItem() as HTMLElement);
		const core = await screen.findByRole("region", { name: "oryn-core" });
		fireEvent.click(
			await within(core).findByRole("button", { name: /session\.ts/ }),
		);
		await waitFor(() =>
			expect(screen.getByTestId("diff-rows")).toHaveTextContent("seq = 1"),
		);
		const last = snapshotUrls().at(-1)?.searchParams;
		expect(last?.get("mount")).toBe("oryn-core");
		expect(last?.get("path")).toBe("src/session.ts");
		expect(
			within(
				screen.getByRole("region", { name: t("review.repoMain") }),
			).getByRole("button", { name: /build\.txt/ }),
		).toBeInTheDocument();
	});

	it("关联仓库的快照未完成：主仓库照常显示，关联仓库写明原因并可刷新", async () => {
		mount(editTurn(), { linked: true });
		seedReviewSnapshot(ORB, "U2", 1);
		override = (u) =>
			u.searchParams.get("mount")
				? reply({ available: false, reason: "incomplete" })
				: null;
		openTurnMenu("A2z");
		fireEvent.click(entryItem() as HTMLElement);
		const core = await screen.findByRole("region", { name: "oryn-core" });
		await within(core).findByText(
			t("runReview.compare.unavailable", {
				reason: t("runReview.compare.reason.incomplete"),
			}),
		);
		expect(await toggle()).toBeEnabled();
		override = null;
		fireEvent.click(
			within(core).getByRole("button", {
				name: t("runReview.compare.refresh"),
			}),
		);
		await within(core).findByRole("button", { name: /session\.ts/ });
	});
});

describe("快照不可用", () => {
	const reasons: GitSnapshotReason[] = [
		"missing",
		"incomplete",
		"timeout",
		"too_many_files",
		"misaligned",
		"git_error",
	];
	const open = async () => {
		openTurnMenu("A2z");
		fireEvent.click(entryItem() as HTMLElement);
		await waitFor(async () => expect(await toggle()).toBeDisabled());
	};
	const notice = (reason: string) =>
		screen.getByText(
			t("runReview.compare.unavailable", {
				reason: t(`runReview.compare.reason.${reason}`),
			}),
		);

	it.each(reasons)(
		"%s：开关禁用并写明原因，退回工具改动记录",
		async (reason) => {
			mount(editTurn());
			override = snapshotReply(reason);
			await open();
			expect(await toggle()).not.toBeChecked();
			expect(notice(reason)).toBeInTheDocument();
			expect(document.querySelector('[data-run-file="a.ts"]')).not.toBeNull();
			// 不拿当前工作区的状态或 diff 冒充
			expect(
				urls.filter((u) => /\/git\/(status|diff)$/.test(u.pathname)),
			).toEqual([]);
		},
	);

	it("orb 没在运行（409）同样禁用并说明；orb 起来后刷新即可打开完整对比", async () => {
		mount(editTurn());
		override = () => reply({ code: "orb_not_ready", message: "x" }, 409);
		await open();
		expect(notice("not_ready")).toBeInTheDocument();
		seedReviewSnapshot(ORB, "U2", 1);
		override = null;
		fireEvent.click(
			screen.getByRole("button", { name: t("runReview.compare.refresh") }),
		);
		await waitFor(async () => expect(await toggle()).toBeChecked());
		expect(
			await screen.findByRole("button", { name: /build\.txt/ }),
		).toBeInTheDocument();
	});

	it("超时是这一轮的定局，不给刷新", async () => {
		mount(editTurn());
		override = snapshotReply("timeout");
		await open();
		expect(
			screen.queryByRole("button", { name: t("runReview.compare.refresh") }),
		).toBeNull();
	});
});

describe("改动芯片打开的回看", () => {
	it("能用完整对比时直接显示（含 bash 改动），关掉开关换成工具改动记录，再打开换回来", async () => {
		mount(editTurn());
		seedReviewSnapshot(ORB, "U2", 1);
		fireEvent.click(
			document.querySelector("[data-run-changes]") as HTMLElement,
		);
		await screen.findByRole("button", { name: /build\.txt/ });
		expect(await toggle()).toBeChecked();
		expect(document.querySelector("[data-run-file]")).toBeNull();
		expect(screen.getByText(t("runReview.compare.note"))).toBeInTheDocument();
		fireEvent.click(await toggle());
		expect(document.querySelector('[data-run-file="a.ts"]')).not.toBeNull();
		fireEvent.click(await toggle());
		await screen.findByRole("button", { name: /build\.txt/ });
	});

	it("刚跑完、结束快照还没拍好：先看工具改动记录，好了自己换上，不用点刷新", async () => {
		mount(editTurn());
		override = snapshotReply("incomplete");
		fireEvent.click(
			document.querySelector("[data-run-changes]") as HTMLElement,
		);
		await waitFor(async () => expect(await toggle()).toBeDisabled());
		expect(document.querySelector('[data-run-file="a.ts"]')).not.toBeNull();
		seedReviewSnapshot(ORB, "U2", 1);
		override = null;
		expect(
			await screen.findByRole(
				"button",
				{ name: /build\.txt/ },
				{ timeout: SNAPSHOT_POLL_MS + 1500 },
			),
		).toBeInTheDocument();
	});

	it("永远等不到的快照（没有起始那份）：问够次数就停", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		try {
			mount(editTurn());
			override = snapshotReply("incomplete");
			fireEvent.click(
				document.querySelector("[data-run-changes]") as HTMLElement,
			);
			await act(() => vi.advanceTimersByTimeAsync(SNAPSHOT_POLL_MS * 60));
			const asked = snapshotUrls().length;
			expect(asked).toBeGreaterThan(5);
			await act(() => vi.advanceTimersByTimeAsync(SNAPSHOT_POLL_MS * 20));
			expect(snapshotUrls()).toHaveLength(asked);
		} finally {
			vi.useRealTimers();
		}
	});
});

describe("turnReviewOf", () => {
	const at = (id: string) => (e: Entry) => e.entryId === id;

	it("连续用户消息取第一条，隔着助手或工具结果就是另一轮", () => {
		const entries = chain([...bashTurn(), ...editTurn()]);
		expect(turnReviewOf(entries, undefined, at("A1z"))?.turn).toBe("U1");
		expect(turnReviewOf(entries, undefined, at("A2z"))).toMatchObject({
			turn: "U2",
			bounded: true,
		});
	});

	it("技能开启的回合没有用户消息：不借用上一轮的 id", () => {
		const skill = {
			...user("S1"),
			type: "custom_message",
			payload: { type: "custom_message", customType: "skill-prompt" },
		} as unknown as Entry;
		const entries = chain([...bashTurn(), skill, answer("S1z")]);
		expect(turnReviewOf(entries, undefined, at("S1z"))).toMatchObject({
			turn: undefined,
			bounded: true,
		});
	});
});
