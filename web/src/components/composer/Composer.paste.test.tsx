/**
 * 输入区占位（paste-design 第 0–2 节）：长粘贴折叠成占位、≥ 100 行的大段菜单（四个选项，Esc = 折叠）、
 * Ctrl/Cmd+Shift+V 原样粘贴、占位整块删除、粘贴里的密钥先问怎么保护（REST 保存、复用提示、同名覆盖）、
 * 主动插入密钥（/secret、选中文字 Ctrl+Shift+K）、附件占位与附件条双向同步、发送时展开、失败恢复时占位表一并放回。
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
import { fileGlyph, GLYPH } from "../../lib/composer-glyphs";
import { settleConfirm } from "../../lib/confirm";
import type * as ImagesLib from "../../lib/images";
import { resetComposerDrafts } from "../../state/composer-drafts";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { Composer } from "./Composer";

const { cmd, upload, del } = vi.hoisted(() => ({
	cmd: vi.fn(),
	upload: vi.fn(),
	del: vi.fn(() => Promise.resolve()),
}));
vi.mock("../../realtime/socket", () => ({
	realtime: {
		cmd: (...args: unknown[]) => cmd(...args),
		uiResponse: () => true,
		subscribe: () => () => undefined,
		focus: () => undefined,
	},
	OmpCommandError: class extends Error {},
}));
vi.mock("../../lib/attachments", async (orig) => ({
	...(await orig<typeof AttachmentsLib>()),
	uploadAttachment: upload,
	deleteAttachment: del,
}));
vi.mock("../../lib/images", async (orig) => ({
	...(await orig<typeof ImagesLib>()),
	prepareImage: () => Promise.reject(new Error("no decode")),
}));

const A = "T-0193a1b2-0000-7000-8000-0000000000f7";
// 拼接出来，免得测试文件自己被密钥扫描当成泄漏
const GH = `ghp_${"aB3dE5fG7hJ9kL1mN2pQ4rS6tU8vW0xY2zA4"}`;

type Post = { path: string; body: Record<string, unknown> };
let posts: Post[] = [];
/** 下一次 `POST /api/v1/chat-secrets` 的应答（按顺序取，用完后按线程级新建）。 */
let secretReplies: Array<(body: Record<string, unknown>) => Response> = [];

const fetchMock = vi.fn(
	async (input: RequestInfo | URL, init?: RequestInit) => {
		const req =
			input instanceof Request ? input : new Request(String(input), init);
		const url = new URL(req.url, "http://x");
		if (req.method === "POST") {
			const text = await req.text();
			const body = text ? JSON.parse(text) : {};
			posts.push({ path: url.pathname, body });
			if (url.pathname === "/api/v1/chat-secrets") {
				const next = secretReplies.shift();
				if (next) return next(body);
				return Response.json(
					{
						secret: secretOf("e-abc123", body.scope as string),
						reused: false,
					},
					{ status: 201 },
				);
			}
			return new Response(null, { status: 204 });
		}
		return Response.json({ code: "not_found", message: "" }, { status: 404 });
	},
);

function secretOf(id: string, scope = "thread") {
	return { id, scope, length: GH.length, createdAt: 1, updatedAt: 1 };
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

/** 附件条（输入框镜像层与转录气泡里也有附件名，按附件条查）。 */
function strip() {
	return within(screen.getByTestId("attachment-strip"));
}

function box(): HTMLTextAreaElement {
	return screen.getByRole("textbox", {
		name: i18n.t("composer.label"),
	}) as HTMLTextAreaElement;
}

/** 输入框上方粘贴发送方式面板里的一个选项。 */
function choice(c: "fold" | "wrap" | "file" | "expand"): HTMLElement {
	return within(screen.getByTestId("paste-prompt")).getByRole("button", {
		name: new RegExp(`^${i18n.t(`composerPaste.card.${c}`)}`),
	});
}

/** 在光标处粘贴一段文字；返回浏览器默认粘贴是否被拦下。 */
function paste(text: string): boolean {
	return !fireEvent.paste(box(), {
		clipboardData: { getData: () => text, files: [] },
	});
}

function framesOf(t: string): Record<string, unknown>[] {
	return cmd.mock.calls
		.map((c) => c[1] as Record<string, unknown>)
		.filter((f) => f.type === t);
}

async function send() {
	await act(async () => {
		fireEvent.keyDown(box(), { key: "Enter" });
	});
}

const lines = (n: number) =>
	Array.from({ length: n }, (_, i) => `第 ${i + 1} 行`).join("\r\n");

beforeEach(() => {
	cmd.mockReset();
	cmd.mockImplementation((_tid: string, f: { type: string }) =>
		f.type === "prompt" ? Promise.resolve({}) : new Promise(() => undefined),
	);
	upload.mockReset();
	del.mockClear();
	resetThreadStores();
	resetComposerDrafts();
	getThreadStore(A).setState({ agentStatus: "ready" });
	posts = [];
	secretReplies = [];
	toastsStore.setState({ toasts: [] });
	vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => {
	vi.unstubAllGlobals();
});

describe("长文本粘贴", () => {
	it("10 行以内照常粘贴；超过 10 行折叠成占位，发送时展开成原文（换行已规整）", async () => {
		mount();
		expect(paste(lines(10))).toBe(false);
		expect(paste(lines(11))).toBe(true);
		await waitFor(() => expect(box().value).toBe(`${GLYPH.paste}\u2009#1`));
		expect(screen.getByTestId("paste-card")).toBeTruthy();
		await send();
		expect(framesOf("prompt")).toMatchObject([
			{ message: lines(11).replace(/\r\n/g, "\n") },
		]);
		expect(box().value).toBe("");
	});

	it("超过 1000 字的单行也折叠，按字数显示", async () => {
		mount();
		expect(paste("x".repeat(1001))).toBe(true);
		await waitFor(() => expect(box().value).toBe(`${GLYPH.paste}\u2009#1`));
	});

	it("插入占位后下一帧之前接着输入，光标不被拽回插入点", async () => {
		// 先截下插入那一帧的回调，模拟用户在它执行之前已经继续打字（后台页面里帧会被推迟）
		const frames: FrameRequestCallback[] = [];
		vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
			frames.push(cb);
			return frames.length;
		});
		mount();
		expect(paste(lines(11))).toBe(true);
		const shown = `${GLYPH.paste}\u2009#1`;
		await waitFor(() => expect(box().value).toBe(shown));
		const typed = `${shown} 看看`;
		fireEvent.change(box(), {
			target: { value: typed, selectionStart: typed.length },
		});
		box().setSelectionRange(typed.length, typed.length);
		for (const cb of frames.splice(0)) cb(0);
		expect(box().value).toBe(typed);
		expect(box().selectionStart).toBe(typed.length);
	});

	it("Ctrl+Shift+V 之后的那次粘贴原样交给浏览器", () => {
		mount();
		fireEvent.keyDown(box(), { key: "V", ctrlKey: true, shiftKey: true });
		expect(paste(lines(20))).toBe(false);
		// 标志只管下一次
		expect(paste(lines(20))).toBe(true);
	});

	it("大段粘贴不弹窗，直接折叠并在输入框上方给出发送方式：改包成块（卡片标记、发送带 <ATT>），卡片可再打开改回折叠", async () => {
		mount();
		paste(lines(120));
		await waitFor(() => expect(box().value).toBe(`${GLYPH.paste}\u2009#1`));
		expect(screen.queryByRole("dialog")).toBeNull();
		// 面板停在输入框上方，缺省「折叠」已生效
		expect(choice("fold").getAttribute("aria-pressed")).toBe("true");
		fireEvent.click(choice("wrap"));
		expect(screen.queryByTestId("paste-prompt")).toBeNull();
		expect(screen.getByTestId("paste-card").textContent).toContain(
			i18n.t("composerPaste.card.wrap"),
		);
		await send();
		expect(framesOf("prompt")[0]?.message).toBe(
			`<ATT id="1">\n${lines(120).replace(/\r\n/g, "\n")}\n</ATT>`,
		);

		paste(lines(120));
		await waitFor(() => expect(box().value).toContain(GLYPH.paste));
		fireEvent.click(choice("wrap"));
		// 点卡片再打开，改回折叠
		fireEvent.click(screen.getByTitle(i18n.t("composerPaste.card.change")));
		expect(choice("wrap").getAttribute("aria-pressed")).toBe("true");
		fireEvent.click(choice("fold"));
		await send();
		expect(framesOf("prompt")[1]?.message).toBe(
			lines(120).replace(/\r\n/g, "\n"),
		);
	});

	it("几 MB 的单行：面板与卡片的预览只取开头有界的一段，发送仍是完整原文", async () => {
		const big = "x".repeat(3_000_000);
		mount();
		paste(big);
		const preview = await screen.findByTestId("paste-prompt-preview");
		expect(preview.textContent?.length).toBeLessThanOrEqual(2000);
		expect(
			screen.getByTestId("paste-card").textContent?.length,
		).toBeLessThanOrEqual(300);
		await send();
		expect(framesOf("prompt")[0]?.message).toBe(big);
	});

	it("发送方式面板不挡输入与发送：开着时照常打字、回车发出（折叠展开成原文），发出后面板随占位消失", async () => {
		mount();
		paste(lines(12));
		await screen.findByTestId("paste-prompt");
		fireEvent.change(box(), { target: { value: `${box().value} 看看` } });
		await send();
		expect(framesOf("prompt")).toMatchObject([
			{ message: `${lines(12).replace(/\r\n/g, "\n")} 看看` },
		]);
		await waitFor(() =>
			expect(screen.queryByTestId("paste-prompt")).toBeNull(),
		);
	});

	it("发送方式面板里「存为文件」上传成 paste-N.md，附件占位落在粘贴原处", async () => {
		const att: Attachment = {
			id: "att_paste",
			name: "paste-1.md",
			mime: "text/markdown",
			size: 10,
			sha256: "0".repeat(64),
			createdAt: 1,
		};
		upload.mockResolvedValue(att);
		mount();
		fireEvent.change(box(), { target: { value: "看 " } });
		box().setSelectionRange(2, 2);
		paste(lines(100));
		await waitFor(() => expect(box().value).toContain(GLYPH.paste));
		fireEvent.change(box(), { target: { value: `${box().value}结尾` } });
		// 点卡片打开发送方式面板（粘贴后它已开着；这里验证卡片入口）
		fireEvent.click(screen.getByTitle(i18n.t("composerPaste.card.change")));
		await act(async () => {
			fireEvent.click(choice("file"));
		});
		const file = upload.mock.calls[0]?.[0] as File;
		expect(file.name).toBe("paste-1.md");
		expect(await file.text()).toBe(lines(100).replace(/\r\n/g, "\n"));
		await waitFor(() =>
			expect(box().value).toBe(`看 ${fileGlyph("paste-1.md")}\u2009#1 结尾`),
		);
		await send();
		expect(framesOf("prompt")).toMatchObject([
			{
				message: "看 [Attachment #1: paste-1.md] 结尾",
				orynAttachments: ["att_paste"],
			},
		]);
	});

	it("Backspace 碰到占位整块删；发送方式面板里「展开」变回可编辑文本", async () => {
		mount();
		paste(lines(11));
		await waitFor(() => expect(box().value).toContain(GLYPH.paste));
		const end = box().value.length;
		box().setSelectionRange(end, end);
		fireEvent.keyDown(box(), { key: "Backspace" });
		expect(box().value).toBe("");

		paste(lines(11));
		await waitFor(() => expect(box().value).toContain(GLYPH.paste));
		fireEvent.click(choice("expand"));
		expect(box().value).toBe(lines(11).replace(/\r\n/g, "\n"));
	});
});

describe("占位是一个整体", () => {
	/** 输入框里放好「看 <折叠粘贴> 吧」，返回占位的起止位置。 */
	async function withToken(): Promise<{ start: number; end: number }> {
		mount();
		fireEvent.change(box(), { target: { value: "看 " } });
		box().focus();
		box().setSelectionRange(2, 2);
		paste(lines(11));
		await waitFor(() => expect(box().value).toContain(GLYPH.paste));
		const start = box().value.indexOf(GLYPH.paste);
		const end = start + `${GLYPH.paste}\u2009#1`.length;
		fireEvent.change(box(), { target: { value: `${box().value} 吧` } });
		return { start, end };
	}

	it("← / → 一次跨过整个占位，Shift 时把整个占位并进选区", async () => {
		const { start, end } = await withToken();
		box().setSelectionRange(start, start);
		fireEvent.keyDown(box(), { key: "ArrowRight" });
		expect([box().selectionStart, box().selectionEnd]).toEqual([end, end]);
		fireEvent.keyDown(box(), { key: "ArrowLeft" });
		expect([box().selectionStart, box().selectionEnd]).toEqual([start, start]);
		fireEvent.keyDown(box(), { key: "ArrowRight", shiftKey: true });
		expect([box().selectionStart, box().selectionEnd]).toEqual([start, end]);
		// 不挨着占位时交给浏览器
		box().setSelectionRange(1, 1);
		expect(fireEvent.keyDown(box(), { key: "ArrowRight" })).toBe(true);
	});

	it("点击或程序把光标放进占位中间时吸附到近的一边，选区扩到整个占位", async () => {
		const { start, end } = await withToken();
		box().setSelectionRange(start + 1, start + 1);
		fireEvent(document, new Event("selectionchange"));
		expect(box().selectionStart).toBe(start);
		box().setSelectionRange(end - 1, end - 1);
		fireEvent(document, new Event("selectionchange"));
		expect(box().selectionStart).toBe(end);
		box().setSelectionRange(0, start + 1);
		fireEvent(document, new Event("selectionchange"));
		expect([box().selectionStart, box().selectionEnd]).toEqual([0, end]);
	});

	it("放大编辑和收起之后，光标仍不会停在占位中间", async () => {
		const { start } = await withToken();
		const toggle = (name: string) =>
			fireEvent.click(screen.getByRole("button", { name }));
		for (const key of [
			"composerExpand.open",
			"composerExpand.collapse",
		] as const) {
			toggle(i18n.t(key));
			box().focus();
			box().setSelectionRange(start + 1, start + 1);
			fireEvent(document, new Event("selectionchange"));
			expect(box().selectionStart).toBe(start);
		}
	});

	it("可取消的 beforeinput 按词删除碰到占位时整块删（不发 Backspace keydown 的删除走这里）", async () => {
		const { start, end } = await withToken();
		box().setSelectionRange(end, end);
		const ev = new InputEvent("beforeinput", {
			inputType: "deleteWordBackward",
			bubbles: true,
			cancelable: true,
		});
		act(() => {
			box().dispatchEvent(ev);
		});
		expect(ev.defaultPrevented).toBe(true);
		expect(box().value).toBe("看  吧");
		await waitFor(() => expect(box().selectionStart).toBe(start));
	});

	it("不可取消的 beforeinput 不动草稿，原生删除只删一格后由修补整块删，相邻文字不多删", async () => {
		const { start, end } = await withToken();
		box().setSelectionRange(end, end);
		const ev = new InputEvent("beforeinput", {
			inputType: "deleteContentBackward",
			bubbles: true,
			cancelable: false,
		});
		const before = box().value;
		act(() => {
			box().dispatchEvent(ev);
		});
		expect(box().value).toBe(before);
		// 随后的原生删除：只删掉占位最后一格
		fireEvent.change(box(), {
			target: { value: before.slice(0, end - 1) + before.slice(end) },
		});
		expect(box().value).toBe(`${before.slice(0, start)}${before.slice(end)}`);
		expect(box().value).toBe("看  吧");
	});

	it("原生编辑切坏占位时修补：删掉残片整块删，插进中间的字挪到占位后面；发送时不留私有区字形", async () => {
		const { start, end } = await withToken();
		const v = box().value;
		fireEvent.change(box(), {
			target: { value: `${v.slice(0, start + 2)}好${v.slice(start + 2)}` },
		});
		expect(box().value).toBe(`${v.slice(0, end)}好${v.slice(end)}`);
		// 按词删除只删掉了 `#1`：字形与细空格一起删
		const w = box().value;
		fireEvent.change(box(), {
			target: { value: w.slice(0, end - 2) + w.slice(end) },
		});
		expect(box().value).toBe("看 好 吧");
		await send();
		expect(framesOf("prompt").at(-1)?.message).toBe("看 好 吧");
	});
});

describe("附件占位", () => {
	const att: Attachment = {
		id: "att_1",
		name: "a.txt",
		mime: "text/plain",
		size: 1,
		sha256: "0".repeat(64),
		createdAt: 1,
	};

	async function attach() {
		upload.mockResolvedValue(att);
		await act(async () => {
			fireEvent.change(screen.getByTestId("attach-file-input"), {
				target: { files: [new File(["x"], "a.txt", { type: "text/plain" })] },
			});
		});
	}

	it("加入附件插入占位，发送展开成 [Attachment #1: 名字]", async () => {
		mount();
		fireEvent.change(box(), { target: { value: "看看" } });
		await attach();
		expect(box().value).toBe(`看看 ${fileGlyph("a.txt")}\u2009#1 `);
		await send();
		expect(framesOf("prompt")).toMatchObject([
			{ message: "看看 [Attachment #1: a.txt]", orynAttachments: ["att_1"] },
		]);
	});

	it("删掉占位即移除附件；附件条上 × 移除附件也去掉占位", async () => {
		mount();
		await attach();
		const end = box().value.length;
		box().setSelectionRange(end - 1, end - 1);
		fireEvent.keyDown(box(), { key: "Backspace" });
		expect(box().value).toBe(" ");
		expect(screen.queryByText("a.txt")).toBeNull();
		expect(del).toHaveBeenCalledWith("att_1");

		await attach();
		expect(box().value).toContain(fileGlyph("a.txt"));
		fireEvent.click(
			screen.getByRole("button", {
				name: i18n.t("attachments.remove", { name: "a.txt" }),
			}),
		);
		expect(box().value).not.toContain(GLYPH.file);
	});
});

describe("密钥粘贴", () => {
	it("对检测到的值询问（不显示明文）；缺省仅本线程，发送展开成 @s:<id>", async () => {
		mount();
		fireEvent.change(box(), { target: { value: "用" } });
		box().setSelectionRange(1, 1);
		expect(paste(GH)).toBe(true);
		const info = await screen.findByTestId("secret-paste-info");
		expect(info.textContent).toContain(String(GH.length));
		expect(document.body.textContent).not.toContain(GH);
		await act(async () => {
			fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
		});
		expect(posts).toEqual([
			{
				path: "/api/v1/chat-secrets",
				body: {
					value: GH,
					scope: "thread",
					threadId: A,
					label: "GitHub token",
				},
			},
		]);
		await waitFor(() => expect(box().value).toBe(`用${GLYPH.secret}\u2009#1`));
		expect(screen.getByTestId("secret-card")).toBeTruthy();
		fireEvent.change(box(), { target: { value: `${box().value}登录` } });
		await send();
		expect(framesOf("prompt")).toMatchObject([
			{ message: "用 @s:e-abc123 登录" },
		]);
	});

	it("「不保护」按原文粘贴，不调接口", async () => {
		mount();
		paste(GH);
		fireEvent.click(await screen.findByTestId("secret-paste-raw"));
		await waitFor(() => expect(box().value).toBe(GH));
		expect(posts).toEqual([]);
	});

	it("起名保存到全局：同名冲突问是否覆盖，同意后带 overwrite 重发；复用时提示", async () => {
		secretReplies = [
			() =>
				Response.json(
					{ code: "chat_secret_exists", message: "exists" },
					{ status: 409 },
				),
			(body) =>
				Response.json(
					{ secret: secretOf("github-token", "global"), reused: false },
					{ status: body.overwrite ? 201 : 409 },
				),
		];
		mount();
		paste(`TOKEN ${GH}`);
		await screen.findByTestId("secret-paste-info");
		fireEvent.click(screen.getByTestId("secret-scope-global"));
		fireEvent.change(screen.getByTestId("secret-dialog-name"), {
			target: { value: "GitHub Token" },
		});
		fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
		await waitFor(() => expect(posts).toHaveLength(1));
		await act(async () => settleConfirm(true));
		await waitFor(() =>
			expect(box().value).toBe(`TOKEN ${GLYPH.secret}\u2009#github-token`),
		);
		expect(posts.map((p) => p.body)).toEqual([
			expect.objectContaining({ scope: "global", name: "github-token" }),
			expect.objectContaining({ overwrite: true }),
		]);

		secretReplies = [
			() =>
				Response.json(
					{ secret: secretOf("github-token", "global"), reused: true },
					{ status: 201 },
				),
		];
		paste(GH);
		await screen.findByTestId("secret-paste-info");
		await act(async () => {
			fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
		});
		await waitFor(() =>
			expect(toastsStore.getState().toasts.map((t) => t.text)).toContain(
				i18n.t("composerPaste.secret.reused", { name: "#github-token" }),
			),
		);
	});

	it("询问待决时点回输入框按 Enter 不发送，焦点交回面板；回答后再发", async () => {
		mount();
		fireEvent.change(box(), { target: { value: "用" } });
		box().setSelectionRange(1, 1);
		paste(GH);
		await screen.findByTestId("secret-paste-info");
		expect(
			screen.getByRole("button", { name: i18n.t("composer.send") }),
		).toBeDisabled();
		// 面板不是模态的：用户点回输入框按回车
		box().focus();
		await send();
		expect(framesOf("prompt")).toEqual([]);
		expect(document.activeElement).toBe(
			screen.getByTestId("secret-dialog-confirm"),
		);
		await act(async () => {
			fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
		});
		await waitFor(() => expect(box().value).toBe(`用${GLYPH.secret}\u2009#1`));
		await send();
		expect(framesOf("prompt")).toMatchObject([{ message: "用 @s:e-abc123" }]);
	});

	it("询问待决时再次粘贴：排队依次询问，不覆盖前一个，两段都落进草稿", async () => {
		const OPENAI = `sk-proj-${"Ab3dE5fG7hI9jK1lM3nO5pQ7rS9tU1vW3xY5z"}`;
		secretReplies = [
			() =>
				Response.json(
					{ secret: secretOf("e-aaa111"), reused: false },
					{ status: 201 },
				),
			() =>
				Response.json(
					{ secret: secretOf("e-bbb222"), reused: false },
					{ status: 201 },
				),
		];
		mount();
		paste(GH);
		await screen.findByTestId("secret-paste-info");
		// 第一段还没回答，再粘贴一段
		paste(` ${OPENAI}`);
		expect(screen.getAllByTestId("secret-prompt")).toHaveLength(1);
		// 第一个面板里改的作用域不带到第二个询问
		fireEvent.click(screen.getByTestId("secret-scope-global"));
		fireEvent.click(screen.getByTestId("secret-scope-thread"));
		await act(async () => {
			fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
		});
		await waitFor(() => expect(posts.map((p) => p.body.value)).toEqual([GH]));
		// 第二个询问接着出现（新实例，作用域回到缺省），回答后两段都在
		await waitFor(() =>
			expect(screen.getByTestId("secret-scope-thread")).toBeChecked(),
		);
		await act(async () => {
			fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
		});
		await waitFor(() =>
			expect(box().value).toBe(
				`${GLYPH.secret}\u2009#1 ${GLYPH.secret}\u2009#2`,
			),
		);
		expect(posts.map((p) => p.body.value)).toEqual([GH, OPENAI]);
		expect(screen.queryByTestId("secret-prompt")).toBeNull();
		await send();
		expect(framesOf("prompt")).toMatchObject([
			{ message: "@s:e-aaa111 @s:e-bbb222" },
		]);
	});

	it("长粘贴里的密钥先保护再折叠，发送时嵌套展开", async () => {
		mount();
		paste(`${lines(11)}\nTOKEN=${GH}`);
		await screen.findByTestId("secret-paste-info");
		await act(async () => {
			fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
		});
		await waitFor(() => expect(box().value).toBe(`${GLYPH.paste}\u2009#1`));
		await send();
		const msg = framesOf("prompt")[0]?.message as string;
		expect(msg).toContain("TOKEN= @s:e-abc123");
		expect(msg).not.toContain(GH);
	});
});

describe("主动插入密钥", () => {
	it("/secret 打开掩码输入对话框，确认后在输入框插入密钥占位", async () => {
		mount();
		fireEvent.change(box(), { target: { value: "/secret" } });
		await send();
		const input = (await screen.findByTestId(
			"secret-dialog-value",
		)) as HTMLInputElement;
		expect(input.type).toBe("password");
		expect(input.autocomplete).toBe("off");
		fireEvent.change(input, { target: { value: "s3cr3t-value" } });
		await act(async () => {
			fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
		});
		expect(posts[0]?.body).toMatchObject({
			value: "s3cr3t-value",
			scope: "thread",
		});
		await waitFor(() => expect(box().value).toBe(`${GLYPH.secret}\u2009#1 `));
	});

	it("选中文字后 Ctrl+Shift+K：预填选中的值，确认后选区换成占位", async () => {
		mount();
		fireEvent.change(box(), {
			target: { value: "密码是 hunter2hunter2 记住" },
		});
		box().setSelectionRange(4, 18);
		fireEvent.keyDown(box(), { key: "K", ctrlKey: true, shiftKey: true });
		const input = (await screen.findByTestId(
			"secret-dialog-value",
		)) as HTMLInputElement;
		expect(input.value).toBe("hunter2hunter2");
		await act(async () => {
			fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
		});
		await waitFor(() =>
			expect(box().value).toBe(`密码是 ${GLYPH.secret}\u2009#1 记住`),
		);
	});
});

describe("发送失败", () => {
	it("草稿连同占位表放回，再发一次仍展开成原文", async () => {
		let fail = true;
		cmd.mockImplementation((_tid: string, f: { type: string }) => {
			if (f.type !== "prompt") return new Promise(() => undefined);
			if (fail) {
				fail = false;
				return Promise.reject(new Error("发送失败"));
			}
			return Promise.resolve({});
		});
		getThreadStore(A).setState({ agentStatus: "starting", lastSeq: 1 });
		mount();
		paste(lines(11));
		await waitFor(() => expect(box().value).toContain(GLYPH.paste));
		await send();
		await waitFor(() => expect(screen.getByRole("alert")).toBeTruthy());
		expect(box().value).toBe(`${GLYPH.paste}\u2009#1`);
		await send();
		expect(framesOf("prompt").map((f) => f.message)).toEqual([
			lines(11).replace(/\r\n/g, "\n"),
			lines(11).replace(/\r\n/g, "\n"),
		]);
	});
});

describe("@ 提及", () => {
	it("选中文件候选插入提及占位，发送时展开成 @路径", async () => {
		cmd.mockImplementation((_tid: string, f: { type: string }) => {
			if (f.type === "get_mention_candidates")
				return Promise.resolve({
					items: [
						{ value: "@src/app.ts", label: "src/app.ts", group: "files" },
					],
				});
			if (f.type === "prompt") return Promise.resolve({});
			return new Promise(() => undefined);
		});
		mount();
		fireEvent.change(box(), { target: { value: "看 @app" } });
		const option = await screen.findByRole("option", { name: /src\/app\.ts/ });
		await waitFor(() =>
			expect(option.getAttribute("aria-disabled")).toBe("false"),
		);
		fireEvent.mouseDown(option);
		await waitFor(() =>
			expect(box().value).toBe(`看 ${GLYPH.mentionFile}\u2009src/app.ts `),
		);
		expect(
			cmd.mock.calls.some(
				(c) => (c[1] as { type: string }).type === "get_mention_candidates",
			),
		).toBe(true);
		fireEvent.change(box(), { target: { value: `${box().value}改一下` } });
		await send();
		expect(framesOf("prompt")).toMatchObject([
			{ message: "看 @src/app.ts 改一下" },
		]);
	});
});

describe("审阅修复", () => {
	const flat = (n: number) => lines(n).replace(/\r\n/g, "\n");

	async function pasteAtEnd(text: string) {
		const end = box().value.length;
		box().setSelectionRange(end, end);
		paste(text);
		await waitFor(() => expect(box().value).toContain(GLYPH.paste));
	}

	it("bash ! 与 eval $ 里的折叠粘贴按发出的快照展开（清草稿之前）", async () => {
		mount();
		fireEvent.change(box(), { target: { value: "!cat <<EOF\n" } });
		await pasteAtEnd(lines(11));
		await send();
		expect(framesOf("bash")[0]?.command).toBe(`cat <<EOF\n${flat(11)}`);
		expect(box().value).toBe("");

		fireEvent.change(box(), { target: { value: "$ s = '''" } });
		await pasteAtEnd(lines(12));
		await send();
		expect(framesOf("eval")[0]?.code).toBe(`s = '''${flat(12)}`);
	});

	it("同一次粘贴里重复出现的已保护值每一处都换成占位", async () => {
		const pw = "Qw3rty-Zx8vbn-Lp0";
		mount();
		paste(`SERVICE_PASSWORD=${pw}\n# 备用：${pw}`);
		await screen.findByTestId("secret-paste-info");
		await act(async () => {
			fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
		});
		const d = `${GLYPH.secret}\u2009#1`;
		await waitFor(() =>
			expect(box().value).toBe(`SERVICE_PASSWORD=${d}\n# 备用：${d}`),
		);
		expect(box().value).not.toContain(pw);
	});

	it("发送失败放回时，新旧草稿都有 #1 的粘贴：新的重新编号，两段都能展开", async () => {
		let reject: (e: unknown) => void = () => undefined;
		cmd.mockImplementation((_tid: string, f: { type: string }) =>
			f.type === "prompt"
				? new Promise((_, r) => {
						reject = r;
					})
				: new Promise(() => undefined),
		);
		getThreadStore(A).setState({ agentStatus: "starting", lastSeq: 1 });
		mount();
		await pasteAtEnd(lines(11));
		await send();
		expect(box().value).toBe("");
		await pasteAtEnd(lines(12));
		await act(async () => reject(new Error("发送失败")));
		expect(box().value).toBe(
			`${GLYPH.paste}\u2009#1\n\n${GLYPH.paste}\u2009#2`,
		);
		cmd.mockImplementation(() => Promise.resolve({}));
		getThreadStore(A).setState({ agentStatus: "ready" });
		await send();
		expect(framesOf("prompt").at(-1)?.message).toBe(
			`${flat(11)}\n\n${flat(12)}`,
		);
	});

	it("剪切 / 整段替换掉附件的最后一个占位时移除附件", async () => {
		upload.mockResolvedValue({
			id: "att_9",
			name: "b.txt",
			mime: "text/plain",
			size: 1,
			sha256: "0".repeat(64),
			createdAt: 1,
		} satisfies Attachment);
		mount();
		fireEvent.change(box(), { target: { value: "看" } });
		await act(async () => {
			fireEvent.change(screen.getByTestId("attach-file-input"), {
				target: { files: [new File(["x"], "b.txt", { type: "text/plain" })] },
			});
		});
		expect(strip().getByText("b.txt")).toBeTruthy();
		fireEvent.change(box(), { target: { value: "看" } });
		expect(screen.queryByText("b.txt")).toBeNull();
		expect(del).toHaveBeenCalledWith("att_9");
	});
});
