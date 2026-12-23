/**
 * 单条提问写到一半的回答：换页卸载后再回来接着写，只回到自己那条提问；自己提交、忽略后用完；在别处作答或过期时能取回文字，
 * 不带到下一条提问上；密码不留、离开前确认。
 */
import {
	act,
	fireEvent,
	render,
	renderHook,
	screen,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { needsLeaveConfirm } from "../../lib/leave-page";
import type { ExtensionUiRequest } from "../../omp/types";
import { OmpCommandError, realtime } from "../../realtime/socket";
import { clearAskDrafts } from "../../state/ask-drafts";
import { getComposerDraft } from "../../state/composer-drafts";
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
const stored = () => sessionStorage.getItem("oryn.askDrafts") ?? "";
const submit = () =>
	fireEvent.click(screen.getByRole("button", { name: "提交" }));
const retry = () =>
	fireEvent.click(screen.getByRole("button", { name: "重试" }));
const failed = (code: string) =>
	new OmpCommandError("extension_ui_response", code, "");

beforeEach(() => {
	T = `T-ask-${++n}`;
	resetThreadStores();
	clearAskDrafts();
	vi.spyOn(realtime, "answerUi").mockResolvedValue();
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
		expect(realtime.answerUi).not.toHaveBeenCalled();
		fireEvent.click(screen.getByRole("button", { name: "不要了" }));
		expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
	});

	it("服务端收下之后才清草稿；等待时卡片与草稿都在，也不能再交一次", async () => {
		let accept = () => {};
		vi.mocked(realtime.answerUi).mockReturnValue(
			new Promise((resolve) => {
				accept = resolve;
			}),
		);
		setPending(T, [request(method)]);
		show(T);
		type(LONG);
		submit();
		submit();
		expect(realtime.answerUi).toHaveBeenCalledTimes(1);
		expect(box()).toHaveValue(LONG);
		expect(box().closest("[inert]")).not.toBeNull();
		expect(stored()).toContain(LONG);
		// 收下的广播比回执先到：不说成「在别处作答」
		setPending(T, []);
		expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
		expect(stored()).toContain(LONG);
		await act(async () => accept());
		expect(stored()).not.toContain(LONG);
		expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
	});

	it("没送达：说明原因、内容还在；原样重试沿用同一个键，改过再交换新键", async () => {
		const answer = vi.mocked(realtime.answerUi);
		answer.mockRejectedValue(failed("timeout"));
		setPending(T, [request(method)]);
		show(T);
		type(LONG);
		await act(async () => submit());
		expect(screen.getByTestId("ask-send-status")).toHaveTextContent("请求超时");
		expect(box()).toHaveValue(LONG);
		expect(box().closest("[inert]")).toBeNull();
		await act(async () => retry());
		type(`${LONG}改`);
		await act(async () => submit());
		const keys = answer.mock.calls.map((c) => c[2]);
		expect(keys[1]).toBe(keys[0]);
		expect(keys[2]).not.toBe(keys[0]);
		fireEvent.click(screen.getByRole("button", { name: "放进输入框" }));
		expect(getComposerDraft(T).insert?.text).toBe(`${LONG}改`);
		answer.mockResolvedValue();
		await act(async () => retry());
		expect(screen.queryByRole("textbox")).toBeNull();
		expect(stored()).not.toContain(LONG);
	});

	it("别处抢先作答：不算交上了，文字能取回", async () => {
		vi.mocked(realtime.answerUi).mockRejectedValue(failed("ui_resolved"));
		setPending(T, [request(method)]);
		show(T);
		type(LONG);
		await act(async () => submit());
		const lost = screen.getByTestId("ask-lost-answer");
		expect(lost).toHaveTextContent(LONG);
		expect(lost).toHaveTextContent("没有提交");
	});
});

const STEPS = [
	{ id: "a", question: "叫什么名字？", options: [{ label: "甲" }] },
	{ id: "b", question: "发给谁？", options: [{ label: "乙" }] },
];
const stepsReq = () => ({ ...request("ask"), questions: STEPS }) as never;
const formReq = (fields: string) =>
	({
		type: "extension_ui_request",
		id: `r${++n}`,
		method: "form",
		html: `<form><h3>发布前确认</h3>${fields}</form>`,
	}) as ExtensionUiRequest;
const NOTE = `<label>说明 <textarea name="note"></textarea></label>`;
const VERSION = `<fieldset><legend>选哪版</legend>
	<label><input type="radio" name="v" value="A"> A</label>
	<label><input type="radio" name="v" value="B"> B</label></fieldset>`;
const field = (name: string) =>
	document.querySelector(`[name="${name}"]`) as HTMLInputElement;
const write = (name: string, value: string) =>
	fireEvent.change(field(name), { target: { value } });

describe("表单提问", () => {
	it("换页卸载后回来接着填，不用先确认；提交的就是接着填的内容", async () => {
		setPending(T, [formReq(NOTE + VERSION)]);
		const view = show(T);
		write("note", LONG);
		fireEvent.click(screen.getByRole("radio", { name: "B" }));
		expect(needsLeaveConfirm()).toBe(false);
		view.unmount();
		show(T);
		expect(field("note")).toHaveValue(LONG);
		expect(screen.getByRole("radio", { name: "B" })).toBeChecked();
		await act(async () => submit());
		expect(realtime.answerUi).toHaveBeenCalledWith(
			T,
			expect.objectContaining({ data: { note: LONG, v: "B" } }),
			expect.any(String),
		);
		expect(stored()).not.toContain(LONG);
	});

	it("在别处作答：只取回写过的文字；同名字段的下一张表单是空的", () => {
		const next = formReq(NOTE);
		setPending(T, [formReq(NOTE + VERSION), next]);
		show(T);
		write("note", LONG);
		fireEvent.click(screen.getByRole("radio", { name: "B" }));
		setPending(T, [next]);
		expect(field("note")).toHaveValue("");
		const lost = screen.getByTestId("ask-lost-answer");
		expect(lost).toHaveTextContent("发布前确认");
		expect(lost).toHaveTextContent(LONG);
	});

	it("只勾了选项：提问没了就清掉，不提示", () => {
		setPending(T, [formReq(VERSION)]);
		show(T);
		fireEvent.click(screen.getByRole("radio", { name: "B" }));
		expect(stored()).toContain(T);
		setPending(T, []);
		expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
		expect(stored()).not.toContain(T);
	});

	it.each([
		["密码框", `<label>进门用 <input type="password" name="x"></label>`],
		["题干要密钥", `<label>API Key： <input name="x"></label>`],
		["题干在前一段", `<p>请输入部署密码：</p><input name="x">`],
		[
			"题干在占位文字",
			`<label>填这里 <input name="x" placeholder="API Key"></label>`,
		],
		["字段名是令牌", `<label>填这里 <input name="access_token"></label>`],
	])("%s：不留草稿、离开先确认、不取回；其余字段照常保留", (_, secret) => {
		const name = secret.includes("access_token") ? "access_token" : "x";
		setPending(T, [formReq(NOTE + secret)]);
		const view = show(T);
		write("note", LONG);
		write(name, "占位值");
		expect(needsLeaveConfirm()).toBe(true);
		expect(stored()).toContain(LONG);
		expect(stored()).not.toContain("占位值");
		view.unmount();
		show(T);
		expect(field("note")).toHaveValue(LONG);
		expect(field(name)).toHaveValue("");
		write(name, "占位值");
		setPending(T, []);
		expect(screen.getByTestId("ask-lost-answer")).not.toHaveTextContent(
			"占位值",
		);
	});

	it("题干只是提到密钥：换页还在，但不写进 sessionStorage", () => {
		setPending(T, [
			formReq(`<label>密钥放在哪个文件里？ <input name="x"></label>`),
		]);
		const view = show(T);
		write("x", LONG);
		expect(needsLeaveConfirm()).toBe(false);
		expect(stored()).not.toContain(LONG);
		view.unmount();
		show(T);
		expect(field("x")).toHaveValue(LONG);
	});
});

it("分步提问在别处作答：各题写过的文字按题取回，不替它作答", () => {
	setPending(T, [stepsReq()]);
	show(T);
	type(LONG);
	fireEvent.click(screen.getByRole("button", { name: "下一步" }));
	type("发给自己");
	setPending(T, []);
	const lost = screen.getByTestId("ask-lost-answer");
	expect(lost).toHaveTextContent("叫什么名字？（共 2 题）");
	expect(lost).toHaveTextContent(LONG);
	expect(lost).toHaveTextContent("发给谁？ 发给自己");
	expect(realtime.answerUi).not.toHaveBeenCalled();
	fireEvent.click(screen.getByRole("button", { name: "不要了" }));
	expect(stored()).not.toContain(LONG);
});

describe("要密钥的题带选项，在「其他回答」里填了密钥", () => {
	const KEY = {
		id: "k",
		question: "请输入 API Key",
		options: [{ label: "跳过" }],
	};
	it.each<[string, () => ExtensionUiRequest]>([
		["单题", () => ({ ...request("ask"), questions: [KEY] }) as never],
		[
			"分步",
			() => ({ ...request("ask"), questions: [KEY, STEPS[0]] }) as never,
		],
		[
			"表单",
			() =>
				formReq(`<fieldset><legend>请输入 API Key</legend>
				<label><input type="radio" name="k" value="skip"> 跳过</label>
				<label><input type="radio" name="k" value="later"> 以后再说</label></fieldset>`),
		],
	])("%s：离开先确认，不留草稿，失效后不显示", (_, make) => {
		setPending(T, [make()]);
		const view = show(T);
		type("占位密钥");
		expect(needsLeaveConfirm()).toBe(true);
		expect(stored()).not.toContain("占位密钥");
		view.unmount();
		show(T);
		expect(box()).toHaveValue("");
		type("占位密钥");
		setPending(T, []);
		expect(screen.queryByText(/占位密钥/)).toBeNull();
	});

	it("只选了选项也不留，离开先确认", () => {
		setPending(T, [{ ...request("ask"), questions: [KEY] } as never]);
		show(T);
		fireEvent.click(screen.getByRole("radio"));
		expect(needsLeaveConfirm()).toBe(true);
	});
});

it("刷新页面：读回这个标签页存下的草稿，形状不对的丢弃", async () => {
	setPending(T, [request("editor")]);
	show(T);
	type(LONG);
	const saved = JSON.parse(stored());
	sessionStorage.setItem(
		"oryn.askDrafts",
		JSON.stringify({ ...saved, bad: [{ reqId: 1 }], worse: "x" }),
	);
	vi.resetModules();
	// 草稿在模块加载时读回：重新加载一份模块才等于刷新页面，静态导入测不到
	const fresh = await import("../../state/ask-drafts");
	const { result } = renderHook(() =>
		["bad", "worse", T].map((id) => fresh.useAskDrafts(id)),
	);
	expect(result.current[0]).toEqual([]);
	expect(result.current[1]).toEqual([]);
	expect(result.current[2]?.map(fresh.writtenText)).toEqual([LONG]);
});

it("题干提到密码的回答：不写盘、刷新前询问；提问没了只能复制或丢弃，不能放进会同步的输入框", async () => {
	const unload = () => {
		const e = new Event("beforeunload", { cancelable: true });
		window.dispatchEvent(e);
		return e.defaultPrevented;
	};
	vi.mocked(realtime.answerUi).mockRejectedValue(failed("timeout"));
	setPending(T, [request("input", { title: "数据库密码是什么" })]);
	show(T);
	expect(unload()).toBe(false);
	type("占位密钥");
	expect(stored()).not.toContain("占位密钥");
	expect(unload()).toBe(true);
	const toComposer = () => screen.queryByRole("button", { name: "放进输入框" });
	await act(async () => submit());
	expect(screen.getByTestId("ask-send-status")).toBeVisible();
	expect(toComposer()).toBeNull();
	setPending(T, []);
	expect(screen.getByTestId("ask-lost-answer")).toHaveTextContent("占位密钥");
	expect(toComposer()).toBeNull();
	fireEvent.click(screen.getByRole("button", { name: "不要了" }));
	expect(screen.queryByText("占位密钥")).toBeNull();
	expect(unload()).toBe(false);
});

/** 刷新：线程状态重来，草稿从 sessionStorage 读回（模块内的副本与它一致）。 */
it.each([
	["快照里有这次作答：已收下，不再提示", true],
	["快照里没有：说明没能确认，文字可取回", false],
])("提交后、等到回执前刷新。%s", async (_, accepted) => {
	const answer = vi.mocked(realtime.answerUi);
	answer.mockRejectedValue(failed("disconnected"));
	const req = request("editor");
	setPending(T, [req]);
	const view = show(T);
	type(LONG);
	await act(async () => submit());
	const key = answer.mock.calls[0]?.[2];
	view.unmount();
	resetThreadStores();
	act(() =>
		getThreadStore(T).setState({
			snapshotReceived: true,
			answeredUi: accepted ? [{ requestId: req.id, key }] : [],
		}),
	);
	show(T);
	if (accepted) {
		expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
		expect(stored()).not.toContain(LONG);
	} else {
		const lost = screen.getByTestId("ask-lost-answer");
		expect(lost).toHaveTextContent(LONG);
		expect(lost).toHaveTextContent("没能确认");
	}
});

it("提问超时：写的内容留着可取回", async () => {
	vi.useFakeTimers();
	try {
		setPending(T, [request("editor", { timeout: 1000 })]);
		show(T);
		type(LONG);
		await act(() => vi.advanceTimersByTimeAsync(1600));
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
