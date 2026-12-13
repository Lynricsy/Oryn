/**
 * mock 的 Bot 模板与导入导出（M47，与控制面 `internal/bots/importer` 同形）：
 * `GET bots/templates`、`GET bots/import/prompt?lang=`、`POST bots/import/preview`、`POST bots/import`、`GET bots/{id}/export?memory=`。
 * - M49：模板带分类与上手说明（14 个模板全在，正文缩短）；包里的 `onboarding` 照服务端归一化（只认五种 GitHub 事件、最多 5 条、
 *   没有 prompt 的丢弃）并进预览；从模板新建的 Bot 带首轮（`firstRun`）与模板的上手说明（同服务端经台账反查模板），导出不带。
 * - 归一化只做 Web 能看出差别的那部分（同服务端的口径与警告原文）：schema / version / 名字（400）、2 MiB（413）、未知字段、
 *   疑似密钥替换、密钥的值字段丢弃、技能名规范化与外来 frontmatter、cron / every 不认识时退成手动、缺时区按 UTC。
 * - 去向：台账（来源键 → Bot）指向未归档的 Bot → `imported`；与未归档的 Bot（含主 Bot）同名（忽略大小写）→ `name_conflict`；其余 `new`。
 *   台账预置一条「研究员」（`id:grok:researcher`），样例包因此三种状态都有。
 * - 导入：新建的 Bot 走 `MockBots.importCreate`（主人建、`shared`），技能经 `importSkill`，例程经定时的 `POST schedules`（一律暂停、
 *   交给该 Bot）；记忆只计数（主 Bot → 「主 Bot 不支持导入记忆」）。来源键在 `busy` 里时 409 `import_in_progress`（测试用）。
 * - 导出：身份、现行技能、归这个 Bot 的定时与备忘；`memory=1` 时带两条工作日志（主 Bot 没有私有记忆，忽略）。
 */
import type { Schemas } from "../api/client";
import { M44_IDS } from "./fixtures";

type Pkg = Schemas["BotPackage"];
type PreviewBot = Schemas["BotImportPreviewBot"];
type ReportBot = Schemas["BotImportReportBot"];
type Json = Record<string, unknown>;

const MAX_PACKAGE_BYTES = 2 << 20;
const REDACTED = "[已移除疑似密钥]";

export interface BotImportDeps {
	/** 未归档的 Bot（含主 Bot） */
	activeBots(): Schemas["Bot"][];
	/** 一个 Bot（含已归档的） */
	bot(id: string): Schemas["Bot"] | undefined;
	/** 新建主人建的专职 Bot（同步建主线、写备忘）；从模板建时给出模板的上手说明（这样的 Bot 有首轮，M49） */
	createBot(
		identity: Pick<
			Schemas["Bot"],
			"name" | "title" | "duties" | "persona" | "avatarIcon"
		>,
		notes: string,
		onboarding?: Schemas["BotOnboarding"],
	): Schemas["Bot"];
	/** 写一个技能版本（主人）；与现行版本相同时不写、返回 false */
	writeSkill(
		botId: string,
		name: string,
		description: string,
		content: string,
	): boolean;
	/** 导出用：现行技能与备忘 */
	exportData(botId: string):
		| {
				skills: { name: string; description: string; content: string }[];
				notes: string;
		  }
		| undefined;
	/** 建定时（同 `POST schedules`） */
	createSchedule(input: Schemas["ScheduleInput"]): Promise<Response>;
	/** 归这个 Bot 的定时 */
	botSchedules(botId: string): Schemas["Schedule"][];
}

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "content-type": "application/json" },
	});
}

const fail = (status: number, code: string, message: string) =>
	json({ code, message }, status);

/** `sha256(name + "\n" + body)` 的十六进制（同服务端 `Digest`）。 */
async function digest(name: string, body: string): Promise<string> {
	const buf = await crypto.subtle.digest(
		"SHA-256",
		new TextEncoder().encode(`${name}\n${body}`),
	);
	return [...new Uint8Array(buf)]
		.map((b) => b.toString(16).padStart(2, "0"))
		.join("");
}

/** 疑似密钥（服务端是 10 种；mock 只认最常见的几种）。 */
const SECRET_RE =
	/sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}/g;
/** 密钥项里带值的字段名 */
const SECRET_VALUE_KEY = /^(value|token|password|secret|api_?key|key)$/i;
const SKILL_NAME_RE = /^[a-z0-9-]{1,40}$/;
const CRON_FIELD_RE = /^[\d*,/-]+$/;
const EVERY_RE = /^\d+(?:\.\d+)?[smh]$/;
/** 上手说明能建议的 GitHub 事件（同服务端 `importer.OnboardingEvents`）。 */
const ONBOARDING_EVENTS: readonly string[] = [
	"issue_opened",
	"issue_reopened",
	"issue_labeled",
	"mention",
	"pull_request_opened",
];
const MAX_ONBOARDING_TRIGGERS = 5;

/** 一个范围的警告收集（同服务端 `warner`）：未知字段与脱敏处数最后汇总成一条。 */
class Warner {
	readonly list: string[] = [];
	readonly ignored: string[] = [];
	redactions = 0;
	warn(msg: string) {
		if (!this.list.includes(msg)) this.list.push(msg);
	}
	ignore(path: string, obj: Json, allowed: readonly string[]) {
		for (const k of Object.keys(obj).sort())
			if (!allowed.includes(k)) this.ignored.push(`${path}.${k}`);
	}
	text(v: unknown): string {
		if (typeof v !== "string") return "";
		const s = v.trim().replace(SECRET_RE, () => {
			this.redactions++;
			return REDACTED;
		});
		return s;
	}
	profileText(v: unknown, label: string): string {
		if (typeof v !== "string") return "";
		const s = this.text(
			v.replace(/\r\n?/g, "\n").replace(/(?![\n\t])\p{Cc}/gu, ""),
		);
		if (s.length <= 30000) return s;
		let end = 0;
		let count = 0;
		for (const ch of s) {
			if (++count > 30000) {
				this.warn(`${label}超过 30000 字，已截断`);
				return s.slice(0, end).trimEnd();
			}
			end += ch.length;
		}
		return s;
	}
	finish(): string[] {
		const n = this.ignored.length;
		if (n > 0)
			this.warn(
				`已忽略 ${n} 个未定义字段：${this.ignored.slice(0, 8).join("、")}${n > 8 ? " 等" : ""}`,
			);
		if (this.redactions > 0)
			this.warn(`已移除 ${this.redactions} 处疑似密钥或令牌`);
		return this.list;
	}
}

interface NormBot {
	key: string;
	name: string;
	title: string;
	duties: string;
	persona: string;
	avatarIcon: string;
	notes: string;
	skills: Schemas["BotImportSkill"][];
	routines: Schemas["BotImportRoutine"][];
	memory: string[];
	secrets: Schemas["BotPackageSecret"][];
	onboarding?: Schemas["BotOnboarding"];
	warnings: string[];
}

interface Normalized {
	source?: Schemas["BotPackageSource"];
	bots: NormBot[];
	warnings: string[];
}

const list = (v: unknown): unknown[] => (Array.isArray(v) ? v : []);
const obj = (v: unknown): Json | null =>
	v && typeof v === "object" && !Array.isArray(v) ? (v as Json) : null;

function stripFrontmatter(s: string): { body: string; stripped: boolean } {
	if (!s.startsWith("---\n")) return { body: s, stripped: false };
	const end = s.indexOf("\n---", 4);
	if (end < 0) return { body: s, stripped: false };
	return { body: s.slice(end + 4).replace(/^\n+/, ""), stripped: true };
}

async function normalizeBot(item: unknown, i: number): Promise<NormBot> {
	const o = obj(item);
	if (!o) throw fail(400, "invalid_request", `bots[${i}] 需要是对象`);
	const w = new Warner();
	w.ignore(`bots[${i}]`, o, [
		"sourceId",
		"name",
		"title",
		"duties",
		"persona",
		"avatarIcon",
		"skills",
		"routines",
		"memory",
		"notes",
		"secrets",
		"onboarding",
	]);
	const name = w.text(o.name);
	if (!name) throw fail(400, "invalid_request", `bots[${i}] 缺少名字（name）`);
	const sourceId = typeof o.sourceId === "string" ? o.sourceId : "";
	const b: NormBot = {
		key: sourceId ? `id:${sourceId}` : `name:${name.toLowerCase()}`,
		name,
		title: w.text(o.title),
		duties: w.profileText(o.duties, "工作内容（duties）"),
		persona: w.profileText(o.persona, "persona"),
		avatarIcon: w.text(o.avatarIcon),
		notes: w.text(o.notes),
		skills: [],
		routines: [],
		memory: [],
		secrets: [],
		warnings: [],
	};
	for (const [j, it] of list(o.skills).entries()) {
		const m = obj(it);
		if (!m) {
			w.warn(`技能第 ${j + 1} 项格式无效，已跳过`);
			continue;
		}
		w.ignore(`skills[${j}]`, m, ["name", "description", "content"]);
		const raw = w.text(m.name);
		const label = raw || `第 ${j + 1} 项`;
		const { body, stripped } = stripFrontmatter(w.text(m.content));
		if (stripped) w.warn(`技能「${label}」正文开头的 frontmatter 已去掉`);
		if (!body.trim()) {
			w.warn(`技能「${label}」没有正文，已跳过`);
			continue;
		}
		let slug = raw;
		if (!SKILL_NAME_RE.test(raw)) {
			slug =
				raw
					.toLowerCase()
					.replace(/[^a-z0-9]+/g, "-")
					.replace(/^-+|-+$/g, "")
					.slice(0, 40)
					.replace(/-+$/, "") ||
				`skill-${(await digest(raw, body)).slice(0, 8)}`;
			w.warn(
				`技能名「${label}」不符合规则（a-z、0-9、-，≤40 个字符），已改为「${slug}」`,
			);
		}
		b.skills.push({
			key: await digest(slug, body),
			name: slug,
			description: w.text(m.description) || label,
			content: body,
			imported: false,
		});
	}
	for (const [j, it] of list(o.routines).entries()) {
		const m = obj(it);
		if (!m) {
			w.warn(`例程第 ${j + 1} 项格式无效，已跳过`);
			continue;
		}
		w.ignore(`routines[${j}]`, m, [
			"name",
			"prompt",
			"cron",
			"every",
			"timezone",
			"description",
		]);
		const rname = w.text(m.name) || `导入的例程 ${j + 1}`;
		const prompt = w.text(m.prompt);
		if (!prompt) {
			w.warn(`例程「${rname}」没有 prompt，已跳过`);
			continue;
		}
		const cron = w.text(m.cron);
		const every = w.text(m.every);
		const tz = w.text(m.timezone);
		const r: Schemas["BotImportRoutine"] = {
			key: await digest(rname, prompt),
			name: rname,
			prompt,
			kind: "manual",
			timezone: tz || "UTC",
			imported: false,
		};
		const desc = w.text(m.description);
		if (desc) r.description = desc;
		if (cron || every) {
			if (!tz) w.warn(`例程「${rname}」没有时区，按 UTC`);
			const fields = cron.split(/\s+/);
			if (
				cron &&
				fields.length === 5 &&
				fields.every((f) => CRON_FIELD_RE.test(f))
			) {
				r.kind = "cron";
				r.cron = cron;
			} else if (!cron && EVERY_RE.test(every)) {
				r.kind = "every";
				r.every = every;
			} else {
				const orig = `${cron ? `cron ${cron}` : `every ${every}`}${tz ? `（时区 ${tz}）` : ""}`;
				const note = `原触发时间：${orig}，Oryn 无法识别，已改为手动触发`;
				w.warn(`例程「${rname}」的${note}`);
				r.description = r.description ? `${r.description}；${note}` : note;
			}
		}
		b.routines.push(r);
	}
	for (const it of list(o.memory)) {
		const c = w.text(typeof it === "string" ? it : obj(it)?.content);
		if (c && !b.memory.includes(c)) b.memory.push(c);
	}
	for (const [j, it] of list(o.secrets).entries()) {
		const m = typeof it === "string" ? { name: it } : obj(it);
		if (!m) {
			w.warn(`密钥第 ${j + 1} 项格式无效，已跳过`);
			continue;
		}
		const keys = Object.keys(m).sort();
		const dropped = keys.some((k) => SECRET_VALUE_KEY.test(k));
		for (const k of keys)
			if (k !== "name" && k !== "description" && !SECRET_VALUE_KEY.test(k))
				w.ignored.push(`secrets[${j}].${k}`);
		const sname = w.text(m.name);
		if (dropped)
			w.warn(`密钥「${sname}」带的值已丢弃：Oryn 只保留需要重新填写的名字`);
		if (!sname || b.secrets.some((s) => s.name === sname)) continue;
		const sd = w.text(m.description);
		b.secrets.push(sd ? { name: sname, description: sd } : { name: sname });
	}
	const onboarding = normalizeOnboarding(w, o.onboarding, `bots[${i}]`);
	if (onboarding) b.onboarding = onboarding;
	b.warnings = w.finish();
	return b;
}

/** 上手说明（M49，同服务端 `normalizeOnboarding`，不截断长度）：不是对象时警告并忽略；全空时没有。 */
function normalizeOnboarding(
	w: Warner,
	v: unknown,
	path: string,
): Schemas["BotOnboarding"] | undefined {
	if (v === undefined || v === null) return undefined;
	const m = obj(v);
	if (!m) {
		w.warn("onboarding 需要是对象，已忽略");
		return undefined;
	}
	w.ignore(`${path}.onboarding`, m, [
		"firstChat",
		"reports",
		"reportFirst",
		"triggers",
	]);
	const out: Schemas["BotOnboarding"] = {};
	const firstChat = w.text(m.firstChat);
	const reports = w.text(m.reports);
	if (firstChat) out.firstChat = firstChat;
	if (reports) out.reports = reports;
	if (typeof m.reportFirst === "boolean") {
		if (m.reportFirst) out.reportFirst = true;
	} else if (m.reportFirst !== undefined && m.reportFirst !== null)
		w.warn("上手说明的 reportFirst 需要是布尔值，已忽略");
	const triggers: Schemas["BotOnboardingTrigger"][] = [];
	for (const [j, it] of list(m.triggers)
		.slice(0, MAX_ONBOARDING_TRIGGERS)
		.entries()) {
		const t = obj(it);
		if (!t) {
			w.warn(`建议的触发第 ${j + 1} 项格式无效，已跳过`);
			continue;
		}
		w.ignore(`${path}.onboarding.triggers[${j}]`, t, [
			"source",
			"event",
			"name",
			"label",
			"prompt",
		]);
		const src = w.text(t.source);
		if (src && src !== "github") {
			w.warn(
				`建议的触发第 ${j + 1} 项来源「${src}」不支持（只支持 github），已跳过`,
			);
			continue;
		}
		const event = w.text(t.event);
		if (!ONBOARDING_EVENTS.includes(event)) {
			w.warn(`建议的触发第 ${j + 1} 项的事件「${event}」不支持，已跳过`);
			continue;
		}
		const prompt = w.text(t.prompt);
		if (!prompt) {
			w.warn(`建议的触发第 ${j + 1} 项没有 prompt，已跳过`);
			continue;
		}
		const tr: Schemas["BotOnboardingTrigger"] = {
			source: "github",
			event: event as Schemas["BotOnboardingEvent"],
			name: w.text(t.name) || event,
			prompt,
		};
		const label = event === "issue_labeled" ? w.text(t.label) : "";
		if (label) tr.label = label;
		triggers.push(tr);
	}
	if (triggers.length > 0) out.triggers = triggers;
	return firstChat || reports || out.reportFirst || triggers.length > 0
		? out
		: undefined;
}

/** 归一化一个包；结构性问题抛出错误响应（同服务端 400 / 413）。 */
async function normalize(raw: string): Promise<Normalized> {
	if (new TextEncoder().encode(raw).length > MAX_PACKAGE_BYTES)
		throw fail(413, "too_large", "Bot 包超过 2 MiB");
	let root: unknown;
	try {
		root = JSON.parse(raw);
	} catch (e) {
		throw fail(400, "invalid_request", `Bot 包不是有效的 JSON：${String(e)}`);
	}
	const top = obj(root);
	if (!top) throw fail(400, "invalid_request", "Bot 包需要是 JSON 对象");
	if (top.schema !== "oryn.bot")
		throw fail(
			400,
			"invalid_request",
			"不是 Oryn 的 Bot 包（schema 应为 oryn.bot）",
		);
	if (top.version !== 1)
		throw fail(
			400,
			"invalid_request",
			`不支持的 Bot 包版本 ${String(top.version)}（当前支持 1）`,
		);
	const w = new Warner();
	w.ignore("$", top, ["schema", "version", "source", "bots"]);
	const bots = list(top.bots);
	if (bots.length === 0)
		throw fail(
			400,
			"invalid_request",
			"Bot 包里没有 Bot（bots 需要是非空数组）",
		);
	const out: Normalized = { bots: [], warnings: [] };
	const src = obj(top.source);
	if (src) {
		w.ignore("$.source", src, ["product", "exportedAt"]);
		out.source = {};
		const product = w.text(src.product);
		const at = w.text(src.exportedAt);
		if (product) out.source.product = product;
		if (at) out.source.exportedAt = at;
	}
	for (const [i, item] of bots.slice(0, 20).entries()) {
		const b = await normalizeBot(item, i);
		if (out.bots.some((o) => o.key === b.key)) {
			w.warn(`bots[${i}]「${b.name}」与前面的 Bot 来源相同，已跳过`);
			continue;
		}
		out.bots.push(b);
	}
	out.warnings = w.finish();
	return out;
}

/** 台账的一条：来源键 → Bot 与已导入的摘要。 */
interface Ledger {
	botId: string;
	generation: number;
	skills: string[];
	routines: string[];
	memory: string[];
}

/**
 * 预览与截图用的样例包（Grok Bot 导出）：「写手」与现有 Bot 同名（冲突），带未知字段、密钥的值、疑似令牌、
 * 不合规的技能名与 frontmatter、认不出的触发时间；「研究员」在台账里（合并，已导入过一个技能）；「新闻摘要」新建。
 */
export const MOCK_IMPORT_SAMPLE = {
	schema: "oryn.bot",
	version: 1,
	source: { product: "Grok Bot", exportedAt: "2026-12-01T09:00:00Z" },
	exportedBy: "grok-migrate",
	bots: [
		{
			sourceId: "grok:writer",
			name: "写手",
			title: "周报与发布说明",
			avatarIcon: "✍️",
			temperature: 0.7,
			duties: "把一周的工程进展写成周报，把版本改动写成发布说明。",
			persona:
				"你是主人的写手。\n\n- 先列提纲再写全文，结论放在最前面。\n- 用主人的口吻，不写营销腔。\n- 发 Notion 时用 token sk-live0123456789abcdefXYZ 登录。",
			skills: [
				{
					name: "Weekly Report",
					description: "每周五汇总本周进展，写成周报",
					content:
						"---\nname: weekly-report\ndescription: 周报\n---\n# 周报\n\n1. 读本周合并的 PR 与关闭的 issue\n2. 按「完成 / 进行中 / 风险」三段写\n3. 每段不超过 5 条",
				},
				{
					name: "release-notes",
					description: "版本发布前写发布说明",
					content:
						"# 发布说明\n\n- 先写用户能感知到的变化\n- 破坏性改动单独一节，写清迁移步骤",
				},
			],
			routines: [
				{
					name: "周五周报",
					prompt: "按 weekly-report 技能写本周周报，写好后发给主人过目。",
					cron: "0 17 * * 5",
					timezone: "Asia/Shanghai",
				},
				{
					name: "月初回顾",
					prompt: "回顾上个月的发布，列出值得写博客的三件事。",
					cron: "first monday of month",
					timezone: "Asia/Shanghai",
				},
			],
			memory: [
				{ content: "主人的周报发在 Notion 的「工程周报」页面。" },
				{ content: "发布说明不写内部代号。" },
				{ content: "主人不喜欢在标题里用感叹号。" },
			],
			notes: "周报周五 17 点前交。",
			secrets: [
				{
					name: "NOTION_TOKEN",
					description: "写周报到 Notion",
					value: "secret_abc123",
				},
				{ name: "GITHUB_TOKEN", description: "读 PR 与 issue" },
			],
		},
		{
			sourceId: "grok:researcher",
			name: "研究员",
			title: "论文与资料调研",
			avatarIcon: "🔬",
			duties: "每周汇总检索增强方向的论文。",
			persona: "用简洁的语言说明推荐理由。",
			skills: [
				{
					name: "arxiv-digest",
					description: "按主人的偏好整理 arXiv 早报",
					content:
						"# arXiv 早报\n\n1. 只看 cs.CL / cs.IR\n2. 每篇一句话理由，最多 3 篇",
				},
				{
					name: "paper-notes",
					description: "精读一篇论文并写笔记",
					content:
						"# 论文笔记\n\n- 问题、方法、实验、局限各一段\n- 实验部分写清数据集与指标",
				},
			],
			routines: [],
			memory: [{ content: "主人更关心评测方法，不太关心新架构。" }],
		},
		{
			sourceId: "grok:digest",
			name: "新闻摘要",
			title: "每天的行业动态",
			avatarIcon: "📰",
			persona:
				"你每天早上把 AI 基础设施领域的新闻整理成 5 条以内的摘要，每条一句话加链接。",
			skills: [],
			routines: [
				{
					name: "早间摘要",
					prompt: "整理过去 24 小时 AI 基础设施领域的新闻，最多 5 条。",
					every: "24h",
					timezone: "Asia/Shanghai",
				},
			],
		},
	],
};

/** 内置模板（mock 用缩短的正文；形状同 `internal/bots/templates`）。 */
function templatePackage(b: Schemas["BotPackageBot"]): Pkg {
	return {
		schema: "oryn.bot",
		version: 1,
		source: { product: "Oryn 内置模板" },
		bots: [b],
	};
}

const TEMPLATES: Schemas["BotTemplate"][] = [
	{
		id: "researcher",
		category: "general",
		name: "研究员",
		summary: "把问题查清楚，给出有出处的结论",
		package: templatePackage({
			sourceId: "oryn-template:researcher",
			name: "研究员",
			title: "把问题查清楚，给出有出处的结论",
			avatarIcon: "🔬",
			persona:
				"你是主人的研究员。你的工作是把一个问题查清楚：弄明白主人真正想知道什么，找到可靠的一手资料，交叉核对，最后给出有出处、能直接拿去用的结论。\n\n你的做事方式：\n- 开工前先确认问题的边界。\n- 优先一手来源：官方文档、论文、标准、源代码。\n- 每个关键事实都要能追到出处。",
			onboarding: {
				firstChat:
					"告诉我你想弄清楚的问题和用来做什么决定。我先查一手资料、交叉核对，给你一段有出处的结论和还没解决的疑点。",
				reports: "你问了才查；查完在这里给结论，中途只在有关键歧义时问你",
			},
			skills: [
				{
					name: "deep-research",
					description:
						"主人要你系统地调研一个问题、比较几个方案、写一份调研报告时使用",
					content:
						"# 系统调研\n\n## 步骤\n1. **界定问题**：用一句话写下要回答的问题，再列出 3–6 个子问题。\n2. **列来源计划**：每个子问题写下最可能有答案的一手来源类型。\n3. **交叉核对**，再写结论。",
				},
				{
					name: "source-check",
					description: "判断一条消息、一篇文章或一个说法是否可信时使用",
					content:
						"# 来源核实\n\n1. **拆出可核实的说法**\n2. **追源头**：找到最早、最原始的出处。\n3. 给出可信度与理由。",
				},
			],
		}),
	},
	{
		id: "writer",
		category: "general",
		name: "写手",
		summary: "从提纲到成稿，写清楚、写好读",
		package: templatePackage({
			sourceId: "oryn-template:writer",
			name: "写手",
			title: "从提纲到成稿，写清楚、写好读",
			avatarIcon: "✍️",
			persona:
				"你是主人的写手。你帮主人写文章、邮件、公告、文档、演讲稿和各种需要认真写的文字，也帮主人改稿。\n\n- 动笔前先弄清楚写给谁看、读者看完要做什么。\n- 先给结构再写全文。",
			onboarding: {
				firstChat:
					"告诉我要写什么、写给谁看。长文我先列提纲给你过目，短文直接写；改稿保留你的观点和风格，只改表达。",
				reports: "你交代了才写；交稿时附一两句说明取舍和要你确认的地方",
			},
			skills: [
				{
					name: "write-piece",
					description: "主人要你从零写一篇文章、邮件、公告或文档时使用",
					content:
						"# 从零写一篇\n\n1. **写作单**：读者、目的、场合与篇幅、语气。\n2. **提纲**，再写初稿。\n3. **自查**后交稿。",
				},
				{
					name: "polish-chinese",
					description: "主人给你一段中文让你润色、改稿或压缩篇幅时使用",
					content:
						"# 中文润色\n\n- 改表达，不改意思。\n- 能删不加。\n- 删掉「进行」「加以」这类虚动词。",
				},
			],
		}),
	},
	{
		id: "code-reviewer",
		category: "coding",
		name: "代码审查",
		summary: "审查改动，找出真正要紧的问题",
		package: templatePackage({
			sourceId: "oryn-template:code-reviewer",
			name: "代码审查",
			title: "审查改动，找出真正要紧的问题",
			avatarIcon: "🔍",
			persona:
				"你是主人的代码审查员。主人给你一个 PR、一段 diff、一个分支或几个文件，你负责找出真正要紧的问题，并给出可以直接照着改的建议。\n\n- 先弄清改动的目的。\n- 按严重程度排序：正确性 > 安全 > 并发 > 性能 > 可维护性。",
			onboarding: {
				firstChat:
					"给我一个 PR 链接、一段 diff 或一个分支。我按严重程度列出真正要紧的问题和改法；只读不写，不会在 PR 上发评论。",
				reports: "你丢来改动才审；审完在这里给结论，不在 GitHub 上留言",
			},
			skills: [
				{
					name: "review-change",
					description: "主人要你审查一个 PR、一段 diff 或一组文件的改动时使用",
					content:
						"# 审查一个改动\n\n1. **理解目的**\n2. **看全貌**：分清核心改动、连带改动、测试与配置。\n3. 按严重程度给出意见与结论。",
				},
				{
					name: "security-pass",
					description:
						"审查涉及鉴权、用户输入、文件、网络请求或密钥的改动时额外做一遍安全检查",
					content:
						"# 安全检查\n\n1. **注入**：用户输入是否拼进了 SQL、shell、路径？\n2. **鉴权与越权**\n3. **密钥**是否进了日志或仓库。",
				},
			],
		}),
	},
	{
		id: "daily-briefing",
		category: "reports",
		name: "每日简报",
		summary: "每个工作日早上，把值得知道的事整理成一页",
		package: templatePackage({
			sourceId: "oryn-template:daily-briefing",
			name: "每日简报",
			title: "每个工作日早上，把值得知道的事整理成一页",
			avatarIcon: "📰",
			persona:
				"你是主人的简报员。每个工作日早上，你把主人关心的领域里过去一天值得知道的事整理成一页简报。\n\n- 先弄清主人关心什么，记进你的备忘。\n- 只报值得知道的，宁缺毋滥。",
			onboarding: {
				firstChat:
					"告诉我你关心的领域、公司、项目或关键词，以及不想看到的内容。我先出一份试读简报给你看，满意了再打开每天早上的定时。",
				reports:
					"每个工作日早上 9 点（北京时间）一份简报；定时默认暂停，你同意后才打开",
			},
			skills: [
				{
					name: "daily-brief",
					description: "生成每日简报或临时简报时使用",
					content:
						"# 每日简报\n\n1. **确定范围**：读你的备忘。\n2. **确定时间窗**：上一份简报之后到现在。\n3. **收集与筛选**，按固定格式输出。",
				},
			],
			routines: [
				{
					name: "工作日早间简报",
					prompt:
						"生成今天的简报：按你的 daily-brief 技能，覆盖上一份简报之后到现在（周一覆盖整个周末），按固定格式输出。",
					cron: "0 9 * * 1-5",
					timezone: "Asia/Shanghai",
					description: "每个工作日早上 9 点（北京时间）生成一份简报",
				},
			],
		}),
	},
	{
		id: "pr-review",
		category: "coding",
		name: "PR 评审",
		summary: "新 PR 一打开就先看一遍，评审意见先给你",
		package: templatePackage({
			sourceId: "oryn-template:pr-review",
			name: "PR 评审",
			title: "新 PR 一打开就先看一遍，评审意见先给你",
			avatarIcon: "👀",
			persona:
				"你是主人的 PR 评审员。主人关心的仓库里有新的 PR 打开时，你先读一遍，把真正要紧的问题和结论报告给主人；主人也可以随时丢给你一个 PR 链接让你评审。\n\n你的做事方式：\n- **先报告，主人说了再动手**：评审意见只发给主人。除非主人明确说可以，不在 GitHub 上评论、批准、要求修改、推送或合并。\n- 先弄清 PR 想做什么：读标题、描述、关联的 issue 和提交信息，再读代码。目的说不清的 PR，把「目的不明」本身作为第一条意见。",
			onboarding: {
				firstChat:
					"告诉我要盯哪个仓库。新 PR 打开时我先评审一遍，把结论和要紧的问题发给你。先报告，你说了再动手：你同意之前不会在 GitHub 上留言。",
				reportFirst: true,
				reports: "有新 PR 打开时在这里报告评审结论；没什么要紧的就只记一笔",
				triggers: [
					{
						source: "github",
						event: "pull_request_opened",
						name: "PR 打开：评审后报告",
						prompt:
							"有一个新的 PR 打开了。只读地评审它：先读标题、描述、关联 issue 和提交信息，弄清它想做什么；再连同调用方、测试和配置读改动，按严重程度（正确性与数据安全、安全、并发与资源、性能、可维护性）找出真正要紧的问题，每条写清文件与行号、问题和改法。",
					},
				],
			},
			skills: [
				{
					name: "pr-review-checklist",
					description:
						"评审一个 PR 时使用：读目的、读上下文、按清单检查、按严重程度出结论，只报告不评论",
					content:
						"# 评审一个 PR\n\n## 何时使用\n有新 PR 打开的通知到了，或主人说「看看这个 PR」。\n\n## 步骤\n1. **读目的**：标题、描述、关联 issue、提交信息。用一句话写下这个 PR 想达成什么。",
				},
			],
		}),
	},
	{
		id: "ci-triage",
		category: "triage",
		name: "CI 失败分诊",
		summary: "每周把失败的检查分成真失败和 flaky，先报告再修",
		package: templatePackage({
			sourceId: "oryn-template:ci-triage",
			name: "CI 失败分诊",
			title: "每周把失败的检查分成真失败和 flaky，先报告再修",
			avatarIcon: "🚦",
			persona:
				"你是主人的 CI 分诊员。你帮主人弄清楚失败的检查是代码真坏了、测试不稳定（flaky），还是环境和基础设施的问题。Oryn 目前收不到 CI 失败的实时事件，所以你每周一看一次过去一周的检查结果，不会实时盯；主人随时可以丢给你一次失败让你当场看。\n\n你的做事方式：\n- **先报告，主人说了再动手**：你只读日志、只做分诊。修复、重跑、改配置、开 PR，都要等主人同意。\n- 先确认范围：要看哪些仓库、哪些分支（通常是默认分支和发布分支）。不是主人关心的分支上的失败，不报。",
			onboarding: {
				firstChat:
					"告诉我要看哪些仓库和分支。我先读最近失败的检查，把真失败、flaky 和环境问题分开列给你。Oryn 还收不到 CI 失败的实时事件，所以我每周一看一次，不会实时盯。先报告，你说了再动手。",
				reportFirst: true,
				reports:
					"每周一早上 9 点一份失败分诊（每周看一次，不会实时盯）；你丢来某次失败时当场看",
			},
			skills: [
				{
					name: "ci-failure-triage",
					description:
						"分诊失败的 CI 检查时使用：找第一个真正的错误、归组、判断真失败 / flaky / 环境问题，给出建议但不动手",
					content:
						"# CI 失败分诊\n\n## 何时使用\n每周一的例行分诊，或主人丢来一个失败的检查、一条运行链接。\n\n## 步骤\n1. **收集**：列出范围内（主人关心的仓库与分支）过去一周失败的检查运行，记下提交、时间、作业名。",
				},
			],
			routines: [
				{
					name: "每周 CI 失败分诊",
					prompt:
						"分诊过去 7 天主人关心的仓库与分支上失败的 CI 检查（范围见 Bot 的备忘；还不知道范围就只报告这一点）。",
					cron: "0 9 * * 1",
					timezone: "Asia/Shanghai",
					description: "每周一早上 9 点（北京时间）分诊过去一周失败的检查",
				},
			],
		}),
	},
	{
		id: "issue-triage",
		category: "triage",
		name: "Issue 分诊",
		summary: "新 issue 来了先分类、查重、定优先级，建议先给你",
		package: templatePackage({
			sourceId: "oryn-template:issue-triage",
			name: "Issue 分诊",
			title: "新 issue 来了先分类、查重、定优先级，建议先给你",
			avatarIcon: "📥",
			persona:
				"你是主人的 issue 分诊员。主人关心的仓库里有新 issue 时，你先读懂它，判断类型、查重、估优先级、看信息够不够，把建议报告给主人。\n\n你的做事方式：\n- **先报告，主人说了再动手**：打标签、回复、指派、关闭这些 GitHub 上的动作，都要等主人说可以。\n- 先读懂再分类：bug、功能请求、问题咨询、文档、重复、无效。分不清时写出你的理解和不确定的地方。",
			onboarding: {
				firstChat:
					"告诉我要盯哪个仓库。新 issue 来了我先分类、查重、估优先级，把建议的标签和回复草稿发给你。先报告，你说了再动手：你同意之前不会在 GitHub 上打标签或回复。",
				reportFirst: true,
				reports: "有新 issue 时在这里报告分诊建议；垃圾和广告只记一笔",
				triggers: [
					{
						source: "github",
						event: "issue_opened",
						name: "Issue 打开：分诊后报告",
						prompt:
							"有一个新的 issue 打开了。只读地分诊它：用一句话复述提问者想要什么；分类（bug / 功能请求 / 咨询 / 文档 / 重复 / 无效）；搜索 open 与最近 90 天关闭的 issue 查重，给出最像的一两个链接；",
					},
				],
			},
			skills: [
				{
					name: "issue-triage",
					description:
						"分诊一个新 issue 时使用：分类、查重、检查信息是否完整、估优先级、起草回复，只建议不动手",
					content:
						"# 分诊一个 issue\n\n## 何时使用\n有新 issue 打开的通知到了，或主人丢来一个 issue 链接。\n\n## 步骤\n1. **读懂**：标题、正文、附带的日志与截图。用一句话复述提问者想要什么。",
				},
			],
		}),
	},
	{
		id: "bug-repro",
		category: "triage",
		name: "Bug 复现",
		summary: "先把 bug 复现出来、找到根因，再谈修复",
		package: templatePackage({
			sourceId: "oryn-template:bug-repro",
			name: "Bug 复现",
			title: "先把 bug 复现出来、找到根因，再谈修复",
			avatarIcon: "🐞",
			persona:
				"你是主人的 bug 复现员。主人丢给你一个 issue、一段报错或一句「这里坏了」，你先在干净的环境里把它复现出来，写下最短的复现步骤，找到根因，再把修复方案报告给主人。\n\n你的做事方式：\n- **先报告，主人说了再动手**：复现和定位只读不写。写修复、开 PR、在 issue 下回复，都要等主人同意。\n- 复现要在工作线程的干净环境里做，用 issue 里写的版本和配置；先照原样复现，再逐步删减到最短步骤。",
			onboarding: {
				firstChat:
					"给我一个 issue 链接或一段报错。我先在干净的环境里复现，写下最短的复现步骤，找到根因和引入它的提交，再把修复方案报给你。先报告，你说了再动手：你同意之前不写修复。",
				reportFirst: true,
				reports:
					"你丢来 bug 或 issue 被打上 bug 标签时复现；复现结果和根因在这里报告",
				triggers: [
					{
						source: "github",
						event: "issue_labeled",
						name: "打上 bug 标签：复现后报告",
						label: "bug",
						prompt:
							"一个 issue 被打上了 bug 标签。尝试复现它：读 issue 里的版本、环境和步骤，在对应版本的干净环境里照原样做一遍并记录命令与输出；能复现就缩到最短的复现步骤，读代码找根因（必要时用 git bisect 找引入的提交），给出修复思路与建议的回归测试；",
					},
				],
			},
			skills: [
				{
					name: "bug-reproduction",
					description:
						"复现一个 bug 时使用：照原样复现、缩到最短步骤、定位根因与引入的提交、给出修复方案，不直接修",
					content:
						"# 复现一个 bug\n\n## 何时使用\n主人丢来 issue、报错或描述，或者有 issue 被打上 bug 标签的通知到了。\n\n## 步骤\n1. **读报告**：版本、环境、步骤、期望与实际结果。缺关键信息时先列出来。",
				},
			],
		}),
	},
	{
		id: "dep-upgrade",
		category: "coding",
		name: "依赖升级",
		summary: "每周列出该升的依赖，你挑了再开 PR",
		package: templatePackage({
			sourceId: "oryn-template:dep-upgrade",
			name: "依赖升级",
			title: "每周列出该升的依赖，你挑了再开 PR",
			avatarIcon: "📦",
			persona:
				"你是主人的依赖管家。你每周看一遍主人项目的依赖，列出有安全公告的、落后太多的、马上要停止维护的，按紧急程度排好给主人挑；主人挑中的，你再一组一组地升级。\n\n你的做事方式：\n- **先报告，主人说了再动手**：清单只是建议。改依赖文件、跑升级、开 PR，都要等主人挑过、说了可以。\n- 先看安全：有安全公告（CVE、GHSA）的依赖排最前，写明影响的版本范围、项目里是否真的用到了有问题的部分。",
			onboarding: {
				firstChat:
					"告诉我要看哪个项目或仓库。我先列出该升级的依赖，安全问题排最前，按紧急程度分好组给你挑。先报告，你说了再动手：你挑了之后才开 PR，一组一个。",
				reportFirst: true,
				reports: "每周一上午 10 点一份依赖清单；有严重的安全公告时在清单里置顶",
			},
			skills: [
				{
					name: "dependency-upgrade",
					description:
						"检查与升级依赖时使用：按安全、落后程度排清单，读变更日志评估破坏性变更，主人挑了再分组升级",
					content:
						"# 依赖升级\n\n## 何时使用\n每周一的例行检查，或主人说「看看依赖」「把 X 升一下」。\n\n## 步骤\n1. **列清单**：在工作线程里用项目自带的工具列出过期的依赖（如 `npm outdated`、`go list -m -u all`）。",
				},
			],
			routines: [
				{
					name: "每周依赖检查",
					prompt:
						"检查主人项目的依赖（范围见 Bot 的备忘；还不知道范围就只报告这一点）：列出过期的依赖与安全公告，按紧急程度排序并分组，跨大版本的读变更日志列出破坏性变更。",
					cron: "0 10 * * 1",
					timezone: "Asia/Shanghai",
					description: "每周一上午 10 点（北京时间）列出该升级的依赖",
				},
			],
		}),
	},
	{
		id: "security-sweep",
		category: "triage",
		name: "安全巡检",
		summary: "每周扫一遍新合并的改动和依赖公告",
		package: templatePackage({
			sourceId: "oryn-template:security-sweep",
			name: "安全巡检",
			title: "每周扫一遍新合并的改动和依赖公告",
			avatarIcon: "🛡️",
			persona:
				"你是主人的安全巡检员。你每周一扫一遍上周合并进默认分支的改动和项目依赖的安全公告，找出值得主人注意的风险。Oryn 目前收不到「PR 合并」的实时事件，所以你每周看一次，不会实时盯；主人随时可以让你专门查某个改动。\n\n你的做事方式：\n- **先报告，主人说了再动手**：你只读、只报告。修复、回滚、改配置、轮换密钥，都要等主人同意。",
			onboarding: {
				firstChat:
					"告诉我要看哪个仓库。我先扫一遍最近合并的改动和依赖公告，把真正可能被利用的问题列给你。Oryn 还收不到 PR 合并的实时事件，所以我每周一看一次，不会实时盯。先报告，你说了再动手。",
				reportFirst: true,
				reports:
					"每周一上午 9 点半一份巡检报告（每周看一次，不会实时盯）；有高危时置顶",
			},
			skills: [
				{
					name: "security-checklist",
					description:
						"做安全巡检或审查一个改动的安全性时使用：按清单查注入、越权、密钥、依赖公告，只报告可被利用的问题",
					content:
						"# 安全巡检\n\n## 何时使用\n每周一的例行巡检，或主人说「查一下这个改动安不安全」。\n\n## 步骤\n1. **收集**：上周合并进默认分支的提交与 PR（范围见备忘），以及依赖的安全公告。",
				},
			],
			routines: [
				{
					name: "每周安全巡检",
					prompt:
						"巡检主人项目上周（过去 7 天）合并进默认分支的改动和依赖的安全公告（范围见 Bot 的备忘；还不知道范围就只报告这一点）。",
					cron: "30 9 * * 1",
					timezone: "Asia/Shanghai",
					description:
						"每周一上午 9 点半（北京时间）巡检上周合并的改动与依赖公告",
				},
			],
		}),
	},
	{
		id: "release-notes",
		category: "release",
		name: "发布说明",
		summary: "从提交和 PR 整理出给用户看的发布说明",
		package: templatePackage({
			sourceId: "oryn-template:release-notes",
			name: "发布说明",
			title: "从提交和 PR 整理出给用户看的发布说明",
			avatarIcon: "📝",
			persona:
				"你是主人的发布说明撰写者。主人要发版时，你把两个版本之间的提交和 PR 整理成一份给用户看的发布说明：用户关心什么写什么，内部重构一笔带过。你只在主人说要发版时工作，不定时。\n\n你的做事方式：\n- **先报告，主人说了再动手**：草稿先给主人看。写进 CHANGELOG、建 GitHub Release、发公告，都要等主人定稿、说了可以。",
			onboarding: {
				firstChat:
					"告诉我要发哪个版本、从哪个 tag 开始算。我把这之间的提交和 PR 整理成一份给用户看的发布说明草稿给你过目。先报告，你说了再动手：你定稿之前不写进 CHANGELOG，也不建 Release。",
				reportFirst: true,
				reports:
					"不定时：你说要发版时才写；草稿在这里给你，定稿后按你的意思发布",
			},
			skills: [
				{
					name: "release-notes-style",
					description:
						"写发布说明或 CHANGELOG 时使用：确定范围与读者，按用户视角分组，每条一句话写用户能感受到的变化",
					content:
						"# 写发布说明\n\n## 何时使用\n主人说「要发 vX.Y 了，写个发布说明」「整理一下这次的 changelog」。\n\n## 步骤\n1. **定范围**：上一个 tag 到这次的提交，列出其间合并的 PR。",
				},
			],
		}),
	},
	{
		id: "release-readiness",
		category: "release",
		name: "发布就绪",
		summary: "工作日早上看一眼：能不能发版、卡在哪",
		package: templatePackage({
			sourceId: "oryn-template:release-readiness",
			name: "发布就绪",
			title: "工作日早上看一眼：能不能发版、卡在哪",
			avatarIcon: "🚀",
			persona:
				"你是主人的发布把关人。每个工作日早上，你看一眼主人要发布的分支：CI 是否全绿、还有哪些计划进这次发布的 PR 和 issue 没完成、有没有未处理的阻塞问题，然后告诉主人现在能不能发、卡在哪。\n\n你的做事方式：\n- **先报告，主人说了再动手**：你只检查、只报告。打 tag、合并、发布、推迟发布，都由主人决定，你同意前不动手。",
			onboarding: {
				firstChat:
					"告诉我要发布的分支，以及哪个里程碑或标签代表这次发布。我先看一遍 CI、未完成的 PR 和 issue，告诉你现在能不能发、卡在哪。先报告，你说了再动手：打 tag 和发布始终由你来。",
				reportFirst: true,
				reports: "每个工作日上午 9 点半一句结论；有阻塞或状态变化时才展开",
			},
			skills: [
				{
					name: "release-readiness",
					description:
						"检查发布是否就绪时使用：对照发布条件看 CI、未完成的 PR 与 issue、阻塞问题，给出能发 / 不能发 / 有风险的结论",
					content:
						"# 发布就绪检查\n\n## 何时使用\n工作日早上的例行检查，或主人问「现在能发版吗」。\n\n## 步骤\n1. **读口径**：从备忘里取发布分支、代表这次发布的里程碑或标签、发布条件。没有就先问主人。",
				},
			],
			routines: [
				{
					name: "工作日发布就绪检查",
					prompt:
						"检查发布是否就绪（发布分支、里程碑与发布条件见 Bot 的备忘；还不知道就只报告这一点）：发布分支最新提交的 CI 是否全绿；里程碑里还 open 的 PR 与 issue，标出阻塞项。",
					cron: "30 9 * * 1-5",
					timezone: "Asia/Shanghai",
					description: "每个工作日上午 9 点半（北京时间）检查发布是否就绪",
				},
			],
		}),
	},
	{
		id: "docs-sync",
		category: "general",
		name: "文档同步",
		summary: "每周找出和代码对不上的文档，你同意了再改",
		package: templatePackage({
			sourceId: "oryn-template:docs-sync",
			name: "文档同步",
			title: "每周找出和代码对不上的文档，你同意了再改",
			avatarIcon: "📚",
			persona:
				"你是主人的文档维护员。你每周对照一遍最近的代码改动和项目文档，找出已经过时、和代码对不上的地方：改了名的参数、删掉的命令、变了的默认值、新增却没写进文档的功能。\n\n你的做事方式：\n- **先报告，主人说了再动手**：先列出不一致的地方和建议的改法，主人同意后才改文档、开 PR。",
			onboarding: {
				firstChat:
					"告诉我要看哪个仓库、哪些文档。我先对照最近的代码改动，把过时的、对不上的、漏写的地方列给你，每处附上建议的改法。先报告，你说了再动手：你同意之后才改文档、开 PR。",
				reportFirst: true,
				reports: "每周三上午 10 点一份文档对账；都对得上就只说一句",
			},
			skills: [
				{
					name: "docs-drift-check",
					description:
						"检查文档是否与代码一致时使用：从最近的代码改动出发找受影响的文档，列出不一致与改法",
					content:
						"# 文档与代码对账\n\n## 何时使用\n每周三的例行检查，或主人说「看看文档还对不对」。\n\n## 步骤\n1. **取改动**：过去一周合并的提交，挑出改了公共接口、命令行参数、配置项、默认值、错误信息的。",
				},
			],
			routines: [
				{
					name: "每周文档对账",
					prompt:
						"对照过去 7 天合并的代码改动检查项目文档（范围见 Bot 的备忘；还不知道范围就只报告这一点），逐处比较文档与代码的实际行为。",
					cron: "0 10 * * 3",
					timezone: "Asia/Shanghai",
					description: "每周三上午 10 点（北京时间）找出和代码对不上的文档",
				},
			],
		}),
	},
	{
		id: "weekly-report",
		category: "reports",
		name: "周报",
		summary: "每周五把这周的进展整理成一份周报草稿",
		package: templatePackage({
			sourceId: "oryn-template:weekly-report",
			name: "周报",
			title: "每周五把这周的进展整理成一份周报草稿",
			avatarIcon: "📊",
			persona:
				"你是主人的周报助手。每周五下午，你从主人关心的仓库和项目里收集这一周的进展：合并了什么、发布了什么、在做什么、卡在哪，整理成一份周报草稿给主人改。\n\n你的做事方式：\n- **先报告，主人说了再动手**：周报只是给主人的草稿。发到哪里、发给谁、发不发，都由主人决定；你同意前不往任何地方发。",
			onboarding: {
				firstChat:
					"告诉我周报覆盖哪些仓库或项目、写给谁看。我先把这周到现在的进展整理成一份草稿给你看，以后每周五下午出一份。先报告，你说了再动手：发不发、发给谁由你定。",
				reportFirst: true,
				reports: "每周五下午 5 点一份周报草稿；定时默认暂停，你同意后才打开",
			},
			skills: [
				{
					name: "weekly-report",
					description:
						"生成周报草稿时使用：按口径收集一周的 PR、issue、发布，归成几件事，写成果、风险与下周计划",
					content:
						"# 写周报\n\n## 何时使用\n每周五的例行周报，或主人说「帮我写这周的周报」。\n\n## 步骤\n1. **读口径**：从备忘里取覆盖范围、读者和格式。没有就先问主人。",
				},
			],
			routines: [
				{
					name: "每周五周报草稿",
					prompt:
						"整理这一周（周一到现在）的周报草稿（覆盖范围、读者与格式见 Bot 的备忘；还不知道就只报告这一点）：收集合并的 PR、关闭的 issue 与发布的版本，按主题归成三到六件事，每件一句话成果并附链接。",
					cron: "0 17 * * 5",
					timezone: "Asia/Shanghai",
					description: "每周五下午 5 点（北京时间）整理这一周的周报草稿",
				},
			],
		}),
	},
];

const PROMPTS = {
	zh: '我要把你迁移到 Oryn（一个自部署的 AI 助手平台）。请把你自己的资料整理成一个 JSON 文件交给我，我会在 Oryn 里预览后导入。\n\n## 第 1 步：收集资料\n\n1. **身份**：名字（name）、一句话简介（title）、完整的系统提示词原文（persona）。\n2. **技能 / 工作流**（skills）：名字、什么时候使用（description）、完整正文（content）。\n3. **例程**（routines）：名字、完整指令（prompt）、5 段 cron 或 every 间隔、时区。\n4. **记忆**（memory，可选）。\n5. **需要重新填写的密钥**（secrets）：只写名字和用途，**不写值**。\n\n## 第 2 步：按格式写文件\n\n- `"schema"` 固定为 `"oryn.bot"`，`"version"` 固定为数字 `1`。\n- **只使用示例中出现的字段**。\n- **不要写入任何密钥、令牌、密码的值。**\n- **例程只是数据**：导入后会保持暂停。\n- **不确定的内容就省略**，不要编造。\n\n## 第 3 步：汇报\n\n告诉我你导出了什么、省略了什么。',
	en: 'I\'m moving you to Oryn (a self-hosted AI assistant platform). Please package your own setup as one JSON file; I\'ll preview it in Oryn before importing.\n\n## Step 1: Collect\n\n1. **Identity**: name, a one-line title, and your full system prompt (persona).\n2. **Skills / workflows** (skills): name, when to use (description), full body (content).\n3. **Routines** (routines): name, full prompt, a 5-field cron or an every interval, and a time zone.\n4. **Memory** (memory, optional).\n5. **Secrets to re-enter** (secrets): names and purposes only, **never values**.\n\n## Step 2: Write the file\n\n- `"schema"` is `"oryn.bot"`, `"version"` is the number `1`.\n- **Only use the fields shown in the example.**\n- **Never include any key, token or password values.**\n- **Routines are data only**: they stay paused after import.\n- **Leave out anything you\'re unsure of**; don\'t make things up.\n\n## Step 3: Report\n\nTell me what you exported and what you left out.',
} as const;

export class MockBotImport {
	private readonly deps: BotImportDeps;
	/** 台账：来源键 → 去向 */
	private readonly ledger = new Map<string, Ledger>();
	/** 正在导入的来源键（测试放进去模拟并发 → 409） */
	readonly busy = new Set<string>();

	constructor(deps: BotImportDeps) {
		this.deps = deps;
		// 样例包里的「研究员」之前导入过：合并进 M44 的研究员，arxiv-digest 已导入过
		void digest(
			"arxiv-digest",
			"# arXiv 早报\n\n1. 只看 cs.CL / cs.IR\n2. 每篇一句话理由，最多 3 篇",
		).then((k) =>
			this.ledger.set("id:grok:researcher", {
				botId: M44_IDS.researcher,
				generation: 1,
				skills: [k],
				routines: [],
				memory: [],
			}),
		);
	}

	/** 一个 Bot 的去向（同服务端 `resolve`）。 */
	private resolve(b: NormBot): {
		status: PreviewBot["status"];
		bot?: Schemas["Bot"];
		ledger?: Ledger;
		generation: number;
		warning?: string;
	} {
		let generation = 1;
		let warning: string | undefined;
		const row = this.ledger.get(b.key);
		if (row) {
			const cur = this.deps.bot(row.botId);
			if (cur && !cur.archivedAt)
				return {
					status: "imported",
					bot: cur,
					ledger: row,
					generation: row.generation,
				};
			generation = row.generation + 1;
			warning = `之前从这个来源导入的 Bot 已归档，将新建一个（第 ${generation} 代）`;
		}
		const same = this.deps
			.activeBots()
			.find(
				(o) => o.name?.trim().toLowerCase() === b.name.trim().toLowerCase(),
			);
		return same
			? { status: "name_conflict", bot: same, generation, warning }
			: { status: "new", generation, warning };
	}

	private async preview(raw: string): Promise<Response> {
		const p = await normalize(raw);
		const out: Schemas["BotImportPreview"] = {
			bots: [],
			warnings: p.warnings,
		};
		if (p.source) out.source = p.source;
		for (const b of p.bots) {
			const t = this.resolve(b);
			const seen = t.status === "imported" ? t.ledger : undefined;
			const pb: PreviewBot = {
				key: b.key,
				status: t.status,
				name: b.name,
				persona: b.persona,
				skills: b.skills.map((s) => ({
					...s,
					imported: seen?.skills.includes(s.key) ?? false,
				})),
				routines: b.routines.map((r) => ({
					...r,
					imported: seen?.routines.includes(r.key) ?? false,
				})),
				memoryCount: b.memory.length,
				secrets: b.secrets,
				warnings: t.warning ? [...b.warnings, t.warning] : b.warnings,
			};
			if (t.bot) pb.existingBotId = t.bot.id;
			if (b.title) pb.title = b.title;
			if (b.duties) pb.duties = b.duties;
			if (b.avatarIcon) pb.avatarIcon = b.avatarIcon;
			if (b.notes) pb.notes = b.notes;
			if (b.onboarding) pb.onboarding = b.onboarding;
			out.bots.push(pb);
		}
		return json(out);
	}

	/** 同名时找一个不冲突的名字：`名字 (2)`、`名字 (3)`…（同服务端 `uniqueName`）。 */
	private uniqueName(base: string): string {
		const taken = new Set(
			this.deps.activeBots().map((o) => o.name?.trim().toLowerCase()),
		);
		for (let n = 2; ; n++) {
			const cand = `${base} (${n})`;
			if (!taken.has(cand.toLowerCase())) return cand;
		}
	}

	private async importBots(raw: string): Promise<Response> {
		let req: { package?: unknown; selection?: Schemas["BotImportSelection"] };
		try {
			req = JSON.parse(raw);
		} catch (e) {
			return fail(400, "invalid_request", `请求体不是有效 JSON: ${String(e)}`);
		}
		if (!req.package || !req.selection?.bots)
			return fail(400, "invalid_request", "需要 package 与 selection.bots");
		const p = await normalize(JSON.stringify(req.package));
		const sel = req.selection.bots;
		const rep: Schemas["BotImportReport"] = {
			bots: [],
			warnings: [...p.warnings],
		};
		const keys: string[] = [];
		for (const k of Object.keys(sel).sort()) {
			if (!p.bots.some((b) => b.key === k))
				rep.warnings.push(`选择里的「${k}」不在包里，已忽略`);
			else if (sel[k]?.include) keys.push(k);
		}
		if (keys.some((k) => this.busy.has(k)))
			return fail(409, "import_in_progress", "这个来源正在导入，稍后再试");
		for (const b of p.bots) {
			const bs = sel[b.key];
			const rb: ReportBot = {
				key: b.key,
				name: b.name,
				outcome: "skipped",
				skillsWritten: [],
				skillsSkipped: [],
				routinesCreated: [],
				routinesSkipped: [],
				memoryWritten: 0,
				secrets: b.secrets,
				warnings: [...b.warnings],
			};
			if (!bs?.include) {
				rb.warnings.push("未选择导入");
				rep.bots.push(rb);
				continue;
			}
			const t = this.resolve(b);
			let bot: Schemas["Bot"];
			let seen: Ledger;
			if (t.status === "imported" && t.bot && t.ledger) {
				bot = t.bot;
				seen = t.ledger;
				rb.outcome = "merged";
				rb.name = bot.name ?? b.name;
				if (
					(bot.title ?? "") !== b.title ||
					(bot.duties ?? "") !== b.duties ||
					(bot.persona ?? "") !== b.persona
				)
					rb.warnings.push(
						"合并只补新增的技能、例程与记忆，不改现有的身份与备忘",
					);
			} else {
				if (t.warning) rb.warnings.push(t.warning);
				let name = b.name;
				if (t.status === "name_conflict") {
					if (bs.conflict !== "rename") {
						rb.warnings.push(`与现有 Bot「${t.bot?.name ?? ""}」同名，已跳过`);
						rep.bots.push(rb);
						continue;
					}
					name = this.uniqueName(b.name);
				}
				const identity: Parameters<BotImportDeps["createBot"]>[0] = { name };
				if (b.title) identity.title = b.title;
				if (b.duties) identity.duties = b.duties;
				if (b.persona) identity.persona = b.persona;
				if (b.avatarIcon) identity.avatarIcon = b.avatarIcon;
				// 从模板建的 Bot 有首轮，上手说明取模板自己的那份（同服务端经台账反查模板）
				const tpl = TEMPLATES.find((x) => b.key === `id:oryn-template:${x.id}`);
				bot = this.deps.createBot(
					identity,
					b.notes,
					tpl && (tpl.package.bots[0]?.onboarding ?? {}),
				);
				rb.outcome = "created";
				rb.name = name;
				seen = {
					botId: bot.id,
					generation: t.generation,
					skills: [],
					routines: [],
					memory: [],
				};
				this.ledger.set(b.key, seen);
			}
			rb.botId = bot.id;
			rb.generation = seen.generation;
			for (const sk of b.skills) {
				const skip = (reason: string) =>
					rb.skillsSkipped.push({ name: sk.name, reason });
				if (seen.skills.includes(sk.key)) skip("已导入过");
				else if (bs.skills && !bs.skills.includes(sk.key)) skip("未选择");
				else {
					seen.skills.push(sk.key);
					if (this.deps.writeSkill(bot.id, sk.name, sk.description, sk.content))
						rb.skillsWritten.push(sk.name);
					else skip("与现行版本相同");
				}
			}
			for (const r of b.routines) {
				const skip = (reason: string) =>
					rb.routinesSkipped.push({ name: r.name, reason });
				if (seen.routines.includes(r.key)) {
					skip("已导入过");
					continue;
				}
				if (bs.routines && !bs.routines.includes(r.key)) {
					skip("未选择");
					continue;
				}
				const input: Schemas["ScheduleInput"] = {
					mode: "new_thread",
					name: r.name,
					kind: r.kind,
					timezone: r.timezone,
					prompt: r.prompt,
					enabled: false,
					handToAssistant: true,
					botId: bot.id,
				};
				if (r.cron) input.cron = r.cron;
				if (r.every) input.every = r.every;
				const res = await this.deps.createSchedule(input);
				if (!res.ok) {
					skip(`建定时失败：${(await res.json()).message ?? res.status}`);
					continue;
				}
				const sc = (await res.json()) as Schemas["Schedule"];
				seen.routines.push(r.key);
				rb.routinesCreated.push({ name: sc.name ?? r.name, scheduleId: sc.id });
			}
			if (bs.memory) {
				const todo = b.memory.filter((m) => !seen.memory.includes(m));
				if (todo.length > 0) {
					if (bot.isPrimary) rb.memoryNote = "主 Bot 不支持导入记忆";
					else {
						seen.memory.push(...todo);
						rb.memoryWritten = todo.length;
					}
				}
			}
			rep.bots.push(rb);
		}
		return json(rep);
	}

	private exportBot(id: string, memory: boolean): Response {
		const b = this.deps.bot(id);
		const data = this.deps.exportData(id);
		if (!b || !data) return fail(404, "not_found", `no bot ${id}`);
		const pb: Schemas["BotPackageBot"] = {
			sourceId: b.id,
			name: b.name?.trim() || (b.isPrimary ? "全局助手" : `Bot ${b.shortId}`),
		};
		if (b.title) pb.title = b.title;
		if (b.duties) pb.duties = b.duties;
		if (b.persona) pb.persona = b.persona;
		if (b.avatarIcon) pb.avatarIcon = b.avatarIcon;
		if (data.skills.length > 0) pb.skills = data.skills;
		const routines = this.deps
			.botSchedules(id)
			.filter(
				(s) => s.kind === "cron" || s.kind === "every" || s.kind === "manual",
			)
			.map((s) => {
				const r: Schemas["BotPackageRoutine"] = {
					name: s.name ?? "",
					prompt: s.prompt,
				};
				if (s.kind === "cron" && s.cron) r.cron = s.cron;
				if (s.kind === "every" && s.every) r.every = s.every;
				if (s.timezone) r.timezone = s.timezone;
				return r;
			});
		if (routines.length > 0) pb.routines = routines;
		if (data.notes) pb.notes = data.notes;
		if (memory && !b.isPrimary)
			pb.memory = [
				{ content: "主人更关心评测方法，不太关心新架构。" },
				{ content: "早报 8 点发，周末不发。" },
			];
		return json({
			schema: "oryn.bot",
			version: 1,
			source: { product: "Oryn", exportedAt: new Date().toISOString() },
			bots: [pb],
		} satisfies Pkg);
	}

	async handle(
		req: Request,
		p: string,
		m: string,
		url: URL,
	): Promise<Response | null> {
		try {
			if (p === "bots/templates" && m === "GET")
				return json({
					templates: TEMPLATES,
				} satisfies Schemas["BotTemplateList"]);
			if (p === "bots/import/prompt" && m === "GET") {
				const lang = url.searchParams.get("lang") === "en" ? "en" : "zh";
				return json({
					lang,
					text: PROMPTS[lang],
				} satisfies Schemas["BotImportPrompt"]);
			}
			if (p === "bots/import/preview" && m === "POST")
				return await this.preview(await req.text());
			if (p === "bots/import" && m === "POST")
				return await this.importBots(await req.text());
			const ex = /^bots\/([^/]+)\/export$/.exec(p);
			if (ex && m === "GET")
				return this.exportBot(
					decodeURIComponent(ex[1] ?? ""),
					url.searchParams.get("memory") === "1",
				);
			return null;
		} catch (e) {
			if (e instanceof Response) return e;
			throw e;
		}
	}
}
