/**
 * 「前面不能（或必须）紧挨着什么」的匹配规则。期望值取自用正则向后断言写的旧实现：旧 Safari（16.4 以前）不认那种写法，
 * 换了写法以后这里一条都不能变。
 */
import { render } from "@testing-library/react";
import type { Paragraph, Text } from "mdast";
import { gfmAutolinkLiteralFromMarkdown } from "mdast-util-gfm-autolink-literal";
import { describe, expect, it } from "vitest";
import { RefHighlight } from "../components/composer/RefMenu";
import { remarkMentions } from "../components/markdown/mentions";
import { remarkRefs } from "../components/markdown/refs";
import { mentionedBots, openTodos } from "../components/room/room-model";
import {
	matchRewindTargets,
	type RewindTarget,
} from "../components/thread/rewind-model";
import { checkOf } from "../components/transcript/turn-summary";
import { ToolView } from "../tool-render/ToolView";
import { plainSnippet } from "./plain-snippet";
import { detectPastedSecrets } from "./secret-detect";

interface MdNode {
	type: string;
	value?: string;
	children?: MdNode[];
	data?: { hProperties: Record<string, string> };
}

/** 一段正文过插件后的样子：没动的文字原样，标出来的写成 `<属性值|…>`。 */
function marked(plugin: (tree: MdNode) => void, value: string): string[] {
	const tree: MdNode = { type: "root", children: [{ type: "text", value }] };
	plugin(tree);
	return (tree.children ?? []).map((c) =>
		c.type === "text"
			? (c.value ?? "")
			: `<${Object.values(c.data?.hProperties ?? {}).join("|")}>`,
	);
}

describe("plainSnippet：记号的左右边界", () => {
	it.each([
		["** 两边空 ** 不动，a** b **c 去掉", "** 两边空 ** 不动，a b c 去掉"],
		["***粗斜*** 与 ~~删~~~", "*粗斜* 与 删~"],
		["a*b* *c*d *e*。*f*", "a*b* *c*d e。f"],
		["*中文*紧挨*英文* 2*3*4", "中文紧挨英文 2*3*4"],
		["😀*斜*😀 **😀**", "😀斜😀 😀"],
		["_*x* -*y* (*z*) **a*b*", "_*x* -y (z) a*b*"],
		["****", ""],
		[" ** ", " ** "],
		["*a.*b*", "*a.b"],
		["~~ ~~", "~~ ~~"],
		["*a*\n*b*", "a\nb"],
		["**\n**x", "**\nx"],
	])("%j", (md, want) => {
		expect(plainSnippet(md).text).toBe(want);
	});
});

describe("remarkRefs：位置与进程引用的左边界", () => {
	it.each([
		[
			"见src/a.ts:12，再看 src/b.ts:3-5、./c.rs:7:2。",
			["见", "<src/a.ts|12>", "，再看 ", "<src/b.ts|3|5>", "、"].concat(
				"<./c.rs|7|2>",
				"。",
			),
		],
		[
			"https://x.dev/a.ts:12 与 www.x.dev/a.ts:3",
			["https://x.dev/a.ts:12 与 www.x.dev/a.ts:3"],
		],
		["a.ts:1 b.ts:2,c.ts:3", ["<a.ts|1>", " ", "<b.ts|2>", ",", "<c.ts|3>"]],
		[
			"foo@1.2.3:4 x/y.ts:0 ../x/y.ts:9 ~/z.ts:1",
			["foo@1.2.3:4 x/y.ts:0 ", "<../x/y.ts|9>", " ", "<~/z.ts|1>"],
		],
		[
			"\\src\\a.ts:3 😀src/a.ts:4😀 (src/a.ts:5)",
			["\\src\\a.ts:3 😀", "<src/a.ts|4>", "😀 (", "<src/a.ts|5>", ")"],
		],
		["src/a.ts:12src/b.ts:13", ["src/a.ts:12src/b.ts:13"]],
		["v1.2:3:4 12:30 提交 1bdbb5508:3", ["v1.2:3:4 12:30 提交 1bdbb5508:3"]],
		["a.ts:1–5,7 b.ts:1234567890", ["<a.ts|1|5>", " b.ts:1234567890"]],
		[
			"agent://Foo/bar,proc://build.1 x/agent://no agent_agent://no",
			["<Foo|agent://Foo/bar>", ",", "<build.1|proc://build.1>"].concat(
				" x/agent://no agent_agent://no",
			),
		],
		[
			"中agent://A-1。proc://b agent://",
			["中", "<A-1|agent://A-1>", "。", "<b|proc://b>", " agent://"],
		],
		["看agent://a/agent://b", ["看", "<a|agent://a/agent>", "://b"]],
	])("%j", (text, want) => {
		expect(marked(remarkRefs(), text)).toEqual(want);
	});
});

describe("remarkMentions：名字是整词才算", () => {
	const plugin = remarkMentions({ names: ["Bob", "写手", "写手二号", "C++"] });
	it.each([
		[
			"@Bob Bob Bob-2 xBob 写手二号写手 写手_",
			["@", "<Bob>", " ", "<Bob>", " Bob-2 xBob ", "<写手二号>"].concat(
				"<写手>",
				" 写手_",
			),
		],
		["C++C++ Bob(Bob)", ["C++", "<C++>", " ", "<Bob>", "(", "<Bob>", ")"]],
		["BobBob Bob", ["BobBob ", "<Bob>"]],
		["Bob", ["<Bob>"]],
	])("%j", (text, want) => {
		expect(marked(plugin, text)).toEqual(want);
	});
});

describe("RefHighlight：输入框里的引用是整词才画底色", () => {
	it.each([
		["issue://7pr://8 pr://o/r/9", ["pr://o/r/9"]],
		["xissue://7 /pr://8 :pr://9 _pr://1", []],
		[
			"见issue://7，pr://8。(pr://h.x/o/r/12)",
			["issue://7", "pr://8", "pr://h.x/o/r/12"],
		],
		["pr://o/r/12/files pr://0 pr://12a issue://3-4", ["issue://3"]],
		["pr://a/pr://b/3", []],
	])("%j", (text, want) => {
		const { container } = render(
			<RefHighlight text={text} className="" inputRef={{ current: null }} />,
		);
		expect(
			[...container.querySelectorAll("mark")].map((m) => m.dataset.refUrl),
		).toEqual(want);
	});
});

describe("房间正文：行内代码里的不算", () => {
	it.each([
		["- [ ] a `x\n- [ ] b` c\n- [ ] d", ["a   c", "d"]],
		["- [ ] ``a`b`` c\n- [ ] `a``b` d", ["c", "d"]],
		["`a\n\n- [ ] 隔空行 `", ["隔空行 `"]],
		["- [ ] ``未闭合 `闭合` 尾", ["``未闭合   尾"]],
		["- [ ] `a```b` c ``` d", ["c ``` d"]],
		["~~~~\n- [ ] x\n~~~\n- [ ] y\n~~~~\n- [ ] z", ["z"]],
	])("待办 %j", (text, want) => {
		expect(openTodos(text)).toEqual(want);
	});

	const members = [
		{ botId: "b", name: "Bob" },
		{ botId: "w", name: "写手" },
	];
	it.each([
		["`@Bob` @写手", ["w"]],
		["``@Bob` @写手`` ", []],
		["`` `@Bob` ``@写手", ["w"]],
		["@Bob`x", ["b"]],
	])("点名 %j", (text, want) => {
		expect([...mentionedBots(text, members)]).toEqual(want);
	});
});

it.each([
	["fix", "prefix fix-up", true],
	["fix", "prefix", false],
	["fix", "_fix", false],
	["fix", "修fix了", false],
	["fix", "😀fix😀", true],
	["é", "cafés é", true],
	["é", "cafés", false],
	["7", "v17 7", true],
	["a.b", "xa.b", true],
	["修", "prefix修", true],
])("回退过滤 %j 在 %j 里：%j", (query, searchText, hit) => {
	const target = { searchText } as RewindTarget;
	expect(matchRewindTargets([target], query)).toEqual(hit ? [0] : []);
});

it.each([
	["bun test && echo ok", "bun test"],
	["bun test & echo", undefined],
	["&bun test", undefined],
	["bun test &", undefined],
	["bun test &&& x", "bun test"],
])("检查命令 %j", (command, name) => {
	expect(checkOf(command)?.name).toBe(name);
});

it.each([
	[
		"resume c++ 上海",
		"presume resumed RESUME, c++ xc++y 在上海市 2resume é-resumé",
		["resumed", "RESUME", "c++", "c++", "上海"],
	],
	["ab abc", "abcd xab ab_abc 中ab", ["abcd", "ab", "abc", "ab"]],
	["上海 hai", "上海hai hai上海", ["上海", "hai", "hai", "上海"]],
	["aa", "aaaa baa 𐞀aa 😀aa", ["aaaa", "aa"]],
])("搜索词 %j 加粗", (query, snippet, want) => {
	const { container } = render(
		<ToolView
			name="web_search"
			args={{ query }}
			result={{
				content: [{ type: "text", text: "" }],
				details: {
					response: {
						provider: "brave",
						sources: [{ url: "https://x.dev/", title: "-", snippet }],
					},
				},
			}}
			defaultOpen
		/>,
	);
	const row = container.querySelector(".tv-ws-row-snippet");
	expect(row?.textContent).toBe(snippet);
	expect(
		[...(row?.querySelectorAll("b") ?? [])].map((b) => b.textContent),
	).toEqual(want);
});

describe("detectPastedSecrets：凭据的左边界", () => {
	// 拼接出来，免得这份测试文件自己被密钥扫描当成泄漏
	const gh = `ghp_${"a1B2".repeat(9)}`;
	const aws = `AKIA${"ABCD1234EFGH5678"}`;
	const gl = `glpat-${"x1Y2z".repeat(4)}`;
	const openai = `sk-proj-${"a1B2".repeat(9)}`;
	const bearer = "abcde".repeat(5);
	it.each([
		["单独一个", gh, [["github", 0, 40]]],
		["前面紧挨字母", `x${gh}`, []],
		["前面紧挨中文", `中${gh}，`, [["github", 1, 41]]],
		["前面紧挨 -", `-${gh}`, []],
		["后面紧挨 -", `${gh}-`, []],
		["后面带 *", `${gh}*`, [["github", 0, 41]]],
		[
			"逗号隔开两个",
			`${gh},${gh}`,
			[
				["github", 0, 40],
				["github", 41, 81],
			],
		],
		["首尾相接的不是 AWS", aws + aws, [["highEntropy", 0, 40]]],
		["前面是 _ 的不算，. 之后的算", `_${aws} .${aws}`, [["aws", 23, 43]]],
		[
			"斜杠两边",
			`${gl}/${openai}`,
			[["gitlab", 0, 26]].concat([["openai", 27, 71]]),
		],
		["bearer 不分大小写", `bearer ${bearer} 1`, [["bearer", 7, 32]]],
		["Bearer 前紧挨字母", `xBearer ${bearer} 1`, []],
		[
			"上一个值的结尾正是 Bearer",
			`Bearer ${bearer}.Bearer ${bearer}`,
			[
				["bearer", 7, 39],
				["bearer", 40, 65],
			],
		],
		[
			"连接串",
			"postgres://u:passw0rd9@h 与 中redis://u:passw0rd9@h",
			[
				["urlPassword", 13, 22],
				["urlPassword", 38, 47],
			],
		],
		["协议名过长", `${"a".repeat(40)}://u:passw0rd9@h 1`, []],
		["协议名前有数字", "1http://u:passw0rd9@h 1", []],
		["协议名大写", "HTTPS://u:passw0rd9@h", [["urlPassword", 10, 19]]],
		["后一个协议", "a://b://u:passw0rd9@h", [["urlPassword", 10, 19]]],
	])("%s", (_, text, want) => {
		expect(
			detectPastedSecrets(text).map((s) => [s.secretKind, s.start, s.end]),
		).toEqual(want);
	});
});

describe("裸写的网址与邮箱（mdast-util-gfm-autolink-literal，本仓库打过补丁）", () => {
	const plugin = gfmAutolinkLiteralFromMarkdown().transforms?.[0];
	it.each([
		[
			"中https://b.dev 1https://c.dev _https://d.dev (https://e.dev",
			"中https://b.dev 1https://c.dev _<https://d.dev> (<https://e.dev>",
		],
		[
			"xwww.c.dev _www.a.dev WWW.b.dev https://a.devhttps://b.dev",
			"xwww.c.dev _<http://www.a.dev> <http://WWW.b.dev> <https://a.devhttps://b.dev>",
		],
		[
			"a@b.cc+d@e.ff a@b.cc.d@e.ff -a@b.cc",
			"<mailto:a@b.cc>+d@e.ff <mailto:a@b.cc.d>@e.ff <mailto:-a@b.cc>",
		],
		[
			"mailto:a@b.cc xmailto:a@b.cc .mailto:a@b.cc @mailto:a@b.cc mailto:a@b.c1",
			"<mailto:a@b.cc> xmailto:<mailto:a@b.cc> .mailto:a@b.cc @mailto:<mailto:a@b.cc> mailto:a@b.c1",
		],
		[
			"xmpp:a@b.cc/r 中xmpp:a@b.cc axmpp:a@b.cc xmpp:a@b.cc/r1",
			"<xmpp:a@b.cc/r> 中<xmpp:a@b.cc> axmpp:<mailto:a@b.cc> xmpp:a@b.cc/r1",
		],
	])("%j", (value, want) => {
		const text: Text = { type: "text", value };
		const paragraph: Paragraph = { type: "paragraph", children: [text] };
		plugin?.({ type: "root", children: [paragraph] });
		expect(
			paragraph.children
				.map((c) => (c.type === "link" ? `<${c.url}>` : (c as Text).value))
				.join(""),
		).toBe(want);
	});
});
