/** 「全部删除」确认框里的名单：只剩这份的标出来；没读完按最重的写；读不到时只写后果，不挡着删。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	cleanup,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../../api/client";
import i18n from "../../../i18n";
import { KeptCodeList } from "./KeptCodeList";

const T = (k: string, o?: object) => i18n.t(k as "common.copy", o as never);

function show(list: Schemas["KeptCodeList"] | null) {
	vi.stubGlobal(
		"fetch",
		vi.fn(async (r: Request) =>
			r.url.endsWith("/kept-code/list")
				? list
					? Response.json(list)
					: Response.json({ code: "internal", message: "x" }, { status: 500 })
				: Response.json({}, { status: 404 }),
		),
	);
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<KeptCodeList projectId="prj_1" count={2} />
		</QueryClientProvider>,
	);
}

afterEach(() => vi.unstubAllGlobals());

/** 名单下面此刻看得见的那句 */
const says = () =>
	[...screen.getByTestId("kept-code-list").querySelectorAll("p")]
		.filter((p) => p.getAttribute("aria-hidden") === "false")
		.map((p) => p.textContent)
		.join();

const item = (o: Partial<Schemas["KeptCodeItem"]>) => ({
	id: "kpr_1",
	path: "workspace/repo",
	savedAt: Date.now(),
	onlyCopy: false,
	commitCount: 2,
	changeCount: 0,
	...o,
});

describe("删除确认的名单", () => {
	it("写明线程、分支和没推送的数量，只剩这份的标出来；没列出来的给个数", async () => {
		show({
			items: [
				item({
					onlyCopy: true,
					branch: "fix/a",
					changeCount: 1,
					thread: { id: "T-1", title: "🔧 FIX: 改登录" },
				}),
				item({ id: "kpr_2", commitCount: undefined, changeCount: undefined }),
			],
			more: 3,
			moreOnlyCopy: 2,
		});
		expect(says()).toBe(T("keptCode.listBodyMixed"));
		const row = (await screen.findByText("改登录")).closest("li");
		if (!row) throw new Error("没有这一行");
		expect(row).not.toHaveTextContent("FIX");
		expect(row).toHaveTextContent("fix/a");
		expect(row).toHaveTextContent(T("keptCode.commits", { count: 2 }));
		expect(row).toHaveTextContent(T("keptCode.changes", { count: 1 }));
		expect(within(row).getByText(T("keptCode.onlyCopy"))).toBeInTheDocument();
		// 线程没了、内容读不出来的也列着
		const other = screen.getByText("workspace/repo", { selector: "p" });
		expect(other.closest("li")).toHaveTextContent(T("keptCode.unreadable"));
		expect(
			screen.getByText(T("keptCode.listMoreOnly", { count: 3, only: 2 })),
		).toBeInTheDocument();
		expect(says()).toBe(T("keptCode.listBodyMixed"));
	});

	it("全都只剩这份、全都不是：各有各的说法", async () => {
		show({ items: [item({ onlyCopy: true })], more: 0, moreOnlyCopy: 0 });
		await waitFor(() => expect(says()).toBe(T("keptCode.listBodyOnly")));
		cleanup();
		show({ items: [item({})], more: 0, moreOnlyCopy: 0 });
		await waitFor(() => expect(says()).toBe(T("keptCode.listBody")));
	});

	it("没全列出来：剩下的也全是只剩这份才说环境里没有了", async () => {
		const only = { items: [item({ onlyCopy: true })], more: 10 };
		show({ ...only, moreOnlyCopy: 10 });
		await waitFor(() => expect(says()).toBe(T("keptCode.listBodyOnly")));
		cleanup();
		show({ ...only, moreOnlyCopy: 9 });
		await screen.findByText("workspace/repo", { selector: "p" });
		expect(says()).toBe(T("keptCode.listBodyMixed"));
	});

	it("读出来是空的：写明已经没有了，不写后果", async () => {
		show({ items: [], more: 0, moreOnlyCopy: 0 });
		expect(
			await screen.findByText(T("keptCode.listEmpty")),
		).toBeInTheDocument();
		expect(says()).toBe("");
	});

	it("名单读不到：只写后果", async () => {
		show(null);
		await waitFor(() => expect(says()).toBe(T("keptCode.deleteAllBody")));
		expect(screen.queryByRole("list")).toBeNull();
	});
});
