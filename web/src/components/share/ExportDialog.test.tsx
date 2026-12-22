/** 导出对话框：扫描命中的确认流程、内容变化后重新确认、取消与关闭时丢弃请求和指纹。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Entry } from "../../api/client";
import i18n from "../../i18n";
import * as download from "../../lib/artifacts/download";
import { getThreadStore } from "../../state/stores";
import { ExportDialog } from "./ExportDialog";

const TID = "T-0193a1b2-0000-7000-8000-0000000000e1";
const T = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(k as "common.copy", o);

function conflict(token: string, preview: string | null, untilSeq = 9) {
	return Response.json(
		{
			code: "secrets_found",
			message: "x",
			scanToken: token,
			untilSeq,
			scan: {
				findings: preview
					? [
							{
								rule: "api_key_sk",
								seq: 3,
								entryId: "e3",
								role: "toolResult",
								preview,
								count: 1,
							},
						]
					: [],
				scanned: 4,
				truncated: false,
			},
		},
		{ status: 409 },
	);
}
const file = () =>
	new Response("# hi", {
		headers: {
			"Content-Type": "text/markdown",
			"Content-Disposition":
				"attachment; filename*=UTF-8''%E5%AF%B9%E8%AF%9D.md",
		},
	});

let requests: Request[];
let replies: (Response | Promise<Response>)[];
const saved = vi.spyOn(download, "downloadBlob");
const query = (i: number) =>
	Object.fromEntries(new URL(requests[i]?.url ?? "").searchParams);

function open(onClose = vi.fn()) {
	const view = render(
		<QueryClientProvider client={new QueryClient()}>
			<ExportDialog threadId={TID} onClose={onClose} />
		</QueryClientProvider>,
	);
	return { ...view, onClose };
}
const click = (key: string) =>
	fireEvent.click(screen.getByRole("button", { name: T(key) }));

beforeEach(() => {
	requests = [];
	replies = [];
	saved.mockReset().mockImplementation(() => {});
	vi.stubGlobal("fetch", async (req: Request) => {
		requests.push(req);
		const reply = replies.shift();
		if (!reply) throw new Error("多余的请求");
		return reply;
	});
});
afterEach(() => vi.unstubAllGlobals());

describe("ExportDialog", () => {
	it("没有命中时直接下载，文件名取自响应", async () => {
		replies = [file()];
		const { onClose } = open();
		click("threadExport.submit");
		await waitFor(() => expect(onClose).toHaveBeenCalled());
		expect(query(0)).toEqual({ format: "md" });
		expect(saved.mock.calls[0]?.[1]).toBe("对话.md");
	});

	it("409 后须勾选确认并带上指纹；再次 409 换成新命中，重新确认才下载", async () => {
		replies = [
			conflict("tok1", "sk-a…11"),
			conflict("tok2", "sk-b…22"),
			file(),
		];
		open();
		click("threadExport.submit");
		await screen.findByText("sk-a…11");
		const again = () =>
			screen.getByRole("button", { name: T("threadExport.submitAnyway") });
		expect(again()).toHaveProperty("disabled", true);
		expect(screen.queryByText(T("threadExport.changed"))).toBeNull();

		fireEvent.click(screen.getByRole("checkbox"));
		fireEvent.click(again());
		await screen.findByText("sk-b…22");
		expect(query(1)).toEqual({
			format: "md",
			acknowledgeFindings: "true",
			ackToken: "tok1",
		});
		expect(screen.queryByText("sk-a…11")).toBeNull();
		expect(screen.getByText(T("threadExport.changed"))).toBeTruthy();
		// 旧的勾选不沿用，也没有自动重试或下载
		expect(again()).toHaveProperty("disabled", true);
		expect(requests).toHaveLength(2);
		expect(saved).not.toHaveBeenCalled();

		fireEvent.click(screen.getByRole("checkbox"));
		fireEvent.click(again());
		await waitFor(() => expect(saved).toHaveBeenCalledTimes(1));
		expect(query(2).ackToken).toBe("tok2");
	});

	it("变化后的内容没有命中时仍要用户再点一次", async () => {
		replies = [conflict("tok1", "sk-a…11"), conflict("tok2", null), file()];
		open();
		click("threadExport.submit");
		fireEvent.click(await screen.findByRole("checkbox"));
		click("threadExport.submitAnyway");
		await screen.findByText(T("threadExport.clean"));
		expect(saved).not.toHaveBeenCalled();
		click("threadExport.submitLatest");
		await waitFor(() => expect(saved).toHaveBeenCalledTimes(1));
		expect(query(2).ackToken).toBe("tok2");
	});

	it("改格式后丢弃旧指纹，重新扫描", async () => {
		replies = [conflict("tok1", "sk-a…11"), file()];
		open();
		click("threadExport.submit");
		await screen.findByText("sk-a…11");
		fireEvent.click(screen.getByRole("radio", { name: /^JSON/ }));
		expect(screen.queryByText("sk-a…11")).toBeNull();
		click("threadExport.submit");
		await waitFor(() => expect(saved).toHaveBeenCalled());
		expect(query(1)).toEqual({ format: "json" });
	});

	it("取消或关闭会中止请求，迟到的响应不下载", async () => {
		const late: ((r: Response) => void)[] = [];
		replies = [0, 1].map(
			() => new Promise<Response>((resolve) => late.push(resolve)),
		);
		const { unmount } = open();
		click("threadExport.submit");
		await waitFor(() => expect(requests).toHaveLength(1));
		click("common.cancel");
		expect(requests[0]?.signal.aborted).toBe(true);
		click("threadExport.submit");
		await waitFor(() => expect(requests).toHaveLength(2));
		unmount();
		expect(requests[1]?.signal.aborted).toBe(true);
		for (const resolve of late) resolve(file());
		await new Promise((r) => setTimeout(r, 20));
		expect(saved).not.toHaveBeenCalled();
	});

	it("从某条提问开始：默认最近一条，包含该条提问", async () => {
		const entry = (seq: number, role: string, content: string): Entry => ({
			seq,
			file: "s.jsonl",
			entryId: `e${seq}`,
			parentId: seq > 1 ? `e${seq - 1}` : undefined,
			type: "message",
			payload: { type: "message", message: { role, content } },
		});
		getThreadStore(TID).setState({
			entries: [
				entry(1, "user", "第一问"),
				entry(2, "assistant", "答"),
				entry(3, "user", "第二问"),
			],
			leafEntryId: "e3",
		});
		replies = [file()];
		open();
		fireEvent.click(
			screen.getByRole("radio", {
				name: new RegExp(`^${T("threadExport.from")}`),
			}),
		);
		expect(
			screen.getByRole("combobox", { name: T("threadExport.fromLabel") })
				.textContent,
		).toContain("第二问");
		click("threadExport.submit");
		await waitFor(() => expect(saved).toHaveBeenCalled());
		expect(query(0)).toEqual({ format: "md", after: "2" });
	});
});
