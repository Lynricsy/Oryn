import type { components } from "../api/schema";

type S = components["schemas"];
type Thread = S["Thread"];
type Review = S["ThreadReview"];
type Check = S["ThreadCheck"];
type Step = S["ThreadReviewStep"];

type Host = {
	thread: (id: string) => Thread | undefined;
	upsert: (t: Thread) => void;
	/** 以自动身份带起一轮 */
	send: (id: string, text: string) => void;
	/** 挂一张等主人答的卡；撤回时不会返回 */
	ask: (id: string, req: Card) => Promise<Record<string, unknown>>;
	withdraw: (id: string, reqId: string) => void;
};

type Card = Record<string, unknown> & { id: string };

/** 提问卡上的选项（同 orynd）。 */
const CHOICES = {
	again: "再改一次",
	accept: "就这样收下",
	check: "再查一次",
	skip: "不查了",
} as const;

const MAX_BACKS = 2;

const FOUND: S["ThreadCheckItem"][] = [
	{
		title: "重连后少补一条",
		detail: "补拉从 lastSeq 之后开始，但 lastSeq 在写入之前就加了一。",
		path: "web/src/realtime/socket.ts",
		line: 214,
	},
	{
		title: "断网时一直转圈",
		detail: "超过 30 秒没连上也没有提示，看着像卡住了。",
		path: "web/src/realtime/status.tsx",
		line: 48,
	},
];

/**
 * 做完换人查（同 orynd `internal/crosscheck/review.go`）。第一遍要改两处，退回后通过；主人的话或重点里写「没谈拢」一直不过，
 * 「没查成」额度用完。
 */
export class MockReviews {
	private readonly steps = new Map<string, Step[]>();
	/** 以前几件事的检查，旧的在前 */
	private readonly past = new Map<string, Check[]>();
	private seq = 0;
	private readonly cards = new Map<string, string>();

	private readonly host: Host;
	private readonly checkMs: number;

	/** 正在跑的是交付：不算新的事，同控制面。 */
	readonly delivering = new Set<string>();

	constructor(host: Host, checkMs = 8_000) {
		this.host = host;
		this.checkMs = checkMs;
	}

	detail(id: string): S["ThreadReviewDetail"] {
		return {
			review: this.host.thread(id)?.review,
			steps: this.steps.get(id) ?? [],
		};
	}

	/** 做过的全部检查，新的在前。 */
	checks(id: string): Check[] {
		return [...(this.past.get(id) ?? []), ...this.checksNow(id)].reverse();
	}

	private checksNow(id: string): Check[] {
		return (this.steps.get(id) ?? []).flatMap((s) => s.check ?? []);
	}

	/** 下一件事从头算。 */
	private fresh(id: string) {
		this.past.set(id, [...(this.past.get(id) ?? []), ...this.checksNow(id)]);
		this.steps.set(id, []);
		this.patch(id, { backs: 0, items: 0 });
	}

	/** 开关或改由谁查；从没说过由谁查时返回 undefined（400）。 */
	settings(id: string, body: S["ThreadReviewSettings"]): Review | undefined {
		const t = this.host.thread(id);
		const old = t?.review;
		const model = body.model && `${body.model.provider}/${body.model.id}`;
		if (!t || !(body.role || model || old?.role || old?.model))
			return undefined;
		const named = body.role || model;
		const next: Review = {
			...(old ?? { state: "idle", backs: 0, items: 0, changedAt: Date.now() }),
			enabled: body.enabled,
			role: named ? body.role : old?.role,
			model: named ? model : old?.model,
			thinkingLevel: body.thinkingLevel ?? old?.thinkingLevel,
			focus: body.focus ?? old?.focus,
		};
		this.host.upsert({ ...t, review: next });
		if (body.enabled && !old?.enabled && t.state === "working") this.begin(id);
		return this.host.thread(id)?.review;
	}

	/** 做不了时返回 undefined（409）。 */
	act(id: string, body: S["ThreadReviewActionRequest"]): Review | undefined {
		const r = this.host.thread(id)?.review;
		switch (body.action) {
			case "check":
				if (this.host.thread(id)?.state !== "idle" || r?.state === "checking")
					return undefined;
				if (
					!this.settings(id, {
						enabled: true,
						role: body.role,
						model: body.model,
						thinkingLevel: body.thinkingLevel,
					})
				)
					return undefined;
				if (r?.state !== "asking" || r.reason === "rounds") this.fresh(id);
				this.check(id);
				break;
			case "again":
				if (r?.state !== "asking" || r.reason !== "rounds") return undefined;
				this.back(id, body.text);
				break;
			case "accept":
				if (r?.state !== "asking") return undefined;
				this.enter(id, "accepted");
				break;
			case "skip":
				if (r?.state === "working" || r?.state === "fixing")
					this.patch(id, { enabled: false });
				else if (r?.state === "checking" || r?.state === "asking")
					this.drop(id, "skipped");
				else return undefined;
				break;
			case "stop":
				if (r?.state !== "checking") return undefined;
				this.drop(id, "stopped");
		}
		return this.host.thread(id)?.review;
	}

	/** 线程状态变了：开工、做完、断了。 */
	changed(prev: string | undefined, t: Thread) {
		if (this.delivering.has(t.id)) {
			if (t.state === "idle") this.delivering.delete(t.id);
			return;
		}
		const r = t.review;
		if (!r || prev === t.state) return;
		if (t.state === "working") {
			if (r.state === "checking") {
				this.closeCheck(t.id, { state: "canceled" });
				this.enter(t.id, "working", { backs: 0, items: 0 });
			} else if (r.enabled && r.state !== "fixing") this.begin(t.id);
			return;
		}
		if (r.state !== "working" && r.state !== "fixing") return;
		if (t.state === "error") {
			this.closeWork(t.id, "broke");
			this.enter(t.id, "asking", { reason: "broke" });
		} else if (t.state === "idle") {
			this.closeWork(t.id, "done");
			if (r.enabled) this.check(t.id);
			else this.enter(t.id, "skipped");
		}
	}

	private begin(id: string) {
		this.fresh(id);
		this.enter(id, "working");
	}

	private patch(id: string, p: Partial<Review>) {
		const t = this.host.thread(id);
		if (t?.review) this.host.upsert({ ...t, review: { ...t.review, ...p } });
	}

	private enter(id: string, state: Review["state"], p: Partial<Review> = {}) {
		const card = this.cards.get(id);
		if (card) {
			this.cards.delete(id);
			this.host.withdraw(id, card);
		}
		if (state === "working" || state === "fixing")
			this.push(id, { kind: "work", at: Date.now(), costUsd: 0 });
		this.patch(id, {
			reason: undefined,
			detail: undefined,
			...p,
			state,
			changedAt: Date.now(),
		});
		if (state === "asking" && p.reason !== "broke") void this.ask(id);
	}

	private async ask(id: string) {
		const r = this.host.thread(id)?.review;
		if (!r) return;
		const rounds = r.reason === "rounds";
		const items = this.steps.get(id)?.findLast((s) => s.check)?.check
			?.verdict?.items;
		const card: Card = {
			type: "extension_ui_request",
			id: `rvw_${++this.seq}`,
			method: "ask",
			questions: [
				{
					id: "review",
					question: rounds
						? `${items?.[0]?.title}，查了 ${r.backs + 1} 遍还没谈拢`
						: "额度用完了，没查成",
					options: (rounds
						? (["again", "accept"] as const)
						: (["check", "skip"] as const)
					).map((k) => ({ label: CHOICES[k] })),
				},
			],
			oryn: { action: "review", reason: r.reason },
		};
		this.cards.set(id, card.id);
		const res = await this.host.ask(id, card);
		this.cards.delete(id);
		const answers = res.answers as
			| { selectedOptions: string[]; customInput?: string }[]
			| undefined;
		const text = answers?.[0]?.customInput;
		const picked = (Object.keys(CHOICES) as (keyof typeof CHOICES)[]).find(
			(k) => answers?.[0]?.selectedOptions.includes(CHOICES[k]),
		);
		const action = text
			? rounds
				? "again"
				: "check"
			: (picked ?? (rounds ? "accept" : "skip"));
		this.act(id, { action, text });
	}

	private push(id: string, step: Step) {
		this.steps.set(id, [...(this.steps.get(id) ?? []), step]);
	}

	private replaceLast(id: string, fn: (s: Step) => Step) {
		const all = this.steps.get(id) ?? [];
		const last = all.at(-1);
		if (last) this.steps.set(id, [...all.slice(0, -1), fn(last)]);
	}

	private closeWork(id: string, how: Step["how"]) {
		this.replaceLast(id, (s) =>
			s.kind === "work" && !s.end
				? {
						...s,
						end: Date.now(),
						how,
						costUsd: 0.62,
						model: "anthropic/claude-sonnet-5",
					}
				: s,
		);
	}

	private closeCheck(id: string, p: Partial<Check>) {
		this.replaceLast(id, (s) => {
			if (!s.check || s.end) return s;
			const end = Date.now();
			const costUsd = p.state === "canceled" ? 0.05 : 0.21;
			return {
				...s,
				end,
				costUsd,
				check: { ...s.check, ...p, finishedAt: end, costUsd },
			};
		});
	}

	private drop(id: string, state: "skipped" | "stopped") {
		this.closeCheck(id, { state: "canceled" });
		this.enter(id, state);
	}

	private check(id: string) {
		const r = this.host.thread(id)?.review;
		if (!r) return;
		const checkId = `chk_mock${++this.seq}`;
		const at = Date.now();
		this.push(id, {
			kind: "check",
			at,
			costUsd: 0,
			check: {
				id: checkId,
				threadId: id,
				cycle: this.past.get(id)?.length ?? 0,
				state: "running",
				costUsd: 0,
				createdAt: at,
				readyAt: at,
				role: r.role,
				model: r.model,
				focus: r.focus,
			},
		});
		this.enter(id, "checking");
		setTimeout(() => this.verdict(id, checkId), this.checkMs);
	}

	private verdict(id: string, checkId: string) {
		const t = this.host.thread(id);
		const last = this.steps.get(id)?.at(-1);
		if (!t?.review || last?.check?.id !== checkId || last.end) return;
		const says = `${t.title} ${t.review.focus ?? ""}`;
		if (says.includes("没查成")) {
			const detail = "You exceeded your current quota";
			this.closeCheck(id, { state: "failed", reason: "quota", detail });
			this.enter(id, "asking", { reason: "quota", detail });
			return;
		}
		const stubborn = says.includes("没谈拢");
		if (t.review.backs > 0 && !stubborn) {
			this.closeCheck(id, {
				state: "passed",
				verdict: {
					pass: true,
					summary: "上次说的都改好了",
					checked: ["重跑了 12 个相关测试"],
					items: [],
				},
			});
			this.enter(id, "passed", { items: 0 });
			return;
		}
		const items =
			t.review.backs === 0
				? FOUND
				: FOUND.slice(0, 1).map((it) => ({ ...it, again: 1 }));
		this.closeCheck(id, {
			state: "changes",
			verdict: {
				pass: false,
				summary: "断线重连时会丢一条消息",
				checked: ["看了全部改动", "断网重连试了 3 次"],
				items,
			},
		});
		this.patch(id, { items: items.length });
		if (t.review.backs < MAX_BACKS) this.back(id);
		else this.enter(id, "asking", { reason: "rounds" });
	}

	/** 退回去改；正文格式同 `internal/crosscheck` 的 backMessage。 */
	private back(id: string, say?: string) {
		const r = this.host.thread(id)?.review;
		const check = this.steps
			.get(id)
			?.filter((s) => s.check)
			.at(-1)?.check;
		if (!r || !check) return;
		const round = r.backs + 1;
		this.enter(id, "fixing", { backs: round });
		const items = (check.verdict?.items ?? [])
			.map(
				(it, i) =>
					`\n${i + 1}. ${it.title}${it.path ? ` (${it.path}${it.line ? `:${it.line}` : ""})` : ""}\n   ${it.detail}\n`,
			)
			.join("");
		this.host.send(
			id,
			`[Oryn check ${check.id} · round ${round} · automatic]\nAnother model checked your work and found something to change. Fix each point below and nothing else, then say briefly what you did about each. If you are sure one of them is wrong, leave the code alone and say why.\n${items}${say ? `\nThe owner adds:\n${say}\n` : ""}`,
		);
	}
}
