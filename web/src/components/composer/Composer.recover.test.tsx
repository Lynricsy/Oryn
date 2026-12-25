/**
 * 输入框里的内容不丢、不重发：断网时发的消息、没送到的命令、没传完与没传上的附件、撤销与重做、放回旧消息时的图片编号。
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
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import type * as AttachmentsLib from "../../lib/attachments";
import type * as ImagesLib from "../../lib/images";
import { OmpCommandError } from "../../realtime/socket";
import {
	enqueueComposerRestore,
	getComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import { resetComposerSync } from "../../state/composer-sync";
import {
	connectionStore,
	getThreadStore,
	resetThreadStores,
} from "../../state/stores";
import { QueueBar } from "../thread/QueueBar";
import { setComposerText } from "../thread/rewind";
import { Composer } from "./Composer";

const { cmd, upload, remove } = vi.hoisted(() => ({
	cmd: vi.fn(),
	upload: vi.fn(),
	remove: vi.fn(async () => undefined),
}));
vi.mock("../../lib/attachments", async (orig) => ({
	...(await orig<typeof AttachmentsLib>()),
	uploadAttachment: upload,
	deleteAttachment: remove,
	attachmentMaxBytes: () => null,
	loadAttachmentLimits: () => undefined,
}));
vi.mock("../../lib/images", async (orig) => ({
	...(await orig<typeof ImagesLib>()),
	prepareImage: () => Promise.reject(new Error("no decode")),
}));
vi.mock("../../realtime/socket", () => {
	class OmpCommandError extends Error {
		code: string;
		constructor(_command: string, code: string, message: string) {
			super(message);
			this.code = code;
		}
	}
	return {
		realtime: {
			cmd,
			uiResponse: () => true,
			subscribe: () => () => undefined,
			focus: () => undefined,
			onBrowserRelayState: () => () => undefined,
			onBrowserRelayClients: () => () => undefined,
		},
		neverSent: (e: unknown) =>
			e instanceof OmpCommandError && e.message === "not connected",
		OmpCommandError,
	};
});

const A = "T-0193a1b2-0000-7000-8000-0000000000fb";
interface Sent {
	frame: { type: string; message?: string; orynAttachments?: string[] };
	settle(error?: Error): void;
	cancel?: () => void;
}
let sent: Sent[] = [];
const messages = () =>
	sent.filter((s) => ["prompt", "steer", "follow_up"].includes(s.frame.type));

const wrap = () =>
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter>
				<QueueBar threadId={A} />
				<Composer threadId={A} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
const box = () =>
	screen.getByRole("textbox", {
		name: i18n.t("composer.label"),
	}) as HTMLTextAreaElement;
const type = (value: string) => {
	box().focus();
	box().setSelectionRange(box().value.length, box().value.length);
	fireEvent.change(box(), { target: { value } });
};
const enter = () =>
	act(async () => {
		fireEvent.keyDown(box(), { key: "Enter" });
	});
const key = (k: string, shiftKey = false) =>
	act(async () => {
		fireEvent.keyDown(box(), { key: k, ctrlKey: true, shiftKey });
	});
/** 过一拍：两次操作不算同一次改动。 */
const tick = () => act(() => new Promise((r) => setTimeout(r, 0)));
const addFile = (name: string) =>
	act(async () => {
		fireEvent.change(screen.getByTestId("attach-file-input"), {
			target: { files: [new File(["abc"], name, { type: "text/plain" })] },
		});
	});
const strip = () => screen.queryByTestId("attachment-strip");
const uploaded = (file: File) => ({
	id: `att-${file.name}-${upload.mock.calls.length}`,
	name: file.name,
	mime: "text/plain",
	size: 3,
	sha256: "0".repeat(64),
	createdAt: 0,
});

/** 控制面的草稿行。 */
const server = { rev: 1, text: "", state: "" };

beforeEach(() => {
	sent = [];
	cmd.mockReset();
	cmd.mockImplementation(
		(_t: string, frame, _ms?: number, _once?: boolean, onHeld?) =>
			new Promise((resolve, reject) => {
				const s: Sent = {
					frame,
					settle: (e) => (e ? reject(e) : resolve({})),
				};
				onHeld?.(() => {
					reject(new OmpCommandError(frame.type, "cancelled", "cancelled"));
				});
				sent.push(s);
			}),
	);
	upload.mockReset();
	upload.mockImplementation(async (file: File) => uploaded(file));
	remove.mockClear();
	Object.assign(server, { rev: 1, text: "", state: "" });
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			if (!(req instanceof Request) || !req.url.includes("/composer-draft"))
				return Response.json({}, { status: 404 });
			if (req.method === "PUT") {
				const b = (await req.json()) as { text: string; state: string };
				Object.assign(server, {
					rev: server.rev + 1,
					text: b.text,
					state: b.state,
				});
			}
			const draft = {
				...server,
				conflicts: [],
				updatedAt: 1,
				withheld: { rev: 0, items: [] },
			};
			return Response.json(
				req.method === "PUT" ? { saved: true, draft } : draft,
			);
		}),
	);
	localStorage.clear();
	resetThreadStores();
	resetComposerDrafts();
	resetComposerSync();
	getThreadStore(A).setState({ agentStatus: "ready" });
	connectionStore.setState({ status: "open" });
});
afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
	connectionStore.setState({ status: "idle" });
});

describe("断网时发送", () => {
	it("连着发两条：输入框当即清空，按先后留着；取消的那条回到输入框，不报错", async () => {
		connectionStore.setState({ status: "reconnecting" });
		wrap();
		type("第一条");
		await enter();
		expect(box().value).toBe("");
		type("第二条");
		await enter();
		expect(messages().map((s) => s.frame.message)).toEqual([
			"第一条",
			"第二条",
		]);
		const rows = within(screen.getByTestId("queue-bar"));
		expect(rows.getAllByText(i18n.t("queue.offline"))).toHaveLength(2);
		const cancels = rows.getAllByRole("button", {
			name: i18n.t("queue.cancelOffline"),
		});
		await act(async () => fireEvent.click(cancels[1] as HTMLElement));
		expect(box().value).toBe("第二条");
		expect(screen.queryByRole("alert")).toBeNull();

		await act(async () => connectionStore.setState({ status: "open" }));
		expect(rows.queryByText(i18n.t("queue.offline"))).toBeNull();
		await act(async () => messages()[0]?.settle());
		expect(box().value).toBe("第二条");
		expect(messages()).toHaveLength(2);
	});

	it.each(["!ls -la /tmp", "$ print(1)"])(
		"「%s」没送到：原文回到输入框；执行途中才失败的不放回",
		async (text) => {
			wrap();
			type(text);
			await enter();
			const run = () =>
				sent.filter((s) => /^(bash|eval)$/.test(s.frame.type)).at(-1);
			expect(box().value).toBe("");
			await act(async () =>
				run()?.settle(
					new OmpCommandError("bash", "disconnected", "not connected"),
				),
			);
			expect(box().value).toBe(text);

			await enter();
			await act(async () =>
				run()?.settle(new OmpCommandError("bash", "command_failed", "boom")),
			);
			expect(box().value).toBe("");
		},
	);
});

describe("附件不悄悄漏掉", () => {
	it("没传完就切走：后台接着传，回来能用能发", async () => {
		let done = () => {};
		upload.mockImplementation(
			(file: File, opts: { signal: AbortSignal }) =>
				new Promise((resolve, reject) => {
					opts.signal.addEventListener("abort", () => reject(new Error("断")));
					done = () => resolve(uploaded(file));
				}),
		);
		const view = wrap();
		await tick();
		await addFile("报告.txt");
		view.unmount();
		await act(async () => done());
		wrap();
		await tick();
		expect(strip()).toHaveTextContent("报告.txt");
		type(`${box().value}总结`);
		await enter();
		expect(messages()[0]?.frame.orynAttachments).toHaveLength(1);
	});

	it("没传完就刷新：说明要重新添加，不会当作发出去了；移除后照发", async () => {
		upload.mockImplementation(() => new Promise(() => undefined));
		wrap();
		await tick();
		await addFile("报告.txt");
		type(`${box().value}总结`);
		await waitFor(() => expect(server.text).toContain("总结"));
		cleanup();
		resetComposerDrafts();
		resetComposerSync();
		wrap();
		await waitFor(() => expect(box().value).toContain("总结"));
		expect(strip()).toHaveTextContent(i18n.t("attachments.onOtherDevice"));
		await enter();
		expect(messages()).toHaveLength(0);
		expect(screen.getByRole("alert")).toHaveTextContent("报告.txt");
		await act(async () =>
			fireEvent.click(
				screen.getByRole("button", {
					name: i18n.t("attachments.sendWithoutMissing"),
				}),
			),
		);
		expect(messages().map((s) => s.frame.message)).toEqual(["总结"]);
	});

	it("没传上的可以重试，占位不变；传上之前不能发", async () => {
		upload.mockRejectedValueOnce(new Error("HTTP 500"));
		wrap();
		await tick();
		await addFile("a.txt");
		const placed = box().value;
		expect(strip()).toHaveTextContent(i18n.t("attachments.uploadFailed"));
		type(`${placed}看看`);
		await enter();
		expect(messages()).toHaveLength(0);
		await act(async () =>
			fireEvent.click(
				screen.getByRole("button", {
					name: i18n.t("attachments.retry", { name: "a.txt" }),
				}),
			),
		);
		expect(box().value).toBe(`${placed}看看`);
		await enter();
		expect(messages()[0]?.frame.message).toContain("[Attachment #1: a.txt]");
		expect(messages()[0]?.frame.orynAttachments).toHaveLength(1);
	});
});

describe("撤销与重做", () => {
	it("加附件：撤销连附件一起去掉，重做连附件一起回来，发得出去", async () => {
		wrap();
		await tick();
		type("看看");
		await tick();
		await addFile("a.txt");
		const placed = box().value;
		await tick();
		await key("z");
		expect(box().value).toBe("看看");
		expect(strip()).toBeNull();
		await key("z", true);
		expect(box().value).toBe(placed);
		await tick();
		expect(strip()).toHaveTextContent("a.txt");
		await enter();
		expect(messages()[0]?.frame.orynAttachments).toHaveLength(1);
	});

	it("误删附件后撤销：上传已经删掉的重新传", async () => {
		wrap();
		await tick();
		await addFile("a.txt");
		const placed = box().value;
		await tick();
		await act(async () =>
			fireEvent.click(
				screen.getByRole("button", {
					name: i18n.t("attachments.remove", { name: "a.txt" }),
				}),
			),
		);
		expect(remove).toHaveBeenCalledTimes(1);
		expect(box().value).toBe("");
		await key("z");
		await tick();
		expect(box().value).toBe(placed);
		expect(upload).toHaveBeenCalledTimes(2);
		expect(getComposerDraft(A).attachments[0]?.attachment?.id).toBe(
			"att-a.txt-2",
		);
	});

	it("折叠的粘贴撤销一次就没了，重做不多出旧字", async () => {
		wrap();
		await tick();
		type("前文");
		await tick();
		await act(async () => {
			fireEvent.paste(box(), {
				clipboardData: {
					files: [],
					getData: () => Array.from({ length: 15 }, (_, i) => i).join("\n"),
				},
			});
		});
		const folded = box().value;
		expect(folded).not.toBe("前文");
		await tick();
		await key("z");
		expect(box().value).toBe("前文");
		await key("y");
		expect(box().value).toBe(folded);
	});

	it("连着打的字、一次组字各算一步", async () => {
		wrap();
		await tick();
		for (const s of ["a", "ab", "abc"]) {
			type(s);
			await tick();
		}
		fireEvent.compositionStart(box());
		for (const s of ["abcn", "abcni", "abc你"]) {
			fireEvent.change(box(), { target: { value: s } });
			await tick();
		}
		fireEvent.compositionEnd(box());
		await tick();
		await key("z");
		expect(box().value).toBe("abc");
		await key("z");
		expect(box().value).toBe("");
	});

	it("带正文的命令发出后全换成别的：撤销不把命令带回来", async () => {
		wrap();
		await tick();
		type("/queue 修登录");
		await enter();
		await tick();
		box().setSelectionRange(0, box().value.length);
		fireEvent.change(box(), { target: { value: "改首页" } });
		await act(async () => messages()[0]?.settle());
		expect(box().value).toBe("改首页");
		await key("z");
		expect(box().value).toBe("改首页");
	});

	it("已经发出的不会被撤销带回来", async () => {
		wrap();
		await tick();
		type("发出去");
		await enter();
		await act(async () => messages()[0]?.settle());
		expect(box().value).toBe("");
		await key("z");
		expect(box().value).toBe("");
	});
});

it("放回带附件的旧消息：原来的编号换成占位，不另加一套；发出去的编号和附件对得上", async () => {
	wrap();
	await tick();
	const file = (name: string) => ({
		...uploaded(new File(["abc"], name)),
		id: `att-${name}`,
	});
	await act(async () => {
		setComposerText(
			A,
			"先看 [Attachment #2: b.txt]，再看 [Attachment #1: a.txt]",
		);
		enqueueComposerRestore(A, {
			kind: "add",
			tag: "r1",
			items: ["a.txt", "b.txt"].map((name, i) => ({
				name,
				size: 3,
				attachment: file(name),
				ref: `[Attachment #${i + 1}: ${name}]`,
			})),
		});
	});
	await tick();
	expect(box().value).not.toContain("[Attachment");
	expect(box().value.match(/#\d/g)).toEqual(["#2", "#1"]);
	await enter();
	expect(messages()[0]?.frame).toMatchObject({
		message: "先看 [Attachment #2: b.txt]，再看 [Attachment #1: a.txt]",
		orynAttachments: ["att-a.txt", "att-b.txt"],
	});
});
