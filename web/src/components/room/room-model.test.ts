/** 房间页的纯函数（M46）：作者分组与间距、`@` 令牌的边界、自动房间名、摘要。 */
import { describe, expect, it } from "vitest";
import type { RoomMessage } from "../../api/room-queries";
import {
	autoRoomName,
	isCardState,
	mentionName,
	mentionToken,
	snippet,
	timelineRows,
} from "./room-model";

const msg = (
	seq: number,
	p: Partial<RoomMessage> & Pick<RoomMessage, "authorKind">,
): RoomMessage => ({
	seq,
	kind: "text",
	text: `#${seq}`,
	depth: 0,
	createdAt: seq,
	...p,
});

describe("timelineRows", () => {
	it("作者切换才出头行；同作者 6px、换作者 12px，首行 0", () => {
		const rows = timelineRows([
			msg(1, { authorKind: "system", kind: "system" }),
			msg(2, { authorKind: "owner" }),
			msg(3, { authorKind: "bot", botId: "bot_a" }),
			msg(4, { authorKind: "bot", botId: "bot_a", kind: "card" }),
			msg(5, { authorKind: "bot", botId: "bot_b" }),
			msg(6, { authorKind: "owner" }),
			msg(7, { authorKind: "owner" }),
		]);
		expect(rows.map((r) => [r.msg.seq, r.head, r.gap])).toEqual([
			[1, true, 0],
			[2, true, 12],
			[3, true, 12],
			[4, false, 6],
			[5, true, 12],
			[6, true, 12],
			[7, false, 6],
		]);
	});
});

describe("mentionToken", () => {
	it("行首、空白、中文之后的 @ 才算；邮箱不算", () => {
		expect(mentionToken("@研", 2)).toEqual({ start: 0, query: "研" });
		expect(mentionToken("你好 @wri", 7)).toEqual({ start: 3, query: "wri" });
		expect(mentionToken("请@写手", 4)).toEqual({ start: 1, query: "写手" });
		expect(mentionToken("a@b.com", 7)).toBeNull();
		expect(mentionToken("@写手 好的", 6)).toBeNull();
	});

	it("只看光标之前：光标在 @ 词中间时查询是光标前的部分", () => {
		expect(mentionToken("@研究员", 2)).toEqual({ start: 0, query: "研" });
		expect(mentionToken("@", 1)).toEqual({ start: 0, query: "" });
	});
});

describe("其它", () => {
	it("mentionName 去掉空白", () => {
		expect(mentionName("Release Bot")).toBe("ReleaseBot");
	});

	it("autoRoomName 按顺序连接，超过 72 个字符截断", () => {
		expect(autoRoomName(["研究员", "写手"], "、")).toBe("研究员、写手");
		const long = autoRoomName(["一".repeat(40), "二".repeat(40)], "、");
		expect([...long]).toHaveLength(72);
		expect(long.endsWith("…")).toBe(true);
	});

	it("snippet 压掉换行并截断", () => {
		expect(snippet("a\n\nb  c")).toBe("a b c");
		expect(snippet("abcdef", 3)).toBe("abc…");
	});

	it("isCardState 只认确认卡的五种状态", () => {
		expect(isCardState("rejected")).toBe(true);
		expect(isCardState("denied")).toBe(false);
	});
});
