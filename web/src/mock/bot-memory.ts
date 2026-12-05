/**
 * mock 的备忘旧版与私有工作日志（M49，与控制面同形）：
 * - `GET bots/{id}/notes/versions`（新的在前，最多 10 版）、`POST bots/{id}/notes/restore {versionId}`（旧版不属于这个 Bot → 404；
 *   当前文本先存成 `by: restore` 的一版，再换回去）。主人 `PUT bots/{id}/notes` 经过时（`MockServer` 在 `MockBots` 之前调用
 *   `handle`，这里只记一版、返回 null 交回去）把被覆盖的文本存成 `by: owner` 的一版。
 * - `GET bots/{id}/journal?offset=&limit=`（≤ 20，新的在前）、`DELETE bots/{id}/journal/{docId}`（只删 `journal:` 开头的）。
 *   主 Bot → 400 `primary_bot_no_private_memory`；`localStorage["oryn.mock.bot-journal"] = "unavailable"` 时 409 `bot_memory_unavailable`。
 * - 夹具（只加不改）：研究员 3 版旧备忘（Bot、你、导入各一）与 23 条日志（三页）；写手没有旧版也没有日志。
 */
import type { Schemas } from "../api/client";
import { M44_IDS, NOW } from "./fixtures";

type Version = Schemas["BotNotesVersion"];
type Entry = Schemas["BotJournalEntry"];
type Notes = Schemas["AssistantNotes"];

const PRIMARY_BOT = "bot_primary";
const MOCK_KEY = "oryn.mock.bot-journal";
const MAX_VERSIONS = 10;
const MAX_NOTES = 1500;
const MAX_JOURNAL_PAGE = 20;
const HOUR = 3600_000;
const DAY = 24 * HOUR;

export interface BotMemoryDeps {
	botState(id: string): "ok" | "archived" | undefined;
	/** 当前备忘 */
	notes(botId: string): Notes | undefined;
	/** 整段替换备忘，返回新的 */
	setNotes(botId: string, text: string): Notes | undefined;
}

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "content-type": "application/json" },
	});
}

const fail = (status: number, code: string, message: string) =>
	json({ code, message }, status);

const JOURNAL_LINES = [
	"主人要的 RAG 评测对比表已发；他更在意引用粒度的打分，下次先列这一项。",
	"arXiv 早报：RAGBench-2 值得读，另两篇是检索架构，按偏好略过。",
	"向量库定价：托管版 B 读请求计费贵，主人说先不考虑。",
	"派出的线程「整理 RAGBench-2 的评测指标」卡在下载数据集，网关限速，明早再试。",
	"主人提醒：周末不发早报。",
	"评测脚本跑完一轮，答案准确率 0.71，引用准确率 0.48，差距主要在长文档。",
];

function journalFixtures(): Entry[] {
	const out: Entry[] = [];
	for (let i = 0; i < 23; i++) {
		const at = NOW - i * 7 * HOUR - 2 * HOUR;
		const date = new Date(at).toISOString().slice(0, 10);
		const n = (23 - i).toString().padStart(3, "0");
		out.push({
			id: `journal:${date}:bj_01JDM49JOURNAL0000000${n}`,
			text: `[${date}] ${JOURNAL_LINES[i % JOURNAL_LINES.length]}`,
			date,
			...(i % 3 === 0 ? { threadId: M44_IDS.researcherMain } : {}),
			createdAt: new Date(at).toISOString(),
		});
	}
	return out;
}

export class MockBotMemory {
	private readonly deps: BotMemoryDeps;
	private seq = 3;
	/** botId → 旧版（新的在前） */
	private readonly versions = new Map<string, Version[]>([
		[
			M44_IDS.researcher,
			[
				{
					id: 3,
					text: "- 主人更关心评测方法\n- 早报 8 点发",
					notesUpdatedAt: NOW - 2 * DAY,
					savedAt: NOW - DAY,
					by: "owner",
				},
				{
					id: 2,
					text: "- 主人更关心评测方法，不太关心新架构\n- 早报 8 点发，周末也发\n- 定价对比只看托管版",
					notesUpdatedAt: NOW - 4 * DAY,
					savedAt: NOW - 2 * DAY,
					by: "bot",
					threadId: M44_IDS.researcherMain,
				},
				{
					id: 1,
					text: "- 每天早上扫一遍 arXiv 上检索增强相关的新论文",
					savedAt: NOW - 4 * DAY,
					by: "import",
				},
			],
		],
	]);
	/** botId → 日志（新的在前） */
	private readonly journal = new Map<string, Entry[]>([
		[M44_IDS.researcher, journalFixtures()],
	]);

	constructor(deps: BotMemoryDeps) {
		this.deps = deps;
	}

	/** 当前文本存成一版（与新文本相同时不存），修剪到 10 版。 */
	private keep(botId: string, by: Version["by"]) {
		const cur = this.deps.notes(botId);
		if (!cur) return;
		const list = this.versions.get(botId) ?? [];
		list.unshift({
			id: ++this.seq,
			text: cur.text,
			...(cur.updatedAt !== undefined ? { notesUpdatedAt: cur.updatedAt } : {}),
			savedAt: Date.now(),
			by,
		});
		this.versions.set(botId, list.slice(0, MAX_VERSIONS));
	}

	private unavailable(): boolean {
		try {
			return globalThis.localStorage?.getItem(MOCK_KEY) === "unavailable";
		} catch {
			return false;
		}
	}

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		const sub =
			/^bots\/([^/]+)\/(notes|notes\/versions|notes\/restore|journal|journal\/(.+))$/.exec(
				p,
			);
		if (!sub) return null;
		const botId = decodeURIComponent(sub[1] ?? "");
		if (!this.deps.botState(botId)) return null;
		const rest = sub[2] ?? "";
		if (rest === "notes") {
			// 主人改写：记下被覆盖的文本，交回 MockBots 保存
			if (m !== "PUT") return null;
			const b = (await req.clone().json()) as Notes;
			const text = typeof b.text === "string" ? b.text : "";
			if (
				[...text].length <= MAX_NOTES &&
				text !== this.deps.notes(botId)?.text
			)
				this.keep(botId, "owner");
			return null;
		}
		if (rest === "notes/versions" && m === "GET")
			return json({ items: this.versions.get(botId) ?? [] });
		if (rest === "notes/restore" && m === "POST") {
			const b = (await req.json()) as { versionId?: unknown };
			const v = (this.versions.get(botId) ?? []).find(
				(x) => x.id === b.versionId,
			);
			if (!v) return fail(404, "not_found", "旧版不存在");
			this.keep(botId, "restore");
			return json(this.deps.setNotes(botId, v.text));
		}
		if (rest.startsWith("journal")) {
			if (botId === PRIMARY_BOT)
				return fail(
					400,
					"primary_bot_no_private_memory",
					"主 Bot 没有私有记忆",
				);
			if (this.unavailable())
				return fail(409, "bot_memory_unavailable", "记忆未启用或未配置");
			const list = this.journal.get(botId) ?? [];
			if (rest === "journal" && m === "GET") {
				const url = new URL(req.url, "http://x");
				const offset = Math.max(0, Number(url.searchParams.get("offset") ?? 0));
				const limit = Math.min(
					Math.max(
						1,
						Number(url.searchParams.get("limit") ?? MAX_JOURNAL_PAGE),
					),
					MAX_JOURNAL_PAGE,
				);
				return json({
					items: list.slice(offset, offset + limit),
					total: list.length,
					hasMore: offset + limit < list.length,
				} satisfies Schemas["BotJournalList"]);
			}
			if (sub[3] !== undefined && m === "DELETE") {
				const docId = decodeURIComponent(sub[3]);
				if (!docId.startsWith("journal:"))
					return fail(400, "invalid_request", "只能删除工作日志");
				const i = list.findIndex((e) => e.id === docId);
				if (i < 0) return fail(404, "not_found", "日志不存在");
				list.splice(i, 1);
				return new Response(null, { status: 204 });
			}
		}
		return null;
	}
}
