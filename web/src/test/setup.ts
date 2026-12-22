import "@testing-library/jest-dom/vitest";
import { cleanup } from "@testing-library/react";
import { afterEach, beforeAll } from "vitest";
import i18n from "../i18n";
import { settleConfirm } from "../lib/confirm";

// jsdom 的 Range 没有矩形接口，CodeMirror 滚动定位后的测量要用；脚本的用例在 node 环境里跑，没有 Range
if (typeof Range !== "undefined")
	Object.assign(Range.prototype, {
		getClientRects: () => [],
		getBoundingClientRect: () => new DOMRect(),
	});

// 测试统一用默认语言 zh-CN，不随 jsdom 的 navigator.language 变化
beforeAll(async () => {
	await i18n.changeLanguage("zh-CN");
});

afterEach(() => {
	cleanup();
	// 全局确认是单例 store：没作答的请求按取消结算，不漏到下一个测试
	settleConfirm(false);
});
