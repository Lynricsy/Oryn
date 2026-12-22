import { vi } from "vitest";
import type { Schemas } from "../api/client";

/** 控制面的不可发送记录（规则同 `internal/threads/withheld.go`）：撤销过的标记不复活。 */
export class FakeWithheld {
	rev = 0;
	/** `ref mark` → 是否已撤销 */
	marks = new Map<string, boolean>();
	/** 为真时登记与恢复都当作断网 */
	offline = false;
	/** 非空时每次请求先等它 */
	gate: Promise<void> | null = null;
	/** 已删除的附件 id */
	gone: string[] = [];
	/** 处理过的请求（`withhold` / `release` 加 ref） */
	log: string[] = [];

	record(): Schemas["WithheldAttachments"] {
		const items = new Map<string, string[]>();
		for (const [k, released] of this.marks) {
			const [ref = "", mark = ""] = k.split(" ");
			if (!released) items.set(ref, [...(items.get(ref) ?? []), mark]);
		}
		return {
			rev: this.rev,
			items: [...items].map(([ref, marks]) => ({ ref, marks })),
		};
	}

	set(refs: readonly string[], marks: readonly string[], release = false) {
		this.rev += 1;
		for (const ref of refs)
			for (const mark of marks) {
				const k = `${ref} ${mark}`;
				if (release || !this.marks.has(k)) this.marks.set(k, release);
			}
	}

	has(ref: string): boolean {
		return this.record().items.some((i) => i.ref === ref);
	}

	/** 是登记或恢复请求时给出应答，否则 null。 */
	async handle(req: Request): Promise<Response | null> {
		const m = /\/withheld(\/release)?$/.exec(new URL(req.url).pathname);
		if (!m) return null;
		if (this.gate) await this.gate;
		if (this.offline) throw new TypeError("Failed to fetch");
		const b = (await req.json()) as Schemas["WithheldAttachmentsInput"];
		const missing = b.refs.filter((r) => this.gone.includes(r));
		if (missing.length > 0)
			return Response.json(
				{
					code: "attachment_not_found",
					message: "gone",
					attachmentIds: missing,
				},
				{ status: 404 },
			);
		this.log.push(`${m[1] ? "release" : "withhold"} ${b.refs.join(",")}`);
		this.set(b.refs, b.marks, !!m[1]);
		return Response.json(this.record());
	}

	/** 只有不可发送记录的假控制面，其余请求 404。 */
	stub() {
		vi.stubGlobal(
			"fetch",
			vi.fn(
				async (req: Request) =>
					(req instanceof Request && (await this.handle(req))) ||
					Response.json({}, { status: 404 }),
			),
		);
	}
}
