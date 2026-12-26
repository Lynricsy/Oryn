import { beforeEach, describe, expect, it, vi } from "vitest";
import type * as AttachmentsModule from "../../lib/attachments";
import {
	type Attachment,
	attachmentSendTimeoutMs,
} from "../../lib/attachments";
import { getThreadStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { draftFromLeafSwitch, regenerateTurn, rewindTo } from "./rewind";

const cmd = vi.fn();
vi.mock("../../realtime/socket", () => ({
	realtime: { cmd: (...a: unknown[]) => cmd(...a) },
}));
const listThreadAttachments = vi.fn();
vi.mock("../../lib/attachments", async (importOriginal) => ({
	...(await importOriginal<typeof AttachmentsModule>()),
	listThreadAttachments: (...a: unknown[]) => listThreadAttachments(...a),
}));
vi.mock("../../state/toasts", () => ({ showToast: vi.fn() }));

const PNG = "att_01HZZZZZZZZZZZZZZZZZZZZZZ1";
const PDF = "att_01HZZZZZZZZZZZZZZZZZZZZZZ2";

function att(id: string, name: string, mime: string): Attachment {
	return {
		id,
		threadId: "T-1",
		name,
		mime,
		size: 10,
		sha256: "0".repeat(64),
		createdAt: 0,
	};
}

const block = (...lines: string[]) =>
	`\n\n<oryn-attachments>\n${lines.join("\n")}\n</oryn-attachments>`;

const threadAttachments = [
	att(PNG, "shot.png", "image/png"),
	att(PDF, "spec.pdf", "application/pdf"),
];

const inline = { type: "image" as const, data: "QUJD", mimeType: "image/webp" };

describe("draftFromLeafSwitch", () => {
	it("去掉附件块，按 id 复用线程附件；图片与内联副本个数相等时配回同一项", () => {
		const { text, items } = draftFromLeafSwitch(
			{
				editorText: `看看这个${block(
					`- /home/u/.oryn/attachments/${PNG}/shot.png (image/png, 10 bytes)`,
					`- /home/u/.oryn/attachments/${PDF}/spec.pdf (application/pdf, 10 bytes)`,
				)}`,
				editorImages: [inline],
			},
			threadAttachments,
		);
		expect(text).toBe("看看这个");
		expect(items).toEqual([
			{
				name: "shot.png",
				size: 10,
				attachment: threadAttachments[0],
				image: inline,
				ref: "[Image #1]",
			},
			{
				name: "spec.pdf",
				size: 10,
				attachment: threadAttachments[1],
				ref: "[Attachment #2: spec.pdf]",
			},
		]);
	});

	it("图片个数对不上时图片只作为文件放回，不配错内联副本", () => {
		const { items } = draftFromLeafSwitch(
			{
				editorText: block(
					`- /a/${PNG}/shot.png (image/png, 10 bytes)`,
				).trimStart(),
				editorImages: [inline, inline],
			},
			threadAttachments,
		);
		expect(items).toEqual([
			{
				name: "shot.png",
				size: 10,
				attachment: threadAttachments[0],
				ref: "[Attachment #1: shot.png]",
			},
		]);
	});

	it("助手与 Space 对话的附件：按文件库的文件放回", () => {
		const file = {
			id: "afl_01JZZZZZZZZZZZZZZZZZZZZZZZ",
			name: "spec.pdf",
			mime: "application/pdf",
			size: 10,
			sha256: "a".repeat(64),
			scope: "shared" as const,
			source: "upload" as const,
			createdAt: 1,
		};
		const r = draftFromLeafSwitch(
			{
				editorText: `看看\n\n<oryn-attachments>\n- ~/library/shared/${file.id}/spec.pdf (application/pdf, 10 bytes)\n</oryn-attachments>`,
			},
			[],
			[file],
		);
		expect(r).toEqual({
			text: "看看",
			items: [
				{
					name: "spec.pdf",
					size: 10,
					libraryFile: file,
					ref: "[Attachment #1: spec.pdf]",
				},
			],
		});
	});

	it("没有线程附件的图片（只随 images 发送）作为内联图片放回", () => {
		const { text, items } = draftFromLeafSwitch(
			{ editorText: "改一下", editorImages: [inline] },
			[],
		);
		expect(text).toBe("改一下");
		expect(items).toEqual([
			{
				name: "image-1.webp",
				size: 3,
				image: inline,
				ref: "[Image #1]",
				near: [],
			},
		]);
	});
});

describe("rewindTo", () => {
	beforeEach(() => cmd.mockReset());

	it("原位回退到已答的 ask 工具结果并重答后，随即发送 resume_after_ask_reanswer 让模型继续该回合", async () => {
		const T = "T-ask-reanswer";
		getThreadStore(T).setState({ leafEntryId: "later-assistant" } as never);
		cmd.mockImplementation(async (_t: string, frame?: { type: string }) => {
			if (frame?.type === "switch_leaf")
				return {
					cancelled: false,
					activeLeafId: "ask-sibling",
					askReanswerCommitted: true,
				};
			return {};
		});
		const r = await rewindTo(T, "ask-tool-result", { rewindsBefore: false });
		expect(r).toBe("rewound");
		const types = cmd.mock.calls
			.filter((c) => c[0] === T)
			.map((c) => (c[1] as { type: string } | undefined)?.type);
		expect(types).toEqual(["switch_leaf", "resume_after_ask_reanswer"]);
	});

	it("记下离开的几轮；接连回退合在一起，切到别的分支不算", async () => {
		const T = "T-left-turns";
		const e = (
			seq: number,
			id: string,
			parentId: string | null,
			role: string,
		) => ({
			seq,
			file: "main.jsonl",
			entryId: id,
			parentId,
			type: "message",
			ts: seq,
			payload: { message: { role, content: [{ type: "text", text: id }] } },
		});
		const entries = [
			e(1, "u1", null, "user"),
			e(2, "a1", "u1", "assistant"),
			e(3, "u2", "a1", "user"),
			e(4, "a2", "u2", "assistant"),
			e(5, "u3", "a2", "user"),
			e(6, "a3", "u3", "assistant"),
		];
		const left = () => uiStore.getState().rewound[T]?.turns;
		const at = (leafEntryId: string) =>
			getThreadStore(T).setState({ entries, leafEntryId, lastSeq: 6 } as never);
		cmd.mockResolvedValue({ cancelled: false });
		at("a3");
		await rewindTo(T, "u3");
		expect(left()).toEqual(["u3"]);
		at("a2");
		await rewindTo(T, "a1", { rewindsBefore: false });
		expect(left()).toEqual(["u3", "u2"]);
		at("a3"); // 撤销回退之后再退到 u3 之前：u2 又在当前对话里了
		await rewindTo(T, "u3");
		expect(left()).toEqual(["u3"]);
		uiStore.getState().setRewound(T, null);
		at("a1");
		await rewindTo(T, "a3", { rewindsBefore: false });
		expect(left()).toBeUndefined();
	});
});

describe("regenerateTurn", () => {
	beforeEach(() => {
		cmd.mockReset();
		listThreadAttachments.mockReset();
	});
	const frames = (T: string) =>
		cmd.mock.calls.filter((c) => c[0] === T).map((c) => c[1]);

	it("出错结束的回合改发 retry，不动叶子", async () => {
		const T = "T-regen-failed";
		cmd.mockResolvedValue({ retried: true });
		await regenerateTurn(T, { userEntryId: "u1", failed: true });
		expect(frames(T)).toEqual([{ type: "retry" }]);
	});

	it("回到用户消息之前，把带回的原文与图片原样重发（旧回复留在分支里）", async () => {
		const T = "T-regen-ok";
		getThreadStore(T).setState({ leafEntryId: "a9" } as never);
		cmd.mockImplementation(async (_t: string, frame?: { type: string }) =>
			frame?.type === "switch_leaf"
				? { cancelled: false, editorText: "再来一次", editorImages: [inline] }
				: {},
		);
		await regenerateTurn(T, { userEntryId: "u1", failed: false });
		expect(frames(T)).toEqual([
			{ type: "switch_leaf", entryId: "u1" },
			{ type: "prompt", message: "再来一次", images: [inline] },
		]);
	});

	/** switch_leaf 带回 `draft`、其余命令成功；返回各命令的 [帧, 时限]。 */
	function serve(T: string, draft: Record<string, unknown>) {
		getThreadStore(T).setState({ leafEntryId: "a9" } as never);
		cmd.mockImplementation(async (_t: string, frame?: { type: string }) =>
			frame?.type === "switch_leaf" ? { cancelled: false, ...draft } : {},
		);
		return () =>
			cmd.mock.calls.filter((c) => c[0] === T).map((c) => [c[1], c[2]]);
	}
	const PNG2 = "att_01HZZZZZZZZZZZZZZZZZZZZZZ3";
	const LIB = "afl_01JDN000000000000000000007";

	it("文件库文件（afl_）以 orynFiles 重发", async () => {
		const T = "T-regen-library";
		const calls = serve(T, {
			editorText: `看看笔记${block(
				`- ~/library/threads/${T}/${LIB}/notes.md (text/markdown, 12 bytes)`,
			)}`,
		});
		await regenerateTurn(T, { userEntryId: "u1", failed: false });
		expect(calls()[1]?.[0]).toEqual({
			type: "prompt",
			message: "看看笔记",
			orynFiles: [LIB],
		});
		expect(listThreadAttachments).not.toHaveBeenCalled();
	});

	it("两张图片只有一张进了内联预算：内联副本原样保留，两张都作为附件重发，带附件时用附件发送的时限", async () => {
		const T = "T-regen-images";
		listThreadAttachments.mockResolvedValue([
			att(PNG, "a.png", "image/png"),
			{ ...att(PNG2, "b.png", "image/png"), size: 50 * 1024 * 1024 },
		]);
		const calls = serve(T, {
			editorText: `两张图${block(
				`- /a/${PNG}/a.png (image/png, 10 bytes)`,
				`- /a/${PNG2}/b.png (image/png, 52428800 bytes)`,
			)}`,
			editorImages: [inline],
		});
		await regenerateTurn(T, { userEntryId: "u1", failed: false });
		expect(calls()[1]).toEqual([
			{
				type: "prompt",
				message: "两张图",
				images: [inline],
				orynAttachments: [PNG, PNG2],
			},
			attachmentSendTimeoutMs(10 + 50 * 1024 * 1024),
		]);
	});

	it.each([
		[
			"附件列表取不到",
			() => listThreadAttachments.mockRejectedValue(new Error("网络断了")),
			"网络断了",
		],
		[
			"附件已不在线程里",
			() => listThreadAttachments.mockResolvedValue([]),
			"shot.png",
		],
	])(
		"%s：不发出缺附件的消息，叶子回到原处并说明已取消",
		async (_n, arrange, reason) => {
			const T = `T-regen-missing-${reason}`;
			arrange();
			const calls = serve(T, {
				editorText: `有正文${block(`- /a/${PNG}/shot.png (image/png, 10 bytes)`)}`,
				editorImages: [inline],
			});
			const err = await regenerateTurn(T, {
				userEntryId: "u1",
				failed: false,
			}).catch((e: Error) => e);
			expect(err).toBeInstanceOf(Error);
			expect((err as Error).message).toContain(reason);
			expect(calls().map((c) => c[0])).toEqual([
				{ type: "switch_leaf", entryId: "u1" },
				{ type: "switch_leaf", entryId: "a9" },
			]);
		},
	);

	it("重发失败时叶子回到原处，错误交给调用方", async () => {
		const T = "T-regen-fail-send";
		getThreadStore(T).setState({ leafEntryId: "a9" } as never);
		cmd.mockImplementation(async (_t: string, frame?: { type: string }) => {
			if (frame?.type === "prompt") throw new Error("agent 不在线");
			return frame?.type === "switch_leaf" ? { editorText: "再来一次" } : {};
		});
		await expect(
			regenerateTurn(T, { userEntryId: "u1", failed: false }),
		).rejects.toThrow("agent 不在线");
		expect(frames(T)).toEqual([
			{ type: "switch_leaf", entryId: "u1" },
			{ type: "prompt", message: "再来一次" },
			{ type: "switch_leaf", entryId: "a9" },
		]);
	});
});
