/**
 * mock 的多 Bot（M44，与控制面同形）：`GET / POST bots`、`GET bots/{id}`、`PUT bots/{id}/identity`、
 * `POST bots/{id}/archive | unarchive`、`GET / PUT bots/{id}/notes`、`GET bots/{id}/skills`、`GET / DELETE bots/{id}/skills/{name}`。
 * `GET bots/{id}/main` 在 `MockAutomation`（主线由协调对话的工厂建）。
 * - 主 Bot（`bot_primary`）的身份、备忘与技能就是旧单例路径那一份（经 deps 读写），旧路径仍是它的别名。
 * - 新建的专职 Bot 同步建出主线；未归档的专职 Bot 超过 20 个时照样新建，响应带 `warning`。
 * - 归档：主线随之归档，取消归档时恢复；主 Bot 不能归档（400）。新建、归档、取消归档推 `bots.changed`，
 *   改身份推带 `botId` 的 `assistant.identity.changed`。归档 / 取消归档另经 `botArchived` 让房间成员离席或回来（M46）。
 * - 夹具：专职 Bot「研究员」（M44）、「写手」与已归档的「运维」（M46 房间用）。
 * - 电脑（M44）：`GET bots/{id}/computer`、`POST …/wake | pause | reset`、`PUT …/binding`；`assistant/computer*` 是主 Bot 的别名。
 *   `shared` 用 `MockAssistant` 的共享电脑；`own` 是该 Bot 自己的一台（不在了时唤醒 → 409 `computer_unavailable`，不重建；
 *   重置删掉并立即新建、改绑到新的那台）；`none` 不用电脑（唤醒 409、暂停 404、重置 400）。
 *   改绑 `own` 时已有未删除的独立电脑就用它，没有就新建；从独立电脑改成别的不删那台，结果带 `note`；绑定变了推 `bots.changed`。
 * - 屏（M45）：共享电脑上主 Bot 的屏是 `main`、专职 Bot 的是它的 `shortId`，独立电脑是 `main`；视图带 `screen`、`shared` 与借用的 Profile。
 *   `PUT | DELETE bots/{id}/computer/profile` 给这块屏借用 / 归还 Profile（经 `MockDesktop.setProfile`，被别的屏独占 → 409）；
 *   电脑还没有时先唤醒（建出来）；不用电脑 → 400。
 * - 导入导出（M47，`MockBotImport` 经 deps 调用）：`activeBots`、`find`、`importCreate`（主人建、`shared`、带备忘）、
 *   `importSkill`（主人写的新版本，与现行相同时不写）、`exportData`（现行技能与备忘）。
 * - 能碰到什么（M48）：`GET bots/{id}/reach`，同 orynd 的形状；全局项（联网、MCP、守门人、GitHub、SSH、密钥）经 `deps.reach`
 *   取各自的 mock，助手记忆按开着算。
 * - 首轮（M49）：「新建 Bot」与从模板建的 Bot 带 `firstRun`（模板的另带上手说明 `onboarding`）；主人在它的主线上发出第一条消息后
 *   （`endFirstRun`，由 `MockServer` 的 prompt 帧调用）清掉两者并推 `bots.changed`。真实服务端要等那个回合结束，mock 简化为发出即结束。
 */
import type { Schemas, Thread } from "../api/client";
import { MAIN_SCREEN } from "../lib/desktop-screens";
import type { ComputerSlot, MockAssistant } from "./assistant";
import { type BotSkillVersion, M9_IDS, M44_IDS, M46_IDS } from "./fixtures";

type Bot = Schemas["Bot"];
type Identity = Schemas["AssistantIdentity"];
type Notes = Schemas["AssistantNotes"];
type Json = Record<string, unknown>;

/** 专职 Bot 的数量提醒阈值（同服务端）。 */
const MANY_BOTS = 20;
const MAX_NOTES = 1500;

/** 「能碰到什么」（M48）里所有 Bot 共用的部分，由 `MockServer` 从各自的 mock 汇总。 */
export interface ReachGlobals {
	web: boolean;
	customPrompt: boolean;
	/** 这个 Bot 能碰到的 MCP 服务器（访问范围按 Bot 算） */
	mcp(botId: string): Schemas["BotReachMcpServer"][];
	gate: Schemas["AssistantGateSettings"];
	github: Pick<Schemas["GitHubStatus"], "identities" | "automationIdentity">;
	ssh: { name: string; allowAutomation: boolean }[];
	secrets: readonly Schemas["SecretMeta"][];
}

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
	/** 电脑的存储位与动作（`MockAssistant`；共享电脑在它那里） */
	computers: Pick<
		MockAssistant,
		| "sharedComputer"
		| "computerOrb"
		| "computerView"
		| "computerAction"
		| "createComputer"
		| "deleteComputer"
	>;
	/** 给 orb 的一块屏选用 / 解除 Profile（`MockDesktop.setProfile`；`profileId` 空串 = 解除），返回新的 orb 或错误响应 */
	setScreenProfile(
		orbId: string,
		screen: string,
		profileId: string,
		mode?: Schemas["BrowserProfileAccess"],
	): Response;
	/** Bot 归档 / 取消归档之后（房间成员联动，M46） */
	botArchived(botId: string, archived: boolean): void;
	/** 全局 config.yml 的顾问设置（`advisor.enabled`、`modelRoles.advisor`，没配时 `modelRoles.slow`） */
	globalAdvisor(): { enabled: boolean; model?: string };
	/** 通用设置的模型 */
	generalModel(): Schemas["ModelRef"] | undefined;
	/** 模型目录里有没有这个模型 */
	hasModel(ref: Schemas["ModelRef"]): boolean;
	/** 「能碰到什么」（M48）的全局项（来自各自的 mock）与屏借用的 Profile */
	reach: {
		globals(): ReachGlobals;
		profile(id: string): Schemas["BrowserProfile"] | undefined;
	};
	/** 演示模式（M47）：`MockDesktop.demoStart / demoStop` 与文件库存库（`MockLibrary.putDemo`） */
	demo: {
		start(orbId: string, screen: string): Response;
		stop(
			orbId: string,
			screen: string,
		): { durationMs: number; stoppedBy: string } | Response;
		save(
			threadId: string,
			name: string,
			size: number,
		): Schemas["AssistantFile"];
	};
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
			duties:
				"你负责帮主人追踪检索增强（RAG）方向的论文与资料：每天早上扫一遍新论文，只挑评测方法相关的，给出一句话理由。",
			persona: "用简洁的语言说明推荐理由。",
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

/** 写手与已归档的运维（M46 房间的成员）：没有技能与备忘，不用电脑。 */
function roomBotFixtures(now: number): BotRecord[] {
	const DAY = 24 * 3600_000;
	const bot = (b: Partial<Bot> & Pick<Bot, "id" | "shortId">): BotRecord => ({
		bot: {
			isPrimary: false,
			createdBy: "owner",
			computerBinding: "none",
			createdAt: now - 4 * DAY,
			...b,
		},
		notes: { text: "" },
		skills: [],
	});
	return [
		bot({
			id: M46_IDS.writer,
			shortId: M46_IDS.writerShort,
			name: "写手",
			title: "发布说明与文档",
			persona: "你负责把工程结论写成主人能直接发出去的发布说明与文档。",
			avatarIcon: "✍️",
		}),
		bot({
			id: M46_IDS.ops,
			shortId: M46_IDS.opsShort,
			name: "运维",
			title: "值班与数据库",
			avatarIcon: "🛠️",
			archivedAt: now - 30 * 60_000,
		}),
	];
}

export class MockBots {
	private readonly deps: BotsDeps;
	/** 专职 Bot（按创建先后） */
	private readonly records: BotRecord[];
	/** 主 Bot 的电脑绑定（专职 Bot 的在 `bot.computerBinding`） */
	private primaryBinding = "shared";
	/** 各 Bot 的独立电脑（改回共享或不用时保留，再选「自己的电脑」时沿用） */
	private readonly ownSlots = new Map<string, ComputerSlot>();
	/** 各 Bot 的顾问开关（没有 = 跟随全局） */
	private readonly advisors = new Map<string, boolean>();
	private readonly models = new Map<string, Schemas["ModelRef"]>();

	constructor(deps: BotsDeps, now = Date.now()) {
		this.deps = deps;
		this.records = [researcherFixture(now), ...roomBotFixtures(now)];
	}

	/** Bot 的显示名（同 orynd `rooms.BotName`：没设名字时主 Bot 是「全局助手」，专职 Bot 是「Bot <短 id>」）。 */
	name(id: string): string {
		const b = this.get(id);
		const name = b?.name?.trim();
		if (name) return name;
		return id === M44_IDS.primary ? "全局助手" : `Bot ${b?.shortId ?? id}`;
	}

	/** 正在用某个角色当头像的 Bot。 */
	wearers(character: string): string[] {
		return [this.primary(), ...this.records.map((r) => r.bot)]
			.filter((b) => b.avatarCharacter === character)
			.map((b) => b.id);
	}

	/** 换头像（角色库换版、删除、恢复时）；`ifBare` 时只给还没选头像的。 */
	wear(
		id: string,
		look: Pick<Identity, "avatarCharacter" | "avatarImage">,
		ifBare = false,
	): void {
		const bot = this.get(id);
		if (!bot) return;
		if (ifBare && (bot.avatarCharacter || bot.avatarIcon || bot.avatarImage))
			return;
		const strip = <T extends Partial<Identity>>(v: T) => {
			const { avatarCharacter: _character, avatarImage: _image, ...keep } = v;
			return keep;
		};
		const r = this.records.find((x) => x.bot.id === id);
		if (r) r.bot = { ...strip(r.bot), ...look };
		else
			this.deps.setPrimaryIdentity({
				...strip(this.deps.primaryIdentity()),
				...look,
			});
		this.deps.broadcast({ type: "assistant.identity.changed", botId: id });
	}

	/** 主 Bot：身份取自 `settings/assistant-identity` 那一份。 */
	private primary(): Bot {
		return {
			id: M44_IDS.primary,
			shortId: "primary",
			isPrimary: true,
			createdBy: "owner",
			computerBinding: this.primaryBinding,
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
		this.deps.botArchived(r.bot.id, archived);
		return r.bot;
	}

	/** `GET / PUT bots/{id}/model`：没选过跟随通用设置；`model: null` 回到跟随；已归档 → 409 `bot_archived`。 */
	private async handleModel(
		req: Request,
		id: string,
		bot: Bot,
		m: string,
	): Promise<Response | null> {
		if (m === "PUT") {
			if (bot.archivedAt)
				return fail(409, "bot_archived", `bot ${id} is archived`);
			const b = (await req.json()) as Schemas["BotModelInput"];
			if (b.model) this.models.set(id, b.model);
			else this.models.delete(id);
		} else if (m !== "GET") return null;
		const model = this.models.get(id);
		const general = this.deps.generalModel();
		return json({
			unavailable: model !== undefined && !this.deps.hasModel(model),
			...(model ? { model } : {}),
			...(general ? { general } : {}),
		} satisfies Schemas["BotModel"]);
	}

	/** `GET / PUT bots/{id}/advisor`：没设过跟随全局；`on: null` 回到跟随全局；已归档 → 409 `bot_archived`。 */
	private async handleAdvisor(
		req: Request,
		id: string,
		bot: Bot,
		m: string,
	): Promise<Response | null> {
		if (m === "PUT") {
			if (bot.archivedAt)
				return fail(409, "bot_archived", `bot ${id} is archived`);
			const b = (await req.json()) as Schemas["BotAdvisorInput"];
			if (b.on === null) this.advisors.delete(id);
			else this.advisors.set(id, b.on);
		} else if (m !== "GET") return null;
		const g = this.deps.globalAdvisor();
		const own = this.advisors.get(id);
		return json({
			on: own ?? g.enabled,
			global: g.enabled,
			...(own !== undefined ? { custom: true } : {}),
			...(g.model ? { model: g.model } : {}),
		} satisfies Schemas["BotAdvisor"]);
	}

	/** 某个 Bot 的电脑绑定：`shared`、`none` 或独立电脑的 orb id。 */
	private bindingOf(id: string): string {
		return id === M44_IDS.primary
			? this.primaryBinding
			: (this.record(id)?.bot.computerBinding ?? "shared");
	}

	private setBinding(id: string, binding: string): void {
		const r = this.record(id);
		if (r) r.bot = { ...r.bot, computerBinding: binding };
		else this.primaryBinding = binding;
	}

	/** 某个 Bot 的独立电脑存储位（没有则建一个空的）。 */
	private ownSlot(id: string): ComputerSlot {
		let slot = this.ownSlots.get(id);
		if (!slot) {
			slot = { toolsReady: false };
			this.ownSlots.set(id, slot);
		}
		return slot;
	}

	/** 某个 Bot 的电脑：绑定、种类、存储位（不用电脑时没有）与它的屏（共享电脑上专职 Bot 用自己的 shortId）。 */
	private computerTarget(id: string): {
		binding: string;
		choice: "shared" | "own" | "none";
		slot: ComputerSlot | undefined;
		screen: string;
	} {
		const binding = this.bindingOf(id);
		const choice = binding === "shared" || binding === "none" ? binding : "own";
		const slot =
			choice === "shared"
				? this.deps.computers.sharedComputer
				: choice === "own"
					? this.ownSlot(id)
					: undefined;
		const screen =
			choice === "shared"
				? (this.record(id)?.bot.shortId ?? MAIN_SCREEN)
				: MAIN_SCREEN;
		return { binding, choice, slot, screen };
	}

	/**
	 * 能碰到什么（M48，同 orynd `coord.Reach` 的形状）：电脑与屏借用的 Profile、主线一段开始时的工具组（电脑没启动过时
	 * computer 组注「首次启动后出现」）、技能白名单、记忆；全局项经 `deps.reach` 取各自的 mock；两栏说明与放宽项同服务端的取舍。
	 */
	private reach(id: string, bot: Bot): Schemas["BotReach"] {
		const { binding, choice, slot, screen } = this.computerTarget(id);
		const computer = this.deps.computers.computerView(slot, binding, screen);
		const g = this.deps.reach.globals();
		const prof = computer.profileId
			? this.deps.reach.profile(computer.profileId)
			: undefined;
		const profile: Schemas["BotReachProfile"] | undefined = prof && {
			id: prof.id,
			name: prof.name,
			mode: computer.profileMode ?? "exclusive",
			signedIn:
				prof.siteCount !== undefined ? prof.siteCount > 0 : prof.revision > 0,
		};
		const noComputer = choice === "none";
		const primary = id === M44_IDS.primary;
		const memory = { enabled: true, private: !primary };
		const groups: Schemas["BotReachToolGroup"][] = [
			{
				name: "core",
				loadedByDefault: true,
				tools: [
					"list_threads",
					"read_thread",
					"create_thread",
					"send_message",
					"archive_thread",
					"list_projects",
					"oryn",
					"update_main_notes",
					"clear_context",
				],
			},
			{
				name: "artifacts",
				loadedByDefault: false,
				tools: ["create_artifact", "read_artifact", "update_artifact"],
			},
			{
				name: "views",
				loadedByDefault: false,
				tools: ["render_ui", "render_html"],
			},
		];
		if (!noComputer) {
			const ready = computer.toolsReady;
			groups.push({
				name: "computer",
				loadedByDefault: false,
				tools: [
					"computer_status",
					"computer_upload",
					"computer_download",
					"computer_record",
					...(ready
						? ["computer_bash", "computer_read", "computer_write"]
						: []),
				],
				...(ready ? {} : { note: "after_first_start" as const }),
			});
		}
		groups.push(
			{
				name: "memory",
				loadedByDefault: false,
				tools: [
					"recall_memory",
					"search_history",
					"recall_engineering",
					"remember",
				],
			},
			{
				name: "schedules",
				loadedByDefault: false,
				tools: ["set_schedule", "list_schedules"],
			},
			{ name: "stats", loadedByDefault: false, tools: ["get_stats"] },
			{
				name: "files",
				loadedByDefault: false,
				tools: ["save_file", "list_files", "share_file"],
			},
			{
				name: "self",
				loadedByDefault: false,
				tools: [
					"update_profile",
					"set_effort",
					"write_skill",
					"create_bot",
					"archive_bot",
				],
			},
			{
				name: "rooms",
				loadedByDefault: false,
				tools: ["create_room", "set_room_members"],
			},
		);
		const versions = this.record(id)?.skills ?? this.deps.primarySkills();
		const latest = new Map<string, BotSkillVersion>();
		for (const v of versions) latest.set(v.summary.name, v);
		const skills = [...latest.values()].filter(
			(v) => !v.summary.deleted,
		).length;
		const rules = g.gate.toolRules;
		const count = (d: Schemas["AssistantGateToolDecision"]) =>
			rules.filter((r) => r.decision === d).length;
		const gate: Schemas["BotReachGate"] = {
			mode: g.gate.mode,
			quotaHourly: g.gate.quotaHourly,
			totalQuotaHourly: g.gate.totalQuotaHourly ?? 300,
			ruleCounts: {
				allow: count("allow"),
				ask: count("ask"),
				deny: count("deny"),
				floor: count("floor"),
				allowInstructions: g.gate.allowInstructions.length,
				blockInstructions: g.gate.blockInstructions.length,
			},
		};
		const sshAuto = g.ssh.filter((h) => h.allowAutomation).map((h) => h.name);
		const rule = (
			key: Schemas["BotReachRuleKey"],
			global: boolean,
		): Schemas["BotReachRule"] => ({ key, global });
		const enforced = [
			rule("credentials_proxy", true),
			rule("web_proxy", true),
			rule("mcp_proxy", true),
			rule("gate_review", true),
			rule("confirm_ops", true),
			rule("self_confirm", true),
			rule("profile_owner_only", true),
			...(noComputer ? [rule("no_computer", false)] : []),
			rule("skills_allowlist", false),
			rule("own_bot_guard", false),
			...(memory.private ? [rule("private_memory", false)] : []),
		];
		const advisory = [
			...(bot.persona?.trim() ? [rule("persona", false)] : []),
			rule("untrusted_content", true),
			rule("owner_limits", true),
			...(g.customPrompt ? [rule("custom_prompt", true)] : []),
			...(noComputer ? [] : [rule("computer_actions", false)]),
		];
		const warn: Schemas["BotReachWarning"][] = [];
		if (g.web) warn.push({ key: "web_on" });
		if (gate.mode === "allow") warn.push({ key: "gate_allow_mode" });
		if (gate.ruleCounts.allow > 0) warn.push({ key: "gate_allow_rules" });
		if (profile?.signedIn)
			warn.push({ key: "profile_signed_in", names: [profile.name] });
		if (sshAuto.length > 0)
			warn.push({ key: "ssh_automation", names: sshAuto });
		const user = g.github.identities.user?.login;
		const agent = g.github.identities.agent?.login;
		return {
			botId: id,
			computer,
			...(profile ? { profile } : {}),
			toolGroups: groups,
			skills: {
				pattern: primary ? "bot-*" : `b${bot.shortId}-*`,
				count: skills,
			},
			memory,
			web: { access: g.web },
			mcp: g.mcp(id),
			gate,
			github: {
				...(user ? { user } : {}),
				...(agent ? { agent } : {}),
				automationIdentity: g.github.automationIdentity,
			},
			ssh: { hosts: g.ssh.map((h) => h.name), allowAutomation: sshAuto },
			secrets: {
				names: g.secrets.filter((s) => s.mode !== "env").map((s) => s.name),
				envNames: g.secrets.filter((s) => s.mode === "env").map((s) => s.name),
			},
			enforced,
			advisory,
			warn,
		};
	}

	/** `rest` 是 `computer`、`computer/<动作>`、`computer/binding` 或 `computer/profile`。 */
	private async handleComputer(
		req: Request,
		id: string,
		rest: string,
		m: string,
	): Promise<Response | null> {
		const c = this.deps.computers;
		const { binding, choice, slot, screen } = this.computerTarget(id);
		if (rest === "computer" && m === "GET")
			return json(c.computerView(slot, binding, screen));
		if (rest === "computer/profile" && (m === "PUT" || m === "DELETE")) {
			if (!slot)
				return fail(400, "invalid_request", "this bot does not use a computer");
			if (!c.computerOrb(slot)) {
				if (choice === "own")
					return fail(
						409,
						"computer_unavailable",
						"这个 Bot 绑定的电脑不可用，请主人在设置里处理",
					);
				c.computerAction(slot, "wake", binding, screen);
			}
			const orbId = c.computerOrb(slot)?.id ?? "";
			const b =
				m === "PUT"
					? ((await req.json()) as Schemas["BotComputerProfileInput"])
					: undefined;
			if (b && (!b.profileId || !["exclusive", "readonly"].includes(b.mode)))
				return fail(400, "invalid_request", "profileId and mode are required");
			const res = this.deps.setScreenProfile(
				orbId,
				screen,
				b?.profileId ?? "",
				b?.mode,
			);
			if (!res.ok) return res;
			return json(c.computerView(slot, binding, screen));
		}
		const action = /^computer\/(wake|pause|reset)$/.exec(rest)?.[1];
		if (action && m === "POST") {
			if (!slot) {
				const msg = "this bot does not use a computer";
				if (action === "wake") return fail(409, "computer_unavailable", msg);
				if (action === "pause") return fail(404, "not_found", msg);
				return fail(400, "invalid_request", msg);
			}
			if (choice === "own" && action === "reset") {
				c.deleteComputer(slot);
				c.createComputer(slot);
				const next = slot.orbId ?? binding;
				this.setBinding(id, next);
				this.deps.broadcast({ type: "bots.changed" });
				return json(c.computerView(slot, next, screen));
			}
			if (choice === "own" && action === "wake" && !c.computerOrb(slot))
				return fail(
					409,
					"computer_unavailable",
					"这个 Bot 绑定的电脑不可用，请主人在设置里处理",
				);
			return c.computerAction(slot, action, binding, screen);
		}
		const demo = /^computer\/demo\/(start|stop)$/.exec(rest)?.[1];
		if (demo && m === "POST")
			return this.handleDemo(req, id, demo, slot, binding, screen);
		if (rest !== "computer/binding" || m !== "PUT") return null;
		const b = (await req.json()) as Schemas["BotComputerBindingInput"];
		if (!["shared", "none", "own"].includes(b.binding))
			return fail(
				400,
				"invalid_request",
				"binding: must be shared, none or own",
			);
		let next: string = b.binding;
		let nextSlot: ComputerSlot | undefined =
			b.binding === "shared" ? c.sharedComputer : undefined;
		if (b.binding === "own") {
			nextSlot = this.ownSlot(id);
			if (!c.computerOrb(nextSlot)) c.createComputer(nextSlot);
			next = nextSlot.orbId ?? binding;
		}
		this.setBinding(id, next);
		if (next !== binding) this.deps.broadcast({ type: "bots.changed" });
		const view = c.computerView(
			nextSlot,
			next,
			b.binding === "shared"
				? (this.record(id)?.bot.shortId ?? MAIN_SCREEN)
				: MAIN_SCREEN,
		);
		if (choice === "own" && b.binding !== "own" && c.computerOrb(slot))
			view.note = "原来的独立电脑没有删除，可以在 orb 列表删除。";
		return json(view);
	}

	/**
	 * 演示模式（M47）：`computer/demo/start` 代主人接管 Bot 的屏并开始录制；`computer/demo/stop {discard?}` 结束、交还，
	 * 视频（按约 75KB/s 估大小）存进这个 Bot 的主线对话（`discard` 时不存）。
	 */
	private async handleDemo(
		req: Request,
		id: string,
		op: string,
		slot: ComputerSlot | undefined,
		binding: string,
		screen: string,
	): Promise<Response> {
		const c = this.deps.computers;
		if (!slot)
			return fail(
				409,
				"computer_unavailable",
				"this bot does not use a computer",
			);
		if (!c.computerOrb(slot)) {
			if (op === "stop")
				return fail(409, "not_recording", "no demonstration is being recorded");
			if (binding !== "shared")
				return fail(
					409,
					"computer_unavailable",
					"这个 Bot 绑定的电脑不可用，请主人在设置里处理",
				);
			c.computerAction(slot, "wake", binding, screen);
		}
		const orbId = c.computerOrb(slot)?.id ?? "";
		if (op === "start") return this.deps.demo.start(orbId, screen);
		let discard = false;
		try {
			const b = (await req.json()) as Schemas["BotComputerDemoStopInput"];
			discard = b?.discard === true;
		} catch {
			discard = false;
		}
		const r = this.deps.demo.stop(orbId, screen);
		if (r instanceof Response) return r;
		const sizeBytes = Math.round((r.durationMs / 1000) * 75_000) + 4096;
		const out: Schemas["BotComputerDemoResult"] = {
			durationMs: r.durationMs,
			sizeBytes,
			stoppedBy: r.stoppedBy,
		};
		if (discard) return json(out);
		this.ensureMain(id);
		const main = this.mainOf(id);
		if (!main) return fail(404, "not_found", "no main conversation");
		const stamp = new Date()
			.toISOString()
			.replace(/[-:]/g, "")
			.replace("T", "-")
			.slice(0, 15);
		const f = this.deps.demo.save(main.id, `demo-${stamp}.mp4`, sizeBytes);
		return json({ ...out, fileId: f.id, name: f.name });
	}

	/** 导入（M47）：未归档的 Bot（含主 Bot），供同名判断。 */
	activeBots(): Bot[] {
		return [
			this.primary(),
			...this.records.map((r) => r.bot).filter((b) => !b.archivedAt),
		];
	}

	/** 导入（M47）：一个 Bot（含已归档的）。 */
	find(id: string): Bot | undefined {
		return this.get(id);
	}

	/** 导入（M47）：新建主人建的专职 Bot（电脑绑定 `shared`），同步建出主线；备忘非空时写入。推 `bots.changed`。
	 * 从模板建时给出模板的上手说明：这样的 Bot 有首轮（M49）。 */
	importCreate(
		identity: Pick<Bot, "name" | "title" | "duties" | "persona" | "avatarIcon">,
		notes: string,
		onboarding?: Schemas["BotOnboarding"],
	): Bot {
		const now = Date.now();
		const bot: Bot = {
			id: `bot_mock${shortId().toUpperCase()}`,
			shortId: shortId(),
			isPrimary: false,
			createdBy: "owner",
			computerBinding: "shared",
			createdAt: now,
			...identity,
			...(onboarding && { firstRun: true, onboarding }),
		};
		this.records.push({
			bot,
			notes: notes ? { text: notes, updatedAt: now } : { text: "" },
			skills: [],
		});
		this.ensureMain(bot.id);
		this.deps.broadcast({ type: "bots.changed" });
		return bot;
	}

	/** 首轮（M49）：主人在某个 Bot 的主线上发出消息后结束它的首轮（清掉 `firstRun` 与上手说明），推 `bots.changed`。 */
	endFirstRun(threadId: string): void {
		const r = this.records.find(
			(x) => x.bot.firstRun && this.mainOf(x.bot.id)?.id === threadId,
		);
		if (!r) return;
		const { firstRun: _, onboarding: __, ...rest } = r.bot;
		r.bot = rest;
		this.deps.broadcast({ type: "bots.changed" });
	}

	/** 导入（M47）：写一个技能新版本（主人）；与现行版本相同时不写、返回 false。 */
	importSkill(
		botId: string,
		name: string,
		description: string,
		content: string,
	): boolean {
		const versions =
			this.record(botId)?.skills ??
			(botId === M44_IDS.primary ? this.deps.primarySkills() : undefined);
		if (!versions) return false;
		const cur = versions.filter((v) => v.summary.name === name).at(-1);
		if (
			cur &&
			!cur.summary.deleted &&
			cur.content === content &&
			cur.summary.description === description
		)
			return false;
		versions.push({
			summary: {
				name,
				version: (cur?.summary.version ?? 0) + 1,
				description,
				createdBy: "owner",
				createdAt: Date.now(),
				deleted: false,
			},
			content,
		});
		return true;
	}

	/** 某个 Bot 的当前备忘（M49 备忘旧版用）；Bot 不存在为 undefined。 */
	notesOf(id: string): Notes | undefined {
		if (!this.get(id)) return undefined;
		return this.record(id)?.notes ?? this.deps.primaryNotes();
	}

	/** 整段替换备忘（M49 恢复旧版用），返回新的；Bot 不存在为 undefined。 */
	setNotes(id: string, text: string): Notes | undefined {
		if (!this.get(id)) return undefined;
		const saved: Notes = { text, updatedAt: Date.now() };
		const r = this.record(id);
		if (r) r.notes = saved;
		else this.deps.setPrimaryNotes(saved);
		return saved;
	}

	/** 导出（M47）：现行技能与备忘。 */
	exportData(id: string):
		| {
				skills: { name: string; description: string; content: string }[];
				notes: string;
		  }
		| undefined {
		if (!this.get(id)) return undefined;
		const r = this.record(id);
		const versions = r ? r.skills : this.deps.primarySkills();
		const latest = new Map<string, BotSkillVersion>();
		for (const v of versions) latest.set(v.summary.name, v);
		return {
			skills: [...latest.values()]
				.filter((v) => !v.summary.deleted)
				.map((v) => ({
					name: v.summary.name,
					description: v.summary.description,
					content: v.content,
				})),
			notes: (r ? r.notes : this.deps.primaryNotes()).text,
		};
	}

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		// 旧的单例路径：主 Bot 的电脑
		if (p === "assistant/computer" || p.startsWith("assistant/computer/"))
			return this.handleComputer(
				req,
				M44_IDS.primary,
				p.slice("assistant/".length),
				m,
			);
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
				firstRun: true,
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
		if (rest === "reach" && m === "GET") return json(this.reach(id, bot));
		if (rest === "model") return this.handleModel(req, id, bot, m);
		if (rest === "advisor") return this.handleAdvisor(req, id, bot, m);
		if (rest === "computer" || rest.startsWith("computer/"))
			return this.handleComputer(req, id, rest, m);
		if (rest === "" && m === "GET") return json(bot);
		if (rest === "identity" && m === "PUT") {
			const v = this.deps.validIdentity((await req.json()) as Identity);
			if ("error" in v) return v.error;
			if (r) {
				const {
					name: _name,
					title: _title,
					duties: _duties,
					persona: _persona,
					avatarIcon: _icon,
					avatarImage: _image,
					avatarCharacter: _character,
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
