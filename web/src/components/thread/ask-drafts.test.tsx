/**
 * 单条提问写到一半的回答：换页卸载后再回来接着写，只回到自己那条提问；自己提交、忽略后用完；在别处作答或过期时能取回文字，
 * 不带到下一条提问上。回答只留在本页内存里，哪里都不写。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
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
	render(
		<QueryClientProvider client={new QueryClient()}>
			<Dock key={threadId} threadId={threadId} />
		</QueryClientProvider>,
	);
const box = () => screen.getByRole("textbox");
const type = (value: string) => fireEvent.change(box(), { target: { value } });
const stored = () =>
	JSON.stringify([{ ...sessionStorage }, { ...localStorage }]);
const toComposer = () => screen.queryByRole("button", { name: "放进输入框" });
/** 刷新、关页面前浏览器会不会问 */
const unload = () => {
	const e = new Event("beforeunload", { cancelable: true });
	window.dispatchEvent(e);
	return e.defaultPrevented;
};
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
		// 收下的广播比回执先到：不说成「在别处作答」
		setPending(T, []);
		expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
		expect(unload()).toBe(true);
		await act(async () => accept());
		expect(unload()).toBe(false);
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
		// 「重试」发的是上次那份，改写之后不能再给
		expect(screen.queryByRole("button", { name: "重试" })).toBeNull();
		expect(screen.getByTestId("ask-send-status")).toHaveTextContent("改写过");
		await act(async () => submit());
		const keys = answer.mock.calls.map((c) => c[2]);
		expect(keys[1]).toBe(keys[0]);
		expect(keys[2]).not.toBe(keys[0]);
		expect(screen.getByRole("button", { name: "复制" })).toBeVisible();
		expect(toComposer()).toBeNull();
		answer.mockResolvedValue();
		await act(async () => retry());
		expect(screen.queryByRole("textbox")).toBeNull();
		expect(unload()).toBe(false);
	});

	it("没送达后改写、再提交被拒：说明先前那份可能已收下，新写的能取回", async () => {
		const answer = vi.mocked(realtime.answerUi);
		answer.mockRejectedValue(failed("timeout"));
		setPending(T, [request(method)]);
		show(T);
		type("先前那份");
		await act(async () => submit());
		type(LONG);
		answer.mockRejectedValue(failed("ui_resolved"));
		await act(async () => submit());
		expect(answer.mock.calls.map((c) => JSON.stringify(c[1]))[1]).toContain(
			LONG,
		);
		const lost = screen.getByTestId("ask-lost-answer");
		expect(lost).toHaveTextContent(LONG);
		expect(lost).toHaveTextContent("没能确认");
	});

	it("等回执期间又改过：收下的是先前那份，改过的留着能取回", async () => {
		let accept = () => {};
		vi.mocked(realtime.answerUi).mockReturnValue(
			new Promise((resolve) => {
				accept = resolve;
			}),
		);
		setPending(T, [request(method)]);
		show(T);
		type("先前那份");
		submit();
		type(LONG);
		await act(async () => accept());
		const lost = screen.getByTestId("ask-lost-answer");
		expect(lost).toHaveTextContent(LONG);
		expect(lost).toHaveTextContent("之后改写的这份没有交上去");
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
			expect.any(Function),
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
		setPending(T, []);
		expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
	});

	it("密码框：换页还在，取回时先遮住", () => {
		const secret = `<label>部署密码 <input name="x" type="password"></label>`;
		const name = "x";
		setPending(T, [formReq(NOTE + secret)]);
		const view = show(T);
		write("note", LONG);
		write(name, "占位值");
		expect(needsLeaveConfirm()).toBe(false);
		expect(stored()).not.toContain("占位值");
		view.unmount();
		show(T);
		expect(field("note")).toHaveValue(LONG);
		expect(field(name)).toHaveValue("占位值");
		setPending(T, []);
		const lost = screen.getByTestId("ask-lost-answer");
		expect(lost).toHaveTextContent(LONG);
		expect(lost).not.toHaveTextContent("占位值");
		fireEvent.click(screen.getByRole("button", { name: "显示内容" }));
		expect(lost).toHaveTextContent("占位值");
	});

	it("没送达后改写：没有「重试」，提交的是新写的", async () => {
		const answer = vi.mocked(realtime.answerUi);
		answer.mockRejectedValueOnce(failed("disconnected"));
		setPending(T, [formReq(NOTE)]);
		show(T);
		write("note", "先前那份");
		await act(async () => submit());
		write("note", LONG);
		expect(screen.queryByRole("button", { name: "重试" })).toBeNull();
		await act(async () => submit());
		expect(answer.mock.calls[1]?.[1]).toMatchObject({ data: { note: LONG } });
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
	expect(unload()).toBe(false);
});

it("分步提问没送达后回去改写：没有「重试」，汇总页提交的是新写的", async () => {
	const answer = vi.mocked(realtime.answerUi);
	answer.mockRejectedValueOnce(failed("disconnected"));
	setPending(T, [stepsReq()]);
	show(T);
	type("先前那份");
	fireEvent.click(screen.getByRole("button", { name: "下一步" }));
	type("发给自己");
	fireEvent.click(screen.getByRole("button", { name: "检查回答" }));
	await act(async () => submit());
	expect(screen.getByRole("button", { name: "重试" })).toBeVisible();
	fireEvent.click(screen.getByRole("button", { name: /叫什么名字/ }));
	type(LONG);
	expect(screen.queryByRole("button", { name: "重试" })).toBeNull();
	fireEvent.click(screen.getByRole("button", { name: "回到汇总" }));
	await act(async () => submit());
	expect(answer.mock.calls[1]?.[1]).toMatchObject({
		answers: [{ customInput: LONG }, { customInput: "发给自己" }],
	});
});

it("忽略没送达之后才写的：「重试」会再忽略一次，不再给", async () => {
	vi.mocked(realtime.answerUi).mockRejectedValue(failed("disconnected"));
	setPending(T, [request("editor")]);
	show(T);
	await act(async () =>
		fireEvent.click(screen.getByRole("button", { name: "忽略" })),
	);
	expect(screen.getByRole("button", { name: "重试" })).toBeVisible();
	type(LONG);
	expect(screen.queryByRole("button", { name: "重试" })).toBeNull();
});

it("提问超时：写的内容留着可取回", async () => {
	vi.useFakeTimers();
	try {
		setPending(T, [request("editor", { timeout: 1000, orynAt: Date.now() })]);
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

it("Core 标明是密码的：换页回来还在，取回时先遮住", () => {
	setPending(T, [request("input", { secret: true })]);
	const view = show(T);
	const secret = () =>
		document.querySelector<HTMLInputElement>("input[type=password]");
	fireEvent.change(secret() as Element, { target: { value: "占位密码" } });
	expect(stored()).not.toContain("占位密码");
	view.unmount();
	show(T);
	expect(secret()).toHaveValue("占位密码");
	setPending(T, []);
	expect(screen.getByTestId("ask-lost-answer")).not.toHaveTextContent(
		"占位密码",
	);
	expect(screen.getByRole("button", { name: "显示内容" })).toBeVisible();
});

describe("回答只留在内存里", () => {
	// 不能是数字或 a–f：存储里有随机的十六进制编号，会碰巧含有它
	const ANSWER = "鹿鸣呦呦食野";
	const make = {
		单条: () => request("input"),
		长文: () => request("editor"),
		单题: () => request("ask"),
		分步: () => stepsReq() as ExtensionUiRequest,
		表单: () => formReq(NOTE),
	};
	const fill = () => {
		for (let i = 1; i <= ANSWER.length; i++) type(ANSWER.slice(0, i));
	};
	it.each(Object.entries(make))(
		"%s：逐字写、提交途中、没送达、别处先答都没写进存储与输入框；只能复制或丢弃",
		async (name, req) => {
			const set = vi.spyOn(Storage.prototype, "setItem");
			let lose = (_: Error) => {};
			vi.mocked(realtime.answerUi).mockReturnValue(
				new Promise((_, reject) => {
					lose = reject;
				}),
			);
			setPending(T, [req()]);
			show(T);
			fill();
			expect(unload()).toBe(true);
			if (name === "分步") {
				fireEvent.click(screen.getByRole("button", { name: "下一步" }));
				type("自己");
				fireEvent.click(screen.getByRole("button", { name: "检查回答" }));
			}
			submit();
			await act(async () => lose(failed("disconnected")));
			expect(screen.getByTestId("ask-send-status")).toBeVisible();
			expect(toComposer()).toBeNull();
			setPending(T, []);
			expect(screen.getByTestId("ask-undelivered")).toHaveTextContent(ANSWER);
			expect(screen.getByRole("button", { name: "复制" })).toBeVisible();
			expect(toComposer()).toBeNull();
			expect(getComposerDraft(T)).toMatchObject({ text: "", insert: null });
			for (const call of set.mock.calls)
				expect(call.join(" ")).not.toContain(ANSWER.slice(0, 4));
			fireEvent.click(screen.getByRole("button", { name: "不要了" }));
			expect(unload()).toBe(false);
		},
	);

	/** 刷新：模块重新加载，只剩 sessionStorage 里的东西。 */
	async function reload() {
		vi.resetModules();
		const drafts = await import("../../state/ask-drafts");
		const stores = await import("../../state/stores");
		const { LostAnswers: Lost } = await import("./LostAnswers");
		const { UiRequestCard: Card } = await import("./UiRequestCard");
		return { drafts, stores, Lost, Card };
	}
	async function submitThenReload() {
		const req = request("editor");
		vi.mocked(realtime.answerUi).mockRejectedValue(failed("disconnected"));
		setPending(T, [req]);
		const view = show(T);
		type(ANSWER);
		await act(async () => submit());
		const key = vi.mocked(realtime.answerUi).mock.calls[0]?.[2] ?? "";
		expect(JSON.parse(sessionStorage.getItem("oryn.askSent") ?? "")).toEqual({
			[T]: { [req.id]: key },
		});
		view.unmount();
		return { req, key, ...(await reload()) };
	}

	it("提交后没等到回执就刷新、快照里有这次作答：不提示，键也清掉", async () => {
		const { req, key, stores, Lost } = await submitThenReload();
		stores.getThreadStore(T).setState({
			snapshotReceived: true,
			answeredUi: [{ requestId: req.id, key }],
		});
		render(<Lost threadId={T} />);
		expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
		expect(sessionStorage.getItem("oryn.askSent")).toBeNull();
	});

	it("快照里没有：说明没能确认，没有内容可复制；看过就清掉", async () => {
		const { stores, Lost } = await submitThenReload();
		stores.getThreadStore(T).setState({ snapshotReceived: true });
		render(<Lost threadId={T} />);
		const lost = screen.getByTestId("ask-lost-answer");
		expect(lost).toHaveTextContent("没能确认");
		expect(screen.queryByRole("button", { name: "复制" })).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "知道了" }));
		expect(sessionStorage.getItem("oryn.askSent")).toBeNull();
	});

	it("提问还在：说明那次没送达、要重新填写", async () => {
		const { req, stores, Card } = await submitThenReload();
		stores
			.getThreadStore(T)
			.setState({ snapshotReceived: true, pendingUi: [req] });
		render(<Card threadId={T} req={req} queued={0} />);
		expect(box()).toHaveValue("");
		expect(screen.getByTestId("ask-send-status")).toHaveTextContent(
			"请重新填写",
		);
	});

	it("以前的版本写在 sessionStorage 里的回答：打开页面就删掉", async () => {
		sessionStorage.setItem("oryn.askDrafts", `{"T-1":"${ANSWER}"}`);
		await reload();
		expect(stored()).not.toContain(ANSWER);
	});
});

describe("提问随环境一起没了、回答没有送达", () => {
	const sent = () => vi.spyOn(realtime, "cmd").mockResolvedValue({});

	it("只点了选项的提问：选的内容留着，可以作为消息发给 agent", async () => {
		const cmd = sent();
		vi.mocked(realtime.answerUi).mockRejectedValue(
			failed("answer_undelivered"),
		);
		const req = {
			type: "extension_ui_request",
			id: "sel-1",
			method: "select",
			title: "用哪个库？",
			options: ["甲", "乙"],
		} as ExtensionUiRequest;
		setPending(T, [req]);
		show(T);
		await act(async () =>
			fireEvent.click(screen.getByRole("button", { name: "乙" })),
		);
		// 环境还没换：提问留着，说明原因、可以重试
		expect(screen.getByTestId("ask-send-status")).toHaveTextContent(
			"线程的环境暂时连不上",
		);
		expect(screen.getByRole("button", { name: "重试" })).toBeVisible();
		setPending(T, []);
		const lost = screen.getByTestId("ask-undelivered");
		expect(lost).toHaveTextContent("用哪个库？");
		expect(lost).toHaveTextContent("没有送达");
		expect(lost).toHaveTextContent("乙");
		await act(async () =>
			fireEvent.click(screen.getByRole("button", { name: "作为消息发送" })),
		);
		expect(cmd.mock.calls[0]?.[1]).toMatchObject({
			type: "prompt",
			message: "回答刚才的提问「用哪个库？」：\n乙",
		});
		expect(screen.queryByTestId("ask-undelivered")).toBeNull();
	});

	it("作为消息发送：agent 写在标题、选项、题干、预填里的密钥引用不生效，主人写的照常生效", async () => {
		const cmd = sent();
		vi.mocked(realtime.answerUi).mockRejectedValue(
			failed("answer_undelivered"),
		);
		const resend = async (req: object, answer: () => void) => {
			setPending(T, [
				{ type: "extension_ui_request", ...req } as ExtensionUiRequest,
			]);
			const view = show(T);
			await act(async () => answer());
			setPending(T, []);
			await act(async () =>
				fireEvent.click(screen.getByRole("button", { name: "作为消息发送" })),
			);
			view.unmount();
			return cmd.mock.calls.at(-1)?.[1];
		};
		// 只点了选项
		expect(
			await resend(
				{
					id: "sel-ref",
					method: "select",
					title: "用 @s:agent-title？",
					options: ["用 @s:agent-option", "不用"],
				},
				() =>
					fireEvent.click(
						screen.getByRole("button", { name: "用 @s:agent-option" }),
					),
			),
		).toMatchObject({
			message: "回答刚才的提问「用 @ s:agent-title？」：\n用 @ s:agent-option",
		});
		// 预填的改过几个字，又自己写了一个引用
		expect(
			await resend(
				{
					id: "edit-ref",
					method: "editor",
					title: "怎么做？",
					prefill: "照 @s:agent-prefill 来",
				},
				() => {
					type("照 @s:agent-prefill 来，用 @s:mine");
					submit();
				},
			),
		).toMatchObject({
			message:
				"回答刚才的提问「怎么做？」：\n照 @ s:agent-prefill 来，用 @s:mine",
		});
		// 表单：每题的题干与选中的选项
		expect(
			await resend(
				{
					id: "form-ref",
					method: "form",
					html: `<form><fieldset><legend>部署 @s:agent-legend</legend><label><input type="radio" name="env" value="用 @s:agent-value"> 用密钥部署</label><label><input type="radio" name="env" value="b"> 不用</label></fieldset><label>备注 <input type="text" name="note"></label></form>`,
				},
				() => {
					fireEvent.click(screen.getByRole("radio", { name: /用密钥部署/ }));
					fireEvent.change(screen.getByRole("textbox", { name: /备注/ }), {
						target: { value: "快点" },
					});
					fireEvent.click(screen.getByRole("button", { name: "提交" }));
				},
			),
		).toSatisfy((frame: { message: string }) => {
			expect(frame.message).toContain("agent-value");
			expect(frame.message).toContain("快点");
			expect(frame.message).not.toContain("@s:");
			return true;
		});
	});

	it("写了字的提问：内容留着；无法确认的如实说明；发送失败时不丢", async () => {
		sent().mockRejectedValue(failed("disconnected"));
		vi.mocked(realtime.answerUi).mockRejectedValue(
			failed("answer_unconfirmed"),
		);
		setPending(T, [request("editor")]);
		show(T);
		type(LONG);
		await act(async () => submit());
		setPending(T, []);
		const lost = screen.getByTestId("ask-undelivered");
		expect(lost).toHaveTextContent("没能确认");
		expect(lost).toHaveTextContent(LONG);
		await act(async () =>
			fireEvent.click(screen.getByRole("button", { name: "作为消息发送" })),
		);
		expect(screen.getByTestId("ask-undelivered")).toHaveTextContent(LONG);
		fireEvent.click(screen.getByRole("button", { name: "不要了" }));
		expect(screen.queryByTestId("ask-undelivered")).toBeNull();
		expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
	});
});
