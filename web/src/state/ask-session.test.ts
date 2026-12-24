/** 提问草稿跟着登录会话走：换了会话、会话失效时清掉，同一会话内刷新、重取身份不受影响。 */
import { act, renderHook } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { UNAUTHORIZED_EVENT } from "../api/client";
import { OmpCommandError, realtime } from "../realtime/socket";
import { useAskDraft } from "./ask-drafts";
import { answerFailure, sendAskAnswer, useAskSend } from "./ask-send";
import {
	bindAskSession,
	clearAskState,
	endAskSession,
	installAskSessionGuard,
} from "./ask-session";
import { connectionStore } from "./stores";

const TEXT = "写了一半的回答";
const stored = () =>
	JSON.stringify([{ ...sessionStorage }, { ...localStorage }]);
function draft(secret = false) {
	const { result } = renderHook(() =>
		useAskDraft("T-1", { reqId: "r1", title: "怎么做？" }),
	);
	act(() =>
		result.current.write(
			{ id: "", index: 0, label: "", from: "", secret },
			{ text: TEXT, selected: [] },
		),
	);
	return () => result.current.answers.map((a) => a.text);
}

installAskSessionGuard();
beforeEach(() => {
	sessionStorage.clear();
	localStorage.clear();
	clearAskState();
	connectionStore.setState({ status: "open" });
	bindAskSession("tag-a");
});

it("同一会话重取身份：草稿留着；换了会话（别的标签页重新登录、换账号）：清掉", () => {
	const texts = draft();
	act(() => bindAskSession("tag-a"));
	expect(texts()).toEqual([TEXT]);
	act(() => bindAskSession("tag-b"));
	expect(texts()).toEqual([]);
	expect(stored()).not.toContain(TEXT);
});

it.each([
	["接口回 401", () => window.dispatchEvent(new Event(UNAUTHORIZED_EVENT))],
	["实时连接被拒", () => connectionStore.setState({ status: "unauthorized" })],
])("会话在别处失效（%s）：立即清掉", (_, expire) => {
	const texts = draft();
	act(() => void expire());
	expect(texts()).toEqual([]);
	expect(stored()).not.toContain(TEXT);
});

/** 浏览器只把改动通知给其他标签页：照着本页写下的内容补发一次事件，就是其他标签页收到的那一次。 */
function heardElsewhere(): void {
	window.dispatchEvent(
		new StorageEvent("storage", {
			key: "oryn.askSession.current",
			newValue: localStorage.getItem("oryn.askSession.current"),
		}),
	);
}

it.each([false, true])(
	"别的标签页退出或换了会话：这一页正显示的回答（要密码：%s）立即清掉；同一会话的标签页打开不影响",
	(secret) => {
		for (const change of [endAskSession, () => bindAskSession("tag-b")]) {
			bindAskSession("tag-a");
			change();
			sessionStorage.setItem("oryn.askSession", "tag-a");
			const texts = draft(secret);
			expect(texts()).toEqual([TEXT]);
			act(heardElsewhere);
			expect(texts()).toEqual([]);
			expect(stored()).not.toContain(TEXT);
		}
		bindAskSession("tag-a");
		const texts = draft(secret);
		act(heardElsewhere);
		expect(texts()).toEqual([TEXT]);
	},
);

it("听说换了会话之后写的，不会在重取身份时又被清掉", () => {
	bindAskSession("tag-b");
	sessionStorage.setItem("oryn.askSession", "tag-a");
	act(heardElsewhere);
	const texts = draft();
	act(() => bindAskSession("tag-b"));
	expect(texts()).toEqual([TEXT]);
});

it("后台冻结的标签页没收到通知：回到前台时发现换了会话，清掉；存储被清空不算", () => {
	const texts = draft(true);
	localStorage.clear();
	act(() => void window.dispatchEvent(new Event("pageshow")));
	expect(texts()).toEqual([TEXT]);
	localStorage.setItem("oryn.askSession.current", "tag-b");
	act(() => void document.dispatchEvent(new Event("visibilitychange")));
	expect(texts()).toEqual([]);
});

it("会话结束时还在等回执的提交：不留下可以重试的旧内容", async () => {
	let fail = (_: Error) => {};
	vi.spyOn(realtime, "answerUi").mockReturnValueOnce(
		new Promise((_, reject) => {
			fail = reject;
		}),
	);
	const { result } = renderHook(() => useAskSend("T-1", "r1"));
	const done = sendAskAnswer("T-1", {
		type: "extension_ui_response",
		id: "r1",
		value: TEXT,
	});
	act(endAskSession);
	await act(async () => {
		fail(new Error("断开"));
		await done;
	});
	expect(result.current).toBeUndefined();
});

it("重试没能确认的提交沿用原来的键，断网时重试不改口说没送达；确定没送达的换新键", async () => {
	const response = {
		type: "extension_ui_response",
		id: "r9",
		value: "甲",
	} as const;
	const { result } = renderHook(() => useAskSend("T-1", "r9"));
	const answer = vi.spyOn(realtime, "answerUi");
	const submit = async (code: string, message = "") => {
		answer.mockRejectedValueOnce(
			new OmpCommandError("extension_ui_response", code, message),
		);
		await act(() => sendAskAnswer("T-1", response));
		return answer.mock.lastCall?.[2];
	};
	const first = await submit("timeout");
	expect(await submit("disconnected", "not connected")).toBe(first);
	expect(answerFailure(result.current?.error)).toBe("unsure");
	expect(await submit("answer_undelivered")).toBe(first);
	expect(answerFailure(result.current?.error)).toBe("undelivered");
	expect(await submit("timeout")).not.toBe(first);
	answer.mockRestore();
});
