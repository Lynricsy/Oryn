/** 房间页的纯函数（M46）：作者分组与间距、`@` 令牌的边界、自动房间名、摘要。 */
import { describe, expect, it } from "vitest";
import type { RoomMessage } from "../../api/room-queries";
import {
	autoRoomName,
	isCardState,
	mentionedBots,
	mentionName,
	mentionToken,
	openTodos,
	roomLinks,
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
	it("同一个人连着说的归成一串：头像只画一次、角按位置收；卡片与单个媒体把一串断开", () => {
		const rows = timelineRows([
			msg(1, { authorKind: "system", kind: "system" }),
			msg(2, { authorKind: "owner" }),
			msg(3, { authorKind: "bot", botId: "bot_a" }),
			msg(4, { authorKind: "bot", botId: "bot_a" }),
			msg(5, { authorKind: "bot", botId: "bot_a" }),
			msg(6, { authorKind: "bot", botId: "bot_a", kind: "card" }),
			msg(7, {
				authorKind: "bot",
				botId: "bot_a",
				text: "![走势](<~/library/a.png>)",
			}),
			msg(8, { authorKind: "bot", botId: "bot_b" }),
			msg(9, { authorKind: "owner" }),
			msg(10, { authorKind: "owner" }),
		]);
		expect(rows.map((r) => [r.msg.seq, r.head, r.gap, r.run, r.media])).toEqual(
			[
				[1, true, 0, undefined, null],
				[2, true, 18, "single", null],
				[3, true, 18, "first", null],
				[4, false, 3, "middle", null],
				[5, false, 3, "last", null],
				[6, false, 10, "single", null],
				[7, false, 10, "single", "image"],
				[8, true, 18, "single", null],
				[9, true, 18, "first", null],
				[10, false, 3, "last", null],
			],
		);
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

describe("mentionedBots（规则同服务端 rooms.Parse）", () => {
	const members = [
		{ botId: "a", name: "Ada Lovelace" },
		{ botId: "b", name: "Bob Bot" },
		{ botId: "c", name: "写手" },
		{ botId: "d", name: "写手二号" },
	];
	const at = (text: string) => [...mentionedBots(text, members)].sort();
	it.each([
		["@写手改一下", ["c"]],
		["@写手二号 改一下", ["d"]],
		["@AdaLovelace 和 @bob", ["a", "b"]],
		["@Ada Lovelace", ["a"]],
		["@bobby 不是他", []],
		["写信给 x@bob.com", []],
		["`@写手` 是写法\n```\n@bob\n```", []],
		["`半个反引号 @写手", ["c"]],
		["@bot 太泛", []],
		["@All 收尾", ["a", "b", "c", "d"]],
	])("%s", (text, want) => {
		expect(at(text)).toEqual(want);
	});
});

it("openTodos：只取没勾掉的，代码块里的不算", () => {
	expect(
		openTodos(
			"## 待办\n- [x] 做完了\n- [ ] 补链接\n  * [ ] 子项\n1. [ ] 编号\n```\n- [ ] 例子\n```\n- 普通",
		),
	).toEqual(["补链接", "子项", "编号"]);
});

it("roomLinks：最近提到的在前、同一个只留一条；普通网址、代码里的与卡片帖不算", () => {
	const pr = "https://github.com/o/r/pull/7";
	const links = roomLinks([
		msg(1, {
			authorKind: "bot",
			text: `见 [发布](${pr}/files) 和 oryn://thread/T-1`,
		}),
		msg(2, { authorKind: "bot", kind: "card", text: "oryn://thread/T-2" }),
		msg(3, {
			authorKind: "owner",
			text: `${pr}，https://example.com，\`oryn://thread/T-3\``,
		}),
	]);
	expect(links.map((l) => l.key)).toEqual([pr, "oryn://thread/T-1"]);
	expect(links[0]).toMatchObject({ repo: "o/r", n: 7 });
});
