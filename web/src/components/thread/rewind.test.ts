import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Attachment } from "../../lib/attachments";
import { getThreadStore } from "../../state/stores";
import { draftFromLeafSwitch, rewindTo } from "./rewind";

const cmd = vi.fn();
vi.mock("../../realtime/socket", () => ({
	realtime: { cmd: (...a: unknown[]) => cmd(...a) },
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
			},
			{ name: "spec.pdf", size: 10, attachment: threadAttachments[1] },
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
			{ name: "shot.png", size: 10, attachment: threadAttachments[0] },
		]);
	});

	it("没有线程附件的图片（只随 images 发送）作为内联图片放回", () => {
		const { text, items } = draftFromLeafSwitch(
			{ editorText: "改一下", editorImages: [inline] },
			[],
		);
		expect(text).toBe("改一下");
		expect(items).toEqual([{ name: "image-1.webp", size: 3, image: inline }]);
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
});
