/**
 * 主线活动行（M49）：主人从巡视建议开始的自动消息（`[Oryn suggestion · started by owner] <标题>`）认成事件，
 * 显示为「你从建议开始了：<标题>」，不再重复来料描述；首行解析与旧消息互不影响。
 */
import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { parseOrynHeader } from "../../lib/oryn-message";
import type { TranscriptItem } from "../../state/transcript";
import { queryWrapper } from "../../test/query";
import { ActivitySummary } from "./ActivityLine";
import { foldMainline, type MainlineActivity } from "./mainline";

const AUTO =
	"[Oryn suggestion · started by owner] oryn-demo/webapp#142 的 CI 没过\n巡视发现 oryn-demo/webapp#142 的 CI 失败了。请查一下失败原因。";

function item(seq: number, message: Record<string, unknown>): TranscriptItem {
	return {
		kind: "message",
		key: `e${seq}`,
		seq,
		entryId: `E${seq}`,
		message: { timestamp: 1000 + seq, ...message },
		live: false,
	};
}

describe("从建议开始", () => {
	it("首行解析出标题；没有标题也认", () => {
		expect(parseOrynHeader(AUTO.split("\n")[0] ?? "")).toEqual({
			kind: "suggestion",
			title: "oryn-demo/webapp#142 的 CI 没过",
		});
		expect(parseOrynHeader("[Oryn suggestion · started by owner]")).toEqual({
			kind: "suggestion",
			title: "",
		});
	});

	it("自动消息开头的回合成为活动行：「你从建议开始了：<标题>」", () => {
		const rows = foldMainline(
			[
				item(1, { role: "user", content: [{ type: "text", text: AUTO }] }),
				item(2, {
					role: "assistant",
					content: [{ type: "text", text: "我先看看 CI 日志。" }],
				}),
			],
			{ since: 0, anchors: new Set() },
			{ result: () => undefined, interrupted: () => false },
		);
		const row = rows[0] as MainlineActivity;
		expect(row.kind).toBe("activity");
		expect(row.events).toEqual([
			{ kind: "suggestion", title: "oryn-demo/webapp#142 的 CI 没过" },
		]);
		const { container } = render(<ActivitySummary row={row} />, {
			wrapper: queryWrapper(),
		});
		expect(container).toHaveTextContent(
			"你从建议开始了：oryn-demo/webapp#142 的 CI 没过",
		);
		expect(container).not.toHaveTextContent("从建议开始 ·");
	});
});
