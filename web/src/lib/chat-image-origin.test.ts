import { describe, expect, it } from "vitest";
import i18n from "../i18n";
import { chatImageOrigin, originOfChatImage } from "./chat-image-origin";

const png = (id: string) => ({ id, mime: "image/png" });
const lib = (fileId: string) => ({ id: null, fileId, mime: "image/png" });

describe("聊天里的图片是哪个附件", () => {
	it("图片与图片附件个数相等：按顺序对应，跳过别的文件", () => {
		const atts = [
			png("att_a"),
			{ id: "att_doc", mime: "text/plain" },
			png("att_b"),
		];
		expect(chatImageOrigin(atts, 2, 1)).toEqual({ id: "att_b" });
	});

	it("个数不等、文件库文件：分不清，都算候选", () => {
		expect(chatImageOrigin([png("att_a"), png("att_b")], 1, 0)).toEqual({
			near: ["att_a", "att_b"],
		});
		// 助手对话里文件库文件恰是没有内联的那张
		expect(chatImageOrigin([lib("afl_a")], 1, 0)).toEqual({ near: ["afl_a"] });
		expect(chatImageOrigin([], 1, 0)).toEqual({ near: [] });
	});

	it("附件地址自带 id；字节读不到时引用仍带候选，打码不算完成", async () => {
		expect(
			(
				await originOfChatImage(
					"/api/v1/attachments/att_0A/content?inline=true",
					{ id: "att_other" },
					true,
				)
			).refs,
		).toEqual(["att_0A"]);
		const outside = (redacted: boolean) =>
			originOfChatImage(
				"https://example.com/a.png",
				{ near: ["att_a"] },
				redacted,
			);
		expect(await outside(false)).toEqual({
			refs: [],
			redacted: false,
			near: ["att_a"],
		});
		await expect(outside(true)).rejects.toThrow(
			i18n.t("imageAnnotator.sourceUnreadable"),
		);
	});
});
