/**
 * 消息附件：任意文件都被接受并上传、超过服务端附件上限（文件库模式 100MiB）在客户端拒绝、取不到上限时交给服务端、内联预算用完的图片只作为文件（「仅文件」）、
 * 上传未完成时 uploading 为真、移除已上传的附件会删除服务端副本；
 * 分享进来的已上传附件直接成为完成条目（addUploaded）；触屏上附件入口多一个拍照键；
 * 助手文件库模式（M13）：文件传进库、内联图片不上传，换去向时按新去向重传并删掉旧上传。
 */
import {
	act,
	fireEvent,
	render,
	renderHook,
	screen,
	waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import type * as AttachmentsLib from "../../lib/attachments";
import type { AssistantFile, Attachment } from "../../lib/attachments";
import {
	decodeSyncState,
	encodeSyncState,
} from "../../lib/composer-sync-state";
import type * as ImagesLib from "../../lib/images";
import { ImageBudgetError, type PreparedImage } from "../../lib/images";
import { AttachButton, AttachmentStrip, useAttachments } from "./attachments";
import { missingAttachments, syncedAttachments } from "./attachments-core";
import { FileDropOverlay, useFileDrop } from "./FileDrop";

const { upload, del, uploadLib, delLib, prepare, limit } = vi.hoisted(() => ({
	upload: vi.fn(),
	del: vi.fn(),
	uploadLib: vi.fn(),
	delLib: vi.fn(),
	prepare: vi.fn(),
	limit: vi.fn(),
}));
vi.mock("../../lib/attachments", async (orig) => ({
	...(await orig<typeof AttachmentsLib>()),
	uploadAttachment: upload,
	deleteAttachment: del,
	uploadAssistantFile: uploadLib,
	deleteAssistantFile: delLib,
	attachmentMaxBytes: limit,
	loadAttachmentLimits: () => undefined,
}));
vi.mock("../../lib/images", async (orig) => ({
	...(await orig<typeof ImagesLib>()),
	prepareImage: prepare,
}));

/** 手动控制的上传结果（tsconfig 的 lib 不含 Promise.withResolvers）。 */
function deferred<T>() {
	let resolve!: (v: T) => void;
	const promise = new Promise<T>((r) => {
		resolve = r;
	});
	return { promise, resolve };
}

function meta(id: string, name: string): Attachment {
	return {
		id,
		name,
		mime: "application/octet-stream",
		size: 3,
		sha256: "0".repeat(64),
		createdAt: 0,
	};
}

const img: PreparedImage = {
	type: "image",
	data: "AAAA",
	mimeType: "image/webp",
	width: 1,
	height: 1,
	inlineBytes: 4,
	name: "a.png",
};

const GiB = 1024 * 1024 * 1024;

describe("useAttachments", () => {
	beforeEach(() => {
		upload.mockReset();
		del.mockReset().mockResolvedValue(undefined);
		prepare.mockReset();
		limit.mockReset().mockReturnValue(GiB);
	});

	it("接受任意文件：加入即上传，完成前 uploading，完成后带上 id", async () => {
		const d = deferred<Attachment>();
		upload.mockReturnValue(d.promise);
		const { result } = renderHook(() => useAttachments({ threadId: "T-1" }));
		const zip = new File(["abc"], "src.zip", { type: "application/zip" });
		await act(() => result.current.addFiles([zip]));
		expect(upload).toHaveBeenCalledWith(
			zip,
			expect.objectContaining({ threadId: "T-1" }),
		);
		expect(result.current.uploading).toBe(true);
		expect(result.current.attachmentIds).toEqual([]);
		await act(async () => d.resolve(meta("att_1", "src.zip")));
		expect(result.current.uploading).toBe(false);
		expect(result.current.attachmentIds).toEqual(["att_1"]);
		expect(result.current.contents).toEqual([]);
		expect(prepare).not.toHaveBeenCalled();
	});

	it("超过服务端附件上限的文件在客户端被拒，不上传", async () => {
		const { result } = renderHook(() => useAttachments());
		const big = new File(["x"], "big.bin");
		Object.defineProperty(big, "size", { value: GiB + 1 });
		await act(() => result.current.addFiles([big]));
		expect(upload).not.toHaveBeenCalled();
		expect(result.current.items).toHaveLength(1);
		expect(result.current.items[0]?.status).toBe("error");
		expect(result.current.attachmentIds).toEqual([]);
		expect(result.current.uploading).toBe(false);
	});

	it("上限之内的大文件照常上传；取不到上限时不预检", async () => {
		upload.mockReturnValue(new Promise(() => {}));
		const { result } = renderHook(() => useAttachments());
		const atLimit = new File(["x"], "edge.bin");
		Object.defineProperty(atLimit, "size", { value: GiB });
		await act(() => result.current.addFiles([atLimit]));
		expect(upload).toHaveBeenCalledTimes(1);
		limit.mockReturnValue(null);
		const huge = new File(["x"], "huge.bin");
		Object.defineProperty(huge, "size", { value: 4 * GiB });
		await act(() => result.current.addFiles([huge]));
		expect(upload).toHaveBeenCalledTimes(2);
		expect(result.current.items.map((i) => i.status)).toEqual([
			"uploading",
			"uploading",
		]);
	});

	it("助手文件库模式按文件库的 100MiB 拒绝", async () => {
		uploadLib.mockReset();
		const { result } = renderHook(() => useAttachments({ library: true }));
		const big = new File(["x"], "big.bin");
		Object.defineProperty(big, "size", { value: 100 * 1024 * 1024 + 1 });
		await act(() => result.current.addFiles([big]));
		expect(uploadLib).not.toHaveBeenCalled();
		expect(result.current.items[0]?.status).toBe("error");
	});

	it("内联预算用完的图片只作为文件附件并标「仅文件」", async () => {
		upload
			.mockResolvedValueOnce(meta("att_a", "a.png"))
			.mockResolvedValueOnce(meta("att_b", "b.png"));
		prepare
			.mockResolvedValueOnce(img)
			.mockRejectedValueOnce(new ImageBudgetError(900_000, 10));
		const { result } = renderHook(() => useAttachments());
		await act(() =>
			result.current.addFiles([
				new File(["a"], "a.png", { type: "image/png" }),
				new File(["b"], "b.png", { type: "image/png" }),
			]),
		);
		expect(result.current.attachmentIds).toEqual(["att_a", "att_b"]);
		expect(result.current.contents).toEqual([
			{
				type: "image",
				data: "AAAA",
				mimeType: "image/webp",
				orynRef: "att_a",
			},
		]);
		expect(result.current.items.map((i) => i.fileOnly ?? false)).toEqual([
			false,
			true,
		]);
		render(
			<AttachmentStrip
				items={result.current.items}
				onRemove={() => {}}
				onRetry={() => {}}
			/>,
		);
		expect(
			screen.getByText(new RegExp(i18n.t("attachments.fileOnly"))),
		).toBeTruthy();
	});

	it("上传失败显示在该文件上，不随消息发送；移除已上传的附件删除服务端副本", async () => {
		upload
			.mockRejectedValueOnce(new Error("boom"))
			.mockResolvedValueOnce(meta("att_ok", "ok.txt"));
		const { result } = renderHook(() => useAttachments());
		await act(() =>
			result.current.addFiles([
				new File(["x"], "bad.txt"),
				new File(["y"], "ok.txt"),
			]),
		);
		expect(result.current.items.map((i) => i.status)).toEqual([
			"error",
			"done",
		]);
		expect(result.current.attachmentIds).toEqual(["att_ok"]);
		const ok = result.current.items[1];
		act(() => result.current.remove(ok?.key ?? ""));
		expect(del).toHaveBeenCalledWith("att_ok");
		expect(result.current.attachmentIds).toEqual([]);
	});

	it("图片预处理期间 composer 卸载（换线程）：预处理完成后不加入、不上传，后续文件也不处理", async () => {
		const decoding = deferred<PreparedImage>();
		prepare.mockReturnValueOnce(decoding.promise);
		upload.mockResolvedValue(meta("att_x", "x"));
		const { result, unmount } = renderHook(() =>
			useAttachments({ threadId: "T-A" }),
		);
		let adding!: Promise<void>;
		act(() => {
			adding = result.current.addFiles([
				new File(["a"], "a.png", { type: "image/png" }),
				new File(["b"], "b.txt"),
			]);
		});
		expect(prepare).toHaveBeenCalledTimes(1);
		unmount();
		decoding.resolve(img);
		await adding;
		expect(upload).not.toHaveBeenCalled();
	});

	it("图片加入后在压缩预处理期间立即显现为 preparing 并阻止发送，完成后释放预览 URL", async () => {
		const decoding = deferred<PreparedImage>();
		prepare.mockReturnValueOnce(decoding.promise);
		const createUrl = vi
			.spyOn(URL, "createObjectURL")
			.mockReturnValue("blob:preview-1");
		const revokeUrl = vi
			.spyOn(URL, "revokeObjectURL")
			.mockImplementation(() => undefined);
		try {
			const { result } = renderHook(() =>
				useAttachments({ threadId: "T-1", library: true }),
			);
			const png = new File(["img"], "shot.png", { type: "image/png" });
			let adding!: Promise<void>;
			act(() => {
				adding = result.current.addFiles([png]);
			});
			expect(result.current.items).toHaveLength(1);
			expect(result.current.items[0]).toMatchObject({
				name: "shot.png",
				status: "preparing",
				previewUrl: "blob:preview-1",
			});
			expect(result.current.uploading).toBe(true);
			const { rerender } = render(
				<AttachmentStrip
					items={result.current.items}
					onRemove={() => {}}
					onRetry={() => {}}
				/>,
			);
			expect(screen.getByText(i18n.t("attachments.preparing"))).toBeTruthy();
			expect(screen.getByAltText("shot.png")).toHaveAttribute(
				"src",
				"blob:preview-1",
			);
			await act(async () => {
				decoding.resolve(img);
				await adding;
			});
			expect(result.current.items[0]?.status).toBe("done");
			expect(result.current.items[0]?.previewUrl).toBeUndefined();
			expect(revokeUrl).toHaveBeenCalledWith("blob:preview-1");
			expect(result.current.uploading).toBe(false);
			rerender(
				<AttachmentStrip
					items={result.current.items}
					onRemove={() => {}}
					onRetry={() => {}}
				/>,
			);
			expect(screen.queryByText(i18n.t("attachments.preparing"))).toBeNull();
		} finally {
			createUrl.mockRestore();
			revokeUrl.mockRestore();
		}
	});
});

describe("addUploaded（系统分享）", () => {
	it("已上传的附件直接成为完成条目：不再上传、不做内联副本，图片标「仅文件」", () => {
		const { result } = renderHook(() => useAttachments());
		const photo = { ...meta("att_p", "p.jpg"), mime: "image/jpeg" };
		act(() =>
			result.current.addUploaded({
				attachments: [meta("att_d", "d.pdf"), photo],
			}),
		);
		expect(upload).not.toHaveBeenCalled();
		expect(prepare).not.toHaveBeenCalled();
		expect(result.current.items).toMatchObject([
			{ name: "d.pdf", size: 3, status: "done", progress: 1, fileOnly: false },
			{ name: "p.jpg", status: "done", progress: 1, fileOnly: true },
		]);
		expect(result.current.attachmentIds).toEqual(["att_d", "att_p"]);
		expect(result.current.contents).toEqual([]);
		expect(result.current.uploading).toBe(false);
	});

	it("已上传与 fileOnly 的图片附件均显示小预览缩略图而非类型图标，点击打开灯箱", async () => {
		const { result } = renderHook(() => useAttachments());
		const photo = { ...meta("att_p", "photo.jpg"), mime: "image/jpeg" };
		act(() =>
			result.current.addUploaded({
				attachments: [meta("att_d", "doc.pdf"), photo],
			}),
		);
		const { container } = render(
			<AttachmentStrip
				items={result.current.items}
				onRemove={() => {}}
				onRetry={() => {}}
			/>,
		);
		// 图片附件展示小预览 img，不渲染文件类型图标；PDF 附件继续展示类型图标
		const thumb = screen.getByRole("img", { name: "photo.jpg" });
		expect(thumb).toHaveAttribute(
			"src",
			"/api/v1/attachments/att_p/content?inline=true",
		);
		await waitFor(() =>
			expect(
				container.querySelectorAll('svg[data-file-icon="pdf"]'),
			).toHaveLength(1),
		);
		expect(container.querySelector('svg[data-file-icon="image"]')).toBeNull();
		// 鼠标点击图片附件（含文字区）弹出灯箱预览
		fireEvent.click(screen.getByText("photo.jpg"));
		const dialog = screen.getByRole("dialog", { name: "photo.jpg" });
		expect(dialog.querySelector("img")?.getAttribute("src")).toBe(
			"/api/v1/attachments/att_p/content?inline=true",
		);
	});

	it("一次加很多个：全部收下", () => {
		const { result } = renderHook(() => useAttachments());
		const list = Array.from({ length: 22 }, (_, i) => meta(`att_${i}`, `${i}`));
		act(() => result.current.addUploaded({ attachments: list }));
		expect(result.current.items).toHaveLength(22);
	});
});

describe("跨设备同步（sync 对齐）", () => {
	beforeEach(() => {
		upload.mockReset();
		del.mockReset().mockResolvedValue(undefined);
		prepare.mockReset();
		limit.mockReset().mockReturnValue(GiB);
	});
	afterEach(() => vi.unstubAllGlobals());

	const photo = { ...meta("att_p", "p.png"), mime: "image/png" };

	it("缺的按 key 加入、已同步但不在目标里的摘出（不删上传）、上传中的本机条目保留；只在别的设备上的标错误不发送", async () => {
		const { result } = renderHook(() => useAttachments({ threadId: "T" }));
		const pending = deferred<Attachment>();
		upload.mockReturnValueOnce(pending.promise);
		act(() =>
			result.current.addUploaded({ attachments: [meta("att_old", "old.pdf")] }),
		);
		await act(() => result.current.addFiles([new File(["x"], "up.pdf")]));
		const oldKey = result.current.items[0]?.key ?? "";
		act(() =>
			result.current.applyRestore({
				kind: "sync",
				items: [
					{
						key: "att-b-1",
						name: "d.pdf",
						size: 3,
						attachment: meta("att_d", "d.pdf"),
					},
					{
						key: "att-b-2",
						name: "only-there.png",
						size: 9,
						inline: true,
						local: true,
					},
				],
			}),
		);
		expect(result.current.items.map((i) => [i.name, i.status])).toEqual([
			["d.pdf", "done"],
			["only-there.png", "error"],
			["up.pdf", "uploading"],
		]);
		expect(result.current.items.some((i) => i.key === oldKey)).toBe(false);
		expect(del).not.toHaveBeenCalled();
		expect(result.current.attachmentIds).toEqual(["att_d"]);
		// 同一份目标再对齐一次不改列表
		const before = result.current.items;
		act(() =>
			result.current.applyRestore({
				kind: "sync",
				items: syncedAttachments(before),
			}),
		);
		expect(result.current.items).toBe(before);
	});

	it("只在另一台设备上的内联图片留着、不拦发送；没传完的文件要拦", () => {
		const { result } = renderHook(() => useAttachments({ library: true }));
		act(() =>
			result.current.applyRestore({
				kind: "sync",
				items: [
					{ key: "k1", name: "图.png", size: 1, inline: true, local: true },
					{ key: "k2", name: "没传完.pdf", size: 1, local: true },
				],
			}),
		);
		expect(missingAttachments(result.current.items, "", [])).toEqual({
			keys: ["k2"],
			names: ["没传完.pdf"],
		});
	});

	it("同步来的图片还在准备时，别的设备移除了它：一起摘掉，不会随下一条发出", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn(() => new Promise(() => undefined)),
		);
		const { result } = renderHook(() => useAttachments({ threadId: "T" }));
		act(() =>
			result.current.applyRestore({
				kind: "sync",
				items: [
					{
						key: "att-b-1",
						name: "p.png",
						size: 3,
						attachment: photo,
						inline: true,
					},
				],
			}),
		);
		expect(result.current.items[0]?.status).toBe("preparing");
		act(() => result.current.applyRestore({ kind: "sync", items: [] }));
		expect(result.current.items).toEqual([]);
	});

	it("回退带回的旧消息附件经草稿同步（重新挂载或另一台设备）后移除：只摘出，不删除上传；别处同步来的上传同样不删", () => {
		const first = renderHook(() =>
			useAttachments({ threadId: "T", onAdd: () => undefined }),
		);
		act(() =>
			first.result.current.applyRestore({
				kind: "add",
				tag: "rw1",
				items: [
					{ name: "old.pdf", size: 3, attachment: meta("att_old", "old.pdf") },
				],
			}),
		);
		const state = encodeSyncState(
			[],
			syncedAttachments(first.result.current.items),
		);
		first.unmount();
		expect(decodeSyncState(state).attachments[0]?.restoredTag).toBe("rw1");

		// 经服务端的 state 到了另一台设备（或本机重新挂载），再加上一项别的设备刚上传、还没发出的附件
		const items = [
			...decodeSyncState(state).attachments,
			{
				key: "att-b-9",
				name: "new.pdf",
				size: 3,
				attachment: meta("att_new", "new.pdf"),
			},
		];
		const second = renderHook(() => useAttachments({ threadId: "T" }));
		act(() => second.result.current.applyRestore({ kind: "sync", items }));
		expect(second.result.current.attachmentIds).toEqual(["att_old", "att_new"]);
		// 原样同步回去（回退标记不丢，也不来回改写）
		expect(
			encodeSyncState([], syncedAttachments(second.result.current.items)),
		).toBe(encodeSyncState([], items));
		for (const it of [...second.result.current.items])
			act(() => second.result.current.remove(it.key));
		expect(second.result.current.items).toEqual([]);
		expect(del).not.toHaveBeenCalled();
	});

	it("别的设备上内联的图片：按上传内容重做内联副本；做不成时只作文件，但同步出去的仍是「内联」（不来回翻转）", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn(() => Promise.resolve(new Response("png", { status: 200 }))),
		);
		prepare
			.mockResolvedValueOnce(img)
			.mockRejectedValueOnce(new Error("no decode"));
		const { result } = renderHook(() => useAttachments({ threadId: "T" }));
		const target = [
			{
				key: "att-b-1",
				name: "p.png",
				size: 3,
				attachment: photo,
				inline: true,
			},
			{
				key: "att-b-2",
				name: "q.png",
				size: 3,
				attachment: { ...photo, id: "att_q" },
				inline: true,
			},
		];
		act(() => result.current.applyRestore({ kind: "sync", items: target }));
		expect(result.current.uploading).toBe(true);
		await waitFor(() => expect(result.current.uploading).toBe(false));
		expect(result.current.items).toMatchObject([
			{ key: "att-b-1", status: "done", image: img },
			{ key: "att-b-2", status: "done", fileOnly: true },
		]);
		expect(result.current.contents).toHaveLength(1);
		expect(encodeSyncState([], syncedAttachments(result.current.items))).toBe(
			encodeSyncState([], target),
		);
	});
});

describe("AttachButton", () => {
	/** 假 matchMedia：只回答 `(pointer: coarse)`。 */
	function pointer(coarse: boolean) {
		vi.stubGlobal("matchMedia", (q: string) => ({
			matches: coarse && q === "(pointer: coarse)",
			media: q,
			addEventListener: () => undefined,
			removeEventListener: () => undefined,
		}));
	}

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it("细指针：加号直接选文件，没有菜单与拍照", () => {
		pointer(false);
		render(<AttachButton onFiles={() => undefined} />);
		expect(screen.getByTestId("attach-file-input")).toHaveAttribute("multiple");
		expect(screen.queryByTestId("attach-menu")).toBeNull();
		expect(screen.queryByTestId("attach-camera-input")).toBeNull();
	});

	it("粗指针：加号展开菜单，「拍照」调后置相机；选中后交出文件并清空 value", () => {
		pointer(true);
		const onFiles = vi.fn();
		render(<AttachButton onFiles={onFiles} />);
		const cam = screen.getByTestId("attach-camera-input") as HTMLInputElement;
		const shoot = vi.spyOn(cam, "click").mockImplementation(() => undefined);
		fireEvent.click(screen.getByTestId("attach-menu"));
		expect(
			screen.getByRole("menuitem", { name: i18n.t("attachments.attach") }),
		).toBeTruthy();
		fireEvent.click(
			screen.getByRole("menuitem", { name: i18n.t("attachments.camera") }),
		);
		expect(shoot).toHaveBeenCalledOnce();
		expect(cam).toHaveAttribute("type", "file");
		expect(cam).toHaveAttribute("accept", "image/*");
		expect(cam).toHaveAttribute("capture", "environment");
		const photo = new File(["x"], "photo.jpg", { type: "image/jpeg" });
		fireEvent.change(cam, { target: { files: [photo] } });
		expect(onFiles).toHaveBeenCalledWith([photo]);
		expect(cam.value).toBe("");
	});
});

describe("useAttachments 助手文件库模式", () => {
	const libFile = (id: string, name: string): AssistantFile => ({
		id,
		name,
		mime: "text/plain",
		size: 3,
		sha256: "0".repeat(64),
		scope: "conversation",
		source: "upload",
		createdAt: 0,
	});

	beforeEach(() => {
		upload.mockReset();
		del.mockReset().mockResolvedValue(undefined);
		uploadLib.mockReset();
		delLib.mockReset().mockResolvedValue(undefined);
		prepare.mockReset();
	});

	it("文件传进助手文件库（fileIds），有内联副本的图片不上传、只随 images 发送", async () => {
		uploadLib.mockResolvedValue(libFile("afl_1", "a.txt"));
		prepare.mockResolvedValue(img);
		const { result } = renderHook(() =>
			useAttachments({ threadId: "T-k", library: true }),
		);
		const txt = new File(["abc"], "a.txt", { type: "text/plain" });
		const png = new File(["x"], "a.png", { type: "image/png" });
		await act(() => result.current.addFiles([txt, png]));
		expect(uploadLib).toHaveBeenCalledTimes(1);
		expect(uploadLib).toHaveBeenCalledWith(
			txt,
			expect.objectContaining({ threadId: "T-k" }),
		);
		expect(upload).not.toHaveBeenCalled();
		expect(result.current.fileIds).toEqual(["afl_1"]);
		expect(result.current.attachmentIds).toEqual([]);
		expect(result.current.contents).toHaveLength(1);
		expect(result.current.hasFiles).toBe(true);
	});

	it("换去向：已加入的文件按新去向重传，旧上传尽力删除；分享来的线程附件切到助手时标为错误", async () => {
		upload.mockResolvedValue(meta("att_1", "a.txt"));
		uploadLib.mockResolvedValue(libFile("afl_1", "a.txt"));
		const { result, rerender } = renderHook(
			({ library }) => useAttachments({ library }),
			{ initialProps: { library: false } },
		);
		const txt = new File(["abc"], "a.txt", { type: "text/plain" });
		await act(() => result.current.addFiles([txt]));
		act(() =>
			result.current.addUploaded({
				attachments: [meta("att_s", "shared.txt")],
			}),
		);
		expect(result.current.attachmentIds).toEqual(["att_1", "att_s"]);

		await act(async () => rerender({ library: true }));
		expect(del).toHaveBeenCalledWith("att_1");
		expect(uploadLib).toHaveBeenCalledWith(txt, expect.anything());
		expect(result.current.fileIds).toEqual(["afl_1"]);
		expect(result.current.attachmentIds).toEqual([]);
		expect(
			result.current.items.find((i) => i.name === "shared.txt"),
		).toMatchObject({ status: "error" });

		await act(async () => rerender({ library: false }));
		expect(delLib).toHaveBeenCalledWith("afl_1");
		expect(result.current.attachmentIds).toEqual(["att_1", "att_s"]);
		expect(result.current.fileIds).toEqual([]);
	});

	it("首图预处理期间切换发送对象：旧队列恢复后不删掉后排文件的新上传控制器，移除仍能取消上传", async () => {
		const decoding = deferred<PreparedImage>();
		const uploading = deferred<AssistantFile>();
		prepare.mockReturnValueOnce(decoding.promise);
		uploadLib.mockReturnValueOnce(uploading.promise);

		const { result, rerender } = renderHook(
			({ library }) => useAttachments({ library }),
			{ initialProps: { library: false } },
		);
		const png = new File(["a"], "a.png", { type: "image/png" });
		const txt = new File(["b"], "b.txt", { type: "text/plain" });
		let adding!: Promise<void>;
		act(() => {
			adding = result.current.addFiles([png, txt]);
		});

		// 首图仍在预处理时切到助手文件库：b.txt 立即按新去向发起上传并换上新控制器
		act(() => rerender({ library: true }));
		expect(uploadLib).toHaveBeenCalledTimes(1);
		const signal = uploadLib.mock.calls[0]?.[1]?.signal as
			| AbortSignal
			| undefined;
		expect(signal).toBeDefined();
		expect(signal?.aborted).toBe(false);

		// 首图预处理完成、旧 addFiles 循环继续扫过 b.txt，随后用户移除 b.txt：新上传必须能被中止
		await act(async () => {
			decoding.resolve(img);
			await adding;
		});
		const txtItem = result.current.items.find((i) => i.name === "b.txt");
		expect(txtItem).toBeDefined();
		act(() => result.current.remove(txtItem?.key ?? ""));
		expect(signal?.aborted).toBe(true);
	});

	it("分享来的库文件：助手文件库模式下直接可发；切到普通线程时标为错误，切回来恢复；不插附件占位", async () => {
		const onAdd = vi.fn();
		const { result, rerender } = renderHook(
			({ library }) => useAttachments({ library, onAdd }),
			{ initialProps: { library: true } },
		);
		act(() =>
			result.current.applyRestore({
				kind: "add",
				tag: "share:s1",
				items: [
					{ name: "n.txt", size: 3, libraryFile: libFile("afl_s", "n.txt") },
				],
				shared: true,
			}),
		);
		expect(onAdd).not.toHaveBeenCalled();
		expect(uploadLib).not.toHaveBeenCalled();
		expect(result.current.fileIds).toEqual(["afl_s"]);
		expect(result.current.items[0]?.restoredTag).toBeUndefined();

		await act(async () => rerender({ library: false }));
		expect(result.current.fileIds).toEqual([]);
		expect(result.current.items[0]).toMatchObject({
			status: "error",
			error: i18n.t("attachments.notForThread"),
		});
		await act(async () => rerender({ library: true }));
		expect(result.current.fileIds).toEqual(["afl_s"]);

		// 分享来的未绑定上传：移除时删掉
		const key = result.current.items[0]?.key ?? "";
		act(() => result.current.remove(key));
		expect(delLib).toHaveBeenCalledWith("afl_s");
	});

	it("普通线程里加入库文件（addUploaded）标为错误，不随消息发送", () => {
		const { result } = renderHook(() => useAttachments());
		act(() =>
			result.current.addUploaded({ files: [libFile("afl_x", "x.txt")] }),
		);
		expect(result.current.fileIds).toEqual([]);
		expect(result.current.hasFiles).toBe(false);
		expect(result.current.items[0]?.status).toBe("error");
	});
});

function DropHost({
	enabled = true,
	onFiles,
}: {
	enabled?: boolean;
	onFiles: (files: File[]) => void;
}) {
	const drop = useFileDrop({ enabled, onFiles });
	return (
		<div data-testid="drop-host" {...drop.bind}>
			<div data-testid="drop-child">body</div>
			<FileDropOverlay active={drop.dragging} />
		</div>
	);
}

describe("FileDrop", () => {
	it("拖入文件显示提示遮罩（子元素进出不提前隐藏），松手后隐藏并交出文件；非文件拖拽不激活", () => {
		const onFiles = vi.fn();
		render(<DropHost onFiles={onFiles} />);
		const host = screen.getByTestId("drop-host");
		const child = screen.getByTestId("drop-child");
		const file = new File(["abc"], "shot.png", { type: "image/png" });

		// 非文件拖拽不激活遮罩
		fireEvent.dragEnter(host, {
			dataTransfer: { types: ["text/plain"], files: [] },
		});
		expect(screen.queryByTestId("file-drop-overlay")).toBeNull();

		// 拖入文件激活遮罩，子元素切换不导致提前消失
		const dt = { types: ["Files"], files: [file], dropEffect: "none" };
		fireEvent.dragEnter(host, { dataTransfer: dt });
		expect(screen.getByTestId("file-drop-overlay")).toBeTruthy();
		expect(screen.getByText(i18n.t("attachments.dropHint"))).toBeTruthy();
		fireEvent.dragEnter(child, { dataTransfer: dt });
		fireEvent.dragLeave(host, { dataTransfer: dt });
		expect(screen.getByTestId("file-drop-overlay")).toBeTruthy();
		fireEvent.dragOver(host, { dataTransfer: dt });
		expect(dt.dropEffect).toBe("copy");

		// 松手投放：隐藏遮罩并回调文件
		fireEvent.drop(host, { dataTransfer: dt });
		expect(screen.queryByTestId("file-drop-overlay")).toBeNull();
		expect(onFiles).toHaveBeenCalledWith([file]);
	});
});
