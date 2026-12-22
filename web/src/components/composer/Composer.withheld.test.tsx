/**
 * 「原图不可发送」标记（T28）跨设备：只有主人明确恢复才能清掉它。两台设备同时标注、远端草稿落地、保存被拒、
 * 冲突副本插入 / 替换、发送失败放回，任一方标过就保留。每条都断言实际发出的附件 id，不只看附件条。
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
import {
	encodeSyncState,
	type SyncedAttachment,
} from "../../lib/composer-sync-state";
import type * as ImagesLib from "../../lib/images";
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
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { Composer } from "./Composer";
import type * as AnnotateLib from "./image-annotate";

const { cmd, upload } = vi.hoisted(() => ({ cmd: vi.fn(), upload: vi.fn() }));
vi.mock("../../lib/attachments", async (orig) => ({
	...(await orig<typeof AttachmentsLib>()),
	uploadAttachment: upload,
	deleteAttachment: () => Promise.resolve(),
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
			frame.type === "prompt"
				? cmd(tid, frame, ...rest)
				: new Promise(() => undefined),
		uiResponse: () => true,
		subscribe: () => () => undefined,
		focus: () => undefined,
		onBrowserRelayState: () => () => undefined,
		onBrowserRelayClients: () => () => undefined,
	},
	OmpCommandError: class extends Error {},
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
const MARKED: SyncedAttachment = { ...SHOT, withheld: OTHER };

/** 控制面的草稿行：规则同 internal/threads/composer_drafts.go（保存基于旧版本时存成冲突副本）。 */
const server = {
	rev: 1,
	text: "",
	state: "",
	conflicts: [] as ComposerConflict[],
	puts: 0,
};
const serverDraft = () => ({ ...server, puts: undefined, updatedAt: 1 });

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
/** 等本机的改动保存（或被拒）落地。 */
async function saved(n: number) {
	await waitFor(() => expect(server.puts).toBeGreaterThanOrEqual(n), {
		timeout: 3000,
	});
	await act(async () => {
		await new Promise((r) => setTimeout(r, 20));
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

async function mount(items: SyncedAttachment[] = [SHOT, NOTE]) {
	remote(items);
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	const view = render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<Composer threadId={A} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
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
	return screen.findByTestId("annotator-canvas");
}
/** 用当前工具拖一笔（默认工具是打码）。 */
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
		upload.mockResolvedValue(COPY);
		Object.assign(server, {
			rev: 1,
			text: "",
			state: "",
			conflicts: [],
			puts: 0,
		});
		vi.stubGlobal(
			"fetch",
			vi.fn(async (req: Request) => {
				if (!(req instanceof Request) || !req.url.includes("/composer-draft"))
					return Response.json({}, { status: 404 });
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
				const ok = b.baseRev === server.rev;
				if (ok) {
					server.rev += 1;
					server.text = b.text;
					server.state = b.state;
				} else {
					server.conflicts = [{ ...b, id: `tcc_${server.puts}`, createdAt: 1 }];
				}
				server.puts += 1;
				return Response.json({ saved: ok, draft: serverDraft() });
			}),
		);
		resetThreadStores();
		resetComposerDrafts();
		resetComposerSync();
		getThreadStore(A).setState({ agentStatus: "ready" });
	});
	afterEach(() => {
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	});

	it("标注层开着时别的设备标了同一张图：本机取消后仍不发原图", async () => {
		await mount();
		await annotate();
		remote([MARKED, NOTE]);
		await push();
		click(i18n.t("common.cancel"));
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("两台设备都打了码：本机撤销只撤自己的标记，原图仍不发送", async () => {
		await mount();
		draw(await annotate());
		await saved(1);
		const [mine, note] = getComposerDraft(A).attachments;
		expect(mine?.withheld).toHaveLength(1);
		remote([
			{ ...SHOT, withheld: [...(mine?.withheld ?? []), ...OTHER].sort() },
			note as SyncedAttachment,
		]);
		await push();
		click(i18n.t("imageAnnotator.undo"));
		click(i18n.t("common.cancel"));
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("原图带着别处的标记，只画箭头就点完成：副本没有打码，同样不发送", async () => {
		await mount([MARKED, NOTE]);
		const canvas = await annotate();
		click(i18n.t("imageAnnotator.tool.arrow"));
		draw(canvas);
		click(i18n.t("imageAnnotator.done"));
		await waitFor(() =>
			expect(
				strip().getByTitle("shot-annotated.png").getAttribute("data-status"),
			).toBe("done"),
		);
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("原图带着标记，重新打码后点完成：发出打码副本", async () => {
		await mount([MARKED, NOTE]);
		draw(await annotate());
		click(i18n.t("imageAnnotator.done"));
		await waitFor(() =>
			expect(
				strip().getByTitle("shot-annotated.png").getAttribute("data-status"),
			).toBe("done"),
		);
		expect(await sentIds()).toEqual([COPY.id, NOTES.id]);
	});

	it.each([
		["副本带标记", [SHOT, NOTE], [MARKED]],
		["主草稿带标记", [MARKED, NOTE], [SHOT]],
	])("插入冲突副本（%s）：原图不发送", async (_, main, copy) => {
		await mount(main);
		await act(async () => {
			insertComposerConflict(A, conflict(copy), 0);
		});
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("用没带标记的旧副本替换当前草稿：原图不发送", async () => {
		await mount([MARKED, NOTE]);
		await act(async () => {
			replaceWithComposerConflict(A, conflict([SHOT, NOTE]));
		});
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("草稿里已是打码副本，插入还带着原图的旧副本：只发打码副本", async () => {
		await mount();
		draw(await annotate());
		click(i18n.t("imageAnnotator.done"));
		await waitFor(() =>
			expect(
				strip().getByTitle("shot-annotated.png").getAttribute("data-status"),
			).toBe("done"),
		);
		await act(async () => {
			insertComposerConflict(A, conflict([SHOT]), 0);
		});
		expect(strip().getByTitle("shot.png")).not.toBeNull();
		expect(await sentIds()).toEqual([COPY.id, NOTES.id]);
	});

	it("本机打码后保存被拒、输入区随即卸载：换成主草稿后原图仍不发送", async () => {
		const view = await mount();
		draw(await annotate());
		// 别的设备先写入了一版（没有标记）
		remote([SHOT, NOTE], "那边打的字");
		view.unmount();
		await saved(1);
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

	it("本机打码后移除原图，保存被拒把它带了回来：仍不发送", async () => {
		await mount();
		draw(await annotate());
		remote([SHOT, NOTE], "那边打的字");
		click(i18n.t("common.cancel"));
		click(i18n.t("imageAnnotator.exit.remove"));
		await saved(1);
		expect(strip().getByTitle("shot.png")).not.toBeNull();
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("别的设备打码后没能同步进主草稿、只留下冲突副本：本机发送主草稿时不带原图", async () => {
		await mount();
		server.conflicts = [conflict([MARKED])];
		await push();
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("本机有未保存的改动时远端带来标记：马上发送也不带原图", async () => {
		await mount();
		fireEvent.change(box(), { target: { value: "正在打字" } });
		remote([MARKED, NOTE]);
		await push();
		expect(box().value).toBe("正在打字");
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("发送失败放回带标记的条目，草稿里已有同一张没带标记的：保留标记", async () => {
		await mount();
		await act(async () => {
			enqueueComposerRestore(A, {
				kind: "unsent",
				items: [{ ...MARKED, status: "done", progress: 1 }],
			});
		});
		expect(await sentIds()).toEqual([NOTES.id]);
	});

	it("主人在附件条上明确恢复：一次清掉所有标记，不会被同一份冲突副本再标上", async () => {
		await mount();
		server.conflicts = [conflict([MARKED])];
		await push();
		await saved(1);
		fireEvent.click(
			strip().getByRole("button", {
				name: i18n.t("attachments.sendOriginal", { name: "shot.png" }),
			}),
		);
		await saved(2);
		await push();
		patchComposerDraft(A, { text: "发吧" });
		expect(await sentIds()).toEqual([ORIGINAL.id, NOTES.id]);
	});

	it("别的设备上主人明确恢复：本机随同步恢复发送", async () => {
		await mount([MARKED, NOTE]);
		remote([SHOT, NOTE]);
		await push();
		expect(strip().queryByText(i18n.t("attachments.withheld"))).toBeNull();
		expect(await sentIds()).toEqual([ORIGINAL.id, NOTES.id]);
	});
});
