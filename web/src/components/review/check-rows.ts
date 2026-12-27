/**
 * 把检查插进转录：检查不是会话里的条目（它在别的环境里跑），按时刻放在它查的那段话之后。退回去的那句是控制面代发的，
 * 内容就是那遍检查的意见，由检查卡代替。
 */
import { backCheckId, type ReviewCheck } from "../../lib/review";
import type { TranscriptItem } from "../../state/transcript";

/** 站内由 `withChecks` 插入，details 是 `{checkId}`；分享页由服务端换好（`internal/share/checks.go`），details 是意见本身。 */
export const CHECK_ROW = "oryn-check";

const textOf = (content: unknown): string =>
	typeof content === "string"
		? content
		: Array.isArray(content) && typeof content[0]?.text === "string"
			? content[0].text
			: "";

const rowOf = (check: ReviewCheck, seq: number): TranscriptItem => ({
	kind: "custom_message",
	key: `check:${check.id}`,
	seq,
	entry: { customType: CHECK_ROW, details: { checkId: check.id } },
});

/** `checks` 新的在前（还没取到为 undefined，退回去的话先不显示；接口的顺序）；`windowed`：更早的条目还没加载，早于第一条的检查先不放。 */
export function withChecks(
	items: TranscriptItem[],
	checks: readonly ReviewCheck[] | undefined,
	windowed: boolean,
): TranscriptItem[] {
	if (!checks)
		return items.filter(
			(it) =>
				it.kind !== "message" ||
				it.message.role !== "user" ||
				!backCheckId(textOf(it.message.content)),
		);
	if (!checks.length) return items;
	const left = checks.toReversed();
	const out: TranscriptItem[] = [];
	let first = true;
	for (const it of items) {
		const asked = it.kind === "message" && it.message.role === "user";
		if (!asked) {
			out.push(it);
			continue;
		}
		const back = backCheckId(textOf(it.message.content));
		const at = Number(it.message.timestamp) || 0;
		while (
			left[0] &&
			(back ? left.some((c) => c.id === back) : left[0].createdAt < at)
		) {
			const check = left.shift() as ReviewCheck;
			if (!(windowed && first)) out.push(rowOf(check, it.seq));
		}
		if (back && checks.some((c) => c.id === back)) {
			// 窗口从退回去的话开始：它对应的检查也要看得见
			if (windowed && first)
				out.push(
					rowOf(checks.find((c) => c.id === back) as ReviewCheck, it.seq),
				);
		} else out.push(it);
		first = false;
	}
	const seq = items.at(-1)?.seq ?? 0;
	for (const check of left) out.push(rowOf(check, seq));
	return out;
}
