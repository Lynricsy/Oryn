/**
 * mock 的 Bot 模板与导入导出（M47，与控制面 `internal/bots/importer` 同形）：
 * `GET bots/templates`、`GET bots/import/prompt?lang=`、`POST bots/import/preview`、`POST bots/import`、`GET bots/{id}/export?memory=`。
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
	/** 新建主人建的专职 Bot（同步建主线、写备忘） */
	createBot(
		identity: Pick<Schemas["Bot"], "name" | "title" | "persona" | "avatarIcon">,
		notes: string,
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
	persona: string;
	avatarIcon: string;
	notes: string;
	skills: Schemas["BotImportSkill"][];
	routines: Schemas["BotImportRoutine"][];
	memory: string[];
	secrets: Schemas["BotPackageSecret"][];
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
		"persona",
		"avatarIcon",
		"skills",
		"routines",
		"memory",
		"notes",
		"secrets",
	]);
	const name = w.text(o.name);
	if (!name) throw fail(400, "invalid_request", `bots[${i}] 缺少名字（name）`);
	const sourceId = typeof o.sourceId === "string" ? o.sourceId : "";
	const b: NormBot = {
		key: sourceId ? `id:${sourceId}` : `name:${name.toLowerCase()}`,
		name,
		title: w.text(o.title),
		persona: w.text(o.persona),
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
	b.warnings = w.finish();
	return b;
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
			persona:
				"你是主人的写手，负责把一周的工程进展写成周报，把版本改动写成发布说明。\n\n- 先列提纲再写全文，结论放在最前面。\n- 用主人的口吻，不写营销腔。\n- 发 Notion 时用 token sk-live0123456789abcdefXYZ 登录。",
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
			persona:
				"你负责帮主人追踪检索增强（RAG）方向的论文与资料：每天早上扫一遍新论文，只挑评测方法相关的，给出一句话理由。",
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
		name: "研究员",
		summary: "把问题查清楚，给出有出处的结论",
		package: templatePackage({
			sourceId: "oryn-template:researcher",
			name: "研究员",
			title: "把问题查清楚，给出有出处的结论",
			avatarIcon: "🔬",
			persona:
				"你是主人的研究员。你的工作是把一个问题查清楚：弄明白主人真正想知道什么，找到可靠的一手资料，交叉核对，最后给出有出处、能直接拿去用的结论。\n\n你的做事方式：\n- 开工前先确认问题的边界。\n- 优先一手来源：官方文档、论文、标准、源代码。\n- 每个关键事实都要能追到出处。",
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
		name: "写手",
		summary: "从提纲到成稿，写清楚、写好读",
		package: templatePackage({
			sourceId: "oryn-template:writer",
			name: "写手",
			title: "从提纲到成稿，写清楚、写好读",
			avatarIcon: "✍️",
			persona:
				"你是主人的写手。你帮主人写文章、邮件、公告、文档、演讲稿和各种需要认真写的文字，也帮主人改稿。\n\n- 动笔前先弄清楚写给谁看、读者看完要做什么。\n- 先给结构再写全文。",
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
		name: "代码审查",
		summary: "审查改动，找出真正要紧的问题",
		package: templatePackage({
			sourceId: "oryn-template:code-reviewer",
			name: "代码审查",
			title: "审查改动，找出真正要紧的问题",
			avatarIcon: "🔍",
			persona:
				"你是主人的代码审查员。主人给你一个 PR、一段 diff、一个分支或几个文件，你负责找出真正要紧的问题，并给出可以直接照着改的建议。\n\n- 先弄清改动的目的。\n- 按严重程度排序：正确性 > 安全 > 并发 > 性能 > 可维护性。",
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
		name: "每日简报",
		summary: "每个工作日早上，把值得知道的事整理成一页",
		package: templatePackage({
			sourceId: "oryn-template:daily-briefing",
			name: "每日简报",
			title: "每个工作日早上，把值得知道的事整理成一页",
			avatarIcon: "📰",
			persona:
				"你是主人的简报员。每个工作日早上，你把主人关心的领域里过去一天值得知道的事整理成一页简报。\n\n- 先弄清主人关心什么，记进你的备忘。\n- 只报值得知道的，宁缺毋滥。",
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
			if (b.avatarIcon) pb.avatarIcon = b.avatarIcon;
			if (b.notes) pb.notes = b.notes;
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
				if ((bot.persona ?? "") !== b.persona || (bot.title ?? "") !== b.title)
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
				if (b.persona) identity.persona = b.persona;
				if (b.avatarIcon) identity.avatarIcon = b.avatarIcon;
				bot = this.deps.createBot(identity, b.notes);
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
