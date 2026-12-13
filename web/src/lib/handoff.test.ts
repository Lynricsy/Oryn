/** 「在 App 中打开」的深链接与 Handoff 的接力页面判定。 */
import { describe, expect, it } from "vitest";
import { handoffActivity, handoffThreadId } from "./handoff";
import { openInAppUrl } from "./open-in-app";

describe("openInAppUrl", () => {
	it("站内路径（连同查询串）百分号编码进 oryn://go 的 path", () => {
		expect(openInAppUrl("/t/T-1?tab=files")).toBe(
			"oryn://go?path=%2Ft%2FT-1%3Ftab%3Dfiles",
		);
	});

	it("不合规的路径（外站、协议相对、反斜杠、控制字符、过长）退回首页，规则同壳的 valid_app_path", () => {
		for (const bad of [
			"https://evil.example/x",
			"//evil.example",
			"/\\evil.example",
			"/a\nb",
			`/${"a".repeat(2048)}`,
		])
			expect(openInAppUrl(bad)).toBe("oryn://go?path=%2F");
	});
});

describe("handoff", () => {
	it("线程页给出线程 id（已解码）；其它页面为 null", () => {
		expect(handoffThreadId("/t/T-1")).toBe("T-1");
		expect(handoffThreadId("/t/a%20b/")).toBe("a b");
		expect(handoffThreadId("/t/T-1/x")).toBeNull();
		expect(handoffThreadId("/assistant/T-1")).toBeNull();
	});

	it("接力路径带查询串；分享中转页与设置（多是本机的）不接力", () => {
		expect(handoffActivity("/t/T-1", "?tab=files", "修 bug")).toEqual({
			path: "/t/T-1?tab=files",
			title: "修 bug",
		});
		expect(handoffActivity("/intake", "?pwa=x", "Oryn")).toBeNull();
		expect(handoffActivity("/settings/desktop", "", "Oryn")).toBeNull();
		expect(handoffActivity("/settingsx", "", "Oryn")).not.toBeNull();
	});
});
