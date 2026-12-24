import { vi } from "vitest";
import type { Schemas } from "../api/client";
import { WithheldModel } from "../mock/withheld-model";

/** 只有不可发送记录与图片来源关系的假控制面。 */
export class FakeWithheld extends WithheldModel {
	/** 为真时登记与恢复都当作断网 */
	offline = false;
	/** 非空时每次请求先等它 */
	gate: Promise<void> | null = null;
	/** 已删除的附件 id */
	gone: string[] = [];
	/** 图片以前发过没有的答复 */
	history: Schemas["ComposerImageHistory"] = {
		history: "none",
		fileKept: false,
	};
	/** 收到的历史查询 */
	asked: URL[] = [];
	/** 登记过来源的标注副本 */
	derived: Schemas["ComposerDerivationInput"][] = [];

	/** 是登记、恢复或登记来源的请求时给出应答，否则 null。 */
	async handle(req: Request): Promise<Response | null> {
		if (req.method === "GET" && req.url.includes("/image-history")) {
			this.asked.push(new URL(req.url));
			if (this.offline) throw new TypeError("Failed to fetch");
			return Response.json(this.history);
		}
		const m = /\/(?:withheld(\/release)?|(derivations))$/.exec(
			new URL(req.url).pathname,
		);
		if (!m) return null;
		if (this.gate) await this.gate;
		if (this.offline) throw new TypeError("Failed to fetch");
		const b = (await req.json()) as Schemas["WithheldAttachmentsInput"] &
			Schemas["ComposerDerivationInput"];
		const missing = (m[2] ? b.parents : b.refs).filter((r) =>
			this.gone.includes(r),
		);
		if (missing.length > 0)
			return Response.json(
				{
					code: "attachment_not_found",
					message: "gone",
					attachmentIds: missing,
				},
				{ status: 404 },
			);
		if (m[2]) {
			this.derived.push(b);
			const source = this.derive(b);
			return Response.json({ ...this.record(), source });
		} else if (m[1] && !b.withdraw) {
			if (!this.confirm(b.refs, b.marks, b.seenRev ?? 0))
				return Response.json(
					{
						code: "withheld_changed",
						message: "redacted again",
						withheld: this.record(),
					},
					{ status: 409 },
				);
		} else this.set(b.refs, b.marks, !!m[1], b.withdraw);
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
