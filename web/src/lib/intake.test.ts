/** 分享进来的内容源：壳的导入结果补齐缺省字段；浏览器的按池逐个上传，单个失败不影响其余。 */
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import type { AssistantFile, Attachment } from "./attachments";
import { uploadAssistantFile, uploadAttachment } from "./attachments";
import type { HostIntake } from "./host";
import { browserIntakeSource, hostIntakeSource } from "./intake";

vi.mock("./attachments", () => ({
	uploadAttachment: vi.fn(),
	uploadAssistantFile: vi.fn(),
}));

const upload = vi.mocked(uploadAttachment);
const uploadLib = vi.mocked(uploadAssistantFile);

const att = (name: string): Attachment => ({
	id: `att_${name}`,
	name,
	mime: "text/plain",
	size: 3,
	sha256: "0".repeat(64),
	createdAt: 0,
});

beforeEach(() => {
	upload.mockReset();
	uploadLib.mockReset();
});

describe("hostIntakeSource", () => {
	it("import 交给壳按 id 与池导入、缺的字段补成空；discard 即 ack", async () => {
		const intake: HostIntake = {
			import: vi.fn(async () => ({ files: [], failed: [] })),
			ack: vi.fn(),
			setTargets: vi.fn(),
		};
		const s = hostIntakeSource(
			{
				id: "abcdefgh",
				source: "share",
				text: null,
				files: [{ name: "a", mime: "text/plain", size: 1 }],
				rejected: [],
			},
			intake,
		);
		expect(await s.import("library")).toEqual({
			attachments: [],
			files: [],
			failed: [],
		});
		expect(intake.import).toHaveBeenCalledWith("abcdefgh", "library");
		s.discard();
		expect(intake.ack).toHaveBeenCalledWith("abcdefgh");
	});
});

describe("browserIntakeSource", () => {
	it("按池上传、不带 threadId；失败的逐个记下原因，进度走到 1", async () => {
		const a = new File(["abc"], "a.txt", { type: "text/plain" });
		const b = new File(["defg"], "b.txt");
		upload
			.mockResolvedValueOnce(att("a.txt"))
			.mockRejectedValueOnce(new ApiError(413, "too_large", ""));
		const s = browserIntakeSource({
			source: "share",
			text: "t",
			files: [a, b],
		});
		expect(s.files).toEqual([
			{ name: "a.txt", mime: "text/plain", size: 3 },
			{ name: "b.txt", mime: "application/octet-stream", size: 4 },
		]);
		const progress: number[] = [];
		const r = await s.import("attachments", (p) => progress.push(p));
		expect(r).toEqual({
			attachments: [att("a.txt")],
			files: [],
			failed: [{ name: "b.txt", reason: "too_large" }],
		});
		expect(upload.mock.calls[0]?.[1]).not.toHaveProperty("threadId");
		expect(progress.at(-1)).toBe(1);

		const lib: AssistantFile = {
			id: "afl_1",
			name: "a.txt",
			mime: "text/plain",
			size: 3,
			sha256: "0".repeat(64),
			scope: "conversation",
			source: "upload",
			createdAt: 0,
		};
		uploadLib.mockResolvedValueOnce(lib).mockRejectedValueOnce(new Error("x"));
		expect(await s.import("library")).toEqual({
			attachments: [],
			files: [lib],
			failed: [{ name: "b.txt", reason: "upload_failed" }],
		});
	});
});
