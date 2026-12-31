/**
 * 交付一轮的改动：点了只打开面板、确认才发消息；默认只带这一轮的文件；做完按实际提交核对，说不清就照实说。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Entry, Orb, Schemas, Thread } from "../../api/client";
import { qk } from "../../api/queries";
import * as reviews from "../../api/review-queries";
import i18n from "../../i18n";
import { confirmStore, settleConfirm } from "../../lib/confirm";
import type { Review } from "../../lib/review";
import {
	buildTurnShipPrompt,
	parseTurnShip,
	type ShipRepo,
} from "../../lib/turn-ship";
import {
	handleOrbFetch,
	resetOrbFs,
	seedLinkedRepo,
	seedReviewSnapshot,
	seedShipped,
} from "../../mock/orbfs";
import { realtime } from "../../realtime/socket";
import type { JsonRecord } from "../../state/message-builder";
import { getThreadStore, indexStore } from "../../state/stores";
import { uiStore, useUi } from "../../state/ui";
import {
	TranscriptContext,
	type TranscriptContextValue,
} from "../transcript/context";
import { TurnChangesCard } from "./TurnChangesCard";
import TurnReview from "./TurnReview";
import { checkShipped } from "./turn-ship";

const t = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(k as "common.save", o);
const ORB = "orb-ship00000000000000000001";
const T = "T-turn-ship";
const DIR = "web/src/review";
const FILES = [
	`${DIR}/a.ts`,
	`${DIR}/NOTES.md`,
	`${DIR}/c.ts`,
	`${DIR}/b.ts`,
	`${DIR}/build.txt`,
];

let U = "";
let no = 0;
let patchShip: ((r: Schemas["GitTurnShip"]) => void) | null;
let sent: string[];
let client: QueryClient;

beforeEach(() => {
	resetOrbFs();
	U = `U${++no}`;
	patchShip = null;
	sent = [];
	vi.spyOn(realtime, "cmd").mockImplementation(async (_id, frame) => {
		sent.push(String((frame as { message?: string }).message));
		return undefined as never;
	});
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			const res = await handleOrbFetch(req);
			if (
				res &&
				patchShip &&
				new URL(req.url).pathname.endsWith("/turn-ship")
			) {
				const body = (await res.json()) as Schemas["GitTurnShip"];
				patchShip(body);
				return Response.json(body);
			}
			return res ?? Response.json({}, { status: 404 });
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
			running: false,
		});
		indexStore.setState({ threads: {} });
	});
});

let seq = 0;
const entry = (id: string, message: JsonRecord): Entry =>
	({
		seq: ++seq,
		file: "main.jsonl",
		entryId: id,
		type: "message",
		ts: 1_000,
		payload: { type: "message", id, message },
	}) as unknown as Entry;
const user = (id: string, text: string) =>
	entry(id, { role: "user", timestamp: 0, content: [{ type: "text", text }] });
const work = (id: string) =>
	entry(id, {
		role: "assistant",
		timestamp: 1,
		stopReason: "stop",
		content: [{ type: "toolCall", id: `c-${id}`, name: "bash", arguments: {} }],
	});
const chain = (list: Entry[]) =>
	list.map((e, i) => ({ ...e, parentId: list[i - 1]?.entryId }));

function Panel() {
	const review = useUi((s) => s.runReview[T]);
	return review ? <TurnReview threadId={T} review={review} /> : null;
}

const pull = (number: number, state: "open" | "merged" = "open") =>
	({
		repo: "o/app",
		number,
		title: "x",
		state,
		draft: false,
		url: `https://github.com/o/app/pull/${number}`,
		listening: true,
	}) as Schemas["ThreadPull"];

function mount({
	after = [],
	state = "latest",
	hosted = false,
	bound = true,
	linked = false,
	pulls = [],
	review,
	threadState = "idle",
}: {
	after?: Entry[];
	bound?: boolean;
	state?: "latest" | "old";
	hosted?: boolean;
	linked?: boolean;
	pulls?: Schemas["ThreadPull"][];
	review?: Review;
	threadState?: Thread["state"];
} = {}) {
	const entries = chain([user(U, "改一下"), work(`${U}a`), ...after]);
	getThreadStore(T).setState({
		entries,
		orb: { id: ORB, state: "ready", stateChangedAt: 1 } as unknown as Orb,
	});
	if (linked) seedLinkedRepo(ORB, "oryn-core");
	indexStore.setState({
		threads: {
			[T]: {
				id: T,
				state: threadState,
				review,
				orbId: ORB,
				projectId: "P",
				pulls,
				linkedRepos: linked
					? [
							{
								projectId: "C",
								mountName: "oryn-core",
								baseBranch: "oryn",
								state: "ready",
							},
						]
					: [],
			} as unknown as Thread,
		},
	});
	seedReviewSnapshot(ORB, U, 1);
	client = new QueryClient();
	client.setQueryData(qk.projects, {
		projects: [
			{
				id: "P",
				name: "app",
				hosted,
				baseBranch: "main",
				github: { bound },
			},
			{ id: "C", name: "core", hosted: true, baseBranch: "main" },
		],
	});
	const message = entries[1]?.payload.message as JsonRecord;
	const messages = [message];
	return render(
		<QueryClientProvider client={client}>
			<TranscriptContext.Provider
				value={
					{ threadId: T, toolResults: new Map() } as TranscriptContextValue
				}
			>
				<TurnChangesCard entryId={`${U}a`} messages={messages} state={state} />
			</TranscriptContext.Provider>
			<Panel />
		</QueryClientProvider>,
	);
}

const open = async () => {
	fireEvent.click(
		await screen.findByRole("button", { name: t("turnShip.open") }),
	);
	await waitFor(() =>
		expect(
			document.querySelector(`[data-ship-file="${DIR}/a.ts"]`),
		).not.toBeNull(),
	);
};
const submit = () =>
	document.querySelector<HTMLButtonElement>(
		"[data-ship-submit]",
	) as HTMLButtonElement;
const box = (path: string) =>
	screen.getByRole<HTMLInputElement>("checkbox", { name: path });
const prompt = (repos: ShipRepo[]) =>
	buildTurnShipPrompt({ turn: U, count: 1, repos });

describe("交付面板", () => {
	it("点「交付…」只打开面板；确认后才发，带的正是这一轮的文件，改名的新旧两个都在", async () => {
		mount({ pulls: [pull(7, "merged")] });
		await open();
		expect(sent).toEqual([]);
		fireEvent.click(submit());
		await waitFor(() => expect(sent).toHaveLength(1));
		const ship = parseTurnShip(sent[0] as string);
		expect(ship).toMatchObject({ turn: U, count: 4 });
		expect(ship?.repos).toHaveLength(1);
		expect(ship?.repos[0]).toMatchObject({ mode: "pr", base: "main", pull: 7 });
		expect([...(ship?.repos[0]?.paths ?? [])].sort()).toEqual(
			[...FILES].sort(),
		);
	});

	it.each([
		["checking", "", "running", "skip"],
		["asking", "rounds", "left", "accept"],
		["asking", "quota", "none", "skip"],
		["stopped", "", "none", undefined],
	] as const)(
		"检查还没过（%s %s）：多确认一次，取消就不发；确认后先了结检查再发",
		async (state, reason, why, action) => {
			const act1 = vi
				.spyOn(reviews, "actOnReview")
				.mockImplementation(async () => {
					expect(sent).toEqual([]);
					return {} as Schemas["ThreadReview"];
				});
			mount({
				review: { state, reason, enabled: true, items: 2 } as Review,
				threadState: state === "asking" ? "awaiting_input" : "idle",
			});
			await open();
			fireEvent.click(submit());
			expect(confirmStore.getState().pending?.title).toBe(
				t(`crosscheck.ship.${why}`, { count: 2 }),
			);
			await act(async () => settleConfirm(false));
			expect(act1).not.toHaveBeenCalled();
			expect(sent).toEqual([]);
			fireEvent.click(submit());
			await act(async () => settleConfirm(true));
			await waitFor(() => expect(sent).toHaveLength(1));
			expect(act1.mock.calls).toEqual(action ? [[T, { action }]] : []);
		},
	);

	it("问着的时候又动起来了：确认了也不发", async () => {
		mount({ review: { state: "checking", enabled: true } as Review });
		await open();
		fireEvent.click(submit());
		act(() =>
			indexStore.setState((s) => ({
				threads: { [T]: { ...s.threads[T], state: "working" } as Thread },
			})),
		);
		await act(async () => settleConfirm(true));
		expect(sent).toEqual([]);
	});

	it.each([
		{ state: "passed", enabled: true },
		{ state: "accepted", enabled: true },
		{ state: "skipped", enabled: true },
		{ state: "idle", enabled: false },
	])("查过、收下、跳过或没开：照常直接发（%o）", async (review) => {
		mount({ review: review as Review });
		await open();
		fireEvent.click(submit());
		expect(confirmStore.getState().pending).toBeNull();
		await waitFor(() => expect(sent).toHaveLength(1));
	});

	it("取消勾选的不带", async () => {
		mount();
		await open();
		fireEvent.click(box(`${DIR}/a.ts`));
		fireEvent.click(submit());
		await waitFor(() => expect(sent).toHaveLength(1));
		expect(parseTurnShip(sent[0] as string)?.repos[0]?.paths).not.toContain(
			`${DIR}/a.ts`,
		);
	});

	it("有打开的 PR 时推送给它；托管的写明直接推上基线", async () => {
		const { unmount } = mount({ pulls: [pull(9)] });
		await open();
		expect(submit()).toHaveTextContent(
			t("turnShip.mode.update", { number: 9 }),
		);
		expect(document.querySelector("[data-ship-direct]")).toBeNull();
		unmount();
		act(() => uiStore.setState({ runReview: {} }));
		mount({ hosted: true });
		await open();
		expect(document.querySelector("[data-ship-direct]")).toHaveTextContent(
			t("turnShip.direct", { base: "main" }),
		);
		expect(submit()).toHaveTextContent(
			t("turnShip.mode.direct", { base: "main" }),
		);
	});

	it("两个仓库各按各的方式交付", async () => {
		mount({ linked: true });
		await open();
		fireEvent.click(submit());
		await waitFor(() => expect(sent).toHaveLength(1));
		expect(
			parseTurnShip(sent[0] as string)?.repos.map((r) => [
				r.mount,
				r.mode,
				r.base,
			]),
		).toEqual([
			[undefined, "pr", "main"],
			["oryn-core", "direct", "oryn"],
		]);
	});

	it("更早的改动、说不准是谁改的都先标出来；说不准的默认不勾；推送过的不列", async () => {
		patchShip = ({ repos: [r] }) => {
			if (!r) return;
			r.mixed = true;
			for (const f of r.files) {
				f.earlier = f.path.endsWith("a.ts");
				if (f.path.endsWith("NOTES.md")) f.state = "landed";
			}
		};
		mount();
		await open();
		expect(
			document.querySelector(`[data-ship-file="${DIR}/a.ts"]`),
		).toHaveTextContent(t("turnShip.earlier"));
		expect(
			document.querySelector(`[data-ship-file="${DIR}/NOTES.md"]`),
		).toBeNull();
		expect(box(`${DIR}/build.txt`).checked).toBe(false);
		// 这几个都没有编辑记录：一个也没勾，按钮让先选
		expect(submit()).toHaveTextContent(t("turnShip.pickFirst"));
		fireEvent.click(box(`${DIR}/a.ts`));
		expect(
			screen.getByText(t("turnShip.earlierNote", { count: 1 })),
		).toBeVisible();
	});

	it("开着时 agent 又动起来：锁住，停下后刷新过才能确认", async () => {
		mount();
		await open();
		const set = (state: string) =>
			act(() =>
				indexStore.setState((s) => ({
					threads: { [T]: { ...s.threads[T], state } as Thread },
				})),
			);
		set("working");
		expect(document.querySelector("[data-ship-locked]")).toHaveTextContent(
			t("turnShip.busy"),
		);
		fireEvent.click(submit());
		set("idle");
		expect(document.querySelector("[data-ship-locked]")).toHaveTextContent(
			t("turnShip.stale"),
		);
		fireEvent.click(submit());
		expect(sent).toEqual([]);
		fireEvent.click(
			screen.getByRole("button", { name: t("turnShip.refresh") }),
		);
		await waitFor(() =>
			expect(document.querySelector("[data-ship-locked]")).toBeNull(),
		);
		fireEvent.click(submit());
		await waitFor(() => expect(sent).toHaveLength(1));
	});

	it("都推送过了：卡片上没有「交付…」", async () => {
		let asked = false;
		patchShip = (r) => {
			asked = true;
			for (const x of r.repos) for (const f of x.files) f.state = "landed";
		};
		mount();
		await waitFor(() => expect(asked).toBe(true));
		await waitFor(() =>
			expect(
				screen.queryByRole("button", { name: t("turnShip.open") }),
			).toBeNull(),
		);
	});
});

describe("该不该交付", () => {
	const offered = async (
		state: "pushed" | "to_push",
		want: boolean,
		o = {},
	) => {
		let asked = false;
		patchShip = (r) => {
			asked = true;
			for (const x of r.repos) for (const f of x.files) f.state = state;
		};
		const { unmount } = mount(o);
		await waitFor(() => expect(asked).toBe(true));
		await waitFor(() => expect(client.isFetching()).toBe(0));
		// 查询结果隔一拍才通知组件，先等它过去，免得把旧画面当成结果
		await act(() => new Promise<void>((r) => setTimeout(r, 20)));
		await waitFor(() =>
			expect(
				screen.queryByRole("button", { name: t("turnShip.open") }) !== null,
			).toBe(want),
		);
		unmount();
	};

	it("直推的推到别的分支还要交付；连了 GitHub 的推送过就不用，没连的提交过就不用", async () => {
		await offered("pushed", true, { hosted: true });
		await offered("pushed", false);
		await offered("to_push", true);
		await offered("to_push", false, { bound: false });
	});

	it("这一轮之后取消挂载的仓库不列，也不算在总数里", async () => {
		seedLinkedRepo(ORB, "oryn-core");
		mount();
		await open();
		expect(
			document.querySelector('[data-ship-file="src/session.ts"]'),
		).toBeNull();
		expect(document.querySelector("[data-ship-panel]")).toHaveTextContent(
			t("turnShip.picked", { count: 4, total: 4 }),
		);
	});

	it("没连 GitHub：说明只能提交，消息里也不要求推送", async () => {
		mount({ bound: false });
		await open();
		expect(document.querySelector("[data-ship-panel]")).toHaveTextContent(
			t("turnShip.noRemote"),
		);
		fireEvent.click(submit());
		await waitFor(() => expect(sent).toHaveLength(1));
		expect(sent[0]).toContain("Do not push.");
	});
});

describe("交付之后的卡片", () => {
	const repo: ShipRepo = {
		mode: "pr",
		base: "main",
		pull: 7,
		paths: ["a", "b"],
	};
	const done = (r: Partial<Schemas["GitTurnShippedRepo"]>) => ({
		repos: [
			{ known: true, moved: true, pushed: true, landed: false, left: [], ...r },
		],
	});

	it("按实际提交核对，说不清的不当成一致", () => {
		const check = (
			r: Partial<Schemas["GitTurnShippedRepo"]>,
			x: Partial<ShipRepo> = {},
		) => {
			const c = checkShipped({ ...repo, ...x }, done(r));
			return [c.state, c.extra, c.missing];
		};
		expect(check({ committed: ["a", "b"] })).toEqual(["ok", [], []]);
		expect(check({ committed: ["a", "z"], left: ["b", "y"] })).toEqual([
			"diff",
			["z"],
			["b"],
		]);
		expect(check({ committed: ["a", "b"], pushed: false })[0]).toBe(
			"not_pushed",
		);
		expect(
			check({ committed: ["a", "b"], pushed: false }, { mode: "commit" })[0],
		).toBe("ok");
		expect(check({ moved: false, left: ["a", "b"] })[0]).toBe("not_committed");
		// 这一轮之前就提交好了，只是推送
		expect(check({ moved: false })[0]).toBe("ok");
		expect(check({})[0]).toBe("unknown");
		// 直推只认基线：推到别的分支不算
		const both = { committed: ["a", "b"] };
		expect(check(both, { mode: "direct" })[0]).toBe("not_pushed");
		expect(check({ ...both, landed: true }, { mode: "direct" })[0]).toBe("ok");
		// 只推分支、只提交的不管和基线合不合得上
		const clash = { ...both, conflicts: ["a"] };
		expect(check(clash, { mode: "push" })[0]).toBe("ok");
		expect(check(clash, { mode: "commit" })[0]).toBe("ok");
		expect(check({ known: false })[0]).toBe("unknown");
	});

	const later = () => [user(`${U}s`, prompt([repo])), work(`${U}sa`)];
	const seed = (r: Partial<Schemas["GitTurnShippedRepo"]>) =>
		seedShipped(ORB, `${U}s`, done(r).repos as Schemas["GitTurnShippedRepo"][]);

	it("一致：只给新开的 PR 链接，不拿以前的 PR 充数", async () => {
		seed({ committed: ["a", "b"] });
		const { unmount } = mount({
			state: "old",
			after: later(),
			pulls: [pull(7, "merged"), pull(8)],
		});
		const link = await screen.findByRole("link", { name: "PR #8" });
		expect(link).toHaveAttribute("href", "https://github.com/o/app/pull/8");
		expect(document.querySelector("[data-ship-result]")).toBeNull();
		unmount();
		mount({ state: "old", after: later(), pulls: [pull(7, "merged")] });
		await screen.findByText(t("turnShip.done.push"));
		expect(screen.queryByRole("link")).toBeNull();
	});

	it("不一致：只列多了和少了的", async () => {
		seed({ committed: ["a", "z"], left: ["b"] });
		mount({ state: "old", after: later() });
		await screen.findByText(t("turnShip.state.diff"));
		expect(
			[...document.querySelectorAll("[data-ship-result] li")].map(
				(x) => x.textContent,
			),
		).toEqual([`z${t("turnShip.extra")}`, `b${t("turnShip.missing")}`]);
	});

	it("没推上去：能再交付，仍要经过面板", async () => {
		seed({ committed: ["a", "b"], pushed: false });
		mount({ state: "old", after: later() });
		fireEvent.click(
			await screen.findByRole("button", { name: t("turnShip.again") }),
		);
		expect(uiStore.getState().runReview[T]?.ship).toBe(U);
		expect(sent).toEqual([]);
	});

	const direct = () => [
		user(`${U}s`, prompt([{ ...repo, mode: "direct" }])),
		work(`${U}sa`),
	];

	it("直推有冲突：列出冲突的文件，不说推上去了；agent 解决后停下就更新", async () => {
		seed({ committed: ["a", "b"], conflicts: ["a"] });
		mount({ state: "old", hosted: true, after: direct() });
		const row = await screen.findByText(
			t("turnShip.state.conflict", { base: "main" }),
		);
		expect(row.closest("[data-ship-result]")).toHaveTextContent(
			`a${t("turnShip.conflict")}`,
		);
		expect(
			screen.getByRole("button", { name: t("turnShip.again") }),
		).toBeVisible();
		expect(
			screen.queryByText(t("turnShip.done.direct", { base: "main" })),
		).toBeNull();

		act(() => getThreadStore(T).setState({ running: true }));
		seed({ committed: ["a", "b"], landed: true });
		act(() => getThreadStore(T).setState({ running: false }));
		await screen.findByText(t("turnShip.done.direct", { base: "main" }));
		expect(document.querySelector("[data-ship-result]")).toBeNull();
	});

	it("PR 有冲突：链接还在，只多一行冲突；合并后不再提", async () => {
		seed({ committed: ["a", "b"], conflicts: ["a"] });
		const { unmount } = mount({
			state: "old",
			after: later(),
			pulls: [pull(8)],
		});
		await screen.findByText(t("turnShip.state.conflict", { base: "main" }));
		expect(screen.getByRole("link", { name: "PR #8" })).toBeVisible();
		unmount();
		mount({ state: "old", after: later(), pulls: [pull(8, "merged")] });
		await screen.findByRole("link", { name: "PR #8" });
		expect(document.querySelector("[data-ship-result]")).toBeNull();
	});
});
