/** 提问草稿跟着登录会话走：换了会话、会话失效时清掉，同一会话内刷新、重取身份不受影响。 */
import { act, renderHook } from "@testing-library/react";
import { beforeEach, expect, it } from "vitest";
import { UNAUTHORIZED_EVENT } from "../api/client";
import { useAskDraft } from "./ask-drafts";
import {
	bindAskSession,
	clearAskState,
	endAskSession,
	installAskSessionGuard,
} from "./ask-session";
import { connectionStore } from "./stores";

const TEXT = "写了一半的回答";
const stored = () => sessionStorage.getItem("oryn.askDrafts") ?? "";
function draft() {
	const { result } = renderHook(() =>
		useAskDraft("T-1", { reqId: "r1", title: "怎么做？" }),
	);
	act(() =>
		result.current.write(
			{ id: "", index: 0, label: "", from: "", secrecy: "keep" },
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

it("同一会话重取身份：草稿留着；换了会话（别的标签页重新登录、换账号）：内存与 sessionStorage 都清掉", () => {
	const texts = draft();
	act(() => bindAskSession("tag-a"));
	expect(texts()).toEqual([TEXT]);
	expect(stored()).toContain(TEXT);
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

it("别的标签页退出或换了会话：这一页立即清掉；同一会话的标签页打开不影响", () => {
	for (const change of [endAskSession, () => bindAskSession("tag-b")]) {
		bindAskSession("tag-a");
		change();
		sessionStorage.setItem("oryn.askSession", "tag-a");
		const texts = draft();
		expect(texts()).toEqual([TEXT]);
		act(heardElsewhere);
		expect(texts()).toEqual([]);
		expect(stored()).not.toContain(TEXT);
	}
	bindAskSession("tag-a");
	const texts = draft();
	act(heardElsewhere);
	expect(texts()).toEqual([TEXT]);
});
