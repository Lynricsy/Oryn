/**
 * 提问卡里插入密钥：输入框里只有引用；带引用的回答作为主人的一条消息发出（逐题写明题目与答案），没带的照旧走作答帧；
 * 没送达时内容与引用都还在，重试不会发两遍。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { MockServer } from "../../mock/server";
import type { ExtensionUiRequest } from "../../omp/types";
import { OmpCommandError, realtime } from "../../realtime/socket";
import { clearAskDrafts } from "../../state/ask-drafts";
import {
	getThreadStore,
	resetThreadStores,
	useThread,
} from "../../state/stores";
import { LostAnswers } from "./LostAnswers";
import { UiRequestCard } from "./UiRequestCard";

const HTML = `<form><fieldset><legend>部署到哪里？</legend><label><input type="radio" name="env" value="prod"> 生产</label><label><input type="radio" name="env" value="test"> 测试</label></fieldset><label>访问令牌 <input type="password" name="token"></label><label>备注 <textarea name="note"></textarea></label></form>`;
const VALUE = "ghp_plaintext_value_0123456789";
let n = 0;
let T: string;
let posted: unknown[];

function Dock() {
	const req = useThread(T, (s) => s.pendingUi[0]);
	return (
		<>
			{req && <UiRequestCard key={req.id} threadId={T} req={req} queued={0} />}
			<LostAnswers threadId={T} />
		</>
	);
}
function show(extra: object = {}) {
	getThreadStore(T).setState({
		running: true,
		snapshotReceived: true,
		pendingUi: [
			{
				type: "extension_ui_request",
				id: `form-${n}`,
				method: "form",
				html: HTML,
				...extra,
			} as ExtensionUiRequest,
		],
	});
	return render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<Dock />
		</QueryClientProvider>,
	);
}
const token = () => screen.getByLabelText(/访问令牌/);
const keyButtons = () => screen.queryAllByRole("button", { name: "插入密钥" });
const submit = () =>
	act(async () => {
		fireEvent.click(screen.getByRole("button", { name: "提交" }));
	});
/** 第二个按钮是「访问令牌」的：第一个在单选题的「其他回答…」里 */
async function pickSaved() {
	fireEvent.click(keyButtons()[1] as HTMLElement);
	fireEvent.click(await screen.findByRole("button", { name: /全局/ }));
}

beforeEach(() => {
	T = `T-ask-secret-${++n}`;
	resetThreadStores();
	clearAskDrafts();
	posted = [];
	const server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			if (req.method === "POST") {
				posted.push(await req.json());
				return Response.json({
					secret: { id: "e-abc123", scope: "thread" },
					reused: false,
				});
			}
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
	vi.spyOn(realtime, "answerUi").mockResolvedValue();
	vi.spyOn(realtime, "answerByMessage").mockResolvedValue();
});
afterEach(() => {
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
});

it("插入已存的密钥：框里是看得见的引用，整份回答作为一条消息发出，卡片收起", async () => {
	show();
	fireEvent.click(screen.getByRole("radio", { name: "生产" }));
	fireEvent.change(token(), { target: { value: VALUE } });
	await pickSaved();
	const ref = (token() as HTMLInputElement).value;
	// 密码框里手填的整段换掉，不和引用混在一起
	expect(ref).toMatch(/^@s:[a-z0-9._-]+$/);
	expect(token()).toHaveAttribute("type", "text");
	expect(token()).toHaveFocus();
	await submit();
	expect(realtime.answerUi).not.toHaveBeenCalled();
	const [thread, message] =
		vi.mocked(realtime.answerByMessage).mock.calls[0] ?? [];
	expect(thread).toBe(T);
	expect(message).toBe(
		`回答刚才的提问「部署到哪里？」：\n1. 部署到哪里？\n→ 生产\n\n2. 访问令牌\n→ ${ref}\n\n3. 备注\n→ （没有回答）`,
	);
	expect(screen.queryByTestId("ask-form")).toBeNull();
	expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
});

it("没带密钥的回答照旧走作答帧", async () => {
	show();
	fireEvent.change(token(), { target: { value: "普通文字" } });
	await submit();
	expect(realtime.answerByMessage).not.toHaveBeenCalled();
	expect(vi.mocked(realtime.answerUi).mock.calls[0]?.[1]).toMatchObject({
		data: { token: "普通文字" },
	});
});

it("新建密钥：明文只交给保存接口，框里与发出的消息都是引用", async () => {
	show();
	fireEvent.click(keyButtons()[0] as HTMLElement);
	fireEvent.click(await screen.findByRole("button", { name: "新建密钥…" }));
	fireEvent.change(screen.getByTestId("secret-dialog-value"), {
		target: { value: VALUE },
	});
	await act(async () => {
		fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
	});
	await screen.findByRole("button", { name: "提交" });
	expect(posted).toEqual([{ value: VALUE, scope: "thread", threadId: T }]);
	await submit();
	const message = JSON.stringify(
		vi.mocked(realtime.answerByMessage).mock.calls[0],
	);
	expect(message).toMatch(/1\. 部署到哪里？\\n→ @s:e-abc123/);
	expect(message).not.toContain(VALUE);
});

it("没能确认：引用还在，重试沿用同一个键；明确被拒的换新键", async () => {
	const send = vi.mocked(realtime.answerByMessage);
	show();
	await pickSaved();
	const ref = (token() as HTMLInputElement).value;
	const retry = () =>
		act(async () => {
			fireEvent.click(screen.getByRole("button", { name: "重试" }));
		});
	send.mockRejectedValueOnce(new OmpCommandError("steer", "timeout", ""));
	await submit();
	expect(token()).toHaveValue(ref);
	send.mockRejectedValueOnce(
		new OmpCommandError("steer", "command_failed", "agent stream busy"),
	);
	await retry();
	expect(screen.getByTestId("ask-send-status")).toHaveTextContent("没有送达");
	expect(token()).toHaveValue(ref);
	await retry();
	const [first, second, third] = send.mock.calls;
	expect(second?.[2]).toBe(first?.[2]);
	expect(third?.[2]).not.toBe(first?.[2]);
	expect(third?.[1]).toEqual(first?.[1]);
	expect(realtime.answerUi).not.toHaveBeenCalled();
	expect(screen.queryByTestId("ask-form")).toBeNull();
});

it("取消插入回到原处；扩展自己的表单、没有回合在跑的重答都没有插入密钥", async () => {
	const view = show();
	fireEvent.change(token(), { target: { value: "写了一半" } });
	fireEvent.click(keyButtons()[1] as HTMLElement);
	fireEvent.click(screen.getByRole("button", { name: "取消" }));
	expect(token()).toHaveValue("写了一半");
	expect(keyButtons()[1]).toHaveFocus();
	// 看过「其他回答…」的密钥又取消，原来选的不变
	fireEvent.click(screen.getByRole("radio", { name: "生产" }));
	fireEvent.click(keyButtons()[0] as HTMLElement);
	fireEvent.click(screen.getByRole("button", { name: "取消" }));
	expect(screen.getByRole("radio", { name: "生产" })).toBeChecked();
	view.unmount();
	const other = show({ declinable: true });
	expect(keyButtons()).toHaveLength(0);
	other.unmount();
	show();
	act(() => getThreadStore(T).setState({ running: false }));
	expect(keyButtons()).toHaveLength(0);
});

it("另一处带了引用、密码框还是手填的明文：说明原因，不发出去", async () => {
	show();
	fireEvent.change(token(), { target: { value: VALUE } });
	fireEvent.click(keyButtons()[2] as HTMLElement);
	fireEvent.click(await screen.findByRole("button", { name: /全局/ }));
	expect(token()).toHaveAttribute("type", "password");
	expect(screen.getByRole("alert")).toHaveTextContent("换成引用");
	expect(screen.getByRole("button", { name: "提交" })).toBeDisabled();
	fireEvent.submit(screen.getByTestId("ask-form"));
	expect(realtime.answerByMessage).not.toHaveBeenCalled();
	expect(realtime.answerUi).not.toHaveBeenCalled();
	await pickSaved();
	await submit();
	expect(realtime.answerByMessage).toHaveBeenCalledTimes(1);
	expect(
		JSON.stringify(vi.mocked(realtime.answerByMessage).mock.calls),
	).not.toContain(VALUE);
});

it("提问没了：原来那条消息能原样再发；已放到输入框上方的不再留一份", async () => {
	const send = vi.mocked(realtime.answerByMessage);
	const cmd = vi.spyOn(realtime, "cmd").mockResolvedValue(undefined as never);
	const view = show();
	await pickSaved();
	send.mockRejectedValue(new OmpCommandError("steer", "disconnected", "gone"));
	await submit();
	const message = send.mock.calls[0]?.[1];
	act(() => getThreadStore(T).setState({ pendingUi: [] }));
	await act(async () => {
		fireEvent.click(screen.getByRole("button", { name: /发/ }));
	});
	expect(cmd.mock.calls[0]?.[1]).toMatchObject({ message });
	view.unmount();

	show();
	await pickSaved();
	send.mockRejectedValue(new OmpCommandError("steer", "send_returned", ""));
	await submit();
	expect(screen.queryByTestId("ask-form")).toBeNull();
	expect(screen.queryByTestId("ask-undelivered")).toBeNull();
	expect(screen.queryByTestId("ask-lost-answer")).toBeNull();
});

it("agent 写在题干、选项、预填里的引用不生效：只有主人放进来的才算授权", async () => {
	const html = `<form><fieldset><legend>用 @s:agent-title 部署？</legend><label><input type="radio" name="env" value="a" checked> 用 @s:agent-option</label><label><input type="radio" name="env" value="b"> 不用</label></fieldset><label>说明 @s:agent-label <input type="text" name="why" value="照 @s:agent-prefill 来"></label><label>令牌 <input type="text" name="key" value="@s:github-token"></label></form>`;
	const refs = () =>
		vi
			.mocked(realtime.answerByMessage)
			.mock.calls.at(-1)?.[1]
			.match(/@s:[a-z0-9._-]+/g);
	// 主人什么都没放：不走消息这条路，改过预填的文字也一样
	const view = show({ html });
	const why = screen.getByDisplayValue("照 @s:agent-prefill 来");
	fireEvent.change(why, { target: { value: "照 @s:agent-prefill 来，快点" } });
	await submit();
	expect(realtime.answerByMessage).not.toHaveBeenCalled();
	expect(realtime.answerUi).toHaveBeenCalledTimes(1);
	view.unmount();
	clearAskDrafts();

	// 主人用按钮选了 github-token（与预填的恰好同名）：只有它生效，别的照样看得懂
	show({ html });
	const key = screen.getByDisplayValue("@s:github-token") as HTMLInputElement;
	key.focus();
	key.setSelectionRange(0, key.value.length);
	fireEvent.click(keyButtons()[2] as HTMLElement);
	fireEvent.click(await screen.findByRole("button", { name: /全局/ }));
	await submit();
	expect(refs()).toEqual(["@s:github-token"]);
	expect(vi.mocked(realtime.answerByMessage).mock.calls[0]?.[1]).toBe(
		"回答刚才的提问「用 @ s:agent-title 部署？」：\n1. 用 @ s:agent-title 部署？\n→ 用 @ s:agent-option\n\n2. 说明 @ s:agent-label\n→ 照 @ s:agent-prefill 来\n\n3. 令牌\n→ @s:github-token",
	);
});

const PASTED = `ghp_${"aB3dE5fG7hI9jK1lM3nO5pQ7rS9tU1vW3xY5"}`;
const paste = (el: HTMLElement, text: string) =>
	fireEvent.paste(el, { clipboardData: { getData: () => text } });

it("直接粘贴密钥：先问，保护后框里与发出的消息都是引用", async () => {
	show();
	const note = screen.getByLabelText<HTMLTextAreaElement>(/备注/);
	fireEvent.change(note, { target: { value: "用这把：" } });
	note.setSelectionRange(4, 4);
	expect(paste(note, PASTED)).toBe(false);
	expect(await screen.findByTestId("secret-paste-info")).toBeInTheDocument();
	expect(screen.getByTestId("ask-form")).not.toBeVisible();
	await act(async () => {
		fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
	});
	expect(posted).toMatchObject([
		{ value: PASTED, scope: "thread", threadId: T },
	]);
	await waitFor(() => expect(note).toHaveValue("用这把： @s:e-abc123 "));
	expect(note).toHaveFocus();
	await submit();
	const message = JSON.stringify(
		vi.mocked(realtime.answerByMessage).mock.calls[0],
	);
	expect(message).toContain("用这把： @s:e-abc123");
	expect(message).not.toContain(PASTED);
});

it("粘贴进密码框、其他回答：密码框整段换成引用，其他回答随之选上", async () => {
	show();
	fireEvent.change(token(), { target: { value: "旧的" } });
	paste(token(), PASTED);
	await screen.findByTestId("secret-paste-info");
	await act(async () => {
		fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
	});
	await waitFor(() => expect(token()).toHaveValue("@s:e-abc123"));
	const other = screen.getByLabelText(/其他回答/);
	paste(other, PASTED);
	await screen.findByTestId("secret-paste-info");
	await act(async () => {
		fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
	});
	await waitFor(() => expect(other).toHaveValue("@s:e-abc123 "));
	await submit();
	expect(vi.mocked(realtime.answerByMessage).mock.calls[0]?.[1]).toMatch(
		/1\. 部署到哪里？\n→ @s:e-abc123\n\n2\. 访问令牌\n→ @s:e-abc123/,
	);
});

it("单行框里粘贴两行、各一把密钥：引用之间留空格，不粘在一起", async () => {
	show();
	const other = screen.getByLabelText<HTMLInputElement>(/其他回答/);
	paste(other, `${PASTED}\n${PASTED.replace("aB3d", "zY8x")}`);
	for (let i = 0; i < 2; i++) {
		await screen.findByText(new RegExp(`${i + 1}.*2`));
		await act(async () => {
			fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
		});
	}
	await waitFor(() => expect(other).toHaveValue("@s:e-abc123 @s:e-abc123 "));
});

it("选「不保护」按原文粘贴；普通文字、引用不生效的表单不问", async () => {
	const view = show();
	const note = () => screen.getByLabelText<HTMLTextAreaElement>(/备注/);
	expect(paste(note(), "普通的一句话")).toBe(true);
	paste(note(), PASTED);
	fireEvent.click(await screen.findByTestId("secret-paste-raw"));
	await waitFor(() => expect(note()).toHaveValue(PASTED));
	expect(posted).toEqual([]);
	view.unmount();
	show({ declinable: true });
	expect(paste(note(), PASTED)).toBe(true);
	expect(screen.queryByTestId("secret-paste-info")).toBeNull();
});
