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
	enqueueComposerRestore,
	getComposerDraft,
	patchComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import {
	type ComposerConflict,
	insertComposerConflict,
	replaceWithComposerConflict,
	resetComposerSync,
} from "../../state/composer-sync";
import {
	connectionStore,
	getThreadStore,
	resetThreadStores,
} from "../../state/stores";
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
			["prompt", "steer", "follow_up", "btw"].includes(frame.type)
				? cmd(tid, frame, ...rest)
				: /^(set_plan_mode|get_state)$/.test(frame.type)
					? Promise.resolve({})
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
		await waitFor(() => expect(frames()).toHaveLength(1));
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
	connectionStore.setState({ status: "open" });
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

const sendBtn = () =>
	screen.getByRole("button", {
		name: new RegExp(
			`^(${i18n.t("composer.send")}|${i18n.t("composer.steer")})$`,
		),
	});
const sentTexts = () => frames().map((f) => f.message);
const told = () =>
	toastsStore
		.getState()
		.toasts.filter((x) => x.text === i18n.t("composer.prevSending")).length;

describe.each(PATHS)("上一条还没离开输入框又按发送：%s", (path) => {
	it("不发、当场说明，按钮看得出在等；有结论后只剩后写的，再按一次只发它", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		edit(`${SENT}再改首页`);
		expect(sendBtn()).toHaveAttribute("aria-busy", "true");
		await enter();
		await act(async () => {
			fireEvent.click(sendBtn());
		});
		expect(told()).toBe(1);
		expect(box().value).toBe(`${SENT}再改首页`);
		edit(`${SENT}再改首页和页脚`); // 等的时候照常能写
		await release();
		expect(sendBtn()).toHaveAttribute("aria-busy", "false");
		expect(hints()).toBe(0);
		await expectLeft(path, "再改首页和页脚");
	});

	it("那段已经被改过、看着还在：不发，有结论后留着并说明", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		edit(`${SENT}再改首页`, "insertText", true); // 全选后粘贴开头相同的内容
		await enter();
		expect(told()).toBe(1);
		await release();
		expect(hints()).toBe(1);
		expect(sentTexts()).toEqual([SENT]);
		expect(box().value).toBe(`${SENT}再改首页`);
	});

	it("全选换成别的内容再按发送：和以前一样当场发，不用等", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		edit("改首页", "insertText", true);
		await enter();
		expect(sendBtn()).toHaveAttribute("aria-busy", "false");
		await release();
		await waitFor(() => expect(sentTexts()).toEqual([SENT, "改首页"]));
	});

	it.each([
		["点按钮时失焦（安卓、桌面）", true],
		["点按钮时不失焦（苹果）", false],
	])("组字中应答到了，%s：点一下就发", async (_name, blurs) => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		fireEvent.compositionStart(box());
		edit(`${SENT}再`);
		await release();
		await act(async () => {
			if (blurs) fireEvent.blur(box());
			fireEvent.click(sendBtn());
		});
		await waitFor(() => expect(sentTexts()).toEqual([SENT, "再"]));
		await waitFor(() => expect(box().value).toBe(""));
	});

	it("组字中切走，应答后到：回来只剩后写的，照常同步、能再发", async () => {
		const view = mount(path);
		await tick();
		const release = await sendAndHold(path);
		fireEvent.compositionStart(box());
		edit(`${SENT}再`);
		view.unmount();
		await release();
		expect(getComposerDraft(A).inFlight).toBeNull();
		mount(path);
		await tick();
		await expectLeft(path, "再");
	});

	it("上一条没发成：一定放开，两段都在，能再发", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		edit(`${SENT}再改首页`);
		await enter();
		fail = new Error("断线");
		await release();
		await waitFor(() =>
			expect(sendBtn()).toHaveAttribute("aria-busy", "false"),
		);
		expect(sentTexts()).toEqual([SENT]);
		expect(box().value).toContain(SENT);
		expect(box().value).toContain("再改首页");
		fail = null;
		await enter();
		await waitFor(() => expect(sentTexts()).toHaveLength(2));
		expect(told()).toBe(1);
	});

	it("组字中上一条没发成，点发送：不把放回来的那条一起发出去", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		fireEvent.compositionStart(box());
		edit(`${SENT}再`);
		fail = new Error("断线");
		await release();
		fail = null;
		await act(async () => {
			fireEvent.blur(box());
			fireEvent.click(sendBtn());
		});
		await tick();
		expect(sentTexts()).toEqual([SENT]);
		expect(box().value).toContain(SENT);
	});
});

it("没有上一条在等：组字中点发送照旧当场发、当场清空", async () => {
	mount("空闲");
	await tick();
	fireEvent.compositionStart(box());
	edit(SENT);
	await act(async () => {
		fireEvent.click(sendBtn());
	});
	await waitFor(() => expect(sentTexts()).toEqual([SENT]));
	await waitFor(() => expect(box().value).toBe(""));
});

it("上一条带附件：接着写的那条不把它的附件再带一遍", async () => {
	const view = mount("空闲");
	await tick();
	const input = view.container.querySelector(
		'input[type="file"]',
	) as HTMLInputElement;
	fireEvent.change(input, { target: { files: [new File(["x"], "a.txt")] } });
	await waitFor(() => expect(sendBtn()).toBeEnabled());
	const g = gate();
	holdCmd = g.wait;
	await enter();
	await waitFor(() => expect(frames()).toHaveLength(1));
	edit(`${box().value}看这个`);
	await enter();
	expect(told()).toBe(1);
	g.open();
	await waitFor(() => expect(box().value).toBe("看这个"));
	await enter();
	await waitFor(() => expect(frames()).toHaveLength(2));
	expect(frames()[0]?.orynAttachments).toEqual(["att-a.txt"]);
	expect(frames()[1]?.message).toBe("看这个");
	expect(frames()[1]?.orynAttachments ?? []).toEqual([]);
});

it("上一条只有分享进来的附件（正文里没有占位）：接着写的那条不再带一遍", async () => {
	mount("空闲");
	await tick();
	await act(async () =>
		enqueueComposerRestore(A, {
			kind: "add",
			tag: "share:s1",
			shared: true,
			items: [
				{
					name: "n.txt",
					size: 3,
					attachment: {
						id: "att-n",
						name: "n.txt",
						mime: "text/plain",
						size: 3,
						sha256: "0".repeat(64),
						createdAt: 0,
					},
				},
			],
		}),
	);
	const g = gate();
	holdCmd = g.wait;
	expect(box().value).toBe("");
	await enter();
	await waitFor(() => expect(frames()).toHaveLength(1));
	edit("看这个");
	await enter();
	expect(told()).toBe(1);
	g.open();
	await waitFor(() => expect(sendBtn()).toHaveAttribute("aria-busy", "false"));
	await enter();
	await waitFor(() => expect(frames()).toHaveLength(2));
	expect(frames()[0]?.orynAttachments).toEqual(["att-n"]);
	expect(frames()[1]?.message).toBe("看这个");
	expect(frames()[1]?.orynAttachments ?? []).toEqual([]);
});

it("环境没就绪：连发三条不被拦，都在", async () => {
	mount("没就绪");
	await tick();
	holdCmd = gate().wait; // agent 一直没应答
	for (const text of ["一", "二", "三"]) {
		edit(text);
		await enter();
		await waitFor(() => expect(box().value).toBe(""));
	}
	await waitFor(() => expect(sentTexts()).toEqual(["一", "二", "三"]));
	expect(toastsStore.getState().toasts).toEqual([]);
});

it("空闲发送后断线：重连确认之前一直拦着并说明，之后各发一次", async () => {
	mount("空闲");
	await tick();
	const release = await sendAndHold("空闲");
	connectionStore.setState({ status: "reconnecting" });
	edit(`${SENT}再改首页`);
	await enter();
	const texts = () => toastsStore.getState().toasts.map((x) => x.text);
	expect(texts()).toEqual([i18n.t("composer.prevOffline")]);
	connectionStore.setState({ status: "open" });
	await enter();
	expect(sentTexts()).toEqual([SENT]);
	await release();
	expect(box().value).toBe("再改首页");
	await enter();
	await waitFor(() => expect(sentTexts()).toEqual([SENT, "再改首页"]));
});

it("空闲发送一直核对不出结果：到时放开，说明可能已经收到，字都在", async () => {
	mount("空闲");
	await tick();
	const release = await sendAndHold("空闲");
	edit(`${SENT}再改首页`);
	fail = new OmpCommandError("prompt", "send_unconfirmed", "timeout");
	await release();
	await screen.findByText(/可能已经收到/);
	expect(sendBtn()).toHaveAttribute("aria-busy", "false");
	expect(box().value).toBe(`${SENT}再改首页`);
	expect(sentTexts()).toEqual([SENT]);
});

it("等上一条时按「中断并发送」：不把上一条再带一遍，说明怎么停", async () => {
	mount("正忙");
	await tick();
	const release = await sendAndHold("正忙");
	edit(`${SENT}再改首页`);
	await act(async () => {
		fireEvent.keyDown(box(), { key: "Enter", altKey: true });
	});
	expect(toastsStore.getState().toasts.map((x) => x.text)).toEqual([
		i18n.t("composer.prevSendingStop"),
	]);
	await release();
	expect(sentTexts()).toEqual([SENT]);
	expect(box().value).toBe("再改首页");
});

it("带正文的命令（/queue）等应答时接着写：完成后只去掉命令，再按只发后写的", async () => {
	mount("空闲");
	await tick();
	const release = await sendAndHold("空闲", "/queue 之后看看");
	expect(sentTexts()).toEqual(["之后看看"]);
	edit("/queue 之后看看再改首页");
	await enter();
	expect(told()).toBe(1);
	await release();
	await waitFor(() => expect(box().value).toBe("再改首页"));
	await enter();
	await waitFor(() => expect(sentTexts()).toEqual(["之后看看", "再改首页"]));
	expect(hints()).toBe(0);
});

it("带正文的命令没发成：命令和后写的都完整留着", async () => {
	mount("空闲");
	await tick();
	const release = await sendAndHold("空闲", "/queue 之后看看");
	edit("/queue 之后看看再改首页");
	fail = new Error("断线");
	await release();
	await waitFor(() => expect(sendBtn()).toHaveAttribute("aria-busy", "false"));
	expect(box().value).toBe("/queue 之后看看再改首页");
});

it("组字没断时点发送被拦：应答到了也不动正在拼的字，拼完点一次就发", async () => {
	mount("空闲");
	await tick();
	const release = await sendAndHold("空闲");
	fireEvent.compositionStart(box());
	edit(`${SENT}zai`);
	await act(async () => {
		fireEvent.click(sendBtn()); // 苹果上点按钮不结束组字
	});
	expect(told()).toBe(1);
	await release();
	expect(box().value).toBe(`${SENT}zai`);
	edit(`${SENT}再`);
	fireEvent.compositionEnd(box());
	await act(async () => {
		fireEvent.click(sendBtn());
	});
	await waitFor(() => expect(sentTexts()).toEqual([SENT, "再"]));
});

it("草稿还没存好、原文没动就按「中断并发送」：有说明，只发一次；连按发送不提示", async () => {
	mount("正忙");
	await tick();
	const release = await sendAndHold("正忙");
	await enter();
	expect(toastsStore.getState().toasts).toEqual([]);
	await act(async () => {
		fireEvent.keyDown(box(), { key: "Enter", altKey: true });
	});
	expect(toastsStore.getState().toasts.map((x) => x.text)).toEqual([
		i18n.t("composer.prevSendingStop"),
	]);
	await release();
	expect(sentTexts()).toEqual([SENT]);
	expect(box().value).toBe("");
});

const copy = (text: string) =>
	({ id: "c1", text, state: "", createdAt: 1 }) as ComposerConflict;

describe.each(PATHS)("等上一条时由程序改写输入框：%s", (path) => {
	const LONG = `${SENT}页和首页`;
	it.each<[string, () => void, string]>([
		[
			"替换成开头相同的副本",
			() => replaceWithComposerConflict(A, copy(LONG)),
			LONG,
		],
		[
			"替换成一模一样的副本",
			() => replaceWithComposerConflict(A, copy(SENT)),
			SENT,
		],
		[
			"把副本插到最前面",
			() => void insertComposerConflict(A, copy(LONG), 0),
			LONG + SENT,
		],
		[
			"会话带回的草稿",
			() =>
				getThreadStore(A).setState({
					editorText: { text: LONG, prepend: true, nonce: 1 },
				}),
			LONG + SENT,
		],
	])("%s：整份留下并说明", async (_name, write, want) => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		await act(async () => write());
		expect(box().value).toBe(want);
		await release();
		expect(box().value).toBe(want);
		expect(hints()).toBe(1);
		expect(sentTexts()).toEqual([SENT]);
	});
	it("把副本插到末尾：照旧只去掉已发的那段", async () => {
		mount(path);
		await tick();
		const release = await sendAndHold(path);
		act(() => void insertComposerConflict(A, copy("再改首页"), SENT.length));
		await release();
		expect(box().value).toBe("再改首页");
		expect(hints()).toBe(0);
	});
});

describe.each(["/queue 修登录", "/btw 修登录", "/plan 修登录"])(
	"等命令应答时：%s",
	(text) => {
		it.each<[string, () => void]>([
			[
				"替换成一模一样的副本",
				() => act(() => replaceWithComposerConflict(A, copy(text))),
			],
			[
				"全选重打一模一样的",
				() => {
					edit("/", "insertText", true);
					edit(text);
				},
			],
		])("%s：完成后留下", async (_name, write) => {
			mount("空闲");
			await tick();
			const release = await sendAndHold("空闲", text);
			write();
			await release();
			expect(box().value).toBe(text);
		});
	},
);
