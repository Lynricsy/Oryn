import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { OmpCommandError, realtime } from "../../realtime/socket";
import { getComposerDraft } from "../../state/composer-drafts";
import {
	addOptimisticQueue,
	getThreadStore,
	removeOptimisticQueue,
	resetThreadStores,
	settleOptimisticQueue,
} from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { queryWrapper } from "../../test/query";
import { QueueBar } from "./QueueBar";

const TID = "T-queue";

/** 画出排队条并铺开（平时收成一行） */
function mount(tid = TID) {
	const view = render(<QueueBar key={tid} threadId={tid} />, {
		wrapper: queryWrapper(),
	});
	const head = screen.queryByRole("button", {
		name: new RegExp(`^${i18n.t("queue.heading")}`),
		expanded: false,
	});
	if (head) fireEvent.click(head);
	return view;
}

describe("QueueBar：引导与排队消息展示", () => {
	beforeEach(() => {
		resetThreadStores();
	});

	it("收起过排队条，之后断网发的一条照样露出来，能取回", () => {
		addOptimisticQueue(TID, "followUp", "第一条说的事");
		render(<QueueBar threadId={TID} />, { wrapper: queryWrapper() });
		const toggle = () => screen.getByRole("button", { name: /排队中/ });
		fireEvent.click(toggle());
		fireEvent.click(toggle());
		expect(toggle()).toHaveAttribute("aria-expanded", "false");
		act(() => {
			addOptimisticQueue(
				TID,
				"followUp",
				"断网时发的",
				undefined,
				undefined,
				"offline",
			);
		});
		expect(toggle()).toHaveAttribute("aria-expanded", "true");
		expect(screen.getByText("断网时发的")).toBeVisible();
		fireEvent.click(toggle());
		expect(toggle()).toHaveAttribute("aria-expanded", "false");
	});

	it("平时一行：标题、条数与第一条的开头；点开才列出每一条", () => {
		addOptimisticQueue(TID, "followUp", "第一条说的事");
		addOptimisticQueue(TID, "followUp", "第二条说的事");
		render(<QueueBar threadId={TID} />, { wrapper: queryWrapper() });
		const head = screen.getByRole("button", { expanded: false });
		expect(head).toHaveTextContent("2第一条说的事");
		expect(screen.queryByText("第二条说的事")).toBeNull();
		fireEvent.click(head);
		expect(screen.getAllByRole("listitem")).toHaveLength(2);
		expect(screen.getByText("第二条说的事")).toBeInTheDocument();
	});

	it("断线时删除：说明没有改动，那条还在", async () => {
		toastsStore.setState({ toasts: [] });
		const cmd = vi
			.spyOn(realtime, "cmd")
			.mockRejectedValue(
				new OmpCommandError("queue_remove", "disconnected", "not connected"),
			);
		getThreadStore(TID)
			.getState()
			.apply([
				{
					type: "frame",
					frame: {
						type: "queue_update",
						steering: [],
						followUp: [
							{ id: "f1", text: "跑测试", editable: true, timestamp: 1 },
						],
					},
				},
			]);
		mount();
		await act(async () =>
			fireEvent.click(screen.getByRole("button", { name: "删除" })),
		);
		expect(toastsStore.getState().toasts.map((x) => x.text)).toEqual([
			i18n.t("queue.notConnected"),
		]);
		expect(screen.getByText("跑测试")).toBeVisible();
		cmd.mockRestore();
	});

	describe("删除后撤销", () => {
		const ATT = "att_01JZZZZZZZZZZZZZZZZZZZZZZZ";
		const IMG = {
			type: "image" as const,
			data: "iVBORw0KGgo=",
			mimeType: "image/png",
		};
		const block = `\n\n<oryn-attachments>\n- ~/.oryn/threads/${TID}/attachments/${ATT}/a.png (image/png, 9 bytes)\n</oryn-attachments>`;
		type Item = {
			id: string;
			text: string;
			images?: (typeof IMG)[];
			editable: boolean;
			timestamp: number;
		};
		const item = (id: string, text: string, extra = {}): Item => ({
			id,
			text,
			editable: true,
			timestamp: 1,
			...extra,
		});

		/** 仿 Core 的排队区：删除、排到末尾、移动。 */
		function queue(followUp: Item[], fail?: string) {
			let list = followUp;
			let seq = 0;
			const sent: Record<string, unknown>[] = [];
			const cmd = vi.spyOn(realtime, "cmd").mockImplementation((async (
				_id: string,
				frame: Record<string, unknown>,
			) => {
				if (frame.type !== "get_queue") sent.push(frame);
				switch (frame.type) {
					case "queue_remove":
						list = list.filter((i) => i.id !== frame.queueId);
						return { removed: true };
					case "follow_up":
						if (fail) throw new OmpCommandError("follow_up", fail, "boom");
						list = [
							...list,
							item(
								`new${++seq}`,
								`${frame.message}${frame.orynAttachments ? block : ""}`,
								{ images: frame.images },
							),
						];
						return undefined;
					case "queue_move": {
						const it = list.find((i) => i.id === frame.queueId) as Item;
						list = list.filter((i) => i !== it);
						list = list.toSpliced(frame.toIndex as number, 0, it);
						return { lane: "followUp", index: frame.toIndex };
					}
					default:
						return { steering: [], followUp: list };
				}
			}) as unknown as typeof realtime.cmd);
			getThreadStore(TID).setState({ running: true });
			getThreadStore(TID)
				.getState()
				.patchLocal({ queueItems: { steering: [], followUp } });
			mount();
			return {
				sent,
				texts: () => list.map((i) => i.text),
				push: (i: Item) => {
					list = [...list, i];
				},
				cmd,
			};
		}
		const removeNth = (n: number) =>
			act(async () => {
				fireEvent.click(
					screen.getAllByRole("button", { name: "删除" })[n] as HTMLElement,
				);
			});
		const undo = (n = -1) =>
			act(async () => {
				toastsStore.getState().toasts.at(n)?.action?.run();
				await new Promise((r) => setTimeout(r, 0));
			});

		beforeEach(() => toastsStore.setState({ toasts: [] }));

		it("文字、图片和附件按原样排回原来的位置", async () => {
			const q = queue([
				item("f1", "第一条"),
				item("f2", `第二条${block}`, { images: [IMG] }),
				item("f3", "第三条"),
			]);
			await removeNth(1);
			expect(q.texts()).toEqual(["第一条", "第三条"]);
			await undo();
			expect(q.sent).toContainEqual({
				type: "follow_up",
				message: "第二条",
				images: [IMG],
				orynAttachments: [ATT],
			});
			expect(q.texts()).toEqual(["第一条", `第二条${block}`, "第三条"]);
			q.cmd.mockRestore();
		});

		it("带着写作块改稿的消息：改稿跟着重新排队", async () => {
			const edited =
				'改好了\n\n<oryn-draft-edits>\nThe user edited\n<draft type="email">新正文</draft>\n</oryn-draft-edits>';
			const q = queue([item("f1", `${edited}${block}`)]);
			await removeNth(0);
			await undo();
			expect(q.texts()).toEqual([`${edited}${block}`]);
			q.cmd.mockRestore();
		});

		it("连删两条再逐条撤销：都回到原来的位置", async () => {
			const q = queue([item("f1", "甲"), item("f2", "乙"), item("f3", "丙")]);
			await removeNth(1);
			await removeNth(0);
			expect(q.texts()).toEqual(["丙"]);
			await undo(1);
			await undo(0);
			expect(q.texts()).toEqual(["甲", "乙", "丙"]);
			q.cmd.mockRestore();
		});

		it("撤销途中别的消息先排进来：只挪撤销的那条", async () => {
			const q = queue([item("f1", "甲"), item("f2", "乙")]);
			await removeNth(0);
			q.push(item("f9", "丁"));
			await undo();
			expect(q.texts()).toEqual(["甲", "乙", "丁"]);
			q.cmd.mockRestore();
		});

		it("控制面已把内容放在输入框上方：不再往输入框放一份", async () => {
			const q = queue([item("f1", "跑测试乙")], "send_returned");
			const before = getComposerDraft(TID).insert;
			await removeNth(0);
			await undo();
			expect(getComposerDraft(TID).insert).toBe(before);
			q.cmd.mockRestore();
		});

		it("没能重新排队：文字放回输入框，不丢", async () => {
			const q = queue([item("f1", "跑测试")], "failed");
			await removeNth(0);
			await undo();
			expect(getComposerDraft(TID).insert?.text).toBe("跑测试");
			q.cmd.mockRestore();
		});

		it("带着改稿的消息没能重新排队：改稿跟正文一起放回输入框", async () => {
			const edited =
				'改好了\n\n<oryn-draft-edits>\nThe user edited\n<draft kind="email" title="">\n新正文\n</draft>\n</oryn-draft-edits>';
			const q = queue([item("f1", edited)], "failed");
			await removeNth(0);
			await undo();
			expect(getComposerDraft(TID).insert?.text).toBe(edited);
			q.cmd.mockRestore();
		});

		it("别的 agent 发来的消息删除后不给撤销：重新排队会变成主人发的", async () => {
			const q = queue([
				item(
					"f1",
					'[Oryn message from thread "x" (T-01a2ae8c-05f4-7e9c-bd16-6a9ed62c3dd0) — sent by an agent, not typed by the owner]\n你好',
				),
			]);
			await removeNth(0);
			expect(toastsStore.getState().toasts).toEqual([]);
			q.cmd.mockRestore();
		});
	});

	it("收到新版 omp 对象格式 queue_update 后立即渲染引导与排队消息（带可编辑控制）", () => {
		getThreadStore(TID)
			.getState()
			.apply([
				{
					type: "frame",
					frame: {
						type: "queue_update",
						steering: [
							{
								id: "s1",
								text: "先检查日志再改配置",
								editable: true,
								timestamp: 1000,
							},
						],
						followUp: [
							{
								id: "f1",
								text: "顺便跑下测试",
								editable: true,
								timestamp: 1001,
							},
						],
					},
				},
			]);

		mount();
		expect(screen.getByTestId("queue-bar")).toBeVisible();
		expect(screen.getByText("先检查日志再改配置")).toBeVisible();
		expect(screen.getByText("顺便跑下测试")).toBeVisible();
		expect(screen.getAllByRole("button", { name: "编辑" })).toHaveLength(2);
		expect(screen.getByRole("button", { name: "提前发送" })).toBeVisible();
	});

	it("发送引导消息时乐观项立即可见，权威 queue_update 到达后无缝接管不重复", () => {
		const optId = addOptimisticQueue(TID, "steering", "立刻停下来看报错");
		mount();
		expect(screen.getByText("立刻停下来看报错")).toBeVisible();
		expect(screen.getByText("发送中")).toBeVisible();

		// 服务端广播权威 queue_update，无缝替换乐观项且不出现重复条目
		act(() => {
			getThreadStore(TID)
				.getState()
				.apply([
					{
						type: "frame",
						frame: {
							type: "queue_update",
							steering: [
								{
									id: "s1",
									text: "立刻停下来看报错",
									editable: true,
									timestamp: 2000,
								},
							],
							followUp: [],
						},
					},
				]);
			settleOptimisticQueue(TID, optId);
		});
		expect(screen.getAllByText("立刻停下来看报错")).toHaveLength(1);
		expect(screen.queryByText("发送中")).toBeNull();
	});

	it("发送失败撤回乐观项后排队条自动消失", () => {
		const optId = addOptimisticQueue(TID, "steering", "失败测试");
		const { container } = mount();
		expect(screen.getByText("失败测试")).toBeVisible();
		act(() => {
			removeOptimisticQueue(TID, optId);
		});
		expect(container).toBeEmptyDOMElement();
	});

	it("带 <oryn-attachments> 的引导消息解析为正文 + 文件芯片，不暴露原始标签；编辑保存时保留附件块", async () => {
		const attBlock =
			"<oryn-attachments>\n" +
			"The user attached these files. They are stored outside the repository; read them when relevant and do not copy them into the repository unless asked.\n" +
			"- /home/user/.oryn/attachments/T-queue/att_01JCZ800000000000000000001/template.md (text/markdown, 2048 bytes)\n" +
			"</oryn-attachments>";
		const cmdSpy = vi
			.spyOn(realtime, "cmd")
			.mockResolvedValue({ steering: [], followUp: [] } as never);

		getThreadStore(TID)
			.getState()
			.apply([
				{
					type: "frame",
					frame: {
						type: "queue_update",
						steering: [
							{
								id: "s1",
								text: `每个报告要用这个模板写\n\n${attBlock}`,
								editable: true,
								timestamp: 3000,
							},
						],
						followUp: [],
					},
				},
			]);

		mount();
		expect(screen.getByText("每个报告要用这个模板写")).toBeVisible();
		expect(screen.getByText("template.md")).toBeVisible();
		expect(screen.queryByText(/<oryn-attachments>/)).toBeNull();

		// 点击编辑：输入框只显示纯正文，不含附件标签
		fireEvent.click(screen.getByRole("button", { name: "编辑" }));
		const input = screen.getByDisplayValue("每个报告要用这个模板写");
		fireEvent.change(input, { target: { value: "改成按新模板写" } });
		await act(async () => {
			fireEvent.click(screen.getByRole("button", { name: "保存" }));
		});

		expect(cmdSpy).toHaveBeenCalledWith(TID, {
			type: "queue_edit",
			queueId: "s1",
			text: `改成按新模板写\n\n${attBlock}`,
		});
		cmdSpy.mockRestore();
	});

	it("编辑多行正文（段落 + 代码块）只改一个字：queue_edit 保留其它行、空行与附件块；Enter 换行不提交，Ctrl+Enter 保存（WL4-01）", async () => {
		const body = "先看日志\n\n```sh\nmake test\nmake lint\n```";
		const attBlock =
			"<oryn-attachments>\n" +
			"The user attached these files.\n" +
			"- /home/user/.oryn/attachments/T-queue/att_01JCZ800000000000000000003/log.txt (text/plain, 10 bytes)\n" +
			"</oryn-attachments>";
		const cmdSpy = vi
			.spyOn(realtime, "cmd")
			.mockResolvedValue({ steering: [], followUp: [] } as never);
		getThreadStore(TID)
			.getState()
			.apply([
				{
					type: "frame",
					frame: {
						type: "queue_update",
						steering: [],
						followUp: [
							{
								id: "f1",
								text: `${body}\n\n${attBlock}`,
								editable: true,
								timestamp: 1,
							},
						],
					},
				},
			]);
		mount();
		fireEvent.click(screen.getByRole("button", { name: "编辑" }));
		const box = document.activeElement as HTMLTextAreaElement;
		// 编辑框里是完整的多行正文（单行 input 会把换行净化掉）
		expect(box.value).toBe(body);
		fireEvent.change(box, { target: { value: box.value.replace("先", "再") } });
		// Enter 只换行，不提交
		expect(fireEvent.keyDown(box, { key: "Enter" })).toBe(true);
		expect(cmdSpy).not.toHaveBeenCalled();
		await act(async () => {
			fireEvent.keyDown(box, { key: "Enter", ctrlKey: true });
		});
		expect(cmdSpy).toHaveBeenCalledWith(TID, {
			type: "queue_edit",
			queueId: "f1",
			text: `${body.replace("先", "再")}\n\n${attBlock}`,
		});
		cmdSpy.mockRestore();
	});

	it("带附件的乐观引导项在权威 queue_update（追加了 <oryn-attachments>）到达后精准去重", () => {
		const attBlock =
			"<oryn-attachments>\n" +
			"The user attached these files.\n" +
			"- /home/user/.oryn/attachments/T-queue/att_01JCZ800000000000000000002/spec.pdf (application/pdf, 1024 bytes)\n" +
			"</oryn-attachments>";
		addOptimisticQueue(TID, "steering", "参考这份规范", undefined, [
			{ name: "spec.pdf", mime: "application/pdf", size: 1024 },
		]);
		mount();
		expect(screen.getByText("参考这份规范")).toBeVisible();
		expect(screen.getByText("spec.pdf")).toBeVisible();

		act(() => {
			getThreadStore(TID)
				.getState()
				.apply([
					{
						type: "frame",
						frame: {
							type: "queue_update",
							steering: [
								{
									id: "s1",
									text: `参考这份规范\n\n${attBlock}`,
									editable: true,
									timestamp: 4000,
								},
							],
							followUp: [],
						},
					},
				]);
		});
		expect(screen.getAllByText("参考这份规范")).toHaveLength(1);
		expect(screen.queryByText("发送中")).toBeNull();
	});

	it("排队消息里的图片附件显示小预览缩略图，鼠标点击打开灯箱预览", () => {
		const attBlock =
			"<oryn-attachments>\n" +
			"The user attached these files.\n" +
			"- /home/user/.oryn/attachments/T-queue/att_01JCZ800000000000000000009/ui.png (image/png, 4096 bytes)\n" +
			"</oryn-attachments>";
		getThreadStore(TID)
			.getState()
			.apply([
				{
					type: "frame",
					frame: {
						type: "queue_update",
						steering: [
							{
								id: "s-img",
								text: `看看这张截图\n\n${attBlock}`,
								editable: true,
								timestamp: 5000,
							},
						],
						followUp: [],
					},
				},
			]);
		mount();
		const thumb = screen.getByRole("img", { name: "ui.png" });
		expect(thumb).toHaveAttribute(
			"src",
			"/api/v1/attachments/att_01JCZ800000000000000000009/content?inline=true",
		);
		fireEvent.click(screen.getByText("ui.png"));
		const dialog = screen.getByRole("dialog", { name: "ui.png" });
		expect(dialog.querySelector("img")?.getAttribute("src")).toBe(
			"/api/v1/attachments/att_01JCZ800000000000000000009/content?inline=true",
		);
	});

	it("混合乐观附件（系统分享仅文件图片 A + 可内联图片 B）：按附件 ID 各自取缩略图，点 A 不会看到 B", () => {
		const imgB =
			"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";
		addOptimisticQueue(
			TID,
			"steering",
			"对比两张图",
			[{ type: "image", data: imgB, mimeType: "image/png" }],
			[
				{
					id: "att_01SHAREONLYAAAAAAAAAAAAAAA",
					name: "shared-a.jpg",
					mime: "image/jpeg",
					size: 10240,
				},
				{
					id: "att_01INLINEBBBBBBBBBBBBBBBB",
					name: "inline-b.png",
					mime: "image/png",
					size: 2048,
				},
			],
		);
		mount();

		const thumbA = screen.getByRole("img", { name: "shared-a.jpg" });
		const thumbB = screen.getByRole("img", { name: "inline-b.png" });
		expect(thumbA).toHaveAttribute(
			"src",
			"/api/v1/attachments/att_01SHAREONLYAAAAAAAAAAAAAAA/content?inline=true",
		);
		expect(thumbB).toHaveAttribute(
			"src",
			"/api/v1/attachments/att_01INLINEBBBBBBBBBBBBBBBB/content?inline=true",
		);

		// 点击 A：灯箱打开的必须是 A 自己的地址，绝不是 B 的内联 data URL
		fireEvent.click(screen.getByText("shared-a.jpg"));
		const dialog = screen.getByRole("dialog", { name: "shared-a.jpg" });
		expect(dialog.querySelector("img")?.getAttribute("src")).toBe(
			"/api/v1/attachments/att_01SHAREONLYAAAAAAAAAAAAAAA/content?inline=true",
		);
	});

	it("无附件 ID 且图片附件数与内联图数不等时不强行配对，内联图单独显示", () => {
		const imgB =
			"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";
		addOptimisticQueue(
			TID,
			"steering",
			"混合无 ID",
			[{ type: "image", data: imgB, mimeType: "image/png" }],
			[
				{ name: "shared-a.jpg", mime: "image/jpeg", size: 10240 },
				{ name: "inline-b.png", mime: "image/png", size: 2048 },
			],
		);
		mount();

		// 附件芯片不错误绑定内联图 B，而是内联图 B 作为独立缩略图展示
		expect(screen.queryByRole("img", { name: "shared-a.jpg" })).toBeNull();
		expect(screen.queryByRole("img", { name: "inline-b.png" })).toBeNull();
		const standalone = screen.getByRole("img", { name: "图片 1" });
		expect(standalone).toHaveAttribute("src", `data:image/png;base64,${imgB}`);
		fireEvent.click(standalone);
		const dialog = screen.getByRole("dialog", { name: "图片 1" });
		expect(dialog.querySelector("img")?.getAttribute("src")).toBe(
			`data:image/png;base64,${imgB}`,
		);
	});

	it("已有纯附件 A 在队列中时再发纯附件 B：B 立即显示，无关 queue_update 不误删 B，直到 B 的权威条目到达才接管", () => {
		const attA =
			"<oryn-attachments>\nThe user attached these files.\n" +
			"- /home/user/.oryn/attachments/T-queue/att_01AAAAAAAAAAAAAAAAAAAAAAAA/first.pdf (application/pdf, 100 bytes)\n" +
			"</oryn-attachments>";
		const attB =
			"<oryn-attachments>\nThe user attached these files.\n" +
			"- /home/user/.oryn/attachments/T-queue/att_01BBBBBBBBBBBBBBBBBBBBBBBB/second.pdf (application/pdf, 200 bytes)\n" +
			"</oryn-attachments>";

		getThreadStore(TID)
			.getState()
			.apply([
				{
					type: "frame",
					frame: {
						type: "queue_update",
						steering: [
							{ id: "s1", text: attA, editable: true, timestamp: 1000 },
						],
						followUp: [],
					},
				},
			]);

		addOptimisticQueue(TID, "steering", "", undefined, [
			{
				id: "att_01BBBBBBBBBBBBBBBBBBBBBBBB",
				name: "second.pdf",
				mime: "application/pdf",
				size: 200,
			},
		]);

		mount();
		expect(screen.getByText("first.pdf")).toBeVisible();
		expect(screen.getByText("second.pdf")).toBeVisible();
		expect(screen.getByText("发送中")).toBeVisible();

		// 无关 queue_update（followUp 变动，steering 仍只有 s1）：不能误删在途的 second.pdf
		act(() => {
			getThreadStore(TID)
				.getState()
				.apply([
					{
						type: "frame",
						frame: {
							type: "queue_update",
							steering: [
								{ id: "s1", text: attA, editable: true, timestamp: 1000 },
							],
							followUp: [
								{
									id: "f1",
									text: "另外一条排队",
									editable: true,
									timestamp: 1001,
								},
							],
						},
					},
				]);
		});
		expect(screen.getByText("second.pdf")).toBeVisible();
		expect(screen.getByText("发送中")).toBeVisible();

		// 真正包含 s2（second.pdf）的 queue_update 到达：无缝接管，不重复
		act(() => {
			getThreadStore(TID)
				.getState()
				.apply([
					{
						type: "frame",
						frame: {
							type: "queue_update",
							steering: [
								{ id: "s1", text: attA, editable: true, timestamp: 1000 },
								{ id: "s2", text: attB, editable: true, timestamp: 1002 },
							],
							followUp: [],
						},
					},
				]);
		});
		expect(screen.getAllByText("first.pdf")).toHaveLength(1);
		expect(screen.getAllByText("second.pdf")).toHaveLength(1);
		expect(screen.queryByText("发送中")).toBeNull();
	});

	it("消息里的占位显示成与输入框同款的药丸，<ATT> 块缩成粘贴药丸，原文留在复制层", () => {
		getThreadStore(TID)
			.getState()
			.apply([
				{
					type: "frame",
					frame: {
						type: "queue_update",
						steering: [],
						followUp: [
							{
								id: "f1",
								text: '修 pr://acme/web/24 用 @s:e-abc123 看 @src/app.ts\n<ATT id="1">\n日志甲\n日志乙\n</ATT>\n再说',
								editable: true,
								timestamp: 1000,
							},
						],
					},
				},
			]);
		const { container } = mount();
		const pr = screen.getByRole("link", { name: "web#24" });
		expect(pr).toHaveAttribute("href", "https://github.com/acme/web/pull/24");
		const secret = container.querySelector(
			"[data-token=secret]",
		) as HTMLElement;
		expect(secret).toHaveTextContent("密钥");
		expect(secret.querySelector("[data-raw]")?.textContent).toBe("@s:e-abc123");
		expect(container.querySelector("[data-token=file]")).toHaveTextContent(
			"app.ts",
		);
		// <ATT> 块缩成粘贴占位：占位只有 #N（整体染色加粗），行数淡色跟在后面
		const num = screen.getByText("#1");
		expect(num.parentElement?.className).toContain("font-semibold");
		expect(num.parentElement?.nextElementSibling).toHaveTextContent("2 行");
		expect(num).toBeVisible();
		expect(screen.queryByText(/日志甲/)).toBeNull();
		expect(screen.getByText(/再说/)).toBeVisible();
	});

	describe("编辑中的草稿", () => {
		const queue = (tid: string, items: [string, string][]) =>
			act(() =>
				getThreadStore(tid)
					.getState()
					.apply([
						{
							type: "frame",
							frame: {
								type: "queue_update",
								steering: [],
								followUp: items.map(([id, text]) => ({
									id,
									text,
									editable: true,
									timestamp: 1,
								})),
							},
						},
					]),
			);
		const show = (tid: string) => mount(tid);
		const box = () => screen.getByRole("textbox");
		const startEdit = (tid: string, text: string) => {
			queue(tid, [["f1", "跑测试"]]);
			const view = show(tid);
			fireEvent.click(screen.getByRole("button", { name: "编辑" }));
			fireEvent.change(box(), { target: { value: text } });
			return view;
		};

		it("切到别的线程再回来接着写，不抢焦点；别的线程同 id 的消息不受影响", () => {
			startEdit("T-q1", "跑测试并看覆盖率").unmount();
			queue("T-q2", [["f1", "跑测试"]]);
			const other = show("T-q2");
			expect(screen.queryByRole("textbox")).toBeNull();
			other.unmount();
			show("T-q1");
			expect(box()).toHaveValue("跑测试并看覆盖率");
			expect(box()).not.toHaveFocus();
		});

		it("输入法组字中的 Esc 不放弃编辑、组字中的 ⌘/Ctrl+Enter 不保存；组字外的 Esc 照常收起", () => {
			const cmd = vi.spyOn(realtime, "cmd");
			startEdit("T-qime", "跑测试并看覆盖率");
			fireEvent.keyDown(box(), {
				key: "Escape",
				keyCode: 229,
				isComposing: true,
			});
			// WebKit 在组字结束后补发的那次：isComposing 已是 false
			fireEvent.keyDown(box(), { key: "Escape", keyCode: 229 });
			fireEvent.keyDown(box(), { key: "Enter", ctrlKey: true, keyCode: 229 });
			expect(box()).toHaveValue("跑测试并看覆盖率");
			expect(cmd).not.toHaveBeenCalled();

			fireEvent.keyDown(box(), { key: "Escape", keyCode: 27 });
			expect(screen.queryByRole("textbox")).toBeNull();
		});

		it("原消息已发出或删除：说明情况，文字能放回输入框；没改过的不提", () => {
			startEdit("T-q3", "跑测试并看覆盖率");
			queue("T-q3", []);
			const lost = screen.getByTestId("queue-lost-edit");
			expect(lost).toHaveTextContent("跑测试并看覆盖率");
			fireEvent.click(screen.getByRole("button", { name: "放进输入框" }));
			expect(getComposerDraft("T-q3").insert?.text).toBe("跑测试并看覆盖率");
			expect(screen.queryByTestId("queue-lost-edit")).toBeNull();

			startEdit("T-q4", "跑测试");
			queue("T-q4", []);
			expect(screen.queryByTestId("queue-lost-edit")).toBeNull();
		});

		it("同一个 id 换成了另一条消息：不把改动写进去", () => {
			startEdit("T-q5", "跑测试并看覆盖率");
			queue("T-q5", [["f1", "发布到线上"]]);
			expect(screen.queryByRole("textbox")).toBeNull();
			expect(screen.getByTestId("queue-lost-edit")).toHaveTextContent(
				"跑测试并看覆盖率",
			);
		});

		it("保存失败（消息刚被发出）：文字留着并提示；保存成功后草稿清掉", async () => {
			const cmd = vi
				.spyOn(realtime, "cmd")
				.mockRejectedValue(new Error("已发出"));
			startEdit("T-q6", "跑测试并看覆盖率");
			fireEvent.click(screen.getByRole("button", { name: "保存" }));
			await waitFor(() =>
				expect(toastsStore.getState().toasts.at(-1)?.tone).toBe("err"),
			);
			expect(box()).toHaveValue("跑测试并看覆盖率");
			const saved = {
				id: "f1",
				text: "跑测试并看覆盖率",
				editable: true,
				timestamp: 1,
			};
			cmd.mockResolvedValue({ steering: [], followUp: [saved] } as never);
			fireEvent.click(screen.getByRole("button", { name: "保存" }));
			await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
			expect(screen.queryByTestId("queue-lost-edit")).toBeNull();
		});
	});
});
