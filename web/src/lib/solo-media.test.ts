import { describe, expect, it } from "vitest";
import { soloMediaOf } from "./solo-media";

describe("soloMediaOf", () => {
	it.each([
		["![二维码](<~/library/f_1/qr.png>)", "image"],
		[
			"![二维码](<~/library/f_1/qr.png>)\n\n用手机扫这个码，2 分钟内有效。",
			"image",
		],
		["[报告.pdf](<~/library/f_1/报告.pdf>)", "file"],
		["![录屏](<~/library/f_1/demo.mp4>)", "video"],
		["![c](https://example.com/a.png)", "image"],
	])("%s → %s", (text, kind) => {
		expect(soloMediaOf(text)).toBe(kind);
	});

	it.each([
		["普通网页链接", "[站点](https://example.com)"],
		[
			"两块各一个引用",
			"![a](<~/library/f_1/a.png>)\n\n![b](<~/library/f_2/b.png>)",
		],
		["同一行里文字加图片", "看这个 ![a](<~/library/f_1/a.png>)"],
		["两行说明", "![a](<~/library/f_1/a.png>)\n\n第一行\n第二行"],
		["说明是列表", "![a](<~/library/f_1/a.png>)\n\n- 第一项"],
		["三块", "![a](<~/library/f_1/a.png>)\n\n说明\n\n再一段"],
		["围栏代码里的图片语法", "```\n![a](<~/library/f_1/a.png>)\n```"],
	])("%s → null", (_name, text) => {
		expect(soloMediaOf(text)).toBeNull();
	});
});
