/**
 * mock 后端的事项（M49 C3，与 orynd `internal/api/workitems.go` + `coord/workitem_view.go` 同形）：
 * - `GET work-items?botId=&status=open|closed|all&limit=&cursor=`（按编号从大到小，`nextCursor` 为本页最后一个编号）、
 *   `POST work-items`（201）、`GET work-items/{ref}`（编号或 `wit_` id）、`PATCH work-items/{ref}`、
 *   `GET work-items/{ref}/events?after=&limit=`、`POST work-items/{ref}/comments`（201）。
 * - 规则同服务端：`expectedVersion` 不符 → 409 `item_changed`；waiting 必须带单行、200 字以内的 `note`；`canceled` 与 `force`
 *   必须带 `reason`；关到 done / canceled 时还有未完成的工作（open / draft / 没读到的 PR、还活着的线程、启用的定时）→ 409
 *   `item_has_open_work`（错误体只有 code 与 message，同服务端），除非 `force`。
 * - 读取时现算：线程链接按线程表映射状态（working / needs_you / failed / completed / delivered / stopped / missing）；
 *   PR 先查线程上的 `pulls`，再查本模块的 PR 缓存夹具，都没有就是 `unread`；线程上的 PR 作为派生链接（`derived` + `viaThreadId`）；
 *   卡片按 pendingUi 里是否还挂着（`pending` / `missing`）；定时按启用与否。`needsYou` = 有待答的卡或在等作答的线程。
 * - 写入后 `deps.changed(botId)` 推 `work_items.changed`。
 * - 夹具（{@link M49_ITEM_IDS}）：主 Bot 在做 7 条（含等你的卡、等你的线程、CI 失败的 PR、没读到的 PR、出错的线程、
 *   4 天没动静）、计划 2 条、已关闭 3 条；研究员在做 1 条（带外链与它派出的线程）、计划 1 条、完成 1 条。
 */
import type { Schemas, Thread } from "../api/client";
import { isNerdGlyph } from "../lib/title";
import { ENV_THREADS, M9_IDS, M44_IDS, MAIN_THREAD } from "./fixtures";

type Json = Record<string, unknown>;
type Item = Schemas["WorkItem"];
type Status = Schemas["WorkItemStatus"];
type LinkKind = Schemas["WorkItemLinkKind"];
type LinkView = Schemas["WorkItemLinkView"];
type ItemEvent = Schemas["WorkItemEvent"];
type OpenWork = Schemas["WorkItemOpenWork"];

const PRIMARY = M44_IDS.primary;
const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

const MAX_TITLE = 200;
const MAX_WAIT_NOTE = 200;
const LINK_KINDS: Record<LinkKind, true> = {
	thread: true,
	pr: true,
	url: true,
	file: true,
	todo: true,
	schedule: true,
	card: true,
};

export const M49_ITEM_IDS = {
	/** 主 Bot「发布 v2.3」：等你的确认卡 + CI 失败的 PR + 在跑的线程（关闭会被守卫拦下） */
	release: 12,
	/** 主 Bot「Docker 重连」：waiting，链接的线程在等你作答 */
	docker: 14,
	/** 主 Bot「nightly 稳定性」：4 天没动静 */
	nightly: 9,
	/** 研究员「RAG 评测方法综述」 */
	rag: 11,
	/** 主线转录里 Bot 用 item_add 建的那条 */
	added: 21,
} as const;

/** 等你的确认卡（`mock/attention.ts` 的 `M48_ATTENTION_IDS.confirm`，挂在主 Bot 的闲聊上）。 */
const PENDING_CARD = "cfm_01JDM48CONFIRM0000000001";

/** 线程上没有、但 Oryn 读到过的 PR（github_pulls 缓存）。 */
const PR_CACHE: Record<
	string,
	Pick<LinkView, "title" | "url" | "checks"> & {
		state: "open" | "draft" | "merged" | "closed";
	}
> = {
	"oryn-demo/webapp#141": {
		state: "open",
		title: "发布 v2.3：版本号与迁移脚本",
		url: "https://github.com/oryn-demo/webapp/pull/141",
		checks: "failure",
	},
};

export interface WorkItemsDeps {
	threads: ReadonlyMap<string, Thread>;
	/** 线程 id → 挂着的待答请求（确认卡 id 即请求 id） */
	pendingUi: ReadonlyMap<string, Json[]>;
	schedules(): Schemas["Schedule"][];
	/** 某个 Bot 的状态（不存在 → undefined） */
	botState(id: string): "ok" | "archived" | undefined;
	/** 某个 Bot 的事项变了：推送 WS `work_items.changed` */
	changed(botId: string): void;
	now?: () => number;
}

/** 存的部分（链接视图、openWork、needsYou 读取时现算）。 */
interface Stored
	extends Omit<Item, "links" | "openWork" | "needsYou" | "waitingOn"> {
	links: { kind: LinkKind; ref: string; addedEvent: number }[];
}

function json(body: unknown, status = 200): Response {
	return Response.json(body, { status });
}

function error(status: number, code: string, message: string): Response {
	return json({ code, message }, status);
}

function str(v: unknown): string {
	return typeof v === "string" ? v : "";
}

const closedStatus = (s: Status) => s === "done" || s === "canceled";

export class MockWorkItems {
	private readonly deps: WorkItemsDeps;
	private readonly items: Stored[] = [];
	private readonly events: ItemEvent[] = [];
	private nextNumber = 1;
	private nextEvent = 1;
	private nextAction = 1;

	constructor(deps: WorkItemsDeps) {
		this.deps = deps;
		this.seed();
	}

	private now(): number {
		return this.deps.now?.() ?? Date.now();
	}

	// ---- 读取时现算 ----

	private threadState(id: string): LinkView["state"] {
		const t = this.deps.threads.get(id);
		if (!t) return "missing";
		if (t.archivedAt) return "stopped";
		if (t.shippedAt) return "delivered";
		switch (t.state) {
			case "working":
			case "provisioning":
				return "working";
			case "awaiting_input":
				return "needs_you";
			case "error":
				return "failed";
			default:
				return "completed";
		}
	}

	private cardPending(id: string): boolean {
		for (const reqs of this.deps.pendingUi.values())
			if (reqs.some((r) => r.id === id)) return true;
		return false;
	}

	/** 显式的 `owner/repo#n`：线程上的 PR → PR 缓存 → 没读到。 */
	private prView(ref: string): Omit<LinkView, "kind" | "ref" | "addedEvent"> {
		const m = /^([\w.-]+\/[\w.-]+)#(\d+)$/.exec(ref);
		if (m)
			for (const t of this.deps.threads.values())
				for (const p of t.pulls ?? [])
					if (p.repo === m[1] && p.number === Number(m[2]))
						return {
							state: p.state === "open" && p.draft ? "draft" : p.state,
							title: p.title,
							url: p.url,
							...(p.checks ? { checks: p.checks } : {}),
							checkedAt: this.now() - 6 * MIN,
						};
		const c = PR_CACHE[ref];
		if (c) return { ...c, checkedAt: this.now() - 12 * MIN };
		return { state: "unread" };
	}

	private view(s: Stored): Item {
		const links: LinkView[] = [];
		const seenPr = new Set<string>();
		for (const l of s.links) {
			const base = { kind: l.kind, ref: l.ref, addedEvent: l.addedEvent };
			if (l.kind === "thread") {
				const t = this.deps.threads.get(l.ref);
				links.push({
					...base,
					state: this.threadState(l.ref),
					...(t ? { title: t.title } : {}),
				});
			} else if (l.kind === "pr") {
				seenPr.add(l.ref);
				links.push({ ...base, ...this.prView(l.ref) });
			} else if (l.kind === "card")
				links.push({
					...base,
					state: this.cardPending(l.ref) ? "pending" : "missing",
				});
			else if (l.kind === "schedule") {
				const sc = this.deps.schedules().find((x) => x.id === l.ref);
				links.push({
					...base,
					state: !sc ? "missing" : sc.enabled ? "enabled" : "paused",
					...(sc?.name ? { title: sc.name } : {}),
				});
			} else links.push({ ...base, state: "none" });
		}
		// 经关联线程现查出来的 PR
		for (const l of s.links) {
			if (l.kind !== "thread") continue;
			for (const p of this.deps.threads.get(l.ref)?.pulls ?? []) {
				const ref = `${p.repo}#${p.number}`;
				if (seenPr.has(ref)) continue;
				seenPr.add(ref);
				links.push({
					kind: "pr",
					ref,
					addedEvent: 0,
					state: p.state === "open" && p.draft ? "draft" : p.state,
					title: p.title,
					url: p.url,
					...(p.checks ? { checks: p.checks } : {}),
					checkedAt: this.now() - 6 * MIN,
					derived: true,
					viaThreadId: l.ref,
				});
			}
		}
		const openWork: OpenWork[] = [];
		const waitingOn: Item["waitingOn"] = [];
		for (const v of links) {
			if (
				v.kind === "pr" &&
				(v.state === "open" || v.state === "draft" || v.state === "unread")
			)
				openWork.push({ kind: "pr", ref: v.ref, state: v.state });
			if (
				v.kind === "thread" &&
				(v.state === "working" || v.state === "needs_you")
			)
				openWork.push({ kind: "thread", ref: v.ref, state: v.state });
			if (v.kind === "schedule" && v.state === "enabled")
				openWork.push({ kind: "schedule", ref: v.ref, state: v.state });
			if (v.kind === "card" && v.state === "pending")
				waitingOn.push({ kind: "card", id: v.ref });
			if (v.kind === "thread" && v.state === "needs_you")
				waitingOn.push({ kind: "thread", id: v.ref });
		}
		return {
			...s,
			links,
			openWork,
			needsYou: waitingOn.length > 0,
			waitingOn,
		};
	}

	// ---- 写入 ----

	/** 内嵌引用 `oryn://item/<n>` 的解析（`refs/resolve`） */
	refInfo(n: number): { title: string; status: string } | undefined {
		return this.find(String(n));
	}

	private find(ref: string): Stored | undefined {
		return /^\d+$/.test(ref)
			? this.items.find((it) => it.number === Number(ref))
			: this.items.find((it) => it.id === ref);
	}

	private event(
		s: Stored,
		action: number,
		kind: ItemEvent["kind"],
		data: Json,
		actor: { kind: ItemEvent["actorKind"]; at?: number } = { kind: "owner" },
	): ItemEvent {
		const e: ItemEvent = {
			id: this.nextEvent++,
			itemId: s.id,
			kind,
			actorKind: actor.kind,
			...(actor.kind === "bot" ? { actorBotId: s.botId } : {}),
			data,
			action,
			createdAt: actor.at ?? this.now(),
		};
		this.events.push(e);
		s.lastEventId = e.id;
		if (actor.kind !== "owner") s.othersLastEventId = e.id;
		s.lastActivityAt = e.createdAt;
		s.updatedAt = e.createdAt;
		return e;
	}

	private add(input: {
		botId: string;
		title: string;
		icon?: string;
		description?: string;
		doneMeans?: string;
		status?: Status;
		waitNote?: string;
		closeNote?: string;
		links?: { kind: LinkKind; ref: string }[];
		by?: "bot" | "owner";
		at?: number;
		number?: number;
	}): Stored {
		const at = input.at ?? this.now();
		const number = input.number ?? this.nextNumber;
		this.nextNumber = Math.max(this.nextNumber, number + 1);
		const by = input.by ?? "owner";
		const s: Stored = {
			id: `wit_01JDM49ITEM${String(number).padStart(14, "0")}`,
			number,
			botId: input.botId,
			title: input.title,
			icon: input.icon ?? "",
			description: input.description ?? "",
			doneMeans: input.doneMeans ?? "",
			status: input.status ?? "working",
			...(input.waitNote ? { waitNote: input.waitNote } : {}),
			...(input.closeNote ? { closeNote: input.closeNote } : {}),
			version: 1,
			lastEventId: 0,
			othersLastEventId: 0,
			createdBy: by,
			createdAt: at,
			updatedAt: at,
			lastActivityAt: at,
			...(closedStatus(input.status ?? "working") ? { closedAt: at } : {}),
			links: [],
		};
		this.items.push(s);
		const action = this.nextAction++;
		this.event(s, action, "made", { title: s.title }, { kind: by, at });
		for (const l of input.links ?? []) {
			const e = this.event(s, action, "linked", { ...l }, { kind: by, at });
			s.links.push({ ...l, addedEvent: e.id });
		}
		return s;
	}

	/** 夹具（见文件头）。 */
	private seed() {
		const now = this.now();
		const bot = { by: "bot" as const };
		// 已关闭的（编号小）
		this.add({
			...bot,
			number: 2,
			botId: PRIMARY,
			title: "侧栏按定时折叠运行线程",
			doneMeans: "同一定时的运行线程在侧栏折成一行，计数不含已归档的",
			status: "done",
			at: now - 6 * DAY,
		});
		this.add({
			...bot,
			number: 5,
			botId: PRIMARY,
			title: "补 M9 截图矩阵",
			status: "done",
			links: [{ kind: "thread", ref: M9_IDS.spaceIdle }],
			at: now - 2 * DAY,
		});
		this.add({
			number: 7,
			botId: PRIMARY,
			title: "旧的重连方案",
			status: "canceled",
			closeNote: "换成 afterSeq 补拉了，旧方案不再需要",
			at: now - 3 * DAY,
		});
		this.add({
			...bot,
			number: 8,
			botId: M44_IDS.researcher,
			title: "arXiv 早报流程",
			doneMeans: "每天 8 点自动扫一遍，只挑评测方法相关的",
			status: "done",
			at: now - 5 * DAY,
		});
		// 在做的
		this.add({
			...bot,
			number: 9,
			botId: PRIMARY,
			title: "nightly 测试稳定性",
			doneMeans: "连续 7 天 nightly 全绿",
			links: [{ kind: "thread", ref: M9_IDS.run3 }],
			at: now - 4 * DAY - 2 * HOUR,
		});
		this.add({
			...bot,
			number: 11,
			botId: M44_IDS.researcher,
			title: "RAG 评测方法综述",
			doneMeans: "列出 5 篇评测方法论文，每篇一句结论和可复用的指标",
			links: [
				{ kind: "url", ref: "https://arxiv.org/abs/2411.01234" },
				{ kind: "thread", ref: "T-0193a1b2-0000-7000-8000-00000000a002" },
			],
			at: now - 3 * HOUR,
		});
		const release = this.add({
			...bot,
			number: 12,
			botId: PRIMARY,
			title: "发布 v2.3",
			icon: "\u{F0463}", // nf-md-rocket
			description:
				"把 v2.3 发出去：版本号、迁移脚本、发布说明。删旧 nightly 线程要你点确认。",
			doneMeans: "v2.3 打了 tag，发布说明发出去，staging 跑一晚没有新报错",
			links: [
				{ kind: "thread", ref: M9_IDS.spaceWorking },
				{ kind: "pr", ref: "oryn-demo/webapp#141" },
				{ kind: "card", ref: PENDING_CARD },
			],
			at: now - 2 * DAY,
		});
		this.event(
			release,
			this.nextAction++,
			"commented",
			{ text: "发布说明我看过了，changelog 再补一节迁移指南。" },
			{ kind: "owner", at: now - 5 * HOUR },
		);
		this.event(
			release,
			this.nextAction++,
			"commented",
			{
				text: "好，迁移指南写进 changelog 了；#141 的 CI 挂在迁移脚本的测试上，在修。",
			},
			{ kind: "bot", at: now - 25 * MIN },
		);
		this.add({
			...bot,
			number: 13,
			botId: M44_IDS.researcher,
			title: "向量库定价对比更新",
			doneMeans: "按 1000 万条 768 维重算三家的月费",
			status: "planned",
			at: now - 30 * HOUR,
		});
		const docker = this.add({
			...bot,
			number: 14,
			botId: PRIMARY,
			title: "Docker provider 冻结后 orbd 重连",
			icon: "\u{E7B0}", // nf-dev-docker
			doneMeans: "冻结再解冻后 30 秒内重连，线程不丢输出",
			links: [
				{ kind: "thread", ref: "T-0193a1b2-0000-7000-8000-00000000a004" },
			],
			at: now - DAY,
		});
		this.event(
			docker,
			this.nextAction++,
			"status",
			{ from: "working", to: "waiting", note: "等你在线程里选重连策略" },
			{ kind: "bot", at: now - 40 * MIN },
		);
		docker.status = "waiting";
		docker.waitNote = "等你在线程里选重连策略";
		docker.version = 2;
		this.add({
			...bot,
			number: 15,
			botId: PRIMARY,
			title: "WebSocket 重连与 afterSeq 补拉",
			doneMeans: "断线重连后不丢帧，补拉的条目不重复",
			links: [{ kind: "thread", ref: MAIN_THREAD }],
			at: now - 2 * HOUR,
		});
		this.add({
			...bot,
			number: 16,
			botId: PRIMARY,
			title: "同步上游 oh-my-pi",
			links: [{ kind: "thread", ref: ENV_THREADS.orbFailed }],
			at: now - 5 * HOUR,
		});
		const upstream = this.add({
			...bot,
			number: 17,
			botId: PRIMARY,
			title: "上游修复 omp 的会话恢复",
			doneMeans: "上游合并后升级内核，回归通过",
			links: [{ kind: "pr", ref: "can1357/oh-my-pi#2211" }],
			at: now - 26 * HOUR,
		});
		upstream.status = "waiting";
		upstream.waitNote = "等上游合并 can1357/oh-my-pi#2211";
		this.add({
			...bot,
			number: 18,
			botId: PRIMARY,
			title: "补全 CLI 的 shell 补全脚本",
			at: now - 7 * HOUR,
		});
		// 计划的
		this.add({
			...bot,
			number: 19,
			botId: PRIMARY,
			title: "整理 models.yml 密钥抽取规则",
			status: "planned",
			at: now - 20 * HOUR,
		});
		this.add({
			number: 20,
			botId: PRIMARY,
			title: "部署文档：1Panel 泛域名证书",
			doneMeans: "照着文档能从零配好泛域名证书",
			status: "planned",
			at: now - 3 * DAY,
		});
		// 主线转录里 Bot 用 item_add 建的那条（之后 item_update 进入等待）
		const added = this.add({
			...bot,
			number: 21,
			botId: PRIMARY,
			title: "发布前检查",
			doneMeans: "三个检查线程都交付，没有卡住的",
			links: [
				{ kind: "thread", ref: M9_IDS.spaceNeedsYou },
				{ kind: "thread", ref: M9_IDS.spaceIdle },
			],
			at: now - 50 * MIN,
		});
		added.status = "waiting";
		added.waitNote = "等你回答折叠计数要不要算已归档的运行";
	}

	// ---- HTTP ----

	async handle(
		req: Request,
		p: string,
		m: string,
		url: URL,
	): Promise<Response | null> {
		if (p === "work-items") {
			if (m === "GET") return this.list(url);
			if (m === "POST") return this.create(await body(req));
			return null;
		}
		const mm = /^work-items\/([^/]+)(\/events|\/comments)?$/.exec(p);
		if (!mm) return null;
		const s = this.find(decodeURIComponent(mm[1] ?? ""));
		if (!s) return error(404, "not_found", "work item not found");
		if (mm[2] === "/events" && m === "GET") {
			const after = Number(url.searchParams.get("after") ?? 0) || 0;
			const limit = Math.min(
				200,
				Number(url.searchParams.get("limit") ?? 100) || 100,
			);
			return json({
				events: this.events
					.filter((e) => e.itemId === s.id && e.id > after)
					.slice(0, limit),
			});
		}
		if (mm[2] === "/comments" && m === "POST") {
			const text = str((await body(req)).text).trim();
			if (!text) return error(400, "invalid_request", "text is required");
			this.event(s, this.nextAction++, "commented", { text });
			s.version += 1;
			this.deps.changed(s.botId);
			return json(this.view(s), 201);
		}
		if (mm[2]) return null;
		if (m === "GET") return json(this.view(s));
		if (m === "PATCH") return this.update(s, await body(req));
		return null;
	}

	private list(url: URL): Response {
		const botId = url.searchParams.get("botId") ?? "";
		const status = url.searchParams.get("status") ?? "open";
		const limit = Math.min(
			100,
			Math.max(1, Number(url.searchParams.get("limit") ?? 50) || 50),
		);
		const cursor = Number(url.searchParams.get("cursor") ?? 0) || 0;
		const rows = this.items
			.filter(
				(s) =>
					(!botId || s.botId === botId) &&
					(status === "all" ||
						(status === "closed") === closedStatus(s.status)) &&
					(!cursor || s.number < cursor),
			)
			.sort((a, b) => b.number - a.number);
		const page = rows.slice(0, limit);
		return json({
			items: page.map((s) => this.view(s)),
			...(rows.length > limit
				? { nextCursor: page[page.length - 1]?.number }
				: {}),
		});
	}

	private create(b: Json): Response {
		const botId = str(b.botId);
		if (!this.deps.botState(botId))
			return error(404, "not_found", `no bot "${botId}"`);
		const title = str(b.title).trim();
		if (!title || [...title].length > MAX_TITLE)
			return error(400, "invalid_request", "title is required (≤ 200)");
		const icon = str(b.icon).trim();
		if ([...icon].length !== 1 || !isNerdGlyph(icon))
			return error(
				400,
				"invalid_request",
				"icon must be a single Nerd Font glyph",
			);
		const status = str(b.status) || "working";
		if (status !== "planned" && status !== "working")
			return error(400, "invalid_request", "status must be planned or working");
		const links: { kind: LinkKind; ref: string }[] = [];
		for (const l of Array.isArray(b.links) ? (b.links as Json[]) : []) {
			const kind = str(l.kind) as LinkKind;
			if (!LINK_KINDS[kind] || !str(l.ref))
				return error(400, "invalid_request", "bad link");
			links.push({ kind, ref: str(l.ref) });
		}
		const s = this.add({
			botId,
			title,
			icon,
			description: str(b.description),
			doneMeans: str(b.doneMeans),
			status,
			links,
		});
		this.deps.changed(botId);
		return json(this.view(s), 201);
	}

	private update(s: Stored, b: Json): Response {
		if (b.expectedVersion !== s.version)
			return error(
				409,
				"item_changed",
				`item #${s.number} changed (now version ${s.version}); read it again before writing`,
			);
		const status = str(b.status) as Status | "";
		const note = str(b.note).trim();
		const reason = str(b.reason).trim();
		const force = b.force === true;
		if (
			status === "waiting" &&
			(!note || note.includes("\n") || [...note].length > MAX_WAIT_NOTE)
		)
			return error(
				400,
				"invalid_request",
				"waiting needs a single-line note (≤ 200)",
			);
		if ((status === "canceled" || force) && !reason)
			return error(400, "invalid_request", "canceled and force need a reason");
		if (b.title !== undefined && !str(b.title).trim())
			return error(400, "invalid_request", "title is required");
		if (status && closedStatus(status) && !closedStatus(s.status) && !force) {
			const open = this.view(s).openWork;
			if (open.length > 0)
				return error(
					409,
					"item_has_open_work",
					`item #${s.number} still has open work: ${open.map((w) => `${w.kind} ${w.ref} (${w.state})`).join(", ")}. Finish or unlink it first, or close with force and a reason`,
				);
		}
		const action = this.nextAction++;
		const fields: string[] = [];
		for (const f of ["title", "description", "doneMeans"] as const) {
			if (b[f] === undefined) continue;
			const v = f === "title" ? str(b[f]).trim() : str(b[f]);
			if (v === s[f]) continue;
			s[f] = v;
			fields.push(f);
		}
		if (fields.length > 0) this.event(s, action, "edited", { fields });
		if (status && (status !== s.status || status === "waiting")) {
			const from = s.status;
			s.status = status;
			if (status === "waiting") s.waitNote = note;
			else delete s.waitNote;
			if (closedStatus(status)) {
				s.closedAt = this.now();
				if (reason) s.closeNote = reason;
			} else {
				delete s.closedAt;
				delete s.closeNote;
			}
			this.event(s, action, "status", {
				from,
				to: status,
				...(note ? { note } : {}),
				...(reason ? { reason } : {}),
				...(force ? { force: true } : {}),
			});
		}
		s.version += 1;
		this.deps.changed(s.botId);
		return json(this.view(s));
	}
}

async function body(req: Request): Promise<Json> {
	try {
		const v: unknown = await req.json();
		return v && typeof v === "object" ? (v as Json) : {};
	} catch {
		return {};
	}
}
