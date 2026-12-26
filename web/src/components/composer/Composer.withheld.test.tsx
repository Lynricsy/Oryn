/**
 * 打过码的原图不可发送（T28）：记录在服务端、与草稿分开，只有主人明确恢复才解除。原图条目来自草稿恢复（上传不是本页做的，
 * 完成打码时不会被删），冲突副本插入 / 替换、保存被拒、移除打码副本、发送失败都会把它带回来；记录没存上时停下来不发送。
 * 每条都断言实际发出的附件 id，不只看附件条。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import type { ComponentProps } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import type { AssistantFile } from "../../api/library-queries";
import i18n from "../../i18n";
import type * as AttachmentsLib from "../../lib/attachments";
import type { Attachment } from "../../lib/attachments";
import {
	decodeSyncState,
	encodeSyncState,
	type SyncedAttachment,
} from "../../lib/composer-sync-state";
import type * as ImagesLib from "../../lib/images";
import { OmpCommandError } from "../../realtime/socket";
import {
	enqueueComposerRestore,
	getComposerDraft,
	patchComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import {
	type ComposerConflict,
	insertComposerConflict,
	onComposerDraftEvent,
	replaceWithComposerConflict,
	resetComposerSync,
} from "../../state/composer-sync";
import {
	getThreadStore,
	indexStore,
	resetThreadStores,
} from "../../state/stores";
import { FakeWithheld } from "../../test/withheld";
import { Composer } from "./Composer";
import type * as AnnotateLib from "./image-annotate";

const { cmd, upload, del } = vi.hoisted(() => ({
	cmd: vi.fn(),
	upload: vi.fn(),
	del: vi.fn(),
}));
vi.mock("../../lib/attachments", async (orig) => ({
	...(await orig<typeof AttachmentsLib>()),
	uploadAttachment: upload,
	deleteAttachment: del,
	attachmentMaxBytes: () => null,
	loadAttachmentLimits: () => undefined,
}));
vi.mock("../../lib/images", async (orig) => ({
	...(await orig<typeof ImagesLib>()),
	prepareImage: () => Promise.reject(new Error("no decode")),
}));
vi.mock("./image-annotate", async (orig) => ({
	...(await orig<typeof AnnotateLib>()),
	loadAnnotatorImage: () => {
		const c = document.createElement("canvas");
		c.width = 40;
		c.height = 30;
		return Promise.resolve({ source: c, width: 40, height: 30 });
	},
}));
vi.mock("../../realtime/socket", () => ({
	realtime: {
		cmd: (tid: string, frame: { type: string }, ...rest: unknown[]) =>
			["prompt", "steer", "follow_up"].includes(frame.type)
				? cmd(tid, frame, ...rest)
				: new Promise(() => undefined),
		uiResponse: () => true,
		subscribe: () => () => undefined,
		focus: () => undefined,
		onBrowserRelayState: () => () => undefined,
		onBrowserRelayClients: () => () => undefined,
	},
	OmpCommandError: class extends Error {
		code: string;
		constructor(_command: string, code: string, message: string) {
			super(message);
			this.code = code;
		}
	},
}));

const A = "T-0193a1b2-0000-7000-8000-0000000000f9";
/** 另一台设备加的标记。 */
const OTHER = ["dev-b-1"];

function meta(id: string, name: string, mime = "image/png"): Attachment {
	return { id, name, mime, size: 3, sha256: "0".repeat(64), createdAt: 0 };
}
const ORIGINAL = meta("att-original", "shot.png");
const COPY = meta("att-copy", "shot-annotated.png");
const NOTES = meta("att-notes", "notes.txt", "text/plain");
const SHOT: SyncedAttachment = {
	key: "shot",
	name: "shot.png",
	size: 3,
	attachment: ORIGINAL,
};
const NOTE: SyncedAttachment = {
	key: "notes",
	name: "notes.txt",
	size: 3,
	attachment: NOTES,
};
const REFS = [SHOT.key, ORIGINAL.id];
let withheld = new FakeWithheld();

/** 控制面的草稿行：规则同 internal/threads/composer_drafts.go（保存基于旧版本时存成冲突副本）。 */
const server = {
	rev: 1,
	text: "",
	state: "",
	conflicts: [] as ComposerConflict[],
	puts: 0,
	sentRev: 0,
	sentDevice: "",
};
const serverDraft = () => ({
	...server,
	puts: undefined,
	updatedAt: 1,
	withheld: withheld.record(),
});

function remote(items: SyncedAttachment[], text = "") {
	server.rev += 1;
	server.text = text;
	server.state = encodeSyncState([], items);
}
async function push() {
	await act(async () => {
		onComposerDraftEvent({
			type: "composer.draft",
			threadId: A,
			rev: server.rev,
			device: "dev-b",
			cause: "saved",
		});
		await new Promise((r) => setTimeout(r, 0));
	});
}
function conflict(items: SyncedAttachment[], text = "副本"): ComposerConflict {
	return {
		id: "tcc_1",
		device: "dev-b",
		text,
		state: encodeSyncState([], items),
		baseRev: 0,
		createdAt: 1,
	};
}

function composer(props: Partial<ComponentProps<typeof Composer>> = {}) {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return (
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<Composer threadId={A} {...props} />
			</MemoryRouter>
		</QueryClientProvider>
	);
}

async function mount(
	items: SyncedAttachment[] = [SHOT, NOTE],
	props?: Partial<ComponentProps<typeof Composer>>,
) {
	remote(items);
	const view = render(composer(props));
	await screen.findByTestId("attachment-strip");
	return view;
}

const box = () =>
	screen.getByRole("textbox", {
		name: i18n.t("composer.label"),
	}) as HTMLTextAreaElement;
const strip = () => within(screen.getByTestId("attachment-strip"));
const click = (name: string) =>
	fireEvent.click(screen.getByRole("button", { name }));

async function annotate(name = "shot.png") {
	fireEvent.click(
		strip().getByRole("button", {
			name: i18n.t("imageAnnotator.open", { name }),
		}),
	);
	const canvas = await screen.findByTestId("annotator-canvas");
	click(i18n.t("imageAnnotator.tool.redact"));
	return canvas;
}
/** 用当前工具拖一笔（`annotate` 选好了打码）。 */
function draw(el: HTMLElement) {
	vi.spyOn(el, "getBoundingClientRect").mockReturnValue(
		new DOMRect(0, 0, 40, 30),
	);
	fireEvent.pointerDown(el, {
		button: 0,
		pointerId: 1,
		clientX: 5,
		clientY: 5,
	});
	fireEvent.pointerUp(el, { pointerId: 1, clientX: 30, clientY: 20 });
}
/** 按 Enter 发送，返回实际发出的附件 id。 */
async function sentIds(): Promise<unknown> {
	await act(async () => {
		fireEvent.keyDown(box(), { key: "Enter" });
	});
	await waitFor(() => expect(cmd).toHaveBeenCalled());
	const frame = cmd.mock.lastCall?.[1] as { orynAttachments?: string[] };
	return frame.orynAttachments;
}

describe("不可发送标记跨设备保留（T28）", () => {
	beforeEach(() => {
		cmd.mockReset();
		cmd.mockResolvedValue({});
		upload.mockReset();
		upload.mockImplementation((_file: File, opts: { itemKey: string }) => {
			withheld.link(opts.itemKey, COPY.id);
			return Promise.resolve(COPY);
		});
		del.mockReset();
		del.mockResolvedValue(undefined);
		withheld = new FakeWithheld();
		localStorage.clear();
		Object.assign(server, {
			rev: 1,
			text: "",
			state: "",
			conflicts: [],
			puts: 0,
			sentRev: 0,
			sentDevice: "",
		});
		vi.stubGlobal(
			"fetch",
			vi.fn(async (req: Request) => {
				if (!(req instanceof Request) || !req.url.includes("/composer-draft"))
					return Response.json({}, { status: 404 });
				const recorded = await withheld.handle(req);
				if (recorded) return recorded;
				if (req.method === "GET") return Response.json(serverDraft());
				if (req.method === "DELETE") {
					server.conflicts = [];
					return new Response(null, { status: 204 });
				}
				const b = (await req.json()) as {
					baseRev: number;
					text: string;
					state: string;
					device: string;
				};
				const same = b.text === server.text && b.state === server.state;
				const ok = same || b.baseRev === server.rev;
				if (same) {
					// 内容相同：视同已保存，版本不动
				} else if (ok) {
					server.rev += 1;
					server.text = b.text;
					server.state = b.state;
					server.conflicts = server.conflicts.filter(
						(c) => c.text !== b.text || c.state !== b.state,
					);
				} else {
					server.conflicts = [{ ...b, id: `tcc_${server.puts}`, createdAt: 1 }];
				}
				server.puts += 1;
				return Response.json({ saved: ok, draft: serverDraft() });
			}),
		);
		indexStore.setState({ threads: {} });
		resetThreadStores();
		resetComposerDrafts();
		resetComposerSync();
		getThreadStore(A).setState({ agentStatus: "ready" });
	});
	afterEach(() => {
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	});

	const finish = async () => {
		click(i18n.t("imageAnnotator.done"));
		await waitFor(() =>
			expect(
				strip().getByTitle("shot-annotated.png").getAttribute("data-status"),
			).toBe("done"),
		);
	};
	/** 附件条上的「查看」：确认框里看得到要发送的是哪一份。 */
	const review = (name = "shot.png") => {
		fireEvent.click(
			strip().getByRole("button", {
				name: i18n.t("attachments.sendOriginal", { name }),
			}),
		);
		const dialog = within(
			screen.getByRole("dialog", { name: i18n.t("attachments.review.title") }),
		);
		expect(
			dialog.getByRole("img", { name: i18n.t("attachments.review.this") }),
		).toBeInTheDocument();
		return dialog;
	};
	const confirmButton = (dialog: ReturnType<typeof review>) =>
		dialog.getByRole("button", { name: i18n.t("attachments.review.confirm") });
	const restore = (name?: string) =>
		fireEvent.click(confirmButton(review(name)));
	const pressEnter = () =>
		act(async () => {
			fireEvent.keyDown(box(), { key: "Enter" });
			await new Promise((r) => setTimeout(r, 0));
		});

	it("打码发出副本后，插入更早的冲突副本：原图仍不发送", async () => {
		await mount();
		server.conflicts = [conflict([SHOT])];
		await push();
		draw(await annotate());
		await finish();
		expect(await sentIds()).toEqual([COPY.id, NOTES.id]);
		expect(del).not.toHaveBeenCalledWith(ORIGINAL.id);
		await act(async () => {
			insertComposerConflict(A, conflict([SHOT, NOTE]), 0);
		});
		expect(strip().getByTitle("shot.png")).not.toBeNull();
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("撤回了没有补发的消息：说清原来发给谁，插入后由主人发出文字与附件", async () => {
		await mount([NOTE]);
		server.conflicts = [
			{ ...conflict([], "看这张"), device: "recalled-tcc_01AB-0-Scout.X" },
		];
		await push();
		const card = screen.getByRole("region", {
			name: i18n.t("composer.sync.returnedTitle"),
		});
		expect(card).toHaveTextContent(
			i18n.t("composer.sync.returnedHintSubagent", { id: "0-Scout.X" }),
		);
		expect(
			within(card).getByRole("button", { name: i18n.t("common.copy") }),
		).toBeEnabled();
		await act(async () => {
			fireEvent.click(
				within(card).getByRole("button", {
					name: i18n.t("composer.sync.insert"),
				}),
			);
		});
		expect(box().value).toBe("看这张");
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("打码发出副本后，用更早的冲突副本替换当前：原图仍不发送", async () => {
		await mount();
		draw(await annotate());
		await finish();
		await sentIds();
		await act(async () => {
			replaceWithComposerConflict(A, conflict([SHOT, NOTE]));
		});
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("打码中途选「移除这张图片」后插入旧副本：原图仍不发送", async () => {
		await mount();
		draw(await annotate());
		click(i18n.t("common.cancel"));
		click(i18n.t("imageAnnotator.exit.remove"));
		await act(async () => {
			insertComposerConflict(A, conflict([SHOT]), 0);
		});
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("打码完成后移除打码副本，再插入旧副本：原图仍不发送", async () => {
		await mount();
		draw(await annotate());
		await finish();
		fireEvent.click(
			strip().getByRole("button", {
				name: i18n.t("attachments.remove", { name: COPY.name }),
			}),
		);
		await act(async () => {
			insertComposerConflict(A, conflict([SHOT]), 0);
		});
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("回退带回同一附件（条目 key 是新的）：仍不发送", async () => {
		await mount([NOTE]);
		withheld.set([ORIGINAL.id], OTHER);
		await push();
		await act(async () => {
			enqueueComposerRestore(A, {
				kind: "add",
				tag: "rewind-1",
				items: [{ name: "shot.png", size: 3, attachment: ORIGINAL }],
			});
		});
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("标注层开着时别的设备标了同一张图：本机取消后仍不发原图", async () => {
		await mount();
		await annotate();
		withheld.set(REFS, OTHER);
		await push();
		click(i18n.t("common.cancel"));
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("两台设备都打了码：本机撤销只撤自己的标记，原图仍不发送", async () => {
		await mount();
		draw(await annotate());
		withheld.set(REFS, OTHER);
		await push();
		click(i18n.t("imageAnnotator.undo"));
		click(i18n.t("common.cancel"));
		expect(await sentIds()).toEqual([NOTES.id]);
		expect(withheld.record().items.map((i) => i.marks)).toEqual([OTHER, OTHER]);
	});

	it("撤销打码后重画：换新标记，原图仍不发送", async () => {
		await mount();
		draw(await annotate());
		click(i18n.t("imageAnnotator.undo"));
		await waitFor(() => expect(withheld.has(ORIGINAL.id)).toBe(false));
		click(i18n.t("imageAnnotator.redo"));
		click(i18n.t("common.cancel"));
		click(i18n.t("imageAnnotator.exit.remove"));
		await waitFor(() => expect(withheld.has(ORIGINAL.id)).toBe(true));
	});

	it("原图带着别处的标记，只画箭头就点完成：副本没有打码，同样不发送", async () => {
		await mount();
		withheld.set(REFS, OTHER);
		await push();
		const canvas = await annotate();
		click(i18n.t("imageAnnotator.tool.arrow"));
		draw(canvas);
		await finish();
		expect(await sentIds()).toEqual([NOTES.id]);
		expect(withheld.has(COPY.id)).toBe(true);
	});

	it("原图带着别处没画完的打码，本机打码后点完成：副本缺那一次，放弃它之后才发送", async () => {
		await mount();
		withheld.set(REFS, OTHER);
		await push();
		draw(await annotate());
		await finish();
		expect(withheld.has(COPY.id)).toBe(true);
		withheld.set(REFS, OTHER, true, true);
		await push();
		expect(await sentIds()).toEqual([COPY.id, NOTES.id]);
		expect(withheld.has(ORIGINAL.id)).toBe(true);
	});

	it("记录没存上：打码副本不进草稿，标注层报错；存上后再点完成才替换", async () => {
		await mount();
		withheld.offline = true;
		draw(await annotate());
		click(i18n.t("imageAnnotator.done"));
		await screen.findByText(i18n.t("attachments.withheldUnsaved"));
		expect(screen.getByTestId("annotator-canvas")).not.toBeNull();
		expect(getComposerDraft(A).attachments.map((a) => a.key)).toEqual([
			SHOT.key,
			NOTE.key,
		]);
		expect(upload).not.toHaveBeenCalled();
		withheld.offline = false;
		await finish();
		expect(withheld.has(ORIGINAL.id)).toBe(true);
		expect(await sentIds()).toEqual([COPY.id, NOTES.id]);
	});

	it("记录没存上就离开标注层：不发送、草稿都在；联网后再发，不带原图", async () => {
		const view = await mount();
		withheld.offline = true;
		draw(await annotate());
		view.unmount();
		render(
			<QueryClientProvider client={new QueryClient()}>
				<MemoryRouter>
					<Composer threadId={A} />
				</MemoryRouter>
			</QueryClientProvider>,
		);
		fireEvent.change(box(), { target: { value: "看这里" } });
		await pressEnter();
		await screen.findByText(i18n.t("attachments.withheldUnsaved"));
		expect(cmd).not.toHaveBeenCalled();
		expect(box().value).toBe("看这里");
		expect(strip().getByTitle("shot.png")).not.toBeNull();
		withheld.offline = false;
		expect(await sentIds()).toEqual([NOTES.id]);
		expect(withheld.has(ORIGINAL.id)).toBe(true);
	});

	it("记录存得慢：存好之前不发送，连按两次 Enter 只发一条", async () => {
		const view = await mount();
		let open: (v?: unknown) => void = () => {};
		withheld.gate = new Promise<void>((r) => {
			open = () => r();
		});
		draw(await annotate());
		view.unmount();
		render(
			<QueryClientProvider client={new QueryClient()}>
				<MemoryRouter>
					<Composer threadId={A} />
				</MemoryRouter>
			</QueryClientProvider>,
		);
		await pressEnter();
		await pressEnter();
		expect(cmd).not.toHaveBeenCalled();
		await act(async () => open());
		await waitFor(() => expect(cmd).toHaveBeenCalled());
		await act(async () => {
			await new Promise((r) => setTimeout(r, 20));
		});
		expect(cmd).toHaveBeenCalledTimes(1);
		expect(cmd.mock.lastCall?.[1].orynAttachments).toEqual([NOTES.id]);
	});

	it("没存上就刷新页面：重新打开后接着存，原图仍不发送", async () => {
		const view = await mount();
		withheld.offline = true;
		draw(await annotate());
		view.unmount();
		// 页面内存清空，只剩 localStorage
		await act(async () => {
			await new Promise((r) => setTimeout(r, 0));
		});
		resetComposerSync();
		resetComposerDrafts();
		withheld.offline = false;
		await mount();
		expect(
			strip().getByText(i18n.t("attachments.withheldUnfinished")),
		).not.toBeNull();
		await waitFor(() => expect(withheld.has(ORIGINAL.id)).toBe(true));
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("原图已被别的设备删掉：只登记条目 key，打码照常完成", async () => {
		await mount();
		withheld.gone = [ORIGINAL.id];
		draw(await annotate());
		await finish();
		expect(withheld.has(SHOT.key)).toBe(true);
		expect(await sentIds()).toEqual([COPY.id, NOTES.id]);
	});

	it("服务端拒绝（本机还没收到记录）：草稿都在，说明原因并标出原图", async () => {
		await mount();
		fireEvent.change(box(), { target: { value: "看这里" } });
		withheld.set(REFS, OTHER);
		cmd.mockRejectedValueOnce(
			new OmpCommandError("prompt", "attachment_withheld", "withheld"),
		);
		expect(await sentIds()).toEqual([ORIGINAL.id, NOTES.id]);
		await screen.findByText(i18n.t("errors.attachment_withheld"));
		expect(box().value).toBe("看这里");
		await screen.findByText(i18n.t("attachments.withheldUnfinished"));
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it.each([
		["联网后直接发送", false],
		["草稿先自动保存再发送", true],
	])(
		"离线时别的设备打码并发出、草稿已清空，没有冲突副本（%s）：原图被拒，文字与其他附件都留着",
		async (_, saveFirst) => {
			await mount();
			fireEvent.change(box(), { target: { value: "离线写的" } });
			// A 打码、发出、清空主草稿；B 离线，什么推送都没收到
			withheld.set(REFS, OTHER);
			remote([]);
			if (saveFirst) await act(() => new Promise((r) => setTimeout(r, 700)));
			cmd.mockImplementation((_tid, f: { orynAttachments?: string[] }) =>
				f.orynAttachments?.includes(ORIGINAL.id)
					? Promise.reject(
							new OmpCommandError("prompt", "attachment_withheld", "withheld"),
						)
					: Promise.resolve({}),
			);
			if (!saveFirst) {
				expect(await sentIds()).toEqual([ORIGINAL.id, NOTES.id]);
				await screen.findByText(i18n.t("errors.attachment_withheld"));
			}
			// 之后的自动保存与对账：不重发、不换空输入框、不留冲突副本
			await act(() => new Promise((r) => setTimeout(r, 1200)));
			expect(cmd).toHaveBeenCalledTimes(saveFirst ? 0 : 1);
			expect(box().value).toBe("离线写的");
			expect(server).toMatchObject({ text: "离线写的", conflicts: [] });
			await strip().findByText(i18n.t("attachments.withheldUnfinished"));
			expect(strip().getByText("notes.txt")).toBeInTheDocument();
			click(i18n.t("attachments.remove", { name: "shot.png" }));
			expect(await sentIds()).toEqual([NOTES.id]);
			await waitFor(() => expect(box().value).toBe(""));
		},
	);

	it.each(["steer", "follow_up"])(
		"插话 / 排队（%s）：不带原图；被服务端拒绝时草稿与附件都放回",
		async (mode) => {
			await mount();
			getThreadStore(A).setState({ running: true });
			fireEvent.change(box(), { target: { value: "接着说" } });
			withheld.set(REFS, OTHER);
			cmd.mockRejectedValueOnce(
				new OmpCommandError(mode, "attachment_withheld", "withheld"),
			);
			const enter = () =>
				act(async () => {
					fireEvent.keyDown(box(), {
						key: "Enter",
						ctrlKey: mode === "follow_up",
					});
					await new Promise((r) => setTimeout(r, 20));
				});
			await enter();
			expect(cmd.mock.lastCall?.[1]).toMatchObject({
				type: mode,
				orynAttachments: [ORIGINAL.id, NOTES.id],
			});
			await screen.findByText(i18n.t("errors.attachment_withheld"));
			expect(box().value).toBe("接着说");
			await screen.findByText(i18n.t("attachments.withheldUnfinished"));
			await enter();
			expect(cmd.mock.lastCall?.[1]).toMatchObject({
				type: mode,
				orynAttachments: [NOTES.id],
			});
		},
	);

	it("本机打码后保存被拒、换成主草稿，输入区随即卸载：原图仍不发送", async () => {
		const view = await mount();
		draw(await annotate());
		remote([SHOT, NOTE], "那边打的字");
		view.unmount();
		await push();
		render(
			<QueryClientProvider client={new QueryClient()}>
				<MemoryRouter>
					<Composer threadId={A} />
				</MemoryRouter>
			</QueryClientProvider>,
		);
		expect(box().value).toBe("那边打的字");
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("本机有未保存的改动时别的设备打了码：马上发送也不带原图", async () => {
		await mount();
		fireEvent.change(box(), { target: { value: "正在打字" } });
		withheld.set(REFS, OTHER);
		await push();
		expect(box().value).toBe("正在打字");
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("发送失败放回原图条目：按现在的记录仍不发送", async () => {
		await mount([NOTE]);
		withheld.set(REFS, OTHER);
		await push();
		await act(async () => {
			enqueueComposerRestore(A, {
				kind: "unsent",
				items: [{ ...SHOT, status: "done", progress: 1 }],
			});
		});
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("主人在附件条上明确恢复：一次撤销所有标记，插入旧副本也不会再标上", async () => {
		await mount();
		withheld.set(REFS, [...OTHER, "dev-c-1"]);
		await push();
		restore();
		await waitFor(() =>
			expect(
				strip().queryByText(i18n.t("attachments.withheldUnfinished")),
			).toBeNull(),
		);
		await act(async () => {
			insertComposerConflict(A, conflict([SHOT]), 0);
		});
		expect(await sentIds()).toEqual([ORIGINAL.id, NOTES.id]);
	});

	/** 另一台设备由同一张图画了箭头的副本。 */
	const ARROW: SyncedAttachment = {
		key: "arrow",
		name: "shot-annotated.png",
		size: 3,
		attachment: meta("att-arrow", "shot-annotated.png"),
	};
	const arrowFromB = () => {
		withheld.derive({
			child: ARROW.key,
			parents: REFS,
			redacted: false,
			name: ARROW.name,
			seenRev: 0,
			device: "dev-b",
		});
		withheld.link(ARROW.key, "att-arrow");
	};

	it("打码途中草稿换成别的设备画了箭头的版本：打码副本加进来，箭头副本标出且不发送", async () => {
		await mount();
		fireEvent.change(box(), { target: { value: "离线写的" } });
		const canvas = await annotate();
		// B 画了箭头并保存；A 的保存在「完成」时才发出、被拒
		arrowFromB();
		remote([ARROW, NOTE], "");
		draw(canvas);
		click(i18n.t("imageAnnotator.done"));
		await waitFor(() =>
			expect(screen.queryByTestId("annotator-canvas")).toBeNull(),
		);
		await waitFor(() => expect(upload).toHaveBeenCalled());
		await waitFor(() => expect(withheld.has("att-arrow")).toBe(true));
		const rows = [
			...screen.getByTestId("attachment-strip").querySelectorAll("li"),
		];
		expect(rows.map((li) => li.title)).toEqual([
			"shot-annotated.png",
			"notes.txt",
			"shot-annotated.png",
		]);
		await waitFor(() =>
			expect(rows[0]?.textContent).toContain(i18n.t("attachments.withheld")),
		);
		expect(rows[2]?.textContent).not.toContain(i18n.t("attachments.withheld"));
		expect(server.conflicts[0]?.text).toBe("离线写的");
		expect(await sentIds()).toEqual([NOTES.id, COPY.id]);
	});

	it("标注途中原图已不在草稿里才画打码：照样登记，同源版本不发送", async () => {
		await mount();
		const canvas = await annotate();
		arrowFromB();
		remote([ARROW, NOTE]);
		await push();
		draw(canvas);
		await waitFor(() => expect(withheld.has("att-arrow")).toBe(true));
		click(i18n.t("common.cancel"));
		click(i18n.t("imageAnnotator.exit.remove"));
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("放弃打码：标记从全部同源版本上撤回", async () => {
		arrowFromB();
		await mount([SHOT, ARROW, NOTE]);
		draw(await annotate());
		await waitFor(() => expect(withheld.has("att-arrow")).toBe(true));
		click(i18n.t("common.cancel"));
		click(i18n.t("imageAnnotator.exit.keep"));
		await waitFor(() => expect(withheld.record().items).toEqual([]));
		expect(await sentIds()).toEqual([ORIGINAL.id, "att-arrow", NOTES.id]);
	});

	it("恢复一个版本：同一张图的其他版本仍不发送", async () => {
		arrowFromB();
		await mount([SHOT, ARROW, NOTE]);
		withheld.set(REFS, OTHER);
		await push();
		restore();
		await waitFor(() => expect(withheld.has(ORIGINAL.id)).toBe(false));
		expect(await sentIds()).toEqual([ORIGINAL.id, NOTES.id]);
	});

	it("无法确认来源的旧副本：说明原因，主人确认后可以发送", async () => {
		await mount([SHOT, ARROW, NOTE]);
		withheld.set([ARROW.key, "att-arrow"], ["unsure:m1"]);
		await push();
		expect(strip().getByText(i18n.t("attachments.unsure"))).toBeInTheDocument();
		expect(await sentIds()).toEqual([ORIGINAL.id, NOTES.id]);
		await act(async () => {
			insertComposerConflict(A, conflict([ARROW]), 0);
		});
		restore(ARROW.name);
		await waitFor(() => expect(withheld.has("att-arrow")).toBe(false));
		expect(await sentIds()).toEqual(["att-arrow"]);
	});

	it("恢复没存上：原图仍不可发送", async () => {
		await mount();
		withheld.set(REFS, OTHER);
		await push();
		withheld.offline = true;
		restore();
		await act(async () => {
			await new Promise((r) => setTimeout(r, 20));
		});
		expect(
			strip().getByText(i18n.t("attachments.withheldUnfinished")),
		).not.toBeNull();
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("恢复途中别的设备又打了码：以打码为准", async () => {
		await mount();
		withheld.set(REFS, OTHER);
		await push();
		withheld.gate = Promise.resolve().then(() =>
			withheld.set(REFS, ["dev-c-9"]),
		);
		restore();
		// 整个不生效，换成最新情况让主人重新看
		expect(await screen.findByRole("alert")).toHaveTextContent(
			i18n.t("attachments.review.changed"),
		);
		expect(withheld.record().items.map((i) => i.marks)).toEqual([
			[...OTHER, "dev-c-9"],
			[...OTHER, "dev-c-9"],
		]);
		click(i18n.t("attachments.review.confirm"));
		await waitFor(() => expect(withheld.has(ORIGINAL.id)).toBe(false));
	});

	/** 另一台设备由原图打码的副本。 */
	const redactOnB = (child: string, id: string) => {
		withheld.derive({
			child,
			parents: [ORIGINAL.id],
			redacted: true,
			marks: [`${child}-drawing`],
			name: "shot-annotated.png",
			seenRev: 0,
			device: "dev-b",
		});
		withheld.link(child, id);
	};

	it("另一台设备从原图另遮了一处：本机的打码副本先不发送，对照另一份、确认后才发送", async () => {
		await mount();
		draw(await annotate());
		await finish();
		redactOnB("from-b", "att-from-b");
		await push();
		expect(
			strip().getByText(i18n.t("attachments.withheldPartial")),
		).toBeInTheDocument();
		const dialog = review(COPY.name);
		const [other] = dialog
			.getAllByRole("img")
			.filter((i) => i.getAttribute("src")?.includes("att-from-b"));
		expect(other).toBeDefined();
		// 默认是回去补遮，不是发送
		expect(document.activeElement).toBe(
			dialog.getByRole("button", { name: i18n.t("attachments.review.redact") }),
		);
		fireEvent.click(confirmButton(dialog));
		await waitFor(() => expect(withheld.has(COPY.id)).toBe(false));
		expect(withheld.has("att-from-b")).toBe(true);
		expect(await sentIds()).toEqual([COPY.id, NOTES.id]);
	});

	it("缺另一次打码的副本不确认就发送：只发出其余附件", async () => {
		await mount();
		draw(await annotate());
		await finish();
		redactOnB("from-b", "att-from-b");
		await push();
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	describe("没有随消息发出的图留在输入框", () => {
		type Frame = {
			type: string;
			message?: string;
			orynAttachments?: string[];
			images?: unknown[];
			orynDraft?: { rev: number; device: string; kept?: string };
		};
		let sent = { rev: -1, cleared: -1 };
		beforeEach(() => {
			sent = { rev: -1, cleared: -1 };
		});
		/** 控制面受理：认领这一版草稿，只留下没有随消息发出的。 */
		const accept = (frame: Frame) => {
			const claim = frame.orynDraft;
			if (!claim) return;
			const continues = claim.rev === sent.rev && server.rev === sent.cleared;
			if (claim.rev !== server.rev && !continues) return;
			server.rev += 1;
			sent = { rev: claim.rev, cleared: server.rev };
			server.text = "";
			server.state = claim.kept ?? "";
			server.sentRev = claim.rev;
			server.sentDevice = claim.device;
		};
		const type = (text: string) =>
			fireEvent.change(box(), { target: { value: text } });
		const serverItems = () =>
			decodeSyncState(server.state).attachments.map((a) => a.name);
		const notice = (name: string) =>
			screen.getByText(i18n.t("attachments.notSent", { names: name }));
		/** 两台设备各遮一处：本机的副本先不发送。 */
		const bothRedacted = async (items?: SyncedAttachment[]) => {
			await mount(items);
			draw(await annotate());
			await finish();
			redactOnB("from-b", "att-from-b");
			await push();
			expect(strip().getByTitle(COPY.name)).toBeInTheDocument();
		};

		for (const status of ["ready", "starting"] as const) {
			it(`agent ${status}：发文字只摘走发出的，说明留下的是哪张；服务端草稿同样留着，刷新后还在`, async () => {
				getThreadStore(A).setState({ agentStatus: status });
				cmd.mockImplementation(async (_t: string, f: Frame) => accept(f));
				await bothRedacted();
				type("看文件");
				expect(await sentIds()).toEqual([NOTES.id]);
				await waitFor(() => expect(box().value).toBe(""));
				expect(strip().getByTitle(COPY.name)).toBeInTheDocument();
				expect(strip().queryByTitle(NOTES.name)).toBeNull();
				expect(notice(COPY.name)).toBeInTheDocument();
				await waitFor(() => expect(serverItems()).toEqual([COPY.name]));
				// 刷新：本机内存没了，从服务端取回
				await refresh();
				expect(strip().getByTitle(COPY.name)).toBeInTheDocument();
				expect(strip().queryByTitle(NOTES.name)).toBeNull();
				expect(box().value).toBe("");
			});

			it(`agent ${status}：没有送出时整份还在，留下的不会多出一份`, async () => {
				getThreadStore(A).setState({ agentStatus: status });
				let fail: (e: Error) => void = () => undefined;
				cmd.mockImplementation(
					() =>
						new Promise((_, reject) => {
							fail = reject;
						}),
				);
				await bothRedacted();
				type("看文件");
				await sentIds();
				await act(async () => fail(new Error("断线")));
				await waitFor(() => expect(box().value).toBe("看文件"));
				expect(strip().getAllByTitle(COPY.name)).toHaveLength(1);
				expect(strip().getAllByTitle(NOTES.name)).toHaveLength(1);
				expect(
					screen.queryByText(
						i18n.t("attachments.notSent", { names: COPY.name }),
					),
				).toBeNull();
			});
		}

		const refresh = async () => {
			cleanup();
			resetComposerDrafts();
			resetComposerSync();
			render(composer());
			await screen.findByTestId("attachment-strip");
		};

		it("已经受理、应答还没到就刷新：留下的图还在，发出的不回来", async () => {
			cmd.mockImplementation((_t: string, f: Frame) => {
				accept(f);
				return new Promise(() => undefined);
			});
			await bothRedacted();
			type("看文件");
			await sentIds();
			await refresh();
			expect(strip().getByTitle(COPY.name)).toBeInTheDocument();
			expect(strip().queryByTitle(NOTES.name)).toBeNull();
			expect(box().value).toBe("");
			expect(server.conflicts).toEqual([]);
		});

		for (const kind of ["assistant", "space"] as const) {
			it(`${kind} 对话：内联的副本与文件库里的图同样留着`, async () => {
				indexStore.getState().upsertThread({ id: A, kind } as Thread);
				cmd.mockImplementation(async (_t: string, f: Frame) => accept(f));
				const file = (id: string, name: string, mime: string) =>
					({ id, name, mime, size: 3 }) as unknown as AssistantFile;
				const items: SyncedAttachment[] = [
					// 内联副本只在本机内存里
					{
						key: "inline",
						name: "inline.png",
						size: 3,
						inline: true,
						local: true,
						image: {
							type: "image",
							data: "AAAA",
							mimeType: "image/png",
						} as unknown as SyncedAttachment["image"],
					},
					{
						key: "lib",
						name: "lib.png",
						size: 3,
						libraryFile: file("afl_1", "lib.png", "image/png"),
					},
					{
						key: "doc",
						name: "doc.txt",
						size: 3,
						libraryFile: file("afl_2", "doc.txt", "text/plain"),
					},
				];
				patchComposerDraft(A, { attachments: items });
				await mount(items, { coordinator: true });
				withheld.set(["inline"], ["m-1"]);
				withheld.set(["lib", "afl_1"], ["m-2"]);
				await push();
				type("看文件");
				await sentIds();
				const frame = cmd.mock.lastCall?.[1] as Frame & {
					orynFiles?: string[];
				};
				expect(frame.orynFiles).toEqual(["afl_2"]);
				expect(frame.images ?? []).toEqual([]);
				await waitFor(() => expect(box().value).toBe(""));
				expect(strip().getByTitle("inline.png")).toBeInTheDocument();
				expect(strip().getByTitle("lib.png")).toBeInTheDocument();
				expect(strip().queryByTitle("doc.txt")).toBeNull();
				expect(
					getComposerDraft(A).attachments.find((x) => x.key === "inline")?.image
						?.data,
				).toBe("AAAA");
			});
		}

		it("两张一样的图都先不发送、只恢复一张：发文字只带走恢复的，另一张留着并说明，刷新后还在", async () => {
			cmd.mockImplementation(async (_t: string, f: Frame) => accept(f));
			const twin = meta("att-twin", "twin.png");
			await mount([
				SHOT,
				{ key: "k-twin", name: twin.name, size: 3, attachment: twin },
			]);
			withheld.set([SHOT.key, ORIGINAL.id], ["m-1"]);
			withheld.set(["k-twin", twin.id], ["m-1"]);
			await push();
			restore(twin.name);
			await waitFor(() => expect(withheld.has(twin.id)).toBe(false));
			expect(withheld.has(ORIGINAL.id)).toBe(true);
			type("看文件");
			expect(await sentIds()).toEqual([twin.id]);
			await waitFor(() => expect(box().value).toBe(""));
			expect(strip().getByTitle(ORIGINAL.name)).toBeInTheDocument();
			expect(strip().queryByTitle(twin.name)).toBeNull();
			expect(notice(ORIGINAL.name)).toBeInTheDocument();
			await waitFor(() => expect(serverItems()).toEqual([ORIGINAL.name]));
			await refresh();
			expect(strip().getByTitle(ORIGINAL.name)).toBeInTheDocument();
			expect(strip().queryByTitle(twin.name)).toBeNull();
		});

		it("只有不能发的图、没有文字：不发空消息，图还在", async () => {
			await bothRedacted([SHOT]);
			await pressEnter();
			expect(cmd).not.toHaveBeenCalled();
			expect(
				screen.getByText(i18n.t("attachments.withheldOnly")),
			).toBeInTheDocument();
			expect(strip().getByTitle(COPY.name)).toBeInTheDocument();
		});

		it("发送途中又写了字：新写的字和留下的图都在", async () => {
			let done: () => void = () => undefined;
			cmd.mockImplementation(
				(_t: string, f: Frame) =>
					new Promise<void>((resolve) => {
						done = () => {
							accept(f);
							resolve();
						};
					}),
			);
			await bothRedacted();
			type("看文件");
			await sentIds();
			type("再补一句");
			await act(async () => done());
			await waitFor(() => expect(strip().queryByTitle(NOTES.name)).toBeNull());
			expect(box().value).toBe("再补一句");
			expect(strip().getByTitle(COPY.name)).toBeInTheDocument();
		});

		it("处理好后再发：只带上留下的那张，不重复带已发出的", async () => {
			cmd.mockImplementation(async (_t: string, f: Frame) => accept(f));
			await bothRedacted();
			type("看文件");
			expect(await sentIds()).toEqual([NOTES.id]);
			await waitFor(() => expect(box().value).toBe(""));
			fireEvent.click(confirmButton(review(COPY.name)));
			await waitFor(() => expect(withheld.has(COPY.id)).toBe(false));
			expect(await sentIds()).toEqual([COPY.id]);
			await waitFor(() =>
				expect(screen.queryByTestId("attachment-strip")).toBeNull(),
			);
			await waitFor(() => expect(server.state).toBe(""));
		});

		it("发送时别的设备已改过草稿：留下的存成冲突副本，不被换掉", async () => {
			cmd.mockImplementation(async (_t: string, f: Frame) => {
				remote([], "别的设备的新输入");
				accept(f);
			});
			await bothRedacted();
			type("看文件");
			await sentIds();
			await push();
			await waitFor(() =>
				expect(
					server.conflicts.flatMap((c) =>
						decodeSyncState(c.state).attachments.map((a) => a.name),
					),
				).toEqual([COPY.name]),
			);
			await waitFor(() => expect(box().value).toBe("别的设备的新输入"));
		});
	});

	it("再次标注已有完整打码副本的图：默认在那份副本上继续，也可以改用点的这份", async () => {
		await mount();
		redactOnB("from-b", "att-from-b");
		await push();
		await annotate();
		expect(screen.getByTestId("annotator-base")).toBeInTheDocument();
		click(i18n.t("imageAnnotator.useOriginal"));
		expect(screen.queryByTestId("annotator-base")).toBeNull();
		click(i18n.t("common.cancel"));
		draw(await annotate());
		await finish();
		expect(withheld.derived.at(-1)?.parents).toEqual(["att-from-b"]);
		// 包含两次打码：不用确认
		expect(await sentIds()).toEqual([COPY.id, NOTES.id]);
	});

	it("没画完的打码：附件条说明并可逐次放弃，别的打码不动", async () => {
		await mount();
		withheld.set(REFS, ["half-1", "half-2"]);
		await push();
		expect(
			strip().getByText(i18n.t("attachments.withheldUnfinished")),
		).toBeInTheDocument();
		const abandon = () =>
			review().getAllByRole("button", {
				name: i18n.t("attachments.review.abandon"),
			});
		const [first] = abandon();
		fireEvent.click(first as HTMLElement);
		await waitFor(() =>
			expect(withheld.record().items[0]?.marks).toEqual(["half-2"]),
		);
		await waitFor(() =>
			expect(
				screen.getAllByRole("button", {
					name: i18n.t("attachments.review.abandon"),
				}),
			).toHaveLength(1),
		);
		click(i18n.t("attachments.review.abandon"));
		await waitFor(() => expect(withheld.has(ORIGINAL.id)).toBe(false));
		expect(await sentIds()).toEqual([ORIGINAL.id, NOTES.id]);
	});

	it("画到一半刷新页面，重新打开后补完：不用另外放弃上次那一半", async () => {
		const { unmount } = await mount();
		draw(await annotate());
		await waitFor(() => expect(withheld.has(ORIGINAL.id)).toBe(true));
		unmount();
		resetComposerSync();
		await mount();
		expect(
			await strip().findByText(i18n.t("attachments.withheldUnfinished")),
		).toBeInTheDocument();
		const canvas = await annotate();
		expect(
			screen.getByText(i18n.t("imageAnnotator.resumes")),
		).toBeInTheDocument();
		draw(canvas);
		await finish();
		expect(withheld.has(ORIGINAL.id)).toBe(true);
		expect(await sentIds()).toEqual([COPY.id, NOTES.id]);
	});

	it("登记来源的应答丢了、重试「完成」：还是同一份副本，不多算一次打码", async () => {
		await mount();
		draw(await annotate());
		await waitFor(() => expect(withheld.has(ORIGINAL.id)).toBe(true));
		const derive = withheld.derive.bind(withheld);
		const lost = vi.spyOn(withheld, "derive").mockImplementationOnce((b) => {
			derive(b);
			throw new TypeError("Failed to fetch");
		});
		click(i18n.t("imageAnnotator.done"));
		await screen.findByText(i18n.t("attachments.withheldUnsaved"));
		await finish();
		expect(lost).toHaveBeenCalledTimes(2);
		expect(await sentIds()).toEqual([COPY.id, NOTES.id]);
	});

	it("别的设备上主人明确恢复：本机随推送恢复发送", async () => {
		await mount();
		withheld.set(REFS, OTHER);
		await push();
		withheld.set(REFS, OTHER, true);
		await push();
		expect(
			strip().queryByText(i18n.t("attachments.withheldUnfinished")),
		).toBeNull();
		expect(await sentIds()).toEqual([ORIGINAL.id, NOTES.id]);
	});

	describe("打码的边界固定写明", () => {
		const lib = {
			key: "lib",
			name: SHOT.name,
			size: 3,
			libraryFile: { id: "afl_1", name: SHOT.name, mime: "image/png", size: 3 },
		} as unknown as SyncedAttachment;
		const inline: SyncedAttachment = {
			key: "inline",
			name: SHOT.name,
			size: 3,
			inline: true,
			local: true,
			image: {
				type: "image",
				data: "AAAA",
				mimeType: "image/png",
			} as unknown as SyncedAttachment["image"],
		};
		const KINDS: [
			string,
			string | undefined,
			SyncedAttachment,
			Partial<ComponentProps<typeof Composer>>,
		][] = [
			["线程", undefined, SHOT, {}],
			["助手", "assistant", lib, { coordinator: true }],
			["Bot", "assistant", inline, { coordinator: true, mainline: true }],
			["Space", "space", inline, { coordinator: true }],
		];
		for (const [label, kind, item, props] of KINDS)
			for (const history of ["sent", "maybe", "none"] as const)
				it(`${label}，${history}：选中打码时和完成后都有，查到依据才另加一句`, async () => {
					if (kind)
						indexStore.getState().upsertThread({ id: A, kind } as Thread);
					// 已上传的图读得到内容
					const rest = globalThis.fetch as (req: Request) => Promise<Response>;
					vi.stubGlobal("fetch", (req: Request | string) =>
						typeof req === "string"
							? Promise.resolve(new Response("png"))
							: rest(req),
					);
					withheld.history = { history, fileKept: false };
					patchComposerDraft(A, { attachments: [item] });
					await mount([item], props);
					await annotate(item.name);
					const scope = i18n.t("imageAnnotator.scope");
					expect(screen.getByTestId("annotator-scope")).toHaveTextContent(
						scope,
					);
					await waitFor(() => expect(withheld.asked).toHaveLength(1));
					await act(async () => undefined);
					const extra = screen.queryByTestId("annotator-history");
					// 只有内联内容、来历不明的，没查到依据也按可能发过说
					const said = history === "none" && item.image ? "maybe" : history;
					if (said === "none") expect(extra).toBeNull();
					else
						expect(extra).toHaveTextContent(
							i18n.t(`imageAnnotator.history.${said}`),
						);
					// 换成别的工具、又没画过打码：与打码无关，不提
					click(i18n.t("imageAnnotator.tool.arrow"));
					expect(screen.queryByTestId("annotator-scope")).toBeNull();
					click(i18n.t("common.cancel"));

					expect(screen.queryByTestId("redacted-scope")).toBeNull();
					withheld.set(["original"], [`copy:${item.key}`]);
					await push();
					expect(await screen.findByTestId("redacted-scope")).toHaveTextContent(
						scope,
					);
				});
	});
});
