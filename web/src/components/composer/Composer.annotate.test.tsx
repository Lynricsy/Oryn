/**
 * 附件的标注副本（T28）：取消不留下任何新附件、不删原图；完成时副本替换原附件（同一位置），已上传的原图被删除，
 * 输入框里的占位改指副本；之后发出的消息只带副本，草稿里没有任何引用原图的占位或附件 id。
 * 对话框写明原图已上传到 Oryn、但不会随消息发送。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import type * as AttachmentsLib from "../../lib/attachments";
import type { Attachment } from "../../lib/attachments";
import { formatBytes } from "../../lib/format";
import type * as ImagesLib from "../../lib/images";
import {
	getComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { Composer } from "./Composer";
import type * as AnnotateLib from "./image-annotate";

const { cmd, upload, del, load, limit } = vi.hoisted(() => ({
	cmd: vi.fn(),
	upload: vi.fn(),
	del: vi.fn(),
	load: vi.fn(),
	limit: vi.fn(),
}));
vi.mock("../../lib/attachments", async (orig) => ({
	...(await orig<typeof AttachmentsLib>()),
	uploadAttachment: upload,
	deleteAttachment: del,
	attachmentMaxBytes: limit,
	loadAttachmentLimits: () => undefined,
}));
vi.mock("../../lib/images", async (orig) => ({
	...(await orig<typeof ImagesLib>()),
	// 不解码：图片只作为文件附件，发送时以附件 id 携带
	prepareImage: () => Promise.reject(new Error("no decode")),
}));
vi.mock("./image-annotate", async (orig) => ({
	...(await orig<typeof AnnotateLib>()),
	loadAnnotatorImage: load,
}));
vi.mock("../../realtime/socket", () => ({
	realtime: {
		cmd: (tid: string, frame: { type: string }, ...rest: unknown[]) =>
			[
				"get_vibe_mode",
				"get_loop_mode",
				"get_settings",
				"get_model_roles",
			].includes(frame.type)
				? new Promise(() => undefined)
				: cmd(tid, frame, ...rest),
		uiResponse: () => true,
		subscribe: () => () => undefined,
		focus: () => undefined,
		onBrowserRelayState: () => () => undefined,
		onBrowserRelayClients: () => () => undefined,
	},
	OmpCommandError: class extends Error {},
}));

const A = "T-0193a1b2-0000-7000-8000-0000000000f8";

function meta(id: string, name: string): Attachment {
	return {
		id,
		name,
		mime: "image/png",
		size: 3,
		sha256: "0".repeat(64),
		createdAt: 0,
	};
}
const ORIGINAL = meta("att-original", "shot.png");
const COPY = meta("att-copy", "shot-annotated.png");
const NOTES = { ...meta("att-notes", "notes.txt"), mime: "text/plain" };
const UPLOADED: Record<string, Attachment> = {
	"shot.png": ORIGINAL,
	"shot-annotated.png": COPY,
	"notes.txt": NOTES,
};

function whiteImage() {
	const c = document.createElement("canvas");
	c.width = 40;
	c.height = 30;
	const ctx = c.getContext("2d");
	if (!ctx) throw new Error("no 2d canvas");
	ctx.fillStyle = "#ffffff";
	ctx.fillRect(0, 0, 40, 30);
	return { source: c, width: 40, height: 30 };
}

function mount() {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<Composer threadId={A} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

function box(): HTMLTextAreaElement {
	return screen.getByRole("textbox", {
		name: i18n.t("composer.label"),
	}) as HTMLTextAreaElement;
}

function strip() {
	return within(screen.getByTestId("attachment-strip"));
}

function stripNames(): string[] {
	return Array.from(
		screen.getByTestId("attachment-strip").querySelectorAll("li"),
	).map((li) => li.getAttribute("title") ?? "");
}

async function attach(file: File) {
	await act(async () => {
		fireEvent.change(screen.getByTestId("attach-file-input"), {
			target: { files: [file] },
		});
	});
}

async function openAnnotator(name: string) {
	fireEvent.click(
		strip().getByRole("button", {
			name: i18n.t("imageAnnotator.open", { name }),
		}),
	);
	return screen.findByTestId("annotator-canvas");
}

/** 在标注画布上拖出一块打码。 */
function redact(el: HTMLElement) {
	vi.spyOn(el, "getBoundingClientRect").mockReturnValue({
		left: 0,
		top: 0,
		right: 40,
		bottom: 30,
		width: 40,
		height: 30,
		x: 0,
		y: 0,
		toJSON: () => ({}),
	});
	fireEvent.pointerDown(el, {
		button: 0,
		pointerId: 1,
		clientX: 5,
		clientY: 5,
	});
	fireEvent.pointerUp(el, { pointerId: 1, clientX: 30, clientY: 20 });
}

function framesOf(t: string): Record<string, unknown>[] {
	return cmd.mock.calls
		.map((c) => c[1] as Record<string, unknown>)
		.filter((f) => f.type === t);
}

describe("附件的标注副本（T28）", () => {
	beforeEach(() => {
		cmd.mockReset();
		cmd.mockResolvedValue({});
		upload.mockReset();
		upload.mockImplementation((file: File) =>
			Promise.resolve(UPLOADED[file.name]),
		);
		del.mockReset();
		del.mockResolvedValue(undefined);
		limit.mockReset();
		limit.mockReturnValue(null);
		load.mockReset();
		load.mockImplementation(() => Promise.resolve(whiteImage()));
		resetThreadStores();
		resetComposerDrafts();
		getThreadStore(A).setState({ agentStatus: "ready" });
	});
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("取消：不留下新附件，原图照旧在草稿里、不删除", async () => {
		mount();
		await attach(new File(["x"], "shot.png", { type: "image/png" }));
		await openAnnotator("shot.png");
		// 原图已上传：对话框写明它不会随消息发送
		expect(screen.getByTestId("annotator-origin").textContent).toBe(
			i18n.t("imageAnnotator.origin.uploaded"),
		);
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("common.cancel") }),
		);
		expect(screen.queryByTestId("annotator-canvas")).toBeNull();
		expect(stripNames()).toEqual(["shot.png"]);
		expect(upload).toHaveBeenCalledTimes(1);
		expect(del).not.toHaveBeenCalled();
		expect(
			getComposerDraft(A).attachments.map((a) => a.attachment?.id),
		).toEqual([ORIGINAL.id]);
	});

	it("完成：副本替换原附件，原图删除，发出的消息只带副本，草稿里不再引用原图", async () => {
		mount();
		fireEvent.change(box(), { target: { value: "看这里 " } });
		await attach(new File(["x"], "shot.png", { type: "image/png" }));
		await attach(new File(["y"], "notes.txt", { type: "text/plain" }));
		const oldKey = getComposerDraft(A).attachments[0]?.key;
		const canvas = await openAnnotator("shot.png");
		redact(canvas);
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("imageAnnotator.done") }),
		);
		// 副本占原位置（排在 notes.txt 前面），原图不在附件条上
		await waitFor(() =>
			expect(stripNames()).toEqual(["shot-annotated.png", "notes.txt"]),
		);
		await waitFor(() =>
			expect(
				strip().getByText("shot-annotated.png").closest("li")?.dataset.status,
			).toBe("done"),
		);
		expect(del).toHaveBeenCalledWith(ORIGINAL.id);
		const copy = upload.mock.calls
			.map((c) => c[0] as File)
			.find((f) => f.name === "shot-annotated.png");
		expect(copy?.type).toBe("image/png");

		const draft = getComposerDraft(A);
		expect(
			draft.attachments.some((a) => a.attachment?.id === ORIGINAL.id),
		).toBe(false);
		expect(
			draft.tokens.some(
				(x) => (x.kind === "image" || x.kind === "file") && x.key === oldKey,
			),
		).toBe(false);

		await act(async () => {
			fireEvent.keyDown(box(), { key: "Enter" });
		});
		const [frame] = framesOf("prompt");
		expect(frame?.orynAttachments).toEqual([COPY.id, NOTES.id]);
		// 输入框里原图的占位展开成副本（附件编号 1），不留空洞
		expect(frame?.message).toContain("[Attachment #1: shot-annotated.png]");
		expect(frame?.message).not.toContain("[Attachment #1: shot.png]");
	});

	it("打码副本超限后取消再发送：消息不带原图及其占位，其他附件照常发送", async () => {
		mount();
		await attach(new File(["x"], "shot.png", { type: "image/png" }));
		await attach(new File(["y"], "notes.txt", { type: "text/plain" }));
		limit.mockReturnValue(16);
		redact(await openAnnotator("shot.png"));
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("imageAnnotator.done") }),
		);
		await screen.findByTestId("annotator-refusal");
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("common.cancel") }),
		);
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Enter" });
		});
		const [frame] = framesOf("prompt");
		expect(frame?.orynAttachments).toEqual([NOTES.id]);
		expect(frame?.message).toContain("[Attachment #1: notes.txt]");
		expect(frame?.message).not.toContain("shot.png");
	});

	it("副本超出附件上限：不关标注层，移除原图；编辑保留，放宽后再点完成才上传副本", async () => {
		mount();
		await attach(new File(["x"], "shot.png", { type: "image/png" }));
		const oldKey = getComposerDraft(A).attachments[0]?.key;
		// 原图 1 字节放得下，导出的 PNG 副本超限
		limit.mockReturnValue(16);
		const canvas = await openAnnotator("shot.png");
		redact(canvas);
		const done = () =>
			fireEvent.click(
				screen.getByRole("button", { name: i18n.t("imageAnnotator.done") }),
			);
		done();
		const refusal = await screen.findByTestId("annotator-refusal");
		expect(refusal.textContent).toBe(
			i18n.t("imageAnnotator.notReplaced", {
				reason: i18n.t("attachments.tooLarge", { max: formatBytes(16) }),
			}),
		);
		// 标注层还在，打码保留
		const ctx = (
			screen.getByTestId("annotator-canvas") as HTMLCanvasElement
		).getContext("2d");
		expect(Array.from(ctx?.getImageData(10, 10, 1, 1).data ?? [])).toEqual([
			0, 0, 0, 255,
		]);
		expect(upload).toHaveBeenCalledTimes(1);
		expect(del).toHaveBeenCalledWith(ORIGINAL.id);
		expect(getComposerDraft(A).attachments).toEqual([]);
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Enter" });
		});
		expect(framesOf("prompt")).toEqual([]);

		limit.mockReturnValue(null);
		done();
		await waitFor(() => expect(stripNames()).toEqual(["shot-annotated.png"]));
		expect(screen.queryByTestId("annotator-canvas")).toBeNull();
		expect(
			getComposerDraft(A).tokens.some(
				(x) => (x.kind === "image" || x.kind === "file") && x.key === oldKey,
			),
		).toBe(false);
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Enter" });
		});
		const [frame] = framesOf("prompt");
		expect(frame?.orynAttachments).toEqual([COPY.id]);
		expect(frame?.message).toContain("[Attachment #1: shot-annotated.png]");
		expect(del).toHaveBeenCalledTimes(1);
	});
});
