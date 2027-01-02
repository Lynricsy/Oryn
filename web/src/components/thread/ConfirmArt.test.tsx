/** 删线程的确认框：分叉出去的线程还在用它的附件时才多说一句。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
} from "@testing-library/react";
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

function mount() {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	render(
		<QueryClientProvider client={client}>
			<ConfirmHost />
		</QueryClientProvider>,
	);
	return client;
}
const sure = () => screen.queryByText(i18n.t("thread.deleteForksLose"));
const maybe = () => screen.queryByText(i18n.t("thread.deleteForksMayLose"));

it("等到了附件列表：分叉还在用才说，没有就不说", async () => {
	for (const inForks of [true, false]) {
		vi.mocked(listThreadAttachments).mockResolvedValue([file(inForks)]);
		const client = mount();
		await act(async () => {
			void confirmDeleteThread(i18n.t, client, "T-1", "重连");
		});
		await screen.findByText(/找不回来/);
		expect(sure() !== null).toBe(inForks);
		expect(maybe()).toBeNull();
		act(() => settleConfirm(false));
		cleanup();
	}
});

it("200 毫秒没等到：写成「如果有」，之后列表到了也不再变", async () => {
	let arrive: (files: Attachment[]) => void = () => undefined;
	vi.mocked(listThreadAttachments).mockReturnValue(
		new Promise((done) => {
			arrive = done;
		}),
	);
	const client = mount();
	await act(async () => {
		void confirmDeleteThread(i18n.t, client, "T-1", "重连");
	});
	await screen.findByText(/找不回来/);
	expect(maybe()).not.toBeNull();
	await act(async () => arrive([file(true)]));
	expect(maybe()).not.toBeNull();
	expect(sure()).toBeNull();
});

it("列表读取失败：也写成「如果有」，照常能删", async () => {
	vi.mocked(listThreadAttachments).mockRejectedValue(new Error("offline"));
	const client = mount();
	await act(async () => {
		void confirmDeleteThread(i18n.t, client, "T-1", "重连");
	});
	await screen.findByText(/找不回来/);
	expect(maybe()).not.toBeNull();
	expect(screen.getByTestId("confirm-ok")).toBeEnabled();
});

it("等的时候连点两次只问一次；刚取过的列表直接用", async () => {
	vi.mocked(listThreadAttachments)
		.mockReset()
		.mockResolvedValue([file(true)]);
	const client = mount();
	let first: Promise<boolean> | undefined;
	let second: Promise<boolean> | undefined;
	await act(async () => {
		first = confirmDeleteThread(i18n.t, client, "T-1", "重连");
		second = confirmDeleteThread(i18n.t, client, "T-1", "重连");
	});
	expect(await second).toBe(false);
	fireEvent.click(await screen.findByTestId("confirm-ok"));
	expect(await first).toBe(true);
	await act(async () => {
		void confirmDeleteThread(i18n.t, client, "T-1", "重连");
	});
	await screen.findByText(/找不回来/);
	expect(sure()).not.toBeNull();
	expect(listThreadAttachments).toHaveBeenCalledTimes(1);
});
