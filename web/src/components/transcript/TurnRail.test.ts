/** 分段滚动条预览里的提问文字：只取主人写的话。 */
import { expect, it } from "vitest";
import { questionText } from "./TurnRail";

it("预览不带给 agent 读的附件块、改稿块与包成块的粘贴", () => {
	const content =
		'看下这个\n<ATT id="1">\n一大段日志\n</ATT>\n为什么 **失败**\n\n<oryn-attachments>\nThe user attached these files.\n- /a/b.png (image/png, 12 bytes)\n</oryn-attachments>';
	expect(questionText({ role: "user", content })).toBe("看下这个 为什么 失败");
	expect(
		questionText({
			role: "user",
			content: "用  登录",
			richText: ["用 ", { type: "secret", id: "DB_PASS" }, " 登录"],
		}),
	).toBe("用 @s:DB_PASS 登录");
});
