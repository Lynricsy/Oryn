/**
 * 主线活动行里的事项（M49）：`item_add` / `item_update` 的调用合并成一组（建了事项、进入等待、关闭了、评论了…），结果未到时是
 * 占位；`[Oryn item · automatic]` 是「你改了 #N」且不再重复来料描述。事项 chip 在主线页里只改 `?item=N`，别处链到 `/items/N`。
 * M55：`tell_owner` 合成的气泡带上结果里的投递信息（`say`）。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { describe, expect, it } from "vitest";
import { workItemKeys } from "../../api/workitem-queries";
import { parseOrynHeader } from "../../lib/oryn-message";
import type { JsonRecord } from "../../state/message-builder";
import type { TranscriptItem } from "../../state/transcript";
import { WorkItemHost } from "../workitems/item-link";
import { ActivitySummary } from "./ActivityLine";
import {
	foldMainline,
	type MainlineActivity,
	type MainlineTools,
	type SayMeta,
} from "./mainline";

function msg(seq: number, ts: number, message: JsonRecord): TranscriptItem {
	return {
		kind: "message",
		key: `e${seq}`,
		seq,
		entryId: `E${seq}`,
		message: { timestamp: ts, ...message },
		live: false,
	};
}

const user = (seq: number, text: string) =>
	msg(seq, seq * 10, { role: "user", content: [{ type: "text", text }] });

function calls(seq: number, list: { name: string; arguments: JsonRecord }[]) {
	return msg(seq, seq * 10, {
		role: "assistant",
		content: list.map((c, i) => ({
			type: "toolCall",
			id: `call-${seq}-${i}`,
			...c,
		})),
		stopReason: "toolUse",
	});
}

function result(details: JsonRecord, isError = false): JsonRecord {
	return {
		role: "toolResult",
		content: [{ type: "text", text: JSON.stringify(details) }],
		details,
		...(isError ? { isError: true } : {}),
	};
}

const SPEECH = { since: 0, anchors: new Set<string>() };
const OWNER =
	'[Oryn item · automatic] The owner changed item #12 (itm_7).\n```json\n{"item":{"number":12}}\n```';

const ITEMS: TranscriptItem[] = [
	user(1, "把发布前检查记成事项"),
	calls(2, [
		{ name: "item_add", arguments: { title: "发布前检查" } },
		{
			name: "item_update",
			arguments: { number: 21, status: "waiting", note: "等你回答" },
		},
		{ name: "item_update", arguments: { number: 5, status: "done" } },
		{
			name: "item_update",
			arguments: { number: 9, status: "canceled", reason: "不做了" },
		},
		{ name: "item_update", arguments: { number: 7, comment: "看过了" } },
		{ name: "item_update", arguments: { number: 8, status: "working" } },
		{ name: "item_update", arguments: { number: 6, title: "新标题" } },
		{ name: "item_update", arguments: { status: "done" } },
	]),
	user(3, OWNER),
	calls(4, [{ name: "item_update", arguments: { number: 12, comment: "好" } }]),
];

const RESULTS = new Map<string, JsonRecord>([
	[
		"call-2-0",
		result({ number: 21, id: "wit_21", version: 1, status: "working" }),
	],
	[
		"call-2-1",
		result({
			number: 21,
			version: 2,
			status: "waiting",
			waitNote: "等你回答折叠计数",
		}),
	],
	["call-2-2", result({ number: 5, version: 3, status: "done" })],
	["call-2-3", result({ number: 9, version: 2, status: "canceled" })],
	["call-2-4", result({ number: 7, version: 2, status: "working" })],
	["call-2-5", result({ number: 8, version: 2, status: "working" })],
	["call-2-6", result({ number: 6, version: 2, status: "working" })],
	["call-2-7", result({ error: "number is required" }, true)],
	["call-4-0", result({ number: 12, version: 4, status: "working" })],
]);

const TOOLS: MainlineTools = {
	result: (id) => RESULTS.get(id),
	interrupted: () => false,
};

describe("foldMainline：事项（M49）", () => {
	it("item_add / item_update 合并成一组；改状态按目标状态分，等待说明取结果里的；出错的结果不是事件", () => {
		const rows = foldMainline(ITEMS, SPEECH, TOOLS);
		const work = rows[1] as MainlineActivity;
		expect(work.kind).toBe("activity");
		expect(work.events).toEqual([
			{
				kind: "item",
				changes: [
					{
						op: "add",
						number: 21,
						title: "发布前检查",
						note: "",
						pending: false,
					},
					{
						op: "wait",
						number: 21,
						title: "",
						note: "等你回答折叠计数",
						pending: false,
					},
					{ op: "close", number: 5, title: "", note: "", pending: false },
					{
						op: "cancel",
						number: 9,
						title: "",
						note: "不做了",
						pending: false,
					},
					{ op: "comment", number: 7, title: "", note: "", pending: false },
					{ op: "start", number: 8, title: "", note: "", pending: false },
					{ op: "edit", number: 6, title: "", note: "", pending: false },
				],
			},
		]);
		// 主人改了事项：自动回合整段收成一行（没说话），事件是「你改了 #12」+ Bot 的评论
		const owner = rows[2] as MainlineActivity;
		expect(owner.fold).toBe("silent");
		expect(owner.events).toEqual([
			{ kind: "itemOwner", number: 12, created: false },
			{
				kind: "item",
				changes: [
					{ op: "comment", number: 12, title: "", note: "", pending: false },
				],
			},
		]);
	});

	it("结果未到：新建与改都给占位（改的带编号）；被打断的调用不是事件", () => {
		const items = [
			user(1, "建一个"),
			calls(2, [
				{ name: "item_add", arguments: { title: "x" } },
				{ name: "item_update", arguments: { number: 3, status: "done" } },
			]),
		];
		const pending = foldMainline(items, SPEECH, {
			result: () => undefined,
			interrupted: () => false,
		});
		expect((pending[1] as MainlineActivity).events).toEqual([
			{
				kind: "item",
				changes: [
					{ op: "add", number: null, title: "x", note: "", pending: true },
					{ op: "close", number: 3, title: "", note: "", pending: true },
				],
			},
		]);
		const settled = foldMainline(items, SPEECH, {
			result: () => undefined,
			interrupted: () => true,
		});
		expect(settled[1]?.kind).toBe("fold");
	});

	it("首行解析：changed / created 与编号", () => {
		expect(parseOrynHeader(OWNER.split("\n")[0] ?? "")).toEqual({
			kind: "item",
			number: 12,
			created: false,
		});
		expect(
			parseOrynHeader(
				"[Oryn item · automatic] The owner created item #3 (itm_1).",
			),
		).toEqual({ kind: "item", number: 3, created: true });
	});
});

describe("foldMainline：发言的投递信息（M55）", () => {
	const SAYS: TranscriptItem[] = [
		user(1, "补货了告诉我"),
		calls(2, [
			{ name: "tell_owner", arguments: { text: "还没补货。" } },
			{ name: "tell_owner", arguments: { text: "好的。" } },
			{ name: "tell_owner", arguments: { text: "在路上。" } },
			{ name: "tell_owner", arguments: { text: "我帮你盯着。" } },
		]),
	];
	const SAY_RESULTS = new Map<string, JsonRecord>([
		[
			"call-2-0",
			result({
				delivery: {
					class: "proactive",
					pushed: false,
					reason: "quota",
					trigger: { kind: "schedule", name: "补货" },
				},
			}),
		],
		["call-2-1", result({ delivery: { class: "agreed", pushed: true } })],
		["call-2-3", result({ error: "watch_required" }, true)],
	]);
	/** 合成的发言气泡：正文 → 它的 `say` */
	function says(tools: MainlineTools): Map<string, SayMeta | undefined> {
		const out = new Map<string, SayMeta | undefined>();
		for (const r of foldMainline(SAYS, SPEECH, tools)) {
			if (r.kind !== "message" || !Array.isArray(r.message.content)) continue;
			const first = r.message.content[0] as JsonRecord | undefined;
			if (r.message.role === "assistant" && typeof first?.text === "string")
				out.set(first.text, r.say);
		}
		return out;
	}

	it("结果里的 delivery 组装成 SayMeta；约定且无盯守与依据时 proactive 为假；结果未到时没有 say", () => {
		const got = says({
			result: (id) => SAY_RESULTS.get(id),
			interrupted: () => false,
		});
		expect(got.get("还没补货。")).toEqual({
			proactive: true,
			urgent: false,
			pushed: false,
			reason: "quota",
			trigger: { kind: "schedule", name: "补货" },
			basis: [],
		} satisfies SayMeta);
		expect(got.get("好的。")).toEqual({
			proactive: false,
			urgent: false,
			pushed: true,
			basis: [],
		} satisfies SayMeta);
		expect(got.has("在路上。")).toBe(true);
		expect(got.get("在路上。")).toBeUndefined();
		expect(got.has("我帮你盯着。")).toBe(false);
	});

	it("被拒的 tell_owner 没有发给主人，不成气泡", () => {
		const got = says({
			result: (id) => SAY_RESULTS.get(id),
			interrupted: () => true,
		});
		expect(got.has("我帮你盯着。")).toBe(false);
		expect(got.has("在路上。")).toBe(true);
		expect(got.has("好的。")).toBe(true);
	});
});

function Where() {
	const l = useLocation();
	return <span data-testid="where">{`${l.pathname}${l.search}`}</span>;
}

function mount(row: MainlineActivity, host: boolean) {
	const qc = new QueryClient();
	// 缓存里有的事项 chip 带标题（chip 自己不发请求）
	qc.setQueryData(workItemKeys.list("bot_primary", "open"), {
		items: [{ number: 12, title: "发布 v2.3" }],
	});
	const body = <ActivitySummary row={row} />;
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/assistant/b/bot_primary"]}>
				{host ? <WorkItemHost>{body}</WorkItemHost> : body}
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

describe("ActivitySummary：事项（M49）", () => {
	it("写成一句话 + 事项 chip；「你改了 #12」不再重复来料描述；主线页里点 chip 只改 ?item=", () => {
		const rows = foldMainline(ITEMS, SPEECH, TOOLS);
		const { container, unmount } = mount(rows[1] as MainlineActivity, true);
		// 紧接着改的还是 #21：不重复 chip
		expect(container).toHaveTextContent(
			"建了事项#21发布前检查进入等待：等你回答折叠计数",
		);
		expect(
			container.querySelectorAll('[data-work-item-chip="21"]'),
		).toHaveLength(1);
		expect(container).toHaveTextContent("关闭了#5");
		expect(container).toHaveTextContent("取消了#9");
		unmount();
		mount(rows[2] as MainlineActivity, true);
		const summary = screen.getByText("你改了").parentElement as HTMLElement;
		expect(summary.textContent).not.toContain("你改了事项");
		const chip = screen
			.getAllByRole("link")
			.find((a) => a.dataset.workItemChip === "12");
		expect(chip).toHaveTextContent("#12发布 v2.3");
		fireEvent.click(chip as HTMLElement);
		expect(screen.getByTestId("where")).toHaveTextContent(
			"/assistant/b/bot_primary?item=12",
		);
	});

	it("结果未到的是占位 chip；不在主线页里 chip 链到 /items/N", () => {
		const rows = foldMainline(
			[
				user(1, "x"),
				calls(2, [{ name: "item_add", arguments: { title: "x" } }]),
			],
			SPEECH,
			{ result: () => undefined, interrupted: () => false },
		);
		mount(rows[1] as MainlineActivity, false);
		expect(screen.getByTestId("activity-pending")).toHaveTextContent(
			"正在建事项…",
		);
		const done = foldMainline(ITEMS, SPEECH, TOOLS);
		mount(done[1] as MainlineActivity, false);
		const chip = screen
			.getAllByRole("link")
			.find((a) => a.dataset.workItemChip === "5");
		expect(chip).toHaveAttribute("href", "/items/5");
	});
});
