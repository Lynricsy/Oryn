/**
 * 分享对话框：无命中直接创建（新链接置顶并复制）、有命中 → 勾选确认 → 带 `acknowledgeFindings` 重发、撤销两步确认。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import {
	afterEach,
	beforeEach,
	describe,
	expect,
	it,
	type Mock,
	vi,
} from "vitest";
import type { ShareScan, ThreadShare } from "../../api/share-queries";
import i18n from "../../i18n";
import { getThreadStore } from "../../state/stores";
import { registerRevealer } from "../transcript/reveal";
import { ShareDialog } from "./ShareDialog";

const TID = "T-0193a1b2-0000-7000-8000-0000000000d1";
const T = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(k as "common.copy", o);

function share(id: string, mode: ThreadShare["mode"]): ThreadShare {
	const slug = id.padEnd(32, "0");
	return {
		id,
		threadId: TID,
		threadTitle: "t",
		mode,
		slug,
		url: `https://oryn.example/s/${slug}`,
		createdAt: 1_000,
		findings: 0,
		protection: {
			masked: 0,
			exposed: 0,
			opens: 0,
			recordedFrom: 1_000,
			oldContent: false,
			lostKeys: 0,
			needsConfirm: false,
		},
	};
}

const SCAN: ShareScan = {
	findings: [
		{
			rule: "api_key_sk",
			seq: 3,
			entryId: "e3",
			role: "toolResult",
			tool: "bash",
			preview: "sk-t…23",
			count: 2,
		},
	],
	scanned: 4,
	truncated: false,
};

let posts: Record<string, unknown>[];
let deletes: string[];
let writeText: Mock<(text: string) => Promise<void>>;

function setup({
	findings,
	onClose = () => {},
	scan = SCAN,
}: {
	findings: boolean;
	onClose?: () => void;
	scan?: ShareScan;
}) {
	posts = [];
	deletes = [];
	const existing = [share("aaaa", "live")];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: Request) => {
			const u = new URL(input.url);
			if (
				u.pathname === `/api/v1/threads/${TID}/shares` &&
				input.method === "GET"
			)
				return Response.json({ shares: existing });
			if (u.pathname === `/api/v1/threads/${TID}/shares`) {
				const body = (await input.json()) as Record<string, unknown>;
				posts.push(body);
				if (findings && body.reveal === true && body.ackToken !== "t2")
					return Response.json(
						{
							code: "secrets_found",
							message: "x",
							scan,
							ackToken: body.ackToken === "t1" ? "t2" : "t1",
						},
						{ status: 409 },
					);
				const created = share("bbbb", "snapshot");
				existing.unshift(created);
				return Response.json(created, { status: 201 });
			}
			if (u.pathname === `/api/v1/threads/${TID}/attachments`)
				return Response.json({
					attachments: [
						{
							id: "att_01ABCDEFGHJKMNPQRSTVWXYZ01",
							name: "keys-sk-live.txt",
							size: 3,
							mime: "text/plain",
							createdAt: 1,
						},
					],
				});
			if (
				u.pathname.startsWith("/api/v1/shares/") &&
				input.method === "DELETE"
			) {
				deletes.push(u.pathname);
				return new Response(null, { status: 204 });
			}
			return Response.json({ code: "not_found" }, { status: 404 });
		}),
	);
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<ShareDialog threadId={TID} onClose={onClose} />
		</QueryClientProvider>,
	);
}

const createButton = () =>
	screen.getByRole("button", { name: T("share.dialog.create") });

const chooseReveal = () =>
	fireEvent.click(
		screen.getByRole("radio", { name: new RegExp(T("share.reveal.on")) }),
	);

beforeEach(() => {
	writeText = vi.fn(async (_text: string) => {});
	Object.defineProperty(navigator, "clipboard", {
		value: { writeText },
		configurable: true,
	});
});
afterEach(() => {
	vi.unstubAllGlobals();
});

describe("ShareDialog", () => {
	it("缺省遮住密钥：点一次就建好，新链接置顶并自动复制", async () => {
		setup({ findings: true });
		expect(
			await screen.findByTitle(share("aaaa", "live").url),
		).toBeInTheDocument();
		fireEvent.click(createButton());
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]).toEqual({ mode: "snapshot", reveal: false });
		const created = share("bbbb", "snapshot").url;
		await waitFor(() => expect(writeText).toHaveBeenCalledWith(created));
		const rows = screen
			.getAllByRole("listitem")
			.filter((li) => li.querySelector("[title^='https://']"));
		expect(rows[0]?.querySelector(`[title='${created}']`)).not.toBeNull();
		expect(
			screen.getByText(T("share.dialog.createdCopied")),
		).toBeInTheDocument();
	});

	it("选实时模式时按 live 创建", async () => {
		setup({ findings: false });
		fireEvent.click(
			screen.getByRole("radio", { name: new RegExp(T("share.mode.live")) }),
		);
		fireEvent.click(createButton());
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]).toMatchObject({ mode: "live" });
	});

	it("模式选择下方说明分享页会显示的身份（快照固化、实时跟随）", () => {
		setup({ findings: false });
		expect(screen.getByTestId("share-identity-hint")).toHaveTextContent(
			T("share.identityHint"),
		);
	});

	it("选公开原文：先列清单，带令牌确认；期间出现新的就再列一次", async () => {
		setup({ findings: true });
		fireEvent.click(
			screen.getByRole("radio", { name: new RegExp(T("share.reveal.on")) }),
		);
		fireEvent.click(createButton());
		expect(
			await screen.findByText(T("share.reveal.title")),
		).toBeInTheDocument();
		expect(screen.getByText(T("share.rule.api_key_sk"))).toBeInTheDocument();
		expect(screen.getByText("sk-t…23")).toBeInTheDocument();
		expect(screen.getByText("bash")).toBeInTheDocument();
		expect(screen.queryByRole("checkbox")).toBeNull();
		const confirm = () =>
			fireEvent.click(
				screen.getByRole("button", { name: T("share.reveal.confirm") }),
			);
		confirm();
		await waitFor(() => expect(posts).toHaveLength(2));
		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: T("share.reveal.confirm") }),
			).toBeEnabled(),
		);
		expect(writeText).not.toHaveBeenCalled();
		confirm();
		await waitFor(() => expect(posts).toHaveLength(3));
		expect(posts.map((p) => p.ackToken)).toEqual([undefined, "t1", "t2"]);
		await waitFor(() =>
			expect(screen.queryByTestId("share-findings")).toBeNull(),
		);
		expect(writeText).toHaveBeenCalledWith(share("bbbb", "snapshot").url);
		// 建好后回到缺省：下一个分享不会沿用公开原文
		expect(
			screen.getByRole("radio", { name: new RegExp(T("share.reveal.off")) }),
		).toBeChecked();
	});

	it("撤销要点两次", async () => {
		setup({ findings: false });
		const revoke = await screen.findByRole("button", {
			name: T("share.dialog.revoke"),
		});
		fireEvent.click(revoke);
		expect(deletes).toEqual([]);
		fireEvent.click(
			screen.getByRole("button", { name: T("share.dialog.revokeConfirm") }),
		);
		await waitFor(() => expect(deletes).toEqual(["/api/v1/shares/aaaa"]));
	});

	it("复制被拒绝：仍说已创建（不说已复制），并给出完整链接与重试", async () => {
		writeText.mockRejectedValue(new DOMException("denied", "NotAllowedError"));
		setup({ findings: false });
		await screen.findByTitle(share("aaaa", "live").url);
		fireEvent.click(createButton());
		const created = share("bbbb", "snapshot").url;
		expect(
			await screen.findByText(T("publish.copyFailed")),
		).toBeInTheDocument();
		expect(screen.getByText(T("share.dialog.created"))).toBeInTheDocument();
		expect(screen.queryByText(T("share.dialog.createdCopied"))).toBeNull();
		expect(
			screen.getByRole("textbox", { name: T("publish.urlLabel") }),
		).toHaveValue(created);
	});

	it("Clipboard API 不可用（普通 HTTP）：同样给出手动复制的出口", async () => {
		Object.defineProperty(navigator, "clipboard", {
			value: undefined,
			configurable: true,
		});
		setup({ findings: false });
		await screen.findByTitle(share("aaaa", "live").url);
		fireEvent.click(createButton());
		expect(
			await screen.findByText(T("publish.copyFailed")),
		).toBeInTheDocument();
		expect(screen.queryByText(T("share.dialog.createdCopied"))).toBeNull();
	});

	it("命中项写明所在条目；「定位」找到就关闭对话框，找不到就地说明", async () => {
		const onClose = vi.fn();
		setup({ findings: true, onClose });
		chooseReveal();
		fireEvent.click(createButton());
		expect(
			await screen.findByText(T("share.findings.where", { seq: 3 })),
		).toHaveAttribute("title", "e3");
		const locate = screen.getByRole("button", {
			name: T("share.findings.locate"),
		});

		fireEvent.click(locate);
		expect(onClose).not.toHaveBeenCalled();
		expect(screen.getByText(T("share.findings.notShown"))).toBeInTheDocument();

		const seen: unknown[] = [];
		const off = registerRevealer(TID, (target) => {
			seen.push(target);
			return true;
		});
		fireEvent.click(locate);
		off();
		expect(seen).toEqual([{ entryId: "e3", seq: 3 }]);
		expect(onClose).toHaveBeenCalledTimes(1);
	});

	it("命中早于已加载窗口（F15-02 尾部订阅）：「定位」先补页，条目并入后定位并关闭对话框", async () => {
		const onClose = vi.fn();
		// 线程页只加载了 seq > 5 的条目
		getThreadStore(TID).setState({ windowStart: 5 });
		setup({ findings: true, onClose });
		chooseReveal();
		fireEvent.click(createButton());
		const locate = await screen.findByRole("button", {
			name: T("share.findings.locate"),
		});
		// 转录的定位函数：前两次还没并入（它每次驱动向前翻页），第三次找到
		let tries = 0;
		const off = registerRevealer(TID, () => ++tries >= 3);
		fireEvent.click(locate);
		expect(screen.queryByText(T("share.findings.notShown"))).toBeNull();
		await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1));
		expect(tries).toBe(3);
		expect(screen.queryByText(T("share.findings.notShown"))).toBeNull();
		off();
		getThreadStore(TID).setState({ windowStart: 0 });
	});

	it("标题与附件名的命中（seq 都是 0）：各自成行、写成「标题」/「附件 <名>」，没有「定位」", async () => {
		const errors = vi.spyOn(console, "error").mockImplementation(() => {});
		const base = SCAN.findings[0] as ShareScan["findings"][number];
		setup({
			findings: true,
			scan: {
				findings: [
					base,
					{
						...base,
						seq: 0,
						entryId: "__title__",
						role: undefined,
						tool: undefined,
						count: 1,
					},
					{
						...base,
						seq: 0,
						entryId: "attachment:att_01ABCDEFGHJKMNPQRSTVWXYZ01",
						role: undefined,
						tool: undefined,
						count: 1,
					},
				],
				scanned: 4,
				truncated: false,
			},
		});
		chooseReveal();
		fireEvent.click(createButton());
		expect(
			await screen.findByText(T("share.findings.inTitle")),
		).toBeInTheDocument();
		expect(
			await screen.findByText(
				T("share.findings.inAttachment", { name: "keys-sk-live.txt" }),
			),
		).toBeInTheDocument();
		const rows = within(screen.getByTestId("share-findings")).getAllByRole(
			"listitem",
		);
		expect(rows).toHaveLength(3);
		expect(
			screen.getAllByRole("button", { name: T("share.findings.locate") }),
		).toHaveLength(1);
		expect(
			screen.queryByText(T("share.findings.where", { seq: 0 })),
		).toBeNull();
		expect(
			errors.mock.calls.some((c) => String(c[0]).includes("same key")),
		).toBe(false);
		errors.mockRestore();
	});
});
