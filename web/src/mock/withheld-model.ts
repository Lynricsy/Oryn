import type { Schemas } from "../api/client";

interface Mark {
	state: "active" | "released" | "withdrawn";
	rev: number;
	scope: string;
}

/**
 * 控制面的不可发送记录与图片来源关系（规则见 `internal/threads/withheld.go`、`lineage.go`），供 dev:mock 与测试用。
 * 不模拟 `unsure:`（没有来源记录的旧副本）与升级前的记录。
 */
export class WithheldModel {
	rev = 0;
	private readonly marks = new Map<string, Map<string, Mark>>();
	private readonly edges: {
		child: string;
		parent: string;
		kind: "same" | "plain" | "redacted";
		/** 附件的内容由上传它的条目决定，之后引用它的条目不算 */
		uploaded?: boolean;
		name: string;
		at: number;
	}[] = [];

	/** agent 已经收下、没能确定撤回的消息 */
	recalls: Schemas["WithheldRecall"][] = [];

	private of(ref: string): Map<string, Mark> {
		let m = this.marks.get(ref);
		if (!m) {
			m = new Map();
			this.marks.set(ref, m);
		}
		return m;
	}

	private give(ref: string, mark: string, m: Mark): boolean {
		const of = this.of(ref);
		if (of.has(mark)) return false;
		of.set(mark, m);
		return true;
	}

	/** 登记这些版本不可发送；`release` 撤销标记，`withdraw` 让标记从全部版本上作废（没有画完的打码）。 */
	set(
		refs: readonly string[],
		marks: readonly string[],
		release = false,
		withdraw = false,
		scope = "",
	) {
		this.rev += 1;
		const state = release ? "released" : "active";
		for (const mark of marks) {
			for (const ref of release ? refs.flatMap((r) => this.same(r)) : refs) {
				const m = { state, rev: this.rev, scope } as const;
				if (!this.give(ref, mark, m) && release) {
					const cur = this.of(ref).get(mark);
					if (cur?.state === "active") Object.assign(cur, m);
				}
			}
			if (withdraw)
				for (const of of this.marks.values()) {
					const cur = of.get(mark);
					if (cur && cur.state !== "withdrawn")
						Object.assign(cur, { state: "withdrawn", rev: this.rev });
				}
		}
		this.spread();
	}

	/** 主人确认发送这一份：确认框打开（`seenRev`）之后又有过别的打码时整个不生效，返回 false。 */
	confirm(refs: readonly string[], marks: readonly string[], seenRev: number) {
		const active = new Set<string>();
		let changed = false;
		for (const ref of refs.flatMap((r) => this.same(r)))
			for (const [mark, m] of this.of(ref)) {
				if (m.state === "active") active.add(mark);
				if (!marks.includes(mark) && (m.state === "active" || m.rev > seenRev))
					changed = true;
			}
		if (active.size === 0) return true;
		if (changed) return false;
		this.set(refs, [...active], true);
		return true;
	}

	/** 与 `ref` 同一份内容的全部条目 key 与附件 id。 */
	private same(ref: string): string[] {
		const out = [ref];
		for (const at of out)
			for (const e of this.edges) {
				if (e.kind !== "same") continue;
				const other =
					e.child === at ? e.parent : e.parent === at ? e.child : at;
				if (!out.includes(other)) out.push(other);
			}
		return out;
	}

	/** 条目 `key` 上传成了 `id`；同一个 `id` 之后再来的是别的条目引用它。 */
	link(key: string, id: string) {
		if (this.edges.some((e) => e.child === key && e.parent === id)) return;
		const uploaded = !this.edges.some(
			(e) => e.kind === "same" && e.parent === id,
		);
		this.edges.push({
			child: key,
			parent: id,
			kind: "same",
			uploaded,
			name: "",
			at: Date.now(),
		});
		this.spread();
	}

	/** 聊天里的图片没有附件 id：mock 不翻转录，来源是图的内容，可能是它的附件都标为无法确认。返回来源认到了没有。 */
	derive(
		input: Schemas["ComposerDerivationInput"],
		scope = "",
	): NonNullable<Schemas["WithheldAttachments"]["source"]> {
		const chat = input.parents.length === 0 && !!input.image;
		const b = chat ? { ...input, parents: [`img:${input.image}`] } : input;
		const near = (chat && input.redacted && input.near) || [];
		if (near.length > 0)
			this.set(near, [`unsure:copy:${b.child}`], false, false, scope);
		const known = this.edges.some((e) => e.child === b.child);
		if (!known) {
			const marks = new Set(b.parents.flatMap((p) => [...this.of(p).keys()]));
			for (const mark of marks) {
				const at = b.parents.flatMap((p) => this.of(p).get(mark) ?? []);
				if (at.every((m) => m.state === "released" && m.rev <= b.seenRev))
					this.give(b.child, mark, { state: "released", rev: 0, scope });
			}
			const kind = b.redacted ? "redacted" : "plain";
			for (const parent of b.parents)
				this.edges.push({
					child: b.child,
					parent,
					kind,
					name: b.name,
					at: Date.now(),
				});
		}
		if (b.redacted && b.parents.length > 0) {
			if (b.marks?.length) this.set(b.parents, b.marks, true, true, scope);
			this.set(b.parents, [`copy:${b.child}`], false, false, scope);
		} else this.spread();
		if (!chat) return "source_matched";
		return near.length > 0 ? "source_ambiguous" : "source_unmatched";
	}

	/** 派生链上包含的打码。 */
	private redactions(ref: string, seen: readonly string[] = []): Set<string> {
		if (seen.includes(ref)) return new Set();
		const next = [...seen, ref];
		const upload = this.edges.find((e) => e.parent === ref && e.uploaded);
		if (upload) return this.redactions(upload.child, next);
		const made = this.edges.filter((e) => e.child === ref && e.kind !== "same");
		const known = (r: string) =>
			this.edges.some((e) => e.child === r || (e.parent === r && e.uploaded));
		const from =
			made.length > 0
				? made.map((e) => e.parent).filter(known)
				: this.edges
						.filter((e) => e.child === ref && !e.uploaded)
						.map((e) => e.parent);
		const sets = from.map((r) => this.redactions(r, next));
		const out = new Set(
			[...(sets[0] ?? [])].filter((m) => sets.every((s) => s.has(m))),
		);
		if (made.some((e) => e.kind === "redacted")) out.add(`copy:${ref}`);
		return out;
	}

	private spread() {
		const before = JSON.stringify(this.record().items);
		for (const state of ["active", "released"])
			for (let again = true; again; ) {
				again = false;
				for (const e of this.edges)
					if (e.kind === "same")
						for (const [from, to] of [
							[e.child, e.parent],
							[e.parent, e.child],
						] as const)
							for (const [mark, m] of [...this.of(from)])
								if (m.state === state)
									again = this.give(to, mark, { ...m }) || again;
			}
		// 每个家族里，不包含某次打码的版本都补上它的标记
		const done = new Set<string>();
		for (const ref of this.marks.keys()) {
			if (done.has(ref)) continue;
			const family = [ref];
			for (const at of family)
				for (const e of this.edges)
					for (const r of e.child === at || e.parent === at
						? [e.child, e.parent]
						: [])
						if (!family.includes(r)) family.push(r);
			for (const r of family) done.add(r);
			const all = family.flatMap((r) => [...this.of(r)]);
			const dead = new Set(
				all.filter(([, m]) => m.state === "withdrawn").map(([k]) => k),
			);
			for (const [mark, m] of all) {
				if (dead.has(mark)) continue;
				for (const r of family)
					if (!this.redactions(r).has(mark))
						this.give(r, mark, {
							state: "active",
							rev: this.rev,
							scope: m.scope,
						});
			}
		}
		if (JSON.stringify(this.record().items) !== before) this.rev += 1;
	}

	private describe(mark: string): Schemas["WithheldRedaction"] {
		const key = mark.replace(/^copy:/, "");
		const copy = this.edges.find(
			(e) => e.kind === "redacted" && e.child === key,
		);
		const file = this.edges.find((e) => e.kind === "same" && e.child === key);
		return {
			mark,
			done: !!copy && !!file,
			at: copy?.at ?? Date.now(),
			name: copy?.name ?? "",
			ref: file?.parent,
		};
	}

	/** 还有效的标记；`mine` 决定这个输入框看得到哪些。 */
	record(
		mine: (ref: string, scope: string) => boolean = () => true,
	): Schemas["WithheldAttachments"] {
		const items: Schemas["WithheldAttachment"][] = [];
		for (const [ref, of] of this.marks) {
			const marks = [...of]
				.filter(([, m]) => m.state === "active" && mine(ref, m.scope))
				.map(([mark]) => mark);
			if (marks.length > 0)
				items.push({ ref, marks, redacted: this.redactions(ref).size > 0 });
		}
		const redactions = [...new Set(items.flatMap((i) => i.marks))]
			.filter((m) => !m.startsWith("unsure:"))
			.map((m) => this.describe(m));
		return { rev: this.rev, items, redactions, recalls: this.recalls };
	}

	has(ref: string): boolean {
		return [...this.of(ref).values()].some((m) => m.state === "active");
	}
}
