import { expect, it } from "vitest";
import { findTextRanges } from "./find-text";

function found(html: string, q: string): string[] {
	const root = document.createElement("div");
	root.innerHTML = html;
	document.body.replaceChildren(root);
	return findTextRanges(root, q).map(String);
}

it("跨行内标签、换行与段落逐字匹配，忽略大小写与变音符", () => {
	expect(
		found(
			"<p>deploy the <strong>Gate</strong>way\nnow</p>",
			"the gateway  now",
		),
	).toEqual(["the Gateway\nnow"]);
	expect(found("<p>café</p><p>CAFE</p>", "cafe")).toEqual(["café", "CAFE"]);
	expect(found("<p>one</p><p>two</p>", "onetwo")).toEqual([]);
	expect(found("<p>a.b axb</p>", "a.b")).toEqual(["a.b"]);
	expect(found("<p>银杏叶，银杏叶</p>", "银杏叶")).toHaveLength(2);
	expect(found("<p>x</p>", "  ")).toEqual([]);
	// 主人的消息按原文显示，记号还在
	expect(found("<p>deploy **gate`way`** now</p>", "gateway now")).toEqual([
		"gate`way`** now",
	]);
});

it("不标思考、工具卡、按钮与复制用的隐藏文字", () => {
	expect(
		found(
			'<div data-ask-scope="thinking">叶</div><div data-tool-call-id="t">叶</div><button>叶</button><span data-raw>叶</span><p>叶子</p>',
			"叶",
		),
	).toEqual(["叶"]);
});
