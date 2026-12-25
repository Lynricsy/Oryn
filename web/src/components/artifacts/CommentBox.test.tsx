import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ArtifactCommentAnchor } from "../../api/artifact-queries";
import i18n from "../../i18n";
import { settleConfirm } from "../../lib/confirm";
import { dismissToast, toastsStore } from "../../state/toasts";
import { queryWrapper } from "../../test/query";
import { CommentBox } from "./CommentBox";
import { UnsentComments } from "./UnsentComments";
import { resetUnsentCommentsForTest } from "./unsent-comments";

it("输入法组字中的 Esc 与 ⌘/Ctrl+Enter 归输入法：不关评论框、不提交；组字外照常，写了字先确认", async () => {
	const fetch = vi.fn(() => new Promise<Response>(() => {}));
	vi.stubGlobal("fetch", fetch);
	const onCancel = vi.fn();
	render(
		<CommentBox
			artifactId="A-1"
			anchor={{
				version: 1,
				path: "index.html",
				page: null,
				offset: null,
				tag: null,
				text: "",
				missing: false,
			}}
			at={{ x: 10, y: 10 }}
			bodyRef={{ current: "" }}
			onDone={vi.fn()}
			onCancel={onCancel}
		/>,
		{ wrapper: queryWrapper() },
	);
	const box = screen.getByRole("textbox");
	fireEvent.change(box, { target: { value: "写了很长的评论" } });
	fireEvent.keyDown(box, { key: "Escape", keyCode: 229, isComposing: true });
	// WebKit 在组字结束后补发的那次：isComposing 已是 false
	fireEvent.keyDown(box, { key: "Escape", keyCode: 229 });
	fireEvent.keyDown(box, { key: "Enter", ctrlKey: true, isComposing: true });
	expect(onCancel).not.toHaveBeenCalled();
	expect(fetch).not.toHaveBeenCalled();
	expect(box).toHaveValue("写了很长的评论");

	fireEvent.keyDown(box, { key: "Escape", keyCode: 27 });
	// 写了字：先确认，取消就留着
	expect(onCancel).not.toHaveBeenCalled();
	await act(async () => settleConfirm(false));
	expect(onCancel).not.toHaveBeenCalled();
	expect(box).toHaveValue("写了很长的评论");
	fireEvent.keyDown(box, { key: "Escape" });
	await act(async () => settleConfirm(true));
	expect(onCancel).toHaveBeenCalledOnce();
});

describe("提交在途", () => {
	const anchor = (text: string): ArtifactCommentAnchor => ({
		version: 1,
		path: "index.html",
		page: null,
		offset: 10,
		tag: "p",
		text,
		missing: false,
	});
	/** 每个提交请求的正文与它的应答。 */
	let sent: { body: string; answer(ok: boolean): Promise<void> }[] = [];

	afterEach(() => {
		for (const t of toastsStore.getState().toasts) dismissToast(t.id);
		resetUnsentCommentsForTest();
		vi.unstubAllGlobals();
	});

	function setup(list = true) {
		sent = [];
		vi.stubGlobal(
			"fetch",
			vi.fn(async (req: Request) => {
				if (req.method !== "POST") return new Response(null, { status: 404 });
				const { body } = (await req.json()) as { body: string };
				return new Promise<Response>((resolve) => {
					sent.push({
						body,
						answer: (ok) =>
							act(async () => {
								resolve(
									ok
										? Response.json({ id: "act_1" }, { status: 201 })
										: Response.json(
												{ code: "internal", message: "服务端出错" },
												{ status: 500 },
											),
								);
								await new Promise((r) => setTimeout(r, 0));
							}),
					});
				});
			}),
		);
		const onDone = vi.fn();
		const bodyRef = { current: "" };
		const ui = (at: ArtifactCommentAnchor | null) => (
			<>
				{list && <UnsentComments artifactId="A-1" />}
				{at && (
					<CommentBox
						artifactId="A-1"
						anchor={at}
						at={{ x: 10, y: 10 }}
						bodyRef={bodyRef}
						onDone={onDone}
						onCancel={vi.fn()}
					/>
				)}
			</>
		);
		const first = anchor("甲");
		const view = render(ui(first), { wrapper: queryWrapper() });
		return {
			onDone,
			show: (at: ArtifactCommentAnchor | null) => view.rerender(ui(at)),
		};
	}
	const field = () => screen.getByRole("textbox");
	const type = (value: string) =>
		fireEvent.change(field(), { target: { value } });
	const submit = async (n: number) => {
		fireEvent.click(screen.getByTestId("comment-submit"));
		await waitFor(() => expect(sent).toHaveLength(n));
	};

	it("收起评论框之后才失败：原文留在列表里，可以重发", async () => {
		const { show } = setup();
		type("写了很长的评论");
		await submit(1);
		show(null);
		await sent[0]?.answer(false);
		const list = screen.getByTestId("comments-unsent");
		expect(list).toHaveTextContent("写了很长的评论");
		expect(list).toHaveTextContent(i18n.t("errors.failure.server"));
		const resend = within(list).getByRole("button", { name: "重发" });
		fireEvent.click(resend);
		await waitFor(() => expect(sent).toHaveLength(2));
		expect(resend).toHaveAttribute("aria-busy", "true");
		await sent[1]?.answer(false);
		expect(list).toHaveTextContent("写了很长的评论");
		fireEvent.click(resend);
		await waitFor(() => expect(sent).toHaveLength(3));
		expect(sent[2]?.body).toBe("写了很长的评论");
		await sent[2]?.answer(true);
		expect(screen.queryByTestId("comments-unsent")).toBeNull();
	});

	it("查看器也关了之后才失败：另外提示，再打开时原文还在", async () => {
		const { show } = setup(false);
		type("写了很长的评论");
		await submit(1);
		show(null);
		await sent[0]?.answer(false);
		const toast = toastsStore.getState().toasts[0];
		expect(toast?.text).toContain(
			`评论没有发出：${i18n.t("errors.failure.server")}`,
		);
		expect(toast?.action?.label).toBe("复制评论内容");
		render(<UnsentComments artifactId="A-1" />, { wrapper: queryWrapper() });
		expect(screen.getByTestId("comments-unsent")).toHaveTextContent(
			"写了很长的评论",
		);
	});

	it("提交后改给别的元素写：失败的那条留在列表里，新框里只有补写的字", async () => {
		const { show } = setup();
		type("给甲的评论");
		await submit(1);
		type("给甲的评论，补一句");
		show(anchor("乙"));
		expect(field()).toHaveValue("，补一句");
		await sent[0]?.answer(false);
		expect(screen.getByTestId("comments-unsent")).toHaveTextContent(
			"给甲的评论",
		);
		expect(field()).toHaveValue("，补一句");
	});

	it("在途时继续补写：成功后框留着，只剩补写的字，再提交不重复前文", async () => {
		const { onDone } = setup();
		type("第一段");
		await submit(1);
		type("第一段\n第二段");
		await sent[0]?.answer(true);
		expect(onDone).not.toHaveBeenCalled();
		expect(field()).toHaveValue("第二段");
		await submit(2);
		expect(sent[1]?.body).toBe("第二段");
		await sent[1]?.answer(true);
		expect(onDone).toHaveBeenCalledOnce();
	});

	it("成功时正在组字：上屏之后才去掉已提交的前文", async () => {
		setup();
		type("第一段");
		await submit(1);
		fireEvent.compositionStart(field());
		type("第一段ni hao");
		await sent[0]?.answer(true);
		expect(field()).toHaveValue("第一段ni hao");
		type("第一段你好");
		fireEvent.compositionEnd(field());
		expect(field()).toHaveValue("你好");
	});
});
