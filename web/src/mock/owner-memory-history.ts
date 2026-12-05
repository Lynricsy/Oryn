/**
 * mock 的主人记忆整理记录与主题版本（M49，与控制面同形），由 `MockOwnerMemory` 持有并转发：
 * - `GET owner-memory/changes?before=&limit=`（新的在前）、`POST owner-memory/changes/{id}/undo`（204；不可撤 → 409 `not_undoable`，
 *   撤过 → 409 `already_undone`，恢复后活跃主题超过 12 个 → 409 `topic_limit`）。撤销本身也记一条（by = undo，不可再撤）。
 * - `GET owner-memory/topics/{id}/versions`（新的在前）、`PUT owner-memory/topics/{id}/pin {versionId|null}`（204；版本不属于该主题
 *   → 404，正文已清空 → 409 `version_purged`）。主题上的 `pinnedVersionId` / `newerThanPin` / `versionCount` 由 `sync` 写回。
 * - `purge()`：任何遗忘或失效之后清空全部版本正文、取消固定（`MockOwnerMemory.markStale` 调用）。
 * - `record()`：主人失效 / 恢复事实、按来源遗忘时由 `MockOwnerMemory` 记一条。
 * - 夹具（只加不改）：两次每日整理（新建、保留、归档、刷新带刷新前版本）、主人失效一条事实、按来源遗忘、一条已撤销的新建与
 *   撤销记录；「关于主人」3 版（一版已清除），「工作习惯」2 版且固定了较旧的那版（有新版）。
 */
import type { Schemas } from "../api/client";
import { NOW } from "./fixtures";

type Json = Record<string, unknown>;
type Topic = Schemas["OwnerMemoryTopic"];
type Change = Schemas["OwnerMemoryChange"];
type Version = Schemas["OwnerMemoryTopicVersion"];

const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;
const MAX_TOPICS = 12;
const DEFAULT_LIMIT = 30;
const MAX_LIMIT = 100;

export interface OwnerMemoryHistoryDeps {
	/** 与 `MockOwnerMemory` 共用的主题数组（原地改） */
	topics: Topic[];
	/** 改一条事实的状态（找不到为 false）；失效与恢复之后由调用方做遗忘保护 */
	setFactState(factId: string, state: "valid" | "invalidated"): boolean;
}

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

const error = (status: number, code: string, message: string) =>
	json({ code, message }, status);

function changeFixtures(): Change[] {
	return [
		{
			id: "omc_09",
			at: NOW - 20 * HOUR,
			runId: "omr_daily_2",
			kind: "topic_created",
			by: "daily",
			topicId: "omt_work_habits",
			subject: "工作习惯",
			after: { status: "active" },
			undoable: true,
		},
		{
			id: "omc_08",
			at: NOW - 20 * HOUR,
			runId: "omr_daily_2",
			kind: "topic_kept",
			by: "daily",
			topicId: "owner-profile",
			subject: "关于主人",
			undoable: false,
		},
		{
			id: "omc_07",
			at: NOW - 20 * HOUR,
			runId: "omr_daily_2",
			kind: "topic_archived",
			by: "daily",
			topicId: "omt_old_machine",
			subject: "旧机器迁移",
			before: { status: "active" },
			after: { status: "archived" },
			undoable: true,
		},
		{
			id: "omc_06",
			at: NOW - 20 * HOUR,
			runId: "omr_daily_2",
			kind: "topic_refreshed",
			by: "daily",
			topicId: "omt_work_habits",
			subject: "工作习惯",
			before: { versionId: "omv_wh_1" },
			undoable: false,
		},
		{
			id: "omc_05",
			at: NOW - 2 * DAY,
			kind: "fact_invalidated",
			by: "owner",
			factId: "omf_04",
			before: { state: "valid" },
			after: { state: "invalidated" },
			undoable: true,
		},
		{
			id: "omc_04",
			at: NOW - 3 * DAY,
			kind: "source_forgotten",
			by: "owner",
			subject: "调试 socket 重连的旧对话",
			after: { deleted: 3, pending: 0 },
			undoable: false,
		},
		{
			id: "omc_03",
			at: NOW - 4 * DAY,
			kind: "topic_archived",
			by: "undo",
			topicId: "omt_moving",
			subject: "临时：搬家",
			before: { status: "active" },
			after: { status: "archived" },
			undoable: false,
		},
		{
			id: "omc_02",
			at: NOW - 5 * DAY,
			runId: "omr_daily_1",
			kind: "topic_created",
			by: "daily",
			topicId: "omt_moving",
			subject: "临时：搬家",
			after: { status: "active" },
			undoable: true,
			undoneAt: NOW - 4 * DAY,
		},
		{
			id: "omc_01",
			at: NOW - 5 * DAY,
			runId: "omr_daily_1",
			kind: "topic_refreshed",
			by: "daily",
			topicId: "owner-profile",
			subject: "关于主人",
			undoable: false,
		},
	];
}

function versionFixtures(): Map<string, Version[]> {
	return new Map([
		[
			"owner-profile",
			[
				{
					id: "omv_op_3",
					topicId: "owner-profile",
					content:
						"- 主人叫 Lynricsy，也叫「林」。\n- 回复用简体中文，先给结论再列理由，不用表情符号。\n- 常在深夜工作，周末会集中处理 Oryn 的大改动。",
					capturedAt: NOW - 3 * HOUR,
					source: "observed",
					pinned: false,
				},
				{
					id: "omv_op_2",
					topicId: "owner-profile",
					content:
						"- 主人叫 Lynricsy，也叫「林」。\n- 回复用简体中文，先给结论再列理由。",
					capturedAt: NOW - 3 * HOUR - 2 * MIN,
					source: "pre_refresh",
					pinned: false,
				},
				{
					id: "omv_op_1",
					topicId: "owner-profile",
					capturedAt: NOW - 5 * DAY,
					source: "pre_refresh",
					purgedAt: NOW - 3 * DAY,
					pinned: false,
				},
			],
		],
		[
			"omt_work_habits",
			[
				{
					id: "omv_wh_2",
					topicId: "omt_work_habits",
					content:
						"- 前端用 bun，不用 npm。\n- 发版前先在 mock 环境跑一遍截图矩阵。\n- 喜欢小步提交，每步都过检查。",
					capturedAt: NOW - 5 * HOUR,
					source: "observed",
					pinned: false,
				},
				{
					id: "omv_wh_1",
					topicId: "omt_work_habits",
					content: "- 前端用 bun，不用 npm。\n- 喜欢小步提交。",
					capturedAt: NOW - 20 * HOUR,
					source: "pre_refresh",
					pinned: true,
				},
			],
		],
	]);
}

export class MockOwnerMemoryHistory {
	private readonly deps: OwnerMemoryHistoryDeps;
	/** 新的在前 */
	private readonly changes: Change[] = changeFixtures();
	private readonly versions = versionFixtures();
	private seq = 100;

	constructor(deps: OwnerMemoryHistoryDeps) {
		this.deps = deps;
		this.sync();
	}

	/** 把固定、有新版、版本数写回主题。 */
	private sync(): void {
		for (const t of this.deps.topics) {
			const list = this.versions.get(t.id) ?? [];
			const pinned = list.find((v) => v.pinned);
			t.versionCount = list.length;
			if (pinned) {
				t.pinnedVersionId = pinned.id;
				t.newerThanPin = list.some((v) => v.capturedAt > pinned.capturedAt);
			} else {
				delete t.pinnedVersionId;
				t.newerThanPin = false;
			}
		}
	}

	/** 记一条改动（新的在前）。 */
	record(c: Omit<Change, "id" | "at">): void {
		this.changes.unshift({ id: `omc_${++this.seq}`, at: Date.now(), ...c });
	}

	/** 遗忘或失效之后：清空全部版本正文、取消固定。 */
	purge(): void {
		const at = Date.now();
		for (const list of this.versions.values())
			for (const v of list) {
				if (v.content !== undefined) {
					delete v.content;
					v.purgedAt = at;
				}
				v.pinned = false;
			}
		this.sync();
	}

	private setTopicStatus(
		topicId: string,
		status: Topic["status"],
	): Response | null {
		const t = this.deps.topics.find((x) => x.id === topicId);
		if (!t) return error(404, "not_found", "主题已不存在");
		if (t.status === status) return null;
		if (
			status === "active" &&
			this.deps.topics.filter((x) => x.status === "active").length >= MAX_TOPICS
		)
			return error(409, "topic_limit", "活跃主题已有 12 个，恢复前先归档一个");
		const before = t.status;
		t.status = status;
		this.record({
			kind: status === "active" ? "topic_restored" : "topic_archived",
			by: "undo",
			topicId,
			subject: t.name,
			before: { status: before },
			after: { status },
			undoable: false,
		});
		return null;
	}

	private undo(id: string): Response {
		const c = this.changes.find((x) => x.id === id);
		if (!c) return error(404, "not_found", "改动不存在");
		if (!c.undoable) return error(409, "not_undoable", "这条改动不能撤销");
		if (c.undoneAt !== undefined)
			return error(409, "already_undone", "这条改动已经撤销过");
		let res: Response | null = null;
		switch (c.kind) {
			case "topic_created":
			case "topic_restored":
				res = this.setTopicStatus(c.topicId ?? "", "archived");
				break;
			case "topic_archived":
				res = this.setTopicStatus(c.topicId ?? "", "active");
				break;
			case "fact_invalidated":
			case "fact_restored": {
				const state = c.kind === "fact_invalidated" ? "valid" : "invalidated";
				if (!this.deps.setFactState(c.factId ?? "", state))
					return error(404, "not_found", "事实已不存在");
				this.record({
					kind: state === "valid" ? "fact_restored" : "fact_invalidated",
					by: "undo",
					factId: c.factId,
					after: { state },
					undoable: false,
				});
				break;
			}
			default:
				return error(409, "not_undoable", "这条改动不能撤销");
		}
		if (res) return res;
		c.undoneAt = Date.now();
		return new Response(null, { status: 204 });
	}

	async handle(
		sub: string,
		m: string,
		body: () => Promise<Json>,
		url: URL,
	): Promise<Response | null> {
		if (sub === "changes" && m === "GET") {
			const before = url.searchParams.get("before");
			const limit = Math.min(
				Math.max(Number(url.searchParams.get("limit") ?? DEFAULT_LIMIT), 1),
				MAX_LIMIT,
			);
			const from = before
				? this.changes.findIndex((c) => c.id === before) + 1
				: 0;
			const page = this.changes.slice(from, from + limit);
			return json({
				items: page,
				hasMore: from + limit < this.changes.length,
			} satisfies Schemas["OwnerMemoryChangeList"]);
		}
		const undo = /^changes\/([^/]+)\/undo$/.exec(sub);
		if (undo && m === "POST")
			return this.undo(decodeURIComponent(undo[1] ?? ""));
		const ver = /^topics\/([^/]+)\/(versions|pin)$/.exec(sub);
		if (!ver) return null;
		const topicId = decodeURIComponent(ver[1] ?? "");
		if (!this.deps.topics.some((t) => t.id === topicId))
			return error(404, "not_found", "主题不存在");
		const list = this.versions.get(topicId) ?? [];
		if (ver[2] === "versions" && m === "GET") {
			const pinned = list.find((v) => v.pinned);
			return json({
				items: list,
				...(pinned ? { pinnedVersionId: pinned.id } : {}),
			} satisfies Schemas["OwnerMemoryTopicVersionList"]);
		}
		if (ver[2] === "pin" && m === "PUT") {
			const b = await body();
			const id = b.versionId;
			if (id !== null && typeof id !== "string")
				return error(400, "invalid_request", "versionId 只能是字符串或 null");
			if (id !== null) {
				const v = list.find((x) => x.id === id);
				if (!v) return error(404, "not_found", "版本不属于这个主题");
				if (v.content === undefined)
					return error(409, "version_purged", "这一版的正文已清空");
			}
			for (const v of list) v.pinned = v.id === id;
			this.sync();
			return new Response(null, { status: 204 });
		}
		return null;
	}
}
