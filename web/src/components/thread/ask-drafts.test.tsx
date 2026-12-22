/**
 * 单条提问写到一半的回答：换页卸载后再回来接着写，只回到自己那条提问；自己提交、忽略后用完；在别处作答或过期时能取回文字，
 * 不带到下一条提问上；密码不留、离开前确认。
 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { needsLeaveConfirm } from "../../lib/leave-page";
import type { ExtensionUiRequest } from "../../omp/types";
import { realtime } from "../../realtime/socket";
import {
	getThreadStore,
	resetThreadStores,
	useThread,
} from "../../state/stores";
import { LostAnswers } from "./LostAnswers";
import { UiRequestCard } from "./UiRequestCard";

const LONG = "第一段写了很久。第二段也写了很久。";
let n = 0;
let T: string;

function request(
	method: "input" | "editor" | "ask",
	extra: object = {},
): ExtensionUiRequest {
	const base = { type: "extension_ui_request", id: `r${++n}`, method };
	return (
		method === "ask"
			? {
					...base,
					questions: [
						{ id: "q", question: "怎么做？", options: [{ label: "甲" }] },
					],
				}
			: { ...base, title: "怎么做？", ...extra }
	) as ExtensionUiRequest;
}
const setPending = (threadId: string, pendingUi: ExtensionUiRequest[]) =>
	act(() =>
		getThreadStore(threadId).setState({ pendingUi, snapshotReceived: true }),
	);
/** 与线程页同样的挂法：第一条待答的卡 + 取回说明 */
function Dock({ threadId }: { threadId: string }) {
	const req = useThread(threadId, (s) => s.pendingUi[0]);
	return (
		<>
			{req && (
				<UiRequestCard key={req.id} threadId={threadId} req={req} queued={0} />
			)}
			<LostAnswers threadId={threadId} />
		</>
	);
}
const show = (threadId: string) =>
	render(<Dock key={threadId} threadId={threadId} />);
const box = () => screen.getByRole("textbox");
const type = (value: string) => fireEvent.change(box(), { target: { value } });

beforeEach(() => {
	T = `T-ask-${++n}`;
	resetThreadStores();
	vi.spyOn(realtime, "uiResponse").mockReturnValue(true);
});
afterEach(() => vi.restoreAllMocks());

describe.each(["input", "editor", "ask"] as const)("%s 提问", (method) => {
	it("换页卸载后回来接着写；别的线程的提问是空的；换页不用先确认", () => {
		const req = request(method);
		setPending(T, [req]);
		setPending(`${T}-b`, [request(method)]);
		const view = show(T);
		type(LONG);
		expect(needsLeaveConfirm()).toBe(false);
		view.unmount();
		const other = show(`${T}-b`);
		expect(box()).toHaveValue("");
		other.unmount();
		show(T);
		expect(box()).toHaveValue(LONG);
	});

	it("在别处作答：文字能复制或丢弃，不带到下一条提问，也不替它作答", () => {
		const req = request(method);
		const next = request(method);
		setPending(T, [req, next]);
		show(T);
		type(LONG);
		setPending(T, [next]);
		expect(box()).toHaveValue("");
		const lost = screen.getByTestId("ask-lost-answer");
		expect(lost).toHaveTextContent(LONG);
		expect(lost).toHaveTextContent("怎么做？");
		expect(screen.getByRole("button", { name: "复制" })).toBeVisible();
		expect(realtime.uiResponse).not.toHaveBeenCalled();
		fireEvent.click(screen.getByRole("button", { name: "不要了" }));
		expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
	});

	it("提交后草稿用完；没发出去时文字还在", () => {
		const req = request(method);
		setPending(T, [req]);
		show(T);
		type(LONG);
		vi.mocked(realtime.uiResponse).mockReturnValue(false);
		fireEvent.click(screen.getByRole("button", { name: "提交" }));
		expect(box()).toHaveValue(LONG);
		vi.mocked(realtime.uiResponse).mockReturnValue(true);
		fireEvent.click(screen.getByRole("button", { name: "提交" }));
		expect(screen.queryByRole("textbox")).toBeNull();
		expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
	});
});

it("提问超时：写的内容留着可取回", () => {
	vi.useFakeTimers();
	try {
		setPending(T, [request("editor", { timeout: 1000 })]);
		show(T);
		type(LONG);
		act(() => vi.advanceTimersByTime(1600));
		expect(screen.queryByRole("textbox")).toBeNull();
		expect(screen.getByTestId("ask-lost-answer")).toHaveTextContent(LONG);
	} finally {
		vi.useRealTimers();
	}
});

it("还没收到快照时不说提问没了；预填内容没改过的不提", () => {
	const req = request("editor", { prefill: "原文" });
	setPending(T, [req]);
	const view = show(T);
	type("改过");
	type("原文");
	setPending(T, []);
	expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
	setPending(T, [req]);
	type("改过");
	view.unmount();
	resetThreadStores();
	show(T);
	expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
});

it("密码不留在卡片之外：离开前要确认，回来是空的，也不显示在取回说明里", () => {
	setPending(T, [request("input", { secret: true })]);
	const view = show(T);
	const secret = () =>
		document.querySelector<HTMLInputElement>("input[type=password]");
	fireEvent.change(secret() as Element, { target: { value: "占位密码" } });
	expect(needsLeaveConfirm()).toBe(true);
	view.unmount();
	expect(needsLeaveConfirm()).toBe(false);
	show(T);
	expect(secret()).toHaveValue("");
	setPending(T, []);
	expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
});
