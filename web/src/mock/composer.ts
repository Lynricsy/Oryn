/**
 * mock 的输入框常用语与习惯（M47，与控制面同形）：`GET / PUT composer/settings`、`GET / POST composer/phrases`、
 * `PATCH / DELETE composer/phrases/{id}`、`PUT composer/phrases/order`、`GET composer/suggestions?threadId=`、
 * `POST composer/shown | feedback`、`DELETE composer/habits`。
 * - 常用语：账号级，≤ 50 条、每条 1–120 字；按归一化键（`composerKey`，同服务端）去重 → 409 `phrase_exists`，已满 → 409 `phrase_limit`。
 * - 习惯分组同服务端：助手对话按 Bot（没有 `botId` 的是主 Bot）、工作线程按项目（没有项目为 `owner`）、Space 为 `owner`，
 *   其它种类不学也不给习惯（不带 `scope`）。主人发消息时经 `learn` 增量学习（同口径的简化过滤）。
 * - 排序只按 `count × (0.35 + 0.5^(Δt / 21 天))` + 接受 × 1.5 − min(忽略, 4) × 0.6，被忽略 ≥ 4 次且从没接受的淘汰；
 *   出现不到 3 次的（同服务端 `MinHabitCount`）照样计数、不给出。
 * - 常用语、设置变了或习惯被清空时推 `composer.changed`；`shown` / `feedback` 只记账。
 * - 夹具：三条常用语；主 Bot 与主线程项目各有几条习惯（截图用）。
 */
import type { Schemas, Thread } from "../api/client";
import { composerKey, isAssistantOffer } from "../lib/composer-suggestions";
import { M44_IDS } from "./fixtures";

type Json = Record<string, unknown>;
type Phrase = Schemas["ComposerPhrase"];
type Settings = Schemas["ComposerSettings"];

const MAX_PHRASES = 50;
const MAX_CHARS = 120;
const MAX_SUGGESTIONS = 20;
const MIN_HABIT_COUNT = 3;
const DAY_MS = 86_400_000;

interface Habit {
	text: string;
	count: number;
	lastSeen: number;
	shown: number;
	taps: number;
	ignores: number;
}

export interface ComposerDeps {
	threads: Map<string, Thread>;
	broadcast(msg: Json): void;
	now?: () => number;
}

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "content-type": "application/json" },
	});
}

const fail = (status: number, code: string, message: string) =>
	json({ code, message }, status);

const noContent = () => new Response(null, { status: 204 });

function bigrams(key: string): Set<string> {
	const rs = [...key.replace(/\s+/g, "")];
	if (rs.length < 2) return new Set(rs);
	const out = new Set<string>();
	for (let i = 0; i + 1 < rs.length; i++) out.add(`${rs[i]}${rs[i + 1]}`);
	return out;
}

/** 两段文字归一化键的字符二元组 Dice 系数（同服务端 `Similarity`）。 */
function similarity(a: string, b: string): number {
	const ka = composerKey(a);
	const kb = composerKey(b);
	if (!ka || !kb) return 0;
	if (ka === kb) return 1;
	const A = bigrams(ka);
	const B = bigrams(kb);
	let both = 0;
	for (const g of A) if (B.has(g)) both++;
	return (2 * both) / (A.size + B.size);
}

export class MockComposer {
	private settings: Settings = { learning: true, phrases: true };
	private phrases: Phrase[] = [];
	/** scope → 归一化键 → 习惯 */
	private readonly habits = new Map<string, Map<string, Habit>>();
	private seq = 0;
	private readonly deps: ComposerDeps;

	constructor(deps: ComposerDeps) {
		this.deps = deps;
		const now = this.now();
		for (const text of ["继续", "先跑一下测试", "总结一下改了什么"])
			this.phrases.push(this.newPhrase(text, now));
		const seed = (scope: string, rows: [string, number, number][]) => {
			for (const [text, count, daysAgo] of rows)
				this.habitsOf(scope).set(composerKey(text), {
					text,
					count,
					lastSeen: now - daysAgo * DAY_MS,
					shown: 0,
					taps: 0,
					ignores: 0,
				});
		};
		seed(`bot:${M44_IDS.primary}`, [
			["今天有什么要我看的？", 6, 1],
			["帮我把这周的进展整理成周报", 4, 3],
			["好的，按这个来", 3, 0],
		]);
		seed("project:prj_01JCZ0000000000000000ORYN", [
			["跑一下 bun run check", 5, 0],
			["提交前再看一遍 diff", 3, 2],
		]);
		seed("owner", [["看看日志里有没有报错", 3, 5]]);
	}

	private now(): number {
		return this.deps.now?.() ?? Date.now();
	}

	private newPhrase(text: string, now: number): Phrase {
		this.seq++;
		return {
			id: `phr_mock${String(this.seq).padStart(4, "0")}`,
			text,
			position: this.phrases.length,
			createdAt: now,
			updatedAt: now,
		};
	}

	private habitsOf(scope: string): Map<string, Habit> {
		let m = this.habits.get(scope);
		if (!m) {
			m = new Map();
			this.habits.set(scope, m);
		}
		return m;
	}

	private changed() {
		this.deps.broadcast({ type: "composer.changed" });
	}

	/** 线程的习惯分组（同服务端 `ScopeOf`）；不学的为 undefined，线程不存在为 null。 */
	private scopeOf(threadId: string): string | undefined | null {
		const t = this.deps.threads.get(threadId);
		if (!t) return null;
		switch (t.kind ?? "work") {
			case "assistant":
				return `bot:${t.botId ?? M44_IDS.primary}`;
			case "work":
				return t.projectId ? `project:${t.projectId}` : "owner";
			case "space":
				return "owner";
			default:
				return undefined;
		}
	}

	private rank(h: Habit, now: number): number {
		const decay = 0.5 ** ((now - h.lastSeen) / (21 * DAY_MS));
		return (
			h.count * (0.35 + decay) + h.taps * 1.5 - Math.min(h.ignores, 4) * 0.6
		);
	}

	/** 主人发出一条消息：能学就记进它的分组（简化过滤：去引用块、≤ 120 字、非代发、非助手口吻），并结算待结算的展示。 */
	learn(threadId: string, message: string): void {
		if (!this.settings.learning) return;
		const scope = this.scopeOf(threadId);
		if (!scope) return;
		const text = message.trim().split(/\s+/).join(" ");
		if (
			!text ||
			[...text].length > MAX_CHARS ||
			text.startsWith("[Oryn ") ||
			/^\s{0,3}>/m.test(message) ||
			/\b(?:issue|pr):\/\//i.test(text) ||
			text.includes("<oryn-") ||
			isAssistantOffer(text)
		)
			return;
		const key = composerKey(text);
		if (!key) return;
		const m = this.habitsOf(scope);
		const h = m.get(key);
		if (h) {
			h.count++;
			h.lastSeen = this.now();
			h.text = text;
		} else
			m.set(key, {
				text,
				count: 1,
				lastSeen: this.now(),
				shown: 0,
				taps: 0,
				ignores: 0,
			});
	}

	private settle(scope: string, accepted: string, shown: string[]): void {
		const m = this.habitsOf(scope);
		let tapped = false;
		for (const s of shown) {
			const h = m.get(composerKey(s));
			if (!tapped && similarity(accepted, s) >= 0.85) {
				tapped = true;
				if (h) h.taps++;
				continue;
			}
			if (h) h.ignores++;
		}
	}

	private cleanText(raw: unknown): string | Response {
		const text = typeof raw === "string" ? raw.trim() : "";
		if (!text) return fail(400, "invalid_request", "常用语不能为空");
		const n = [...text].length;
		if (n > MAX_CHARS)
			return fail(
				400,
				"invalid_request",
				`常用语最长 ${MAX_CHARS} 个字符（现为 ${n}）`,
			);
		if (!composerKey(text))
			return fail(400, "invalid_request", "常用语不能只有标点");
		return text;
	}

	private duplicate(text: string, self?: string): boolean {
		const k = composerKey(text);
		return this.phrases.some((p) => p.id !== self && composerKey(p.text) === k);
	}

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		if (!p.startsWith("composer/")) return null;
		const body = async (): Promise<Json> => {
			try {
				return (await req.json()) as Json;
			} catch {
				return {};
			}
		};
		const rest = p.slice("composer/".length);
		if (rest === "settings") {
			if (m === "GET") return json(this.settings);
			if (m !== "PUT") return null;
			const b = await body();
			if (typeof b.learning !== "boolean" || typeof b.phrases !== "boolean")
				return fail(400, "invalid_request", "learning 与 phrases 必填");
			this.settings = { learning: b.learning, phrases: b.phrases };
			this.changed();
			return json(this.settings);
		}
		if (rest === "phrases") {
			if (m === "GET") return json({ phrases: this.phrases });
			if (m !== "POST") return null;
			const text = this.cleanText((await body()).text);
			if (text instanceof Response) return text;
			if (this.phrases.length >= MAX_PHRASES)
				return fail(409, "phrase_limit", `常用语最多 ${MAX_PHRASES} 条`);
			if (this.duplicate(text))
				return fail(409, "phrase_exists", "已有相同的常用语");
			const now = this.now();
			const phrase = {
				...this.newPhrase(text, now),
				position: (this.phrases.at(-1)?.position ?? -1) + 1,
			};
			this.phrases.push(phrase);
			this.changed();
			return json(phrase, 201);
		}
		if (rest === "phrases/order") {
			if (m !== "PUT") return null;
			const ids = (await body()).ids;
			const all = new Set(this.phrases.map((x) => x.id));
			if (
				!Array.isArray(ids) ||
				ids.length !== all.size ||
				new Set(ids).size !== ids.length ||
				!ids.every((id) => typeof id === "string" && all.has(id))
			)
				return fail(400, "invalid_request", "ids 须恰好是全部常用语的 id");
			const now = this.now();
			const byId = new Map(this.phrases.map((x) => [x.id, x]));
			this.phrases = (ids as string[]).map((id, i) => ({
				...(byId.get(id) as Phrase),
				position: i,
				updatedAt: now,
			}));
			this.changed();
			return json({ phrases: this.phrases });
		}
		const one = /^phrases\/([^/]+)$/.exec(rest);
		if (one) {
			const id = decodeURIComponent(one[1] ?? "");
			const i = this.phrases.findIndex((x) => x.id === id);
			if (m === "DELETE") {
				if (i < 0) return fail(404, "not_found", "常用语不存在");
				this.phrases.splice(i, 1);
				this.changed();
				return noContent();
			}
			if (m !== "PATCH") return null;
			const text = this.cleanText((await body()).text);
			if (text instanceof Response) return text;
			if (this.duplicate(text, id))
				return fail(409, "phrase_exists", "已有相同的常用语");
			const cur = this.phrases[i];
			if (!cur) return fail(404, "not_found", "常用语不存在");
			const next = { ...cur, text, updatedAt: this.now() };
			this.phrases[i] = next;
			this.changed();
			return json(next);
		}
		if (rest === "suggestions" && m === "GET") {
			const threadId =
				new URL(req.url, "http://x").searchParams.get("threadId") ?? "";
			let scope: string | undefined;
			if (threadId) {
				const s = this.scopeOf(threadId);
				if (s === null) return fail(404, "not_found", "线程不存在");
				scope = s;
			}
			const phrases = this.settings.phrases
				? this.phrases.map((x) => x.text)
				: [];
			const out: Schemas["ComposerSuggestions"] = { phrases, habits: [] };
			if (scope) out.scope = scope;
			if (!scope || !this.settings.learning) return json(out);
			const now = this.now();
			const phraseKeys = new Set(phrases.map(composerKey));
			out.habits = [...this.habitsOf(scope).entries()]
				.filter(
					([k, h]) =>
						!phraseKeys.has(k) &&
						h.count >= MIN_HABIT_COUNT &&
						!(h.ignores >= 4 && h.taps === 0) &&
						now - h.lastSeen < 90 * DAY_MS,
				)
				.map(([, h]) => ({
					text: h.text,
					score: Math.round(this.rank(h, now) * 1000) / 1000,
				}))
				.sort((a, b) => b.score - a.score)
				.slice(0, MAX_SUGGESTIONS);
			return json(out);
		}
		if ((rest === "shown" || rest === "feedback") && m === "POST") {
			const b = await body();
			const threadId = typeof b.threadId === "string" ? b.threadId : "";
			if (!threadId) return fail(400, "invalid_request", "threadId 必填");
			const scope = this.scopeOf(threadId);
			if (scope === null) return fail(404, "not_found", "线程不存在");
			const shown = Array.isArray(b.shown)
				? b.shown.filter((s): s is string => typeof s === "string")
				: [];
			if (!scope || !this.settings.learning) return noContent();
			if (rest === "shown") {
				for (const s of shown) {
					const h = this.habitsOf(scope).get(composerKey(s));
					if (h) h.shown++;
				}
				return noContent();
			}
			if (typeof b.accepted !== "string" || !b.accepted.trim())
				return fail(400, "invalid_request", "accepted 必填");
			this.settle(scope, b.accepted, shown);
			return noContent();
		}
		if (rest === "habits" && m === "DELETE") {
			this.habits.clear();
			this.changed();
			return noContent();
		}
		return null;
	}
}
