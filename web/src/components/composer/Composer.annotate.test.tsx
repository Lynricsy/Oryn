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
import { resetComposerSync } from "../../state/composer-sync";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { applyWithheld } from "../../state/withheld";
import { FakeWithheld } from "../../test/withheld";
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
let withheld = new FakeWithheld();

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

/** 按 Enter 发送，返回实际发出的 prompt 帧。 */
async function send() {
	await act(async () => {
		fireEvent.keyDown(box(), { key: "Enter" });
	});
	return framesOf("prompt");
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
		resetComposerSync();
		localStorage.clear();
		withheld = new FakeWithheld();
		withheld.stub();
		getThreadStore(A).setState({ agentStatus: "ready" });
	});
	afterEach(() => {
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	});

	it("以前发过的图：打码前后都写明历史里仍有原图，刷新后还在；没有依据的不说从未发出", async () => {
		withheld.history = { history: "sent", fileKept: true };
		const view = mount();
		await attach(new File(["x"], "shot.png", { type: "image/png" }));
		const canvas = await openAnnotator("shot.png");
		const before = await screen.findByTestId("annotator-history");
		expect(before.textContent).toContain(i18n.t("imageAnnotator.history.sent"));
		expect(before.textContent).toContain(
			i18n.t("imageAnnotator.history.fileKept"),
		);
		expect(withheld.asked[0]?.searchParams.getAll("ref")).toContain(
			ORIGINAL.id,
		);
		redact(canvas);
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("imageAnnotator.done") }),
		);
		const after = await screen.findByTestId("redacted-history");
		expect(after.textContent).toContain("shot-annotated.png");
		expect(after.textContent).toContain(i18n.t("imageAnnotator.history.sent"));
		expect(withheld.asked.at(-1)?.searchParams.get("masked")).toBe("true");
		view.unmount();
		mount();
		expect(await screen.findByTestId("redacted-history")).toBeInTheDocument();
	});

	it("没有依据时不提；查不到时按可能发过说", async () => {
		mount();
		await attach(new File(["x"], "shot.png", { type: "image/png" }));
		await openAnnotator("shot.png");
		await waitFor(() => expect(withheld.asked).toHaveLength(1));
		await act(async () => undefined);
		expect(screen.queryByTestId("annotator-history")).toBeNull();
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("common.cancel") }),
		);
		withheld.offline = true;
		await openAnnotator("shot.png");
		expect(
			(
				await screen.findByTestId("annotator-history", undefined, {
					timeout: 4000,
				})
			).textContent,
		).toBe(i18n.t("imageAnnotator.history.maybe"));
	});

	it("同一条里内容相同的两张只遮一张：另一张也不发，说明原因，可以点开查看", async () => {
		const files: Record<string, Attachment> = {
			...UPLOADED,
			"same.png": meta("att-same", "same.png"),
			"other.png": meta("att-other", "other.png"),
		};
		upload.mockImplementation((file: File, opts: { itemKey: string }) => {
			const a = files[file.name] as Attachment;
			withheld.link(opts.itemKey, a.id);
			return Promise.resolve(a);
		});
		mount();
		await attach(new File(["x"], "shot.png", { type: "image/png" }));
		await attach(new File(["x"], "same.png", { type: "image/png" }));
		await attach(new File(["y"], "other.png", { type: "image/png" }));
		redact(await openAnnotator("shot.png"));
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("imageAnnotator.done") }),
		);
		await waitFor(() => expect(stripNames()[0]).toBe("shot-annotated.png"));
		await waitFor(() =>
			expect(
				strip().getByRole("button", { name: /same\.png 为什么不发送/ }),
			).toBeInTheDocument(),
		);
		expect(toastsStore.getState().toasts.map((x) => x.text)).toContain(
			i18n.t("imageAnnotator.twins", { names: "same.png" }),
		);
		expect((await send()).at(-1)?.orynAttachments).toEqual([
			COPY.id,
			"att-other",
		]);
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

	/** 附上 shot.png 与 notes.txt，打开前者的标注层并打一块码。 */
	async function redactShot() {
		const view = mount();
		await attach(new File(["x"], "shot.png", { type: "image/png" }));
		await attach(new File(["y"], "notes.txt", { type: "text/plain" }));
		redact(await openAnnotator("shot.png"));
		return view;
	}
	const click = (name: string) =>
		fireEvent.click(screen.getByRole("button", { name }));
	const exitDialog = () =>
		screen.queryByRole("dialog", { name: i18n.t("imageAnnotator.exit.title") });
	function expectWithoutOriginal(frames: Record<string, unknown>[]) {
		expect(frames).toHaveLength(1);
		expect(frames[0]?.orynAttachments).toEqual([NOTES.id]);
		expect(frames[0]?.message).toContain("[Attachment #1: notes.txt]");
		expect(frames[0]?.message).not.toContain("shot.png");
	}
	function expectWithOriginal(frames: Record<string, unknown>[]) {
		expect(frames).toHaveLength(1);
		expect(frames[0]?.orynAttachments).toEqual([ORIGINAL.id, NOTES.id]);
		expect(frames[0]?.message).toContain("[Attachment #1: shot.png]");
	}

	it.each<[string, () => void]>([
		["取消按钮", () => click(i18n.t("common.cancel"))],
		["Esc", () => fireEvent.keyDown(window, { key: "Escape" })],
		[
			"点遮罩",
			() => {
				const [scrim] = screen.getAllByRole("button", {
					name: i18n.t("common.close"),
				});
				fireEvent.click(scrim as HTMLElement);
			},
		],
		[
			"返回手势",
			() => {
				// 返回手势弹出标注层压入的历史记录
				window.history.replaceState(null, "");
				fireEvent.popState(window);
			},
		],
	])("有打码时经%s退出先询问；选移除后发出的消息不带原图", async (_, exit) => {
		await redactShot();
		exit();
		expect(exitDialog()).not.toBeNull();
		// 默认焦点在「继续编辑」，回车不会放行原图
		expect(document.activeElement?.textContent).toBe(
			i18n.t("imageAnnotator.exit.continue"),
		);
		// 还没作出选择：不发送
		expect(await send()).toEqual([]);

		// 继续编辑：打码还在，再次退出仍然询问
		click(i18n.t("imageAnnotator.exit.continue"));
		expect(exitDialog()).toBeNull();
		const ctx = (
			screen.getByTestId("annotator-canvas") as HTMLCanvasElement
		).getContext("2d");
		expect(Array.from(ctx?.getImageData(10, 10, 1, 1).data ?? [])).toEqual([
			0, 0, 0, 255,
		]);
		exit();
		click(i18n.t("imageAnnotator.exit.remove"));
		expect(screen.queryByTestId("annotator-canvas")).toBeNull();
		expect(stripNames()).toEqual(["notes.txt"]);
		expect(del).toHaveBeenCalledWith(ORIGINAL.id);
		expectWithoutOriginal(await send());
	});

	it("PNG 导出失败：留在标注层报错；退出走同一询问，移除后不发原图", async () => {
		const toBlob = vi
			.spyOn(HTMLCanvasElement.prototype, "toBlob")
			.mockImplementation((cb) => cb(null));
		await redactShot();
		click(i18n.t("imageAnnotator.done"));
		await screen.findByRole("alert");
		expect(screen.getByTestId("annotator-canvas")).not.toBeNull();
		expect(toBlob).toHaveBeenCalled();
		click(i18n.t("common.cancel"));
		expect(exitDialog()).not.toBeNull();
		click(i18n.t("imageAnnotator.exit.remove"));
		expectWithoutOriginal(await send());
	});

	it("PNG 导出失败后可重试：成功时发出的是副本", async () => {
		const toBlob = vi
			.spyOn(HTMLCanvasElement.prototype, "toBlob")
			.mockImplementation((cb) => cb(null));
		await redactShot();
		click(i18n.t("imageAnnotator.done"));
		await screen.findByRole("alert");
		toBlob.mockRestore();
		click(i18n.t("imageAnnotator.done"));
		await waitFor(() =>
			expect(stripNames()).toEqual(["shot-annotated.png", "notes.txt"]),
		);
		const [frame] = await send();
		expect(frame?.orynAttachments).toEqual([COPY.id, NOTES.id]);
	});

	it("明确选「放弃打码，保留原图」：原图照常发送", async () => {
		await redactShot();
		click(i18n.t("common.cancel"));
		click(i18n.t("imageAnnotator.exit.keep"));
		expect(screen.queryByTestId("annotator-canvas")).toBeNull();
		expectWithOriginal(await send());
	});

	it("撤销打码后取消：不询问，原图照常发送", async () => {
		await redactShot();
		click(i18n.t("imageAnnotator.undo"));
		click(i18n.t("common.cancel"));
		expect(exitDialog()).toBeNull();
		expect(screen.queryByTestId("annotator-canvas")).toBeNull();
		expectWithOriginal(await send());
	});

	it("只有箭头时取消：不询问，原图照常发送", async () => {
		mount();
		await attach(new File(["x"], "shot.png", { type: "image/png" }));
		await attach(new File(["y"], "notes.txt", { type: "text/plain" }));
		const canvas = await openAnnotator("shot.png");
		click(i18n.t("imageAnnotator.tool.arrow"));
		redact(canvas);
		click(i18n.t("common.cancel"));
		expect(exitDialog()).toBeNull();
		expect(screen.queryByTestId("annotator-canvas")).toBeNull();
		expectWithOriginal(await send());
	});

	it("有打码时输入区被卸载：重新挂上后原图标为不可发送，消息不带它", async () => {
		const { unmount } = await redactShot();
		unmount();
		mount();
		expect(
			strip().getByText(i18n.t("attachments.withheldUnfinished")).closest("li")
				?.title,
		).toBe("shot.png");
		expectWithoutOriginal(await send());
	});

	it("卸载后明确恢复：原图重新可发送", async () => {
		const { unmount } = await redactShot();
		unmount();
		mount();
		fireEvent.click(
			strip().getByRole("button", {
				name: i18n.t("attachments.sendOriginal", { name: "shot.png" }),
			}),
		);
		click(i18n.t("attachments.review.confirm"));
		await waitFor(() =>
			expect(
				strip().queryByText(i18n.t("attachments.withheldUnfinished")),
			).toBeNull(),
		);
		expectWithOriginal(await send());
	});

	it("卸载后重新打开标注、不打码就取消：原图仍不可发送", async () => {
		const { unmount } = await redactShot();
		unmount();
		mount();
		await openAnnotator("shot.png");
		click(i18n.t("common.cancel"));
		expectWithoutOriginal(await send());
	});

	it("别的设备把原图标为不可发送：本机同一条目随同步停发，恢复后重新可发", async () => {
		mount();
		await attach(new File(["x"], "shot.png", { type: "image/png" }));
		await attach(new File(["y"], "notes.txt", { type: "text/plain" }));
		withheld.set([ORIGINAL.id], ["dev-b-1"]);
		await act(async () => applyWithheld(A, withheld.record()));
		expect(
			strip().getByText(i18n.t("attachments.withheldUnfinished")),
		).not.toBeNull();
		withheld.set([ORIGINAL.id], ["dev-b-1"], true);
		await act(async () => applyWithheld(A, withheld.record()));
		expectWithOriginal(await send());
	});

	it("草稿里只剩不可发送的原图：不发出空消息，说明原因", async () => {
		const { unmount } = mount();
		await attach(new File(["x"], "shot.png", { type: "image/png" }));
		redact(await openAnnotator("shot.png"));
		unmount();
		mount();
		expect(await send()).toEqual([]);
		expect(screen.getByText(i18n.t("attachments.withheldOnly"))).not.toBeNull();
		expect(stripNames()).toEqual(["shot.png"]);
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
