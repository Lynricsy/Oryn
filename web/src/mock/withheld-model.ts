import type { Schemas } from "../api/client";

interface Mark {
	state: "active" | "released" | "withdrawn";
	rev: number;
	scope: string;
}

/**
 * 控制面的不可发送记录与图片来源关系（规则见 `internal/threads/withheld.go`、`lineage.go`），供 dev:mock 与测试用。
 * 不模拟 `unsure:`（没有来源记录的旧副本）。
 */
export class WithheldModel {
	rev = 0;
	private readonly marks = new Map<string, Map<string, Mark>>();
	private readonly edges: {
		child: string;
		parent: string;
		kind: "same" | "plain" | "redacted";
	}[] = [];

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

	/** 登记、恢复这些版本，或撤回没有完成的打码（`withdraw`）。 */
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
					if (cur) cur.state = "withdrawn";
				}
		}
		this.spread();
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

	/** 条目 `key` 上传成了 `id`。 */
	link(key: string, id: string) {
		if (this.edges.some((e) => e.child === key && e.parent === id)) return;
		this.edges.push({ child: key, parent: id, kind: "same" });
		this.spread();
	}

	derive(b: Schemas["ComposerDerivationInput"], scope = "") {
		if (this.edges.some((e) => e.child === b.child)) return;
		if (!b.redacted) {
			const marks = new Set(b.parents.flatMap((p) => [...this.of(p).keys()]));
			for (const mark of marks) {
				const at = b.parents.flatMap((p) => this.of(p).get(mark) ?? []);
				if (at.every((m) => m.state === "released" && m.rev <= b.seenRev))
					this.give(b.child, mark, { state: "released", rev: 0, scope });
			}
		}
		const kind = b.redacted ? "redacted" : "plain";
		for (const parent of b.parents)
			this.edges.push({ child: b.child, parent, kind });
		if (b.redacted)
			this.set(b.parents, [`copy:${b.child}`], false, false, scope);
		else this.spread();
	}

	private spread() {
		const pass = (from: string, to: string, same: boolean) => {
			let any = false;
			for (const [mark, m] of [...this.of(from)])
				if (m.state !== "withdrawn")
					any =
						this.give(to, mark, {
							...m,
							state: same ? m.state : "active",
						}) || any;
			return any;
		};
		const same = () => {
			for (let again = true; again; ) {
				again = false;
				for (const e of this.edges)
					if (e.kind === "same")
						again =
							pass(e.child, e.parent, true) ||
							pass(e.parent, e.child, true) ||
							again;
			}
		};
		const before = this.record().items.length;
		for (let again = true; again; ) {
			same();
			again = false;
			for (const e of this.edges) {
				if (e.kind === "same") continue;
				again = pass(e.child, e.parent, false) || again;
				if (e.kind === "plain") again = pass(e.parent, e.child, false) || again;
			}
		}
		if (this.record().items.length !== before) this.rev += 1;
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
			if (marks.length > 0) items.push({ ref, marks });
		}
		return { rev: this.rev, items };
	}

	has(ref: string): boolean {
		return [...this.of(ref).values()].some((m) => m.state === "active");
	}
}
