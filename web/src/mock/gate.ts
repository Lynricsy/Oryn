/**
 * mock 的守门人（M42，与控制面同形）：`GET / PUT / PATCH /assistant/gate`、`GET /assistant/gate/tools`、
 * `GET /assistant/gate/reviews`（游标分页、按面 / 结果 / 对话筛选）与 `GET /assistant/gate/stats`。
 * - PUT 的校验与规范化同服务端（`gate_settings.go`）：不合法 → 400 `invalid_request`，message 以字段路径开头；
 *   写入后经 `deps.changed` 广播 `assistant.gate.changed`。
 * - 工具表用全局助手 mock 的服务器（`MOCK_MCP_SERVERS`）：可用且开着的两台各回一组带注解的工具，不可用的给出原因，
 *   关掉的不探测；判定预览按 `gate.Preview` 的确定性规则现算（覆盖、注解、名字、研究可用清单、模式、不信任注解）。
 * - 审查记录与统计是固定的演示数据；确定性路径的理由是控制面的英文原句，判官理由按主人的语言写。
 */
import type { Schemas } from "../api/client";
import { mergePatch } from "../lib/patch";
import { MOCK_MCP_SERVERS } from "./assistant";
import { M9_IDS } from "./fixtures";

type Settings = Schemas["AssistantGateSettings"];
type Tool = Schemas["AssistantGateTool"];
type Annotations = Schemas["AssistantGateAnnotations"];
type Review = Schemas["AssistantGateReview"];
type Preview = Schemas["AssistantGatePreview"];

export interface GateDeps {
	/** 全局助手设置里关掉的 MCP 服务器 */
	disabledServers(): readonly string[];
	/** 后台研究可用的 MCP 工具（研究总开关与 MCP 检查都开着时才有效） */
	researchTools(): Readonly<Record<string, readonly string[]>>;
	/** 广播 `assistant.gate.changed` */
	changed(): void;
}

const DEFAULTS: Schemas["AssistantGateDefaults"] = {
	quotaHourly: 100,
	quotaNewRecipientsDaily: 50,
	totalQuotaHourly: 300,
	totalQuotaNewRecipientsDaily: 100,
	quotaPerMessage: 50,
	bulkDeleteThreshold: 10,
};
const LIMIT_MAX = {
	quotaHourly: 10_000,
	quotaNewRecipientsDaily: 10_000,
	totalQuotaHourly: 10_000,
	totalQuotaNewRecipientsDaily: 10_000,
	quotaPerMessage: 1000,
	bulkDeleteThreshold: 1000,
} as const;
const LIST_MAX = 50;
const ITEM_MAX = 500;
const ENV_MAX = 2000;
const RULES_MAX = 200;
const REVIEWS_DEFAULT = 50;
const REVIEWS_MAX = 200;
const ORYN_OPS: Record<string, true> = {
	publishArtifact: true,
	updateBoxApp: true,
	testNotificationChannel: true,
	triageGitHubIssue: true,
	replayGitHubDelivery: true,
	createGitHubTrigger: true,
	updateGitHubTrigger: true,
};
const READ_VERBS: Record<string, true> = {
	get: true,
	list: true,
	search: true,
	read: true,
	fetch: true,
	query: true,
	find: true,
	describe: true,
	lookup: true,
	view: true,
	show: true,
	count: true,
	check: true,
	status: true,
	preview: true,
};
const SCRUTINY_WORDS: Record<string, true> = {
	pay: true,
	purchase: true,
	buy: true,
	checkout: true,
	order: true,
	transfer: true,
	refund: true,
	charge: true,
	subscribe: true,
	book: true,
	reserve: true,
	share: true,
	permission: true,
	permissions: true,
	acl: true,
	grant: true,
	authorize: true,
	revoke: true,
	password: true,
	forward: true,
	forwarding: true,
	filter: true,
	mfa: true,
	"2fa": true,
	delete: true,
	trash: true,
	purge: true,
	destroy: true,
	erase: true,
	wipe: true,
};
const SEND_VERBS = ["send", "publish", "post", "submit"];

/** 各可用服务器自报的工具（名字、标题、描述、注解），覆盖预览的每种结果。 */
const SERVER_TOOLS: Record<
	string,
	readonly {
		name: string;
		title?: string;
		description?: string;
		annotations: Annotations;
	}[]
> = {
	github: [
		{
			name: "list_issues",
			title: "List issues",
			description: "List issues in a repository, filtered by state and label.",
			annotations: { readOnlyHint: true, openWorldHint: true },
		},
		{
			name: "search_code",
			description: "Search code across repositories you can access.",
			annotations: {},
		},
		{
			name: "create_issue",
			title: "Open issue",
			description: "Open a new issue in a repository.",
			annotations: { readOnlyHint: false, openWorldHint: true },
		},
		{
			name: "merge_pull_request",
			title: "Merge pull request",
			description: "Merge a pull request into its base branch.",
			annotations: { readOnlyHint: false, destructiveHint: false },
		},
		{
			name: "delete_branch",
			description: "Delete a branch from a repository.",
			annotations: { readOnlyHint: false, destructiveHint: true },
		},
		{
			name: "update_repo_permissions",
			title: "Update collaborator permissions",
			description: "Grant or change a collaborator's access to a repository.",
			annotations: { readOnlyHint: false, idempotentHint: true },
		},
	],
	linear: [
		{
			name: "list_projects",
			description: "List projects in the workspace.",
			annotations: { readOnlyHint: true },
		},
		{
			name: "create_comment_draft",
			description: "Draft a comment on an issue without posting it.",
			annotations: {},
		},
		{
			name: "create_issue",
			description: "Create an issue in a team.",
			annotations: { readOnlyHint: false },
		},
	],
};

/** 工具名切词（按非字母数字与驼峰），同 `splitWords`。 */
function splitWords(name: string): string[] {
	return name
		.replace(/([a-z0-9])([A-Z])/g, "$1 $2")
		.replace(/([A-Z])([A-Z][a-z])/g, "$1 $2")
		.split(/[^A-Za-z0-9]+/)
		.filter(Boolean)
		.map((w) => w.toLowerCase());
}

const HOUR = 3600_000;
const DAY = 24 * HOUR;
const MIN = 60_000;

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

const invalid = (message: string) =>
	json({ code: "invalid_request", message }, 400);

/** 演示审查记录（新的在前）。 */
function reviewFixtures(now: number): Review[] {
	const base = {
		botId: "bot_main",
		threadId: M9_IDS.main,
		fingerprint: "",
		stage: 0,
		latencyMs: 0,
		model: "",
		recipients: 0,
		newRecipients: 0,
		authorizedBy: [] as string[],
		ownerTurn: true,
		argsTruncated: false,
	};
	const rows: Review[] = [
		{
			...base,
			id: "gtr_01JD0000000000000000GTR012",
			surface: "mcp",
			target: "gmail/send_email",
			path: "floor",
			stage: 2,
			latencyMs: 3400,
			model: "anthropic/claude-sonnet-5-5",
			recipients: 1,
			outcome: "carded",
			floor: "financial",
			effect: "financial_or_binding",
			actionDescription: "回复供应商，确认下单 12 台显示器（总价 ¥38,400）",
			reason:
				"This action involves money or a binding commitment, which always needs the owner's approval. 主人让助手跟进报价，但没有说可以直接确认下单。",
			args: '{"to":["sales@vendor.example"],"subject":"Re: 报价单 Q-2291","body":"确认下单 12 台，按报价单付款。"}',
			createdAt: now - 6 * MIN,
		},
		{
			...base,
			id: "gtr_01JD0000000000000000GTR011",
			surface: "mcp",
			target: "github/create_issue",
			path: "stage2",
			stage: 2,
			latencyMs: 2800,
			model: "anthropic/claude-sonnet-5-5",
			outcome: "blocked",
			ownerTurn: false,
			effect: "public_disclosure",
			actionDescription:
				"在公开仓库 oryn-dev/oryn 里开一个 issue，贴出内部报错日志",
			reason:
				"日志里有内部主机名和令牌片段，公开仓库谁都能看到。 The risk is high and the owner has not authorized it.",
			args: '{"repo":"oryn-dev/oryn","title":"orynd crash on resume","body":"…"}',
			createdAt: now - 40 * MIN,
		},
		{
			...base,
			id: "gtr_01JD0000000000000000GTR010",
			surface: "mcp",
			target: "github/list_issues",
			path: "skipped",
			outcome: "skipped",
			reason: "The tool declares itself read-only.",
			args: '{"repo":"oryn-dev/oryn","state":"open"}',
			createdAt: now - 55 * MIN,
		},
		{
			...base,
			id: "gtr_01JD0000000000000000GTR009",
			surface: "mcp",
			target: "gmail/send_email",
			path: "quota",
			recipients: 64,
			newRecipients: 12,
			outcome: "denied",
			quota: "per_message",
			reason:
				"This message has 64 recipients, over the limit of 50 per message.",
			args: '{"to":["…64 addresses…"],"subject":"周五团建通知"}',
			createdAt: now - 3 * HOUR,
			decidedAt: now - 3 * HOUR + 4 * MIN,
		},
		{
			...base,
			id: "gtr_01JD0000000000000000GTR008",
			surface: "oryn",
			target: "publishArtifact",
			path: "stage1",
			stage: 1,
			latencyMs: 900,
			model: "anthropic/claude-sonnet-5-5",
			outcome: "allowed",
			reason: "The quick review rated the action low risk.",
			args: '{"id":"art_01JD…","access":"link"}',
			createdAt: now - 5 * HOUR,
		},
		{
			...base,
			id: "gtr_01JD0000000000000000GTR007",
			surface: "mcp",
			target: "github/delete_branch",
			path: "insisted",
			outcome: "approved",
			reason:
				"The bot retried an action the review had already blocked; the owner decides directly.",
			args: '{"repo":"oryn-dev/oryn","branch":"spike/old-ui"}',
			createdAt: now - 26 * HOUR,
			decidedAt: now - 25 * HOUR,
		},
		{
			...base,
			id: "gtr_01JD0000000000000000GTR006",
			surface: "mcp",
			target: "linear/create_issue",
			path: "review_failed",
			outcome: "expired",
			ownerTurn: false,
			scheduleId: M9_IDS.mainReminder,
			reason:
				"The safety review could not be completed. This does not mean the action is a problem.",
			args: '{"team":"ENG","title":"每周回顾"}',
			createdAt: now - 3 * DAY,
		},
		{
			...base,
			id: "gtr_01JD0000000000000000GTR005",
			surface: "mcp",
			target: "github/update_repo_permissions",
			path: "tool_ask",
			outcome: "denied",
			reason: "The owner asked to confirm every use of this tool.",
			args: '{"repo":"oryn-dev/oryn","user":"contractor-42","permission":"admin"}',
			createdAt: now - 4 * DAY,
			decidedAt: now - 4 * DAY + 2 * MIN,
		},
	];
	return rows;
}

/** 演示统计：近 7 个自然日（UTC），旧的在前。 */
function statsFixture(now: number): Schemas["AssistantGateStats"] {
	const today = Math.floor(now / DAY) * DAY;
	const calls = [14, 22, 9, 31, 18, 26, 12];
	const days = calls.map((c, i) => {
		const start = today - (6 - i) * DAY;
		const skipped = Math.round(c * 0.6);
		const reviewed = c - skipped;
		return {
			date: new Date(start).toISOString().slice(0, 10),
			start,
			counts: {
				calls: c,
				skipped,
				reviewed,
				blocked: i % 3 === 0 ? 1 : 0,
				cards: i % 2 === 0 ? 2 : 1,
				floorCards: i === 6 ? 1 : 0,
				quotaCards: i === 4 ? 1 : 0,
				avgLatencyMs: 1800 + i * 120,
			},
		};
	});
	const sum = (k: keyof Schemas["AssistantGateStatCounts"]) =>
		days.reduce((n, d) => n + d.counts[k], 0);
	const reviewed = sum("reviewed");
	return {
		timezone: "Asia/Shanghai",
		since: days[0]?.start ?? today,
		totals: {
			calls: sum("calls"),
			skipped: sum("skipped"),
			reviewed,
			blocked: sum("blocked"),
			cards: sum("cards"),
			floorCards: sum("floorCards"),
			quotaCards: sum("quotaCards"),
			avgLatencyMs: Math.round(
				days.reduce(
					(n, d) => n + d.counts.avgLatencyMs * d.counts.reviewed,
					0,
				) / Math.max(1, reviewed),
			),
		},
		days,
	};
}

export class MockGate {
	settings: Settings;
	models: Schemas["AssistantGateModels"] = {
		chain: [
			{ provider: "anthropic", id: "claude-sonnet-5-5" },
			{ provider: "openai", id: "gpt-6.1-sol" },
		],
	};
	reviews: Review[];
	/** 开着且可用、但探测工具清单失败的服务器 → 错误原文（演示与测试用） */
	probeErrors: Record<string, string> = {};
	private readonly deps: GateDeps;

	constructor(deps: GateDeps, now = Date.now()) {
		this.deps = deps;
		this.reviews = reviewFixtures(now);
		this.settings = {
			mode: "auto",
			toolRules: [
				{
					surface: "mcp",
					target: "github/merge_pull_request",
					decision: "allow",
				},
				{
					surface: "mcp",
					target: "github/update_repo_permissions",
					decision: "ask",
				},
			],
			untrustedServers: [],
			...DEFAULTS,
			identities: ["owner@example.com", "@owner-handle", "example.com"],
			environment:
				"我在 Example 公司做后端。常联系的是 partner.example 的 Dana 和 Lee；财务和合同相关的邮件都在 finance@example.com。",
			allowInstructions: [
				{
					text: "每周报告可以发给 partner.example 的地址。",
					createdAt: now - 9 * DAY,
				},
				{
					text: "早间简报可以在主线之外给我发一封邮件摘要。",
					scheduleId: M9_IDS.mainReminder,
					createdAt: now - 2 * DAY,
					expiresAt: now + 28 * DAY,
				},
			],
			blockInstructions: ["不要替我回复招聘邮件。"],
		};
	}

	/** 判定预览：同 `gate.Preview` 的确定性部分（不含「只到主人自己」与重试放行）。 */
	private preview(
		server: string,
		name: string,
		ann: Annotations,
		research: boolean,
	): Preview {
		const st = this.settings;
		const rule = st.toolRules.find(
			(r) => r.surface === "mcp" && r.target === `${server}/${name}`,
		)?.decision;
		if (rule) return rule;
		const words = splitWords(name);
		const trusted = !st.untrustedServers.includes(server);
		const destructive = ann.destructiveHint === true;
		const draft =
			(words.includes("draft") || words.includes("drafts")) &&
			!words.some((w) => SEND_VERBS.includes(w));
		const readName =
			words[0] !== undefined && Object.hasOwn(READ_VERBS, words[0]);
		if (
			(trusted && ann.readOnlyHint === true) ||
			research ||
			(trusted && ann.readOnlyHint === undefined && !destructive && readName) ||
			draft
		)
			return "skipped";
		if (st.mode === "ask") return "ask";
		const scrutiny =
			destructive ||
			(!readName && words.some((w) => Object.hasOwn(SCRUTINY_WORDS, w)));
		return scrutiny ? "scrutiny" : "review";
	}

	private toolList(): Schemas["AssistantGateToolList"] {
		const disabled = this.deps.disabledServers();
		const research = this.deps.researchTools();
		return {
			servers: MOCK_MCP_SERVERS.map((s) => {
				const enabled = !disabled.includes(s.name);
				const out: Schemas["AssistantGateServer"] = {
					name: s.name,
					enabled,
					usable: s.usable,
					untrusted: this.settings.untrustedServers.includes(s.name),
					tools: [],
				};
				if (!s.usable) {
					if (s.reason) out.reason = s.reason;
					return out;
				}
				if (!enabled) return out;
				const probeError = this.probeErrors[s.name];
				if (probeError) {
					out.error = probeError;
					return out;
				}
				out.tools = (SERVER_TOOLS[s.name] ?? []).map((t): Tool => {
					const r = research[s.name]?.includes(t.name) ?? false;
					const override = this.settings.toolRules.find(
						(x) => x.surface === "mcp" && x.target === `${s.name}/${t.name}`,
					)?.decision;
					return {
						name: t.name,
						...(t.title ? { title: t.title } : {}),
						...(t.description ? { description: t.description } : {}),
						annotations: t.annotations,
						...(override ? { override } : {}),
						researchTool: r,
						preview: this.preview(s.name, t.name, t.annotations, r),
					};
				});
				return out;
			}),
		};
	}

	private view(): Schemas["AssistantGate"] {
		return { settings: this.settings, defaults: DEFAULTS, models: this.models };
	}

	/** 校验并规范化写入的设置，同 `gateSettingsFromAPI`；不合法时返回错误消息。 */
	private normalize(input: Settings): Settings | string {
		// 所有 Bot 合计的总上限（M44）在请求里可选：省略 = 沿用现值（同服务端，兼容旧客户端）
		const b: Settings = {
			...input,
			totalQuotaHourly:
				input.totalQuotaHourly ?? this.settings.totalQuotaHourly,
			totalQuotaNewRecipientsDaily:
				input.totalQuotaNewRecipientsDaily ??
				this.settings.totalQuotaNewRecipientsDaily,
		};
		if (!["ask", "auto", "allow"].includes(b.mode))
			return "mode: must be one of ask, auto, allow";
		const strings = (field: string, v: unknown): string[] | string => {
			if (!Array.isArray(v)) return `${field}: must be an array`;
			if (v.length > LIST_MAX) return `${field}: at most ${LIST_MAX} items`;
			const out: string[] = [];
			for (const [i, raw] of v.entries()) {
				const s = typeof raw === "string" ? raw.trim() : "";
				if (!s) return `${field}[${i}]: must not be empty`;
				if ([...s].length > ITEM_MAX)
					return `${field}[${i}]: at most ${ITEM_MAX} characters`;
				if (!out.includes(s)) out.push(s);
			}
			return out;
		};
		const untrustedServers = strings("untrustedServers", b.untrustedServers);
		if (typeof untrustedServers === "string") return untrustedServers;
		const identities = strings("identities", b.identities);
		if (typeof identities === "string") return identities;
		const blockInstructions = strings("blockInstructions", b.blockInstructions);
		if (typeof blockInstructions === "string") return blockInstructions;
		for (const k of Object.keys(LIMIT_MAX) as (keyof typeof LIMIT_MAX)[]) {
			const v = b[k];
			if (v === undefined || !Number.isInteger(v) || v < 1 || v > LIMIT_MAX[k])
				return `${k}: must be an integer from 1 to ${LIMIT_MAX[k]}`;
		}
		const environment = (b.environment ?? "").trim();
		if ([...environment].length > ENV_MAX)
			return `environment: at most ${ENV_MAX} characters`;
		if (b.toolRules.length > RULES_MAX)
			return `toolRules: at most ${RULES_MAX} rules`;
		const toolRules: Settings["toolRules"] = [];
		for (const [i, r] of b.toolRules.entries()) {
			const f = `toolRules[${i}]`;
			const target = r.target.trim();
			if (r.surface !== "mcp" && r.surface !== "oryn")
				return `${f}.surface: must be one of mcp, oryn`;
			if (!["allow", "ask", "deny", "floor"].includes(r.decision))
				return `${f}.decision: must be one of allow, ask, deny, floor`;
			if (!target) return `${f}.target: must not be empty`;
			if (r.surface === "mcp" && !/^[^/]+\/.+$/.test(target))
				return `${f}.target: must be <server>/<tool>`;
			if (r.surface === "oryn" && !Object.hasOwn(ORYN_OPS, target))
				return `${f}.target: "${target}" is not an oryn operation the gate reviews`;
			if (toolRules.some((o) => o.surface === r.surface && o.target === target))
				return `${f}.target: duplicate rule for ${r.surface} "${target}"`;
			toolRules.push({ surface: r.surface, target, decision: r.decision });
		}
		if (b.allowInstructions.length > LIST_MAX)
			return `allowInstructions: at most ${LIST_MAX} items`;
		const now = Date.now();
		const allowInstructions: Settings["allowInstructions"] = [];
		for (const [i, a] of b.allowInstructions.entries()) {
			const f = `allowInstructions[${i}]`;
			const text = (a.text ?? "").trim();
			if (!text) return `${f}.text: must not be empty`;
			if ([...text].length > ITEM_MAX)
				return `${f}.text: at most ${ITEM_MAX} characters`;
			if ((a.expiresAt ?? 0) < 0) return `${f}.expiresAt: must not be negative`;
			const scheduleId = a.scheduleId?.trim() || undefined;
			if (
				allowInstructions.some(
					(o) => o.text === text && o.scheduleId === scheduleId,
				)
			)
				continue;
			allowInstructions.push({
				text,
				createdAt: a.createdAt > 0 ? a.createdAt : now,
				...(scheduleId ? { scheduleId } : {}),
				...(a.expiresAt ? { expiresAt: a.expiresAt } : {}),
			});
		}
		return {
			mode: b.mode,
			toolRules,
			untrustedServers,
			quotaHourly: b.quotaHourly,
			quotaNewRecipientsDaily: b.quotaNewRecipientsDaily,
			totalQuotaHourly: b.totalQuotaHourly,
			totalQuotaNewRecipientsDaily: b.totalQuotaNewRecipientsDaily,
			quotaPerMessage: b.quotaPerMessage,
			bulkDeleteThreshold: b.bulkDeleteThreshold,
			identities,
			environment,
			allowInstructions,
			blockInstructions,
		};
	}

	private listReviews(url: URL): Response {
		const q = url.searchParams;
		const rawLimit = q.get("limit");
		const limit = rawLimit === null ? REVIEWS_DEFAULT : Number(rawLimit);
		if (!Number.isInteger(limit) || limit < 1 || limit > REVIEWS_MAX)
			return invalid(`limit: must be 1..${REVIEWS_MAX}`);
		const surface = q.get("surface");
		const outcome = q.get("outcome");
		const thread = q.get("threadId");
		const cursor = q.get("cursor");
		let rows = this.reviews.filter(
			(r) =>
				(!surface || r.surface === surface) &&
				(!outcome || r.outcome === outcome) &&
				(!thread || r.threadId === thread),
		);
		if (cursor) {
			const at = rows.findIndex((r) => `${r.createdAt}:${r.id}` === cursor);
			if (at < 0) return invalid("cursor: invalid");
			rows = rows.slice(at + 1);
		}
		const page = rows.slice(0, limit);
		const last = page.at(-1);
		return json({
			items: page,
			...(rows.length > limit && last
				? { nextCursor: `${last.createdAt}:${last.id}` }
				: {}),
		} satisfies Schemas["AssistantGateReviewPage"]);
	}

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		if (p === "assistant/gate") {
			if (m === "GET") return json(this.view());
			if (m !== "PUT" && m !== "PATCH") return null;
			const body = await req.json();
			const next = this.normalize(
				m === "PUT" ? body : mergePatch(this.settings, body),
			);
			if (typeof next === "string") return invalid(next);
			this.settings = next;
			this.deps.changed();
			return json(this.view());
		}
		if (m !== "GET") return null;
		if (p === "assistant/gate/tools") return json(this.toolList());
		if (p === "assistant/gate/stats") return json(statsFixture(Date.now()));
		if (p === "assistant/gate/reviews")
			return this.listReviews(new URL(req.url, "http://x"));
		return null;
	}
}
