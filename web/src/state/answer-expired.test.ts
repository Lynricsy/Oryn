import { afterEach, expect, it, vi } from "vitest";
import { OmpCommandError, realtime } from "../realtime/socket";
import { answerUi } from "./actions";
import * as toasts from "./toasts";

afterEach(() => vi.restoreAllMocks());

const reply = {
	type: "extension_ui_response",
	id: "cfm_1",
	confirmed: true,
} as const;

it.each([
	["ui_expired", 1],
	["ui_resolved", 0],
])(
	"收件箱、侧栏的卡批晚了（%s）：卡片收起，过期的写明没有执行",
	async (code, shown) => {
		vi.spyOn(realtime, "answerUi").mockRejectedValue(
			new OmpCommandError("extension_ui_response", code, ""),
		);
		const toast = vi
			.spyOn(toasts, "showToast")
			.mockReturnValue(undefined as never);
		expect(await answerUi("T-1", reply)).toBe(true);
		expect(toast).toHaveBeenCalledTimes(shown);
		if (shown)
			expect(toast).toHaveBeenCalledWith({
				text: "已过期，没有执行。",
				tone: "err",
			});
	},
);
