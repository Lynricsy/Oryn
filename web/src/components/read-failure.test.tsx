/** 读取失败时各处的统一表现：给出原因与「重试」，不说成「还没有」，重试读到之后才显示空白文案。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import type { Space } from "../api/space-queries";
import i18n from "../i18n";
import { FollowUpsDialog } from "./assistant/FollowUpsDialog";
import { RemindersDialog } from "./assistant/RemindersDialog";
import { FileDiff } from "./changes/FileDiff";
import type { GitFileChange, GitFileDiff } from "./changes/git";
import { FileTree } from "./files/FileTree";
import { BotPicker } from "./room/RoomDialogs";
import { SpaceSchedules } from "./space/SpaceSchedules";

afterEach(() => vi.unstubAllGlobals());

const RETRY = "重试";
const space = { id: "spc_1", name: "空间" } as Space;

it.each<[string, string, ReactNode, unknown, string]>([
	[
		"提醒",
		"/api/v1/schedules",
		<RemindersDialog key="r" threadId="t1" onClose={() => {}} />,
		{ schedules: [] },
		"还没有提醒",
	],
	[
		"跟进",
		"/topics",
		<FollowUpsDialog key="f" onClose={() => {}} />,
		{ topics: [] },
		"还没有跟进",
	],
	[
		"空间的定时",
		"/api/v1/schedules",
		<SpaceSchedules key="s" space={space} />,
		{ schedules: [] },
		"这个空间还没有定时任务。",
	],
	[
		"选 Bot",
		"/bots",
		<BotPicker key="b" selected={[]} onChange={() => {}} />,
		{ bots: [] },
		"没有匹配的 Bot",
	],
])("%s：读取失败不说成空，重试后恢复", async (_name, path, node, ok, empty) => {
	let failing = true;
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: Request) => {
			if (!new URL(input.url).pathname.endsWith(path))
				return new Promise<Response>(() => {});
			return failing
				? Response.json(
						{ code: "internal", message: "database is locked" },
						{ status: 500 },
					)
				: Response.json(ok);
		}),
	);
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter>{node}</MemoryRouter>
		</QueryClientProvider>,
	);
	expect(await screen.findByRole("alert")).toHaveTextContent(
		i18n.t("loadState.failed"),
	);
	expect(screen.queryByText(empty)).toBeNull();
	failing = false;
	fireEvent.click(screen.getByRole("button", { name: RETRY }));
	expect(await screen.findByText(empty)).toBeInTheDocument();
	expect(screen.queryByRole("alert")).toBeNull();
});

it("文件 diff 没读到：重试重新拉取同一个文件", async () => {
	const load = vi
		.fn<() => Promise<GitFileDiff>>()
		.mockRejectedValueOnce(new Error("断了"))
		.mockResolvedValue({ kind: "binary" } as GitFileDiff);
	render(
		<FileDiff
			target={{ orbId: "o1", threadId: "t1", scope: { scope: "all" } }}
			file={{ path: "a.bin", status: "modified" } as GitFileChange}
			refresh={{ n: 0, bg: false }}
			source={{ key: "k", repo: "main", load }}
		/>,
	);
	fireEvent.click(await screen.findByRole("button", { name: RETRY }));
	expect(
		await screen.findByText(i18n.t("changes.diff.binary")),
	).toBeInTheDocument();
	expect(load).toHaveBeenCalledTimes(2);
});

it("目录没读到：重试的是那个目录", () => {
	const onRetry = vi.fn();
	render(
		<FileTree
			rootPath="/r"
			dirs={{ "/r": { status: "error", error: new Error("断了") } }}
			expanded={{}}
			selectedPath={null}
			caps={{
				write: true,
				mkdir: true,
				rename: true,
				upload: true,
				download: true,
			}}
			onToggle={() => {}}
			onRetry={onRetry}
			onOpen={() => {}}
			onAction={() => {}}
			onDropFiles={() => {}}
		/>,
	);
	fireEvent.click(screen.getByRole("button", { name: RETRY }));
	expect(onRetry).toHaveBeenCalledWith("/r");
});
