/**
 * mock 的群聊房间（M46，与控制面同形）：`GET / POST rooms`、`GET / PATCH rooms/{id}`、`POST rooms/{id}/archive | unarchive`、
 * `PUT rooms/{id}/members`、`GET / POST rooms/{id}/messages`、`POST rooms/{id}/read`、
 * `GET / PUT rooms/{id}/board`、`GET rooms/{id}/board/versions`、`POST rooms/{id}/board/restore`。
 * - 建房间、改成员、归档 / 取消归档都写一条系统行（文案同 orynd），推 `rooms.changed`（写了行的另推 `room.message`）。
 * - 主人发言：写行、推 `room.message`；活跃成员 ≥ 2 时按受众（`@名字` / `@所有人` / 回复某成员的帖；都没有时 mock 判官挑第一个活跃成员）
 *   让 1–2 个成员「思考」（`working`，推 `rooms.changed`），稍后各回一帖（推 `room.message` 与 `rooms.changed`）。
 * - Bot 归档 / 取消归档（`MockBots` 联动 `botArchived`）：成员标 `bot_archived` 或恢复，写系统行。
 * - 行分页从新到旧，`cursor` 是上一页的 `nextCursor`（只返回 seq 小于它的行）。
 * - 白板：每次改写（或恢复旧版）是新的一版，保留最近 20 版；`baseVersion` 不是当前版本 → 409 `board_conflict`；
 *   正文与当前相同时原样返回；写成功写一条系统行并推 `rooms.changed`。改白板不叫醒任何成员。
 */
import type { Schemas } from "../api/client";
import { mentionName } from "../components/room/room-model";
import { M44_IDS, M46_IDS } from "./fixtures";

type Room = Schemas["Room"];
type RoomMember = Schemas["RoomMember"];
type RoomMessage = Schemas["RoomMessage"];
type RoomBoard = Schemas["RoomBoard"];
type Json = Record<string, unknown>;

const MIN_MEMBERS = 2;
const MAX_MEMBERS = 6;
const MAX_TEXT = 8000;
const BOARD_MAX = 4000;
const BOARD_KEEP = 20;

export interface RoomsDeps {
	broadcast(msg: Json): void;
	/** Bot 的状态（存在 / 已归档；不存在为 undefined） */
	botState(id: string): "ok" | "archived" | undefined;
	/** Bot 的显示名（系统行、受众解析用；同 orynd `BotName`） */
	botName(id: string): string;
	/** Bot 回帖前「思考」的时长（毫秒；测试里调短） */
	replyDelayMs?: number;
}

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "content-type": "application/json" },
	});
}

const fail = (status: number, code: string, message: string) =>
	json({ code, message }, status);

const B32 = "abcdefghijklmnopqrstuvwxyz234567";
const ULID = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
function randomOf(abc: string, n: number): string {
	let s = "";
	for (let i = 0; i < n; i++) s += abc[Math.floor(Math.random() * abc.length)];
	return s;
}

/** 房间的存储：`Room` 里随行变化的字段（未读、最新一行、seq）由 `view` 现算。 */
interface RoomRecord {
	id: string;
	shortId: string;
	name: string;
	topic?: string;
	createdBy: string;
	members: RoomMember[];
	messages: RoomMessage[];
	ownerReadSeq: number;
	/** 白板保留的版本（从旧到新，至多 20 版） */
	board: RoomBoard[];
	archivedAt?: number;
	createdAt: number;
	updatedAt: number;
}

const EVERYONE = /(?:^|[^\w])@(?:所有人|everyone|all)(?![\w])/i;

const MIN = 60_000;

function line(
	seq: number,
	at: number,
	p: Partial<RoomMessage> & Pick<RoomMessage, "authorKind" | "text">,
): RoomMessage {
	return {
		seq,
		kind: p.authorKind === "system" ? "system" : "text",
		depth: 0,
		createdAt: at,
		...p,
	};
}

/** 夹具：三 Bot 的房间（@、回复、系统行、只读待批准卡、两个成员在想）、空房间、有成员因 Bot 归档离席的房间、已归档的房间。 */
function fixtureRooms(now: number): RoomRecord[] {
	const launchStart = now - 50 * MIN;
	const at = (m: number) => launchStart + m * MIN;
	const launch: RoomMessage[] = [
		line(1, at(0), {
			authorKind: "system",
			text: "主人创建了房间，成员：全局助手、研究员、写手",
		}),
		line(2, at(2), {
			authorKind: "owner",
			text: "@研究员 帮我核对一下 RAGBench-2 的结论能不能写进 v2.3 的发布说明？@写手 等研究员确认后改一版说明。",
			audience: {
				kind: "named",
				named: [M44_IDS.researcher, M46_IDS.writer],
			},
		}),
		line(3, at(6), {
			authorKind: "bot",
			botId: M44_IDS.researcher,
			text: "核对过了：RAGBench-2 的**引用粒度打分**在我们的评测集上复现出来了，比旧指标高 3.1 分，可以写，但要注明是内部复现。",
			replyToSeq: 2,
			depth: 1,
		}),
		line(4, at(6), {
			authorKind: "bot",
			botId: M44_IDS.researcher,
			text: "原始数据放在共享电脑的 `~/evals/ragbench2/` 下了。",
			depth: 1,
		}),
		line(5, at(9), {
			authorKind: "bot",
			botId: M46_IDS.writer,
			text: "收到。我先按「内部复现」的口径改第二节。@全局助手 定稿前要把 changelog 的链接补上。",
			depth: 2,
		}),
		line(6, at(12), {
			authorKind: "bot",
			botId: M44_IDS.primary,
			kind: "card",
			text: "在等主人在私聊里批准发布 Release。",
			depth: 3,
			card: {
				confirmationId: "cfm_01JDROOMCARD00000000000001",
				action: "发布 GitHub Release",
				what: "oryn v2.3.0：把草稿 Release 转为正式发布",
				reason: "主人上周说过发布说明定稿后就发",
				state: "pending",
			},
		}),
		line(7, at(15), {
			authorKind: "owner",
			text: "先别发，等写手改完再说。@所有人 下班前把各自负责的部分收尾，有阻塞就在这里说。",
			replyToSeq: 6,
			audience: { kind: "everyone" },
		}),
		line(8, at(16), {
			authorKind: "bot",
			botId: M44_IDS.primary,
			text: "好，Release 先不发。卡片留在我们的私聊里，写手改完你再批。",
			replyToSeq: 7,
			depth: 1,
		}),
	];
	const leftStart = now - 3 * 60 * MIN;
	const left: RoomMessage[] = [
		line(1, leftStart, {
			authorKind: "system",
			text: "主人创建了房间，成员：全局助手、运维",
		}),
		line(2, leftStart + 3 * MIN, {
			authorKind: "owner",
			text: "@运维 今晚的数据库迁移谁值班？",
		}),
		line(3, leftStart + 5 * MIN, {
			authorKind: "bot",
			botId: M46_IDS.ops,
			text: "我值班，迁移脚本已经在预发跑过一遍。",
			replyToSeq: 2,
			depth: 1,
		}),
		line(4, leftStart + 40 * MIN, {
			authorKind: "bot",
			botId: M44_IDS.primary,
			kind: "card",
			text: "在等主人在私聊里批准重启预发数据库。",
			depth: 1,
			card: {
				confirmationId: "cfm_01JDROOMCARD00000000000002",
				action: "重启预发数据库",
				what: "staging-db-1",
				reason: "迁移后连接数没有回落",
				state: "approved",
			},
		}),
		line(5, leftStart + 90 * MIN, {
			authorKind: "system",
			botId: M46_IDS.ops,
			text: "运维 已归档，离开了房间",
		}),
	];
	const oldStart = now - 9 * 24 * 60 * MIN;
	return [
		{
			id: M46_IDS.launch,
			shortId: "k3v9q2ma",
			name: "v2.3 发布前对齐",
			topic: "发布说明、评测数据与 Release 的分工",
			createdBy: "owner",
			members: [
				{
					botId: M44_IDS.primary,
					active: true,
					autoReply: true,
					working: false,
				},
				{
					botId: M44_IDS.researcher,
					active: true,
					autoReply: true,
					working: true,
				},
				{ botId: M46_IDS.writer, active: true, autoReply: true, working: true },
			],
			messages: launch,
			ownerReadSeq: 7,
			board: [
				{
					version: 1,
					authorKind: "owner",
					text: "## 分工\n- 研究员：核对 RAGBench-2 的结论\n- 写手：改发布说明第二节\n- 全局助手：Release 等定稿后再发",
					updatedAt: at(3),
				},
				{
					version: 2,
					authorKind: "bot",
					botId: M44_IDS.researcher,
					text: "## 分工\n- 研究员：核对 RAGBench-2 的结论\n- 写手：改发布说明第二节\n- 全局助手：Release 等定稿后再发\n\n## 结论\n- RAGBench-2 的引用粒度打分内部复现 +3.1，可以写进说明（注明内部复现）",
					updatedAt: at(7),
				},
				{
					version: 3,
					authorKind: "bot",
					botId: M46_IDS.writer,
					text: "## 分工\n- 研究员：核对 RAGBench-2 的结论\n- 写手：改发布说明第二节\n- 全局助手：Release 等定稿后再发\n\n## 结论\n- RAGBench-2 的引用粒度打分内部复现 +3.1，可以写进说明（注明内部复现）\n\n## 待办\n- [x] 第二节按「内部复现」口径改写（写手）\n- [ ] 补 changelog 链接（全局助手）",
					updatedAt: at(10),
				},
			],
			createdAt: launchStart,
			updatedAt: at(16),
		},
		{
			id: M46_IDS.empty,
			shortId: "p8d4x6tn",
			name: "研究员、写手",
			createdBy: "owner",
			members: [
				{
					botId: M44_IDS.researcher,
					active: true,
					autoReply: true,
					working: false,
				},
				{
					botId: M46_IDS.writer,
					active: true,
					autoReply: true,
					working: false,
				},
			],
			messages: [
				line(1, now - 2 * 60 * MIN, {
					authorKind: "system",
					text: "主人创建了房间，成员：研究员、写手",
				}),
			],
			ownerReadSeq: 1,
			board: [],
			createdAt: now - 2 * 60 * MIN,
			updatedAt: now - 2 * 60 * MIN,
		},
		{
			id: M46_IDS.left,
			shortId: "w2h7c5rf",
			name: "夜间迁移值班",
			createdBy: "owner",
			members: [
				{
					botId: M44_IDS.primary,
					active: true,
					autoReply: true,
					working: false,
				},
				{
					botId: M46_IDS.ops,
					active: false,
					inactiveReason: "bot_archived",
					autoReply: true,
					working: false,
				},
			],
			messages: left,
			ownerReadSeq: 5,
			board: [],
			createdAt: leftStart,
			updatedAt: leftStart + 90 * MIN,
		},
		{
			id: M46_IDS.archived,
			shortId: "m5t3b8ze",
			name: "上线复盘",
			createdBy: "owner",
			members: [
				{
					botId: M44_IDS.primary,
					active: true,
					autoReply: true,
					working: false,
				},
				{
					botId: M44_IDS.researcher,
					active: true,
					autoReply: true,
					working: false,
				},
			],
			messages: [
				line(1, oldStart, {
					authorKind: "system",
					text: "主人创建了房间，成员：全局助手、研究员",
				}),
				line(2, oldStart + 30 * MIN, {
					authorKind: "system",
					text: "主人归档了房间",
				}),
			],
			ownerReadSeq: 2,
			board: [
				{
					version: 1,
					authorKind: "owner",
					text: "复盘结论：回滚预案要提前在预发演练一遍。",
					updatedAt: oldStart + 20 * MIN,
				},
			],
			archivedAt: oldStart + 30 * MIN,
			createdAt: oldStart,
			updatedAt: oldStart + 30 * MIN,
		},
	];
}

export class MockRooms {
	private readonly deps: RoomsDeps;
	private readonly records: RoomRecord[];

	constructor(deps: RoomsDeps, now = Date.now()) {
		this.deps = deps;
		this.records = fixtureRooms(now);
	}

	private view(r: RoomRecord): Room {
		const last = r.messages[r.messages.length - 1];
		const seq = last?.seq ?? 0;
		const unread = r.messages.filter(
			(m) => m.seq > r.ownerReadSeq && m.authorKind !== "owner",
		).length;
		return {
			id: r.id,
			shortId: r.shortId,
			name: r.name,
			...(r.topic ? { topic: r.topic } : {}),
			createdBy: r.createdBy,
			members: r.members.map((m) => ({ ...m })),
			unread,
			...(last ? { lastMessage: last } : {}),
			seq,
			ownerReadSeq: r.ownerReadSeq,
			boardVersion: r.board[r.board.length - 1]?.version ?? 0,
			...(r.archivedAt ? { archivedAt: r.archivedAt } : {}),
			createdAt: r.createdAt,
			updatedAt: r.updatedAt,
		};
	}

	/** 白板的当前版本（从没写过是 version 0、空正文）。 */
	private boardOf(r: RoomRecord): RoomBoard {
		return r.board[r.board.length - 1] ?? { version: 0, text: "" };
	}

	/** 写白板的新一版（只留最近 20 版），写系统行、推 `rooms.changed`。 */
	private writeBoard(
		r: RoomRecord,
		p: Omit<RoomBoard, "version" | "updatedAt">,
		say: (version: number) => string,
	): RoomBoard {
		const board: RoomBoard = {
			...p,
			version: this.boardOf(r).version + 1,
			updatedAt: Date.now(),
		};
		r.board.push(board);
		if (r.board.length > BOARD_KEEP)
			r.board.splice(0, r.board.length - BOARD_KEEP);
		this.append(r, {
			authorKind: "system",
			...(p.botId ? { botId: p.botId } : {}),
			text: say(board.version),
		});
		this.changed(r.id);
		return board;
	}

	/** 成员 Bot 用工具整体改写白板（mock 里给演示与测试用；同主人改写的校验）。 */
	botWriteBoard(
		roomId: string,
		botId: string,
		text: string,
	): RoomBoard | undefined {
		const r = this.find(roomId);
		if (!r || r.archivedAt) return undefined;
		const clean = text.trim();
		if (clean === this.boardOf(r).text) return this.boardOf(r);
		const name = this.deps.botName(botId);
		return this.writeBoard(r, { authorKind: "bot", botId, text: clean }, (v) =>
			clean ? `${name}更新了白板（v${v}）` : `${name}清空了白板（v${v}）`,
		);
	}

	/** `rooms/{id}/board…`：读、整体改写、版本列表、恢复旧版。 */
	private async board(
		req: Request,
		r: RoomRecord,
		rest: string,
		m: string,
	): Promise<Response | null> {
		const cur = this.boardOf(r);
		if (rest === "board/versions")
			return m === "GET"
				? json({
						items: [...r.board].reverse(),
					} satisfies Schemas["RoomBoardVersionList"])
				: null;
		if (rest === "board" && m === "GET") return json(cur);
		const restore = rest === "board/restore" && m === "POST";
		if (!restore && !(rest === "board" && m === "PUT")) return null;
		if (r.archivedAt) return fail(409, "room_archived", "房间已归档");
		const b = (await req.json()) as Partial<
			Schemas["RoomBoardInput"] & Schemas["RoomBoardRestore"]
		>;
		if (restore) {
			const from = r.board.find((x) => x.version === b.version);
			if (!from) return fail(404, "not_found", "这一版已不保留");
			if (b.baseVersion !== cur.version)
				return fail(409, "board_conflict", "白板已被更新");
			if (from.text === cur.text) return json(cur);
			return json(
				this.writeBoard(
					r,
					{ authorKind: "owner", text: from.text, restoredFrom: from.version },
					(v) => `主人把白板恢复为 v${from.version} 的内容（v${v}）`,
				),
			);
		}
		const text = typeof b.text === "string" ? b.text.trim() : "";
		if ([...text].length > BOARD_MAX)
			return fail(400, "invalid_request", "白板至多 4000 个字符");
		if (b.baseVersion !== cur.version)
			return fail(409, "board_conflict", "白板已被更新");
		if (text === cur.text) return json(cur);
		return json(
			this.writeBoard(r, { authorKind: "owner", text }, (v) =>
				text ? `主人更新了白板（v${v}）` : `主人清空了白板（v${v}）`,
			),
		);
	}

	private find(id: string): RoomRecord | undefined {
		return this.records.find((r) => r.id === id || r.shortId === id);
	}

	private changed(roomId?: string): void {
		this.deps.broadcast(
			roomId ? { type: "rooms.changed", roomId } : { type: "rooms.changed" },
		);
	}

	/** 写一行（seq 递增），推 `room.message`。 */
	private append(
		r: RoomRecord,
		p: Partial<RoomMessage> & Pick<RoomMessage, "authorKind" | "text">,
	): RoomMessage {
		const now = Date.now();
		const seq = (r.messages[r.messages.length - 1]?.seq ?? 0) + 1;
		const msg = line(seq, now, p);
		r.messages.push(msg);
		r.updatedAt = now;
		this.deps.broadcast({ type: "room.message", roomId: r.id, seq });
		return msg;
	}

	/** 成员 id 校验（同 orynd）：去重后 2–6 个，存在且未归档；不通过时是错误响应。 */
	private checkMembers(raw: unknown): string[] | Response {
		if (!Array.isArray(raw) || raw.some((x) => typeof x !== "string"))
			return fail(400, "invalid_request", "botIds 必须是 Bot id 数组");
		const ids = [...new Set(raw as string[])];
		if (ids.length < MIN_MEMBERS || ids.length > MAX_MEMBERS)
			return fail(400, "invalid_request", "房间要有 2–6 个成员");
		for (const id of ids) {
			const st = this.deps.botState(id);
			if (!st) return fail(400, "invalid_request", `没有 Bot ${id}`);
			if (st === "archived")
				return fail(400, "bot_archived", `Bot ${id} 已归档`);
		}
		return ids;
	}

	private cleanName(raw: unknown): string | Response {
		const name = typeof raw === "string" ? raw.trim() : "";
		if (!name || [...name].length > 72)
			return fail(400, "invalid_request", "房间名要 1–72 个字符");
		return name;
	}

	/** Bot 归档 / 取消归档（`MockBots` 调）：所在房间里的成员随之离席或回来，写系统行。 */
	botArchived(botId: string, archived: boolean): void {
		const name = this.deps.botName(botId);
		for (const r of this.records) {
			const m = r.members.find((x) => x.botId === botId);
			if (!m) continue;
			if (archived && m.active) {
				m.active = false;
				m.inactiveReason = "bot_archived";
				m.working = false;
				this.append(r, {
					authorKind: "system",
					botId,
					text: `${name} 已归档，离开了房间`,
				});
				this.changed(r.id);
			} else if (!archived && m.inactiveReason === "bot_archived") {
				m.active = true;
				delete m.inactiveReason;
				this.append(r, {
					authorKind: "system",
					botId,
					text: `${name} 取消了归档，回到了房间`,
				});
				this.changed(r.id);
			}
		}
	}

	/** 主人一行的受众：`@所有人`、`@名字`、回复某成员的帖；都没有时 mock 判官挑第一个活跃成员。 */
	private audience(r: RoomRecord, text: string, replyTo?: number): string[] {
		const active = r.members.filter((m) => m.active).map((m) => m.botId);
		if (EVERYONE.test(text)) return active;
		const named = active.filter((id) =>
			text.includes(`@${mentionName(this.deps.botName(id))}`),
		);
		const replied = r.messages.find((m) => m.seq === replyTo);
		if (replied?.authorKind === "bot" && replied.botId) {
			const id = replied.botId;
			if (active.includes(id) && !named.includes(id)) named.push(id);
		}
		if (named.length > 0) return named;
		return active.slice(0, 1);
	}

	/** 被唤醒的成员先「思考」，稍后各回一帖（至多 2 个成员，同参考实现「每次触发有上限」）。 */
	private wake(r: RoomRecord, ownerLine: RoomMessage): void {
		const active = r.members.filter((m) => m.active);
		if (active.length < MIN_MEMBERS) return;
		const ids = this.audience(r, ownerLine.text, ownerLine.replyToSeq).slice(
			0,
			2,
		);
		if (ids.length === 0) return;
		for (const m of r.members) if (ids.includes(m.botId)) m.working = true;
		this.changed(r.id);
		const delay = this.deps.replyDelayMs ?? 1600;
		ids.forEach((id, i) => {
			setTimeout(
				() => {
					const m = r.members.find((x) => x.botId === id);
					if (!m) return;
					m.working = false;
					if (!m.active || r.archivedAt) {
						this.changed(r.id);
						return;
					}
					const quote = ownerLine.text.replace(/\s+/g, " ").slice(0, 40);
					this.append(r, {
						authorKind: "bot",
						botId: id,
						text:
							i === 0
								? `收到，我来处理「${quote}」，有结果在这里说。`
								: "我这边补充一点：需要我配合的地方直接 @ 我。",
						replyToSeq: i === 0 ? ownerLine.seq : undefined,
						depth: 1,
					});
					this.changed(r.id);
				},
				delay * (i + 1),
			);
		});
	}

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		if (p === "rooms") {
			if (m === "GET") {
				const archived =
					new URL(req.url, "http://x").searchParams.get("archived") === "true";
				const rooms = this.records
					.filter((r) => Boolean(r.archivedAt) === archived)
					.sort((a, b) => b.updatedAt - a.updatedAt)
					.map((r) => this.view(r));
				return json({ rooms } satisfies Schemas["RoomList"]);
			}
			if (m !== "POST") return null;
			const b = (await req.json()) as Partial<Schemas["RoomCreate"]>;
			const name = this.cleanName(b.name);
			if (name instanceof Response) return name;
			const topic = typeof b.topic === "string" ? b.topic.trim() : "";
			if ([...topic].length > 280)
				return fail(400, "invalid_request", "话题至多 280 个字符");
			const ids = this.checkMembers(b.botIds);
			if (ids instanceof Response) return ids;
			const now = Date.now();
			const r: RoomRecord = {
				id: `room_${randomOf(ULID, 26)}`,
				shortId: randomOf(B32, 8),
				name,
				...(topic ? { topic } : {}),
				createdBy: "owner",
				members: ids.map((botId) => ({
					botId,
					active: true,
					autoReply: true,
					working: false,
				})),
				messages: [],
				board: [],
				ownerReadSeq: 0,
				createdAt: now,
				updatedAt: now,
			};
			this.records.push(r);
			const created = this.append(r, {
				authorKind: "system",
				text: `主人创建了房间，成员：${ids.map((id) => this.deps.botName(id)).join("、")}`,
			});
			r.ownerReadSeq = created.seq;
			this.changed(r.id);
			return json(this.view(r), 201);
		}
		const sub = /^rooms\/([^/]+)(?:\/(.+))?$/.exec(p);
		if (!sub) return null;
		const r = this.find(decodeURIComponent(sub[1] ?? ""));
		const rest = sub[2] ?? "";
		if (!r) return fail(404, "not_found", "没有这个房间");
		if (rest === "") {
			if (m === "GET") return json(this.view(r));
			if (m !== "PATCH") return null;
			const b = (await req.json()) as Schemas["RoomUpdate"];
			if (b.name !== undefined) {
				const name = this.cleanName(b.name);
				if (name instanceof Response) return name;
				r.name = name;
			}
			if (b.topic !== undefined) {
				const topic = b.topic.trim();
				if ([...topic].length > 280)
					return fail(400, "invalid_request", "话题至多 280 个字符");
				if (topic) r.topic = topic;
				else delete r.topic;
			}
			r.updatedAt = Date.now();
			this.changed(r.id);
			return json(this.view(r));
		}
		if ((rest === "archive" || rest === "unarchive") && m === "POST") {
			const archived = rest === "archive";
			if (Boolean(r.archivedAt) !== archived) {
				this.append(r, {
					authorKind: "system",
					text: archived ? "主人归档了房间" : "主人取消了房间的归档",
				});
				if (archived) {
					r.archivedAt = Date.now();
					for (const x of r.members) x.working = false;
				} else delete r.archivedAt;
				this.changed(r.id);
			}
			return json(this.view(r));
		}
		const one = /^members\/([^/]+)$/.exec(rest);
		if (one && m === "PATCH") {
			if (r.archivedAt) return fail(409, "room_archived", "房间已归档");
			const botId = decodeURIComponent(one[1] ?? "");
			const member = r.members.find((x) => x.botId === botId && x.active);
			if (!member) return fail(404, "not_found", "它不在这个房间里");
			const b = (await req.json()) as Schemas["RoomMemberUpdate"];
			member.autoReply = b.autoReply;
			this.changed(r.id);
			return json(this.view(r));
		}
		if (rest === "members" && m === "PUT") {
			if (r.archivedAt) return fail(409, "room_archived", "房间已归档");
			const b = (await req.json()) as Partial<Schemas["RoomMembersInput"]>;
			const ids = this.checkMembers(b.botIds);
			if (ids instanceof Response) return ids;
			let touched = false;
			for (const id of ids) {
				const cur = r.members.find((x) => x.botId === id);
				if (cur?.active) continue;
				if (cur) {
					cur.active = true;
					delete cur.inactiveReason;
				} else
					r.members.push({
						botId: id,
						active: true,
						autoReply: true,
						working: false,
					});
				this.append(r, {
					authorKind: "system",
					botId: id,
					text: `${this.deps.botName(id)} 加入了房间`,
				});
				touched = true;
			}
			for (const x of r.members) {
				if (ids.includes(x.botId) || !x.active) continue;
				x.active = false;
				x.inactiveReason = "removed";
				x.working = false;
				this.append(r, {
					authorKind: "system",
					botId: x.botId,
					text: `${this.deps.botName(x.botId)} 离开了房间`,
				});
				touched = true;
			}
			if (touched) this.changed(r.id);
			return json(this.view(r));
		}
		if (rest === "messages") {
			if (m === "GET") {
				const q = new URL(req.url, "http://x").searchParams;
				const limit = Math.min(
					500,
					Math.max(1, Number(q.get("limit") ?? 100) || 100),
				);
				const cursor = q.get("cursor");
				const before = cursor ? Number(cursor) : Infinity;
				const older = r.messages.filter((x) => x.seq < before).reverse();
				const items = older.slice(0, limit);
				const page: Schemas["RoomMessagePage"] = { items };
				const tail = items[items.length - 1];
				if (older.length > limit && tail) page.nextCursor = tail.seq;
				return json(page);
			}
			if (m !== "POST") return null;
			if (r.archivedAt) return fail(409, "room_archived", "房间已归档");
			const b = (await req.json()) as Partial<Schemas["RoomPost"]>;
			const text = typeof b.text === "string" ? b.text : "";
			if (!text.trim() || [...text].length > MAX_TEXT)
				return fail(400, "invalid_request", "正文要 1–8000 个字符");
			if (
				b.replyToSeq !== undefined &&
				!r.messages.some((x) => x.seq === b.replyToSeq)
			)
				return fail(400, "invalid_request", "replyToSeq 不是本房间的行");
			const msg = this.append(r, {
				authorKind: "owner",
				text,
				...(b.replyToSeq !== undefined ? { replyToSeq: b.replyToSeq } : {}),
			});
			// 主人自己写的行不算未读：读到的位置跟到这一行
			r.ownerReadSeq = msg.seq;
			this.wake(r, msg);
			return json(msg, 201);
		}
		if (rest === "board" || rest.startsWith("board/"))
			return this.board(req, r, rest, m);
		if (rest === "read" && m === "POST") {
			const b = (await req.json()) as Partial<Schemas["RoomReadInput"]>;
			const max = r.messages[r.messages.length - 1]?.seq ?? 0;
			const seq = Math.min(max, Math.max(0, Number(b.seq) || 0));
			if (seq > r.ownerReadSeq) {
				r.ownerReadSeq = seq;
				this.changed(r.id);
			}
			return new Response(null, { status: 204 });
		}
		return null;
	}
}
