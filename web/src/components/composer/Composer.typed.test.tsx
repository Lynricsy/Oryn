/**
 * 发送途中接着写：发出的是按下发送那一刻的内容，之后只去掉它那一段，新写的留在输入框、服务端草稿与刷新后的页面里，
 * 再按发送只发新写的。三条路各卡在固定的位置：正忙与 agent 没就绪时卡在草稿保存的应答，空闲时卡在消息的应答。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import type * as AttachmentsLib from "../../lib/attachments";
import type * as ImagesLib from "../../lib/images";
import { OmpCommandError } from "../../realtime/socket";
import {
	enqueueComposerFiles,
	getComposerDraft,
	patchComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import { resetComposerSync } from "../../state/composer-sync";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { Composer } from "./Composer";

const { cmd, upload } = vi.hoisted(() => ({ cmd: vi.fn(), upload: vi.fn() }));
vi.mock("../../lib/attachments", async (orig) => ({
	...(await orig<typeof AttachmentsLib>()),
	uploadAttachment: upload,
	deleteAttachment: vi.fn(async () => undefined),
	attachmentMaxBytes: () => null,
	loadAttachmentLimits: () => undefined,
}));
vi.mock("../../lib/images", async (orig) => ({
	...(await orig<typeof ImagesLib>()),
	prepareImage: () => Promise.reject(new Error("no decode")),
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

const A = "T-0193a1b2-0000-7000-8000-0000000000fa";
const SENT = "修登录";
interface Frame {
	message: string;
	orynAttachments?: string[];
	orynDraft?: { rev: number; edited: boolean; kept?: string };
}

/** 控制面的草稿行：保存与认领规则同 internal/threads/composer_drafts.go。 */
const server = { rev: 1, text: "", state: "", sentRev: 0 };
let puts = 0;
let holdPut: Promise<void> | null = null;
let holdCmd: Promise<void> | null = null;
let fail: Error | null = null;

function gate() {
	let open = () => {};
	const wait = new Promise<void>((r) => {
		open = r;
	});
	return { wait, open };
}

const PATHS = ["正忙", "没就绪", "空闲"] as const;
type Path = (typeof PATHS)[number];

function mount(path: Path) {
	getThreadStore(A).setState(
		path === "没就绪"
			? { agentStatus: "starting" }
			: path === "正忙"
				? {
						agentStatus: "ready",
						running: true,
						turn: {
							current: { id: "t1", text: "", verifiable: true },
							since: 0,
							prior: null,
						},
					}
				: { agentStatus: "ready" },
	);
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

const box = () =>
	screen.getByRole("textbox", {
		name: i18n.t("composer.label"),
	}) as HTMLTextAreaElement;
/** 一次编辑：像浏览器那样先带着改动之前的选区发 `beforeinput`（缺省光标在末尾），值变了才有 change。 */
function edit(value: string, inputType = "insertText", all = false) {
	const el = box();
	el.setSelectionRange(all ? 0 : el.value.length, el.value.length);
	fireEvent(el, new InputEvent("beforeinput", { bubbles: true, inputType }));
	fireEvent.change(el, { target: { value } });
}
const enter = () =>
	act(async () => {
		fireEvent.keyDown(box(), { key: "Enter" });
	});
const frames = () => cmd.mock.calls.map((c) => c[1] as Frame);
const tick = () => act(() => new Promise((r) => setTimeout(r, 0)));

/** 写好 `text` 并按发送，停在应答之前；返回放开应答的函数。 */
async function sendAndHold(path: Path, text = SENT) {
	const g = gate();
	if (path === "空闲") {
		edit(text);
		await waitFor(() => expect(server.text).toBe(text));
		holdCmd = g.wait;
		await enter();
		expect(frames()).toHaveLength(1);
	} else {
		holdPut = g.wait;
		edit(text);
		await waitFor(() => expect(puts).toBe(1));
		await enter();
		expect(cmd).not.toHaveBeenCalled();
	}
	return async () => {
		holdPut = null;
		holdCmd = null;
		g.open();
		await waitFor(() => expect(cmd).toHaveBeenCalled());
		await tick();
		await tick();
	};
}

async function refresh(path: Path) {
	cleanup();
	resetComposerDrafts();
	resetComposerSync();
	mount(path);
	await tick();
}

/** 输入框、服务端草稿、刷新后的页面都是 `text`；第一条只发过一次且是当时的内容，再按发送只发 `next`。 */
async function expectLeft(path: Path, text: string, next = text) {
	expect(frames().map((f) => f.message)).toEqual([SENT]);
	expect(box().value).toBe(text);
	await waitFor(() => expect(server.text).toBe(text));
	await refresh(path);
	await waitFor(() => expect(box().value).toBe(text));
	await enter();
	await waitFor(() =>
		expect(frames().map((f) => f.message)).toEqual([SENT, next]),
	);
	await waitFor(() => expect(box().value).toBe(""));
	await waitFor(() => expect(server.text).toBe(""));
}

beforeEach(() => {
	Object.assign(server, { rev: 1, text: "", state: "", sentRev: 0 });
	puts = 0;
	holdPut = null;
	holdCmd = null;
	fail = null;
	localStorage.clear();
	cmd.mockReset();
	cmd.mockImplementation(async (_t: string, f: Frame) => {
		const claim = f.orynDraft;
		if (claim) {
			if (!claim.edited && claim.rev <= server.sentRev)
				throw new OmpCommandError("prompt", "draft_already_sent", "已发出");
			server.sentRev = claim.rev;
			if (claim.rev === server.rev && !fail)
				Object.assign(server, {
					rev: server.rev + 1,
					text: "",
					state: claim.kept ?? "",
				});
		}
		await holdCmd;
		if (fail) throw fail;
		return {};
	});
	upload.mockReset();
	upload.mockImplementation(async (file: File) => ({
		id: `att-${file.name}`,
		name: file.name,
		mime: "text/plain",
		size: 3,
		sha256: "0".repeat(64),
		createdAt: 0,
	}));
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			if (!(req instanceof Request) || !req.url.includes("/composer-draft"))
				return Response.json({}, { status: 404 });
			const draft = () => ({
				...server,
				sentDevice: "",
				conflicts: [],
				updatedAt: 1,
				withheld: { rev: 0, items: [] },
			});
			if (req.method !== "PUT") return Response.json(draft());
			const b = (await req.json()) as {
				baseRev: number;
				text: string;
				state: string;
			};
			puts += 1;
			await holdPut;
			const saved = b.baseRev === server.rev;
			if (saved)
				Object.assign(server, {
					rev: server.rev + 1,
					text: b.text,
					state: b.state,
				});
			return Response.json({ saved, draft: draft() });
		}),
	);
	resetThreadStores();
	resetComposerDrafts();
	resetComposerSync();
	toastsStore.setState({ toasts: [] });
});
afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
});

const hints = () =>
	toastsStore
		.getState()
		.toasts.filter((x) => x.text === i18n.t("composer.sentStillHere")).length;

describe.each(PATHS)("发送途中接着写：%s", (path) => {
	it("什么都没动：发出后清空，刷新后也是空的", async () => {
		mount(path);
		await tick();
		await (await sendAndHold(path))();
		expect(frames().map((f) => f.message)).toEqual([SENT]);
		expect(box().value).toBe("");
		await waitFor(() => expect(server.text).toBe(""));
		await refresh(path);
		expect(box().value).toBe("");
		expect(hints()).toBe(0);
	});

	it("在末尾接着打：只留新打的，光标在新打的末尾", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		edit(`${SENT}再改首页`);
		box().setSelectionRange(5, 5);
		await release();
		expect(box().selectionStart).toBe(2);
		expect(hints()).toBe(0);
		await expectLeft(path, "再改首页");
	});

	it("全选重打一模一样的：是新的一条，再发一次", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		edit("", "deleteContentBackward", true);
		edit("修");
		edit(SENT);
		await release();
		expect(hints()).toBe(0);
		await expectLeft(path, SENT);
	});

	it.each([
		["别的", "看日志"],
		["原文加后续", `${SENT}和注册`],
		["一模一样的", SENT],
	])("全选粘贴%s：一个字都不少", async (_name, text) => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		edit(text, "insertFromPaste", true);
		await release();
		expect(hints()).toBe(1);
		await expectLeft(path, text);
	});

	it.each(["historyUndo", "insertFromDrop", "insertReplacementText"])(
		"%s 看不出改在哪：整段留下并说明",
		async (inputType) => {
			mount(path);
			await tick();
			const release = await sendAndHold(path);
			edit(`${SENT}和注册`, inputType);
			await release();
			expect(hints()).toBe(1);
			expect(box().value).toBe(`${SENT}和注册`);
		},
	);

	it.each([
		["中间插字", "修一下登录"],
		["删掉一部分", "修"],
		["在前面插字", "先修登录"],
	])("%s：整段留下并说明上一条已经发出", async (_name, text) => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		edit(text);
		await release();
		expect(hints()).toBe(1);
		await expectLeft(path, text);
	});

	it("加一个附件：发出的不带它，它和它的占位留着", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		await act(async () => {
			enqueueComposerFiles(A, [new File(["abc"], "b.txt")]);
		});
		await waitFor(() =>
			expect(getComposerDraft(A).attachments.map((x) => x.name)).toEqual([
				"b.txt",
			]),
		);
		edit(`${box().value}看这个`);
		const rest = box().value.slice(SENT.length).trimStart();
		await release();
		expect(frames()[0]?.orynAttachments ?? []).toEqual([]);
		expect(box().value).toBe(rest);
		await enter();
		await waitFor(() => expect(frames()).toHaveLength(2));
		expect(frames()[1]?.orynAttachments).toEqual(["att-b.txt"]);
		expect(frames()[1]?.message).not.toContain(SENT);
	});

	it("换一段引用：新引用留着", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		act(() => patchComposerDraft(A, { quote: { text: "引用" } }));
		await release();
		expect(box().value).toBe("");
		expect(getComposerDraft(A).quote).toEqual({ text: "引用" });
	});

	it("组字途中：等组字结束才改输入框，拼的字不丢", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		fireEvent.compositionStart(box());
		edit(`${SENT}zai`);
		await release();
		expect(box().value).toBe(`${SENT}zai`);
		edit(`${SENT}再`);
		await act(async () => {
			fireEvent.compositionEnd(box());
			await new Promise((r) => setTimeout(r, 0));
		});
		await expectLeft(path, "再");
	});

	it("切走再回来接着打：只留新打的", async () => {
		const view = mount(path);
		await tick();
		const release = await sendAndHold(path);
		view.unmount();
		mount(path);
		await tick();
		edit(`${box().value}再改首页`);
		await release();
		await expectLeft(path, "再改首页");
	});

	it("途中输入框被另一台设备的草稿换掉：不按旧位置切", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		act(() => patchComposerDraft(A, { text: "另一台写的一长段" }));
		edit("另一台写的一长段。");
		await release();
		expect(box().value).toBe("另一台写的一长段。");
	});

	it("连按两次发送：只发一次", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		await enter();
		await release();
		expect(frames()).toHaveLength(1);
		expect(box().value).toBe("");
	});
});

describe.each(["正忙", "没就绪"] as const)("发送失败：%s", (path) => {
	it("原文放回到新打的前面，各一份", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		edit(`${SENT}再改首页`);
		fail = new Error("断线");
		await release();
		await waitFor(() => expect(box().value).toBe(`${SENT}\n\n再改首页`));
	});
});
