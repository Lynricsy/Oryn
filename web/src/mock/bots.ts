/**
 * mock 的多 Bot（M44，与控制面同形）：`GET / POST bots`、`GET bots/{id}`、`PUT bots/{id}/identity`、
 * `POST bots/{id}/archive | unarchive`、`GET / PUT bots/{id}/notes`、`GET bots/{id}/skills`、`GET / DELETE bots/{id}/skills/{name}`。
 * `GET bots/{id}/main` 在 `MockAutomation`（主线由协调对话的工厂建）。
 * - 主 Bot（`bot_primary`）的身份、备忘与技能就是旧单例路径那一份（经 deps 读写），旧路径仍是它的别名。
 * - 新建的专职 Bot 同步建出主线；未归档的专职 Bot 超过 20 个时照样新建，响应带 `warning`。
 * - 归档：主线随之归档，取消归档时恢复；主 Bot 不能归档（400）。新建、归档、取消归档推 `bots.changed`，
 *   改身份推带 `botId` 的 `assistant.identity.changed`。
 */
import type { Schemas, Thread } from "../api/client";
import { type BotSkillVersion, M9_IDS, M44_IDS } from "./fixtures";

type Bot = Schemas["Bot"];
type Identity = Schemas["AssistantIdentity"];
type Notes = Schemas["AssistantNotes"];
type Json = Record<string, unknown>;

/** 专职 Bot 的数量提醒阈值（同服务端）。 */
const MANY_BOTS = 20;
const MAX_NOTES = 1500;

export interface BotsDeps {
	threads: Map<string, Thread>;
	addThread(t: Thread): void;
	upsertThread(t: Thread): void;
	broadcast(msg: Json): void;
	/** 主 Bot 的身份（`settings/assistant-identity` 那一份） */
	primaryIdentity(): Identity;
	setPrimaryIdentity(v: Identity): void;
	/** 身份的校验与清洗（同 `settings/assistant-identity`）；不通过时是错误响应 */
	validIdentity(b: Identity): { identity: Identity } | { error: Response };
	/** 主 Bot 的备忘（`assistant/main/notes` 那一份） */
	primaryNotes(): Notes;
	setPrimaryNotes(v: Notes): void;
	/** 技能接口（同 `assistant/skills*`），作用在给定的版本表上 */
	handleSkills(
		req: Request,
		name: string,
		m: string,
		versions: BotSkillVersion[],
	): Response | null;
	/** 主 Bot 的技能版本表 */
	primarySkills(): BotSkillVersion[];
}

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "content-type": "application/json" },
	});
}

const fail = (status: number, code: string, message: string) =>
	json({ code, message }, status);

/** 8 位小写 base32 短 id（同服务端）。 */
function shortId(): string {
	const abc = "abcdefghijklmnopqrstuvwxyz234567";
	let s = "";
	for (let i = 0; i < 8; i++) s += abc[Math.floor(Math.random() * 32)];
	return s;
}

/** 专职 Bot 的存储（主 Bot 的身份不在这里，见 deps）。 */
interface BotRecord {
	bot: Bot;
	notes: Notes;
	skills: BotSkillVersion[];
}

function researcherFixture(now: number): BotRecord {
	const DAY = 24 * 3600_000;
	return {
		bot: {
			id: M44_IDS.researcher,
			shortId: M44_IDS.researcherShort,
			isPrimary: false,
			createdBy: "owner",
			computerBinding: "shared",
			name: "研究员",
			title: "论文与资料调研",
			persona:
				"你负责帮主人追踪检索增强（RAG）方向的论文与资料：每天早上扫一遍新论文，只挑评测方法相关的，给出一句话理由。",
			avatarIcon: "🔬",
			createdAt: now - 6 * DAY,
		},
		notes: {
			text: "- 主人更关心评测方法，不太关心新架构\n- 早报 8 点发，周末不发",
			updatedAt: now - DAY,
		},
		skills: [
			{
				summary: {
					name: `b${M44_IDS.researcherShort}-arxiv-digest`,
					version: 1,
					description: "按主人的偏好整理 arXiv 早报",
					createdBy: "bot",
					createdAt: now - 2 * DAY,
					deleted: false,
				},
				content:
					"# arXiv 早报\n\n1. 只看 cs.CL / cs.IR\n2. 每篇一句话理由，最多 3 篇",
			},
		],
	};
}

export class MockBots {
	private readonly deps: BotsDeps;
	/** 专职 Bot（按创建先后） */
	private readonly records: BotRecord[];

	constructor(deps: BotsDeps, now = Date.now()) {
		this.deps = deps;
		this.records = [researcherFixture(now)];
	}

	/** 主 Bot：身份取自 `settings/assistant-identity` 那一份。 */
	private primary(): Bot {
		return {
			id: M44_IDS.primary,
			shortId: "primary",
			isPrimary: true,
			createdBy: "owner",
			computerBinding: "shared",
			createdAt: Date.now() - 90 * 86_400_000,
			...this.deps.primaryIdentity(),
		};
	}

	/** 某个 Bot 的状态（`MockAutomation` 建对话与主线时校验）。 */
	state(id: string): "ok" | "archived" | undefined {
		if (id === M44_IDS.primary) return "ok";
		const r = this.records.find((x) => x.bot.id === id);
		if (!r) return undefined;
		return r.bot.archivedAt ? "archived" : "ok";
	}

	private get(id: string): Bot | undefined {
		if (id === M44_IDS.primary) return this.primary();
		return this.records.find((x) => x.bot.id === id)?.bot;
	}

	private record(id: string): BotRecord | undefined {
		return this.records.find((x) => x.bot.id === id);
	}

	private mainOf(id: string): Thread | undefined {
		for (const t of this.deps.threads.values())
			if (t.main && t.botId === id) return t;
		return undefined;
	}

	/** 新建的专职 Bot 同步建出主线（同 orynd `EnsureMain`）。 */
	private ensureMain(id: string): void {
		if (this.mainOf(id)) return;
		const now = Date.now();
		this.deps.addThread({
			id: `T-mock-bot-${shortId()}`,
			title: "Main",
			titleSource: "user",
			state: "idle",
			stateChangedAt: now,
			pinned: false,
			labels: [],
			unread: false,
			createdAt: now,
			updatedAt: now,
			kind: "assistant",
			botId: id,
			main: true,
			orbId: M9_IDS.coordOrb,
		});
	}

	/** 归档 / 取消归档：主线随之归档或恢复。 */
	private setArchived(r: BotRecord, archived: boolean): Bot {
		if (Boolean(r.bot.archivedAt) === archived) return r.bot;
		const { archivedAt: _, ...rest } = r.bot;
		r.bot = archived ? { ...rest, archivedAt: Date.now() } : rest;
		const main = this.mainOf(r.bot.id);
		if (main) {
			const { archivedAt: __, ...open } = main;
			this.deps.upsertThread(
				archived ? { ...main, archivedAt: Date.now() } : open,
			);
		}
		this.deps.broadcast({ type: "bots.changed" });
		return r.bot;
	}

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		if (p === "bots") {
			if (m === "GET") {
				const all = new URL(req.url, "http://x").searchParams.get("archived");
				const bots = [
					this.primary(),
					...this.records
						.map((r) => r.bot)
						.filter((b) => all === "true" || !b.archivedAt),
				];
				return json({ bots } satisfies Schemas["BotList"]);
			}
			if (m !== "POST") return null;
			const b = (await req.json()) as Schemas["BotCreate"];
			if (typeof b.name !== "string" || !b.name.trim())
				return fail(400, "invalid_request", "name 必填");
			const v = this.deps.validIdentity(b);
			if ("error" in v) return v.error;
			const bot: Bot = {
				id: `bot_mock${shortId().toUpperCase()}`,
				shortId: shortId(),
				isPrimary: false,
				createdBy: "owner",
				computerBinding: "shared",
				createdAt: Date.now(),
				...v.identity,
			};
			this.records.push({
				bot,
				notes: { text: "" },
				skills: [],
			});
			this.ensureMain(bot.id);
			this.deps.broadcast({ type: "bots.changed" });
			const active = this.records.filter((r) => !r.bot.archivedAt).length;
			const out: Schemas["BotCreated"] = { bot };
			if (active > MANY_BOTS)
				out.warning = `已有 ${active} 个专职 Bot，超过 ${MANY_BOTS} 个；Bot 多了容易分不清，考虑归档用不上的。`;
			return json(out, 201);
		}
		const sub = /^bots\/([^/]+)(?:\/(.+))?$/.exec(p);
		if (!sub) return null;
		const id = decodeURIComponent(sub[1] ?? "");
		const rest = sub[2] ?? "";
		// `bots/{id}/main` 归 MockAutomation
		if (rest === "main") return null;
		const bot = this.get(id);
		if (!bot) return fail(404, "not_found", `no bot ${id}`);
		const r = this.record(id);
		if (rest === "" && m === "GET") return json(bot);
		if (rest === "identity" && m === "PUT") {
			const v = this.deps.validIdentity((await req.json()) as Identity);
			if ("error" in v) return v.error;
			if (r) {
				const {
					name: _name,
					title: _title,
					persona: _persona,
					avatarIcon: _icon,
					avatarImage: _image,
					...keep
				} = r.bot;
				r.bot = { ...keep, ...v.identity };
			} else this.deps.setPrimaryIdentity(v.identity);
			this.deps.broadcast({ type: "assistant.identity.changed", botId: id });
			return json(this.get(id));
		}
		if ((rest === "archive" || rest === "unarchive") && m === "POST") {
			if (!r) return fail(400, "invalid_request", "主 Bot 不能归档");
			return json(this.setArchived(r, rest === "archive"));
		}
		if (rest === "notes") {
			if (m === "GET") return json(r ? r.notes : this.deps.primaryNotes());
			if (m !== "PUT") return null;
			const b = (await req.json()) as Notes;
			const text = typeof b.text === "string" ? b.text : "";
			if ([...text].length > MAX_NOTES)
				return fail(
					400,
					"invalid_request",
					`notes must be at most ${MAX_NOTES} characters`,
				);
			const saved: Notes = { text, updatedAt: Date.now() };
			if (r) r.notes = saved;
			else this.deps.setPrimaryNotes(saved);
			return json(saved);
		}
		const versions = r ? r.skills : this.deps.primarySkills();
		if (rest === "skills") return this.deps.handleSkills(req, "", m, versions);
		const skill = /^skills\/([^/]+)$/.exec(rest);
		if (skill)
			return this.deps.handleSkills(
				req,
				decodeURIComponent(skill[1] ?? ""),
				m,
				versions,
			);
		return null;
	}
}
