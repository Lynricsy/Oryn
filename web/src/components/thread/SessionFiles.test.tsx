import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
import type { Schemas } from "../../api/client";
import "../../i18n";
import { InfoLayers } from "./info-parts";
import { SessionFilesNote, SessionFilesRow } from "./SessionFiles";

const T = "T-session-files";

function mount(data: Schemas["SessionFiles"]) {
	vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
		Response.json(data),
	);
	render(
		<QueryClientProvider client={new QueryClient()}>
			<InfoLayers resetKey="t" label="信息" compact={false}>
				<SessionFilesRow threadId={T} />
			</InfoLayers>
			<div data-testid="note">
				<SessionFilesNote threadId={T} />
			</div>
		</QueryClientProvider>,
	);
}

/** 展开状态会记住，别的用例可能已经点开过。 */
async function expand() {
	const row = screen.getByRole("button", { name: /引用的文件/ });
	if (row.getAttribute("aria-expanded") !== "true") await userEvent.click(row);
}

afterEach(() => vi.restoreAllMocks());

test("没存好时写明原因，已存好的部分照样说清楚", async () => {
	mount({ files: 3, bytes: 2048, pending: "disk_full" });
	expect(await screen.findByText("还没存好")).toBeVisible();
	await expand();
	expect(screen.getByText(/服务器的磁盘快满了/)).toBeVisible();
	expect(screen.getByText(/之前存好的 3 个文件/)).toBeVisible();
	const note = screen.getByTestId("note");
	expect(note).toHaveTextContent("3 个文件");
	expect(note).toHaveTextContent("没来得及保存");
});

test("都存好时只写个数、点不开，也不提没存好", async () => {
	mount({ files: 14, bytes: 10 });
	const row = await screen.findByTestId("session-files-row");
	expect(row).toHaveTextContent("引用的文件14");
	expect(screen.queryByRole("button")).toBeNull();
	expect(screen.queryByText("还没存好")).toBeNull();
	expect(screen.getByTestId("note")).not.toHaveTextContent("没来得及保存");
});

test("内容读不出来时写明是哪个文件，不算进能放回的", async () => {
	mount({
		files: 3,
		bytes: 2048,
		missing: 1,
		missingPaths: ["2026_a/local/plan.md"],
	});
	expect(await screen.findByText("1 个读不出来")).toBeVisible();
	await expand();
	const lost = screen.getByTestId("session-files-missing");
	expect(lost).toHaveTextContent("丢失或损坏");
	expect(lost).toHaveTextContent("local://plan.md");
	const note = screen.getByTestId("note");
	expect(note).toHaveTextContent("2 个文件");
	expect(note).toHaveTextContent("另有 1 个存过的文件");
});
