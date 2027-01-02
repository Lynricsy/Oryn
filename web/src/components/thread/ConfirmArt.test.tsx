/** 删线程的确认框：分叉出去的线程还在用它的附件时才多说一句。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { type Attachment, listThreadAttachments } from "../../lib/attachments";
import { settleConfirm } from "../../lib/confirm";
import { ConfirmHost } from "../ui/ConfirmHost";
import { confirmDeleteThread } from "./ConfirmArt";

vi.mock("../../lib/attachments", async (load) => ({
	...(await load<typeof import("../../lib/attachments")>()),
	listThreadAttachments: vi.fn(),
}));

afterEach(() => {
	settleConfirm(false);
	cleanup();
});

const file = (inForks: boolean): Attachment => ({
	id: "att_1",
	threadId: "T-1",
	name: "a.log",
	mime: "text/plain",
	size: 1,
	sha256: "0",
	createdAt: 1,
	...(inForks ? { inForks } : {}),
});

it.each([
	[true, 1],
	[false, 0],
])("分叉还在用附件：%s", async (inForks, said) => {
	vi.mocked(listThreadAttachments).mockResolvedValue([file(inForks)]);
	render(
		<QueryClientProvider client={new QueryClient()}>
			<ConfirmHost />
		</QueryClientProvider>,
	);
	await act(async () => {
		void confirmDeleteThread(i18n.t, "T-1", "重连");
	});
	await screen.findByText(/找不回来/);
	expect(screen.queryAllByText(i18n.t("thread.deleteForksLose"))).toHaveLength(
		said,
	);
});

it.each([
	["一直没回来", () => new Promise<Attachment[]>(() => undefined)],
	["读取失败", () => Promise.reject(new Error("offline"))],
])("附件列表%s：照常能删，不再补那一句", async (_, files) => {
	vi.mocked(listThreadAttachments).mockImplementation(files);
	render(
		<QueryClientProvider client={new QueryClient()}>
			<ConfirmHost />
		</QueryClientProvider>,
	);
	await act(async () => {
		void confirmDeleteThread(i18n.t, "T-1", "重连");
	});
	await screen.findByText(/找不回来/);
	expect(screen.getByTestId("confirm-ok")).toBeEnabled();
	expect(screen.queryByText(i18n.t("thread.deleteForksLose"))).toBeNull();
});
