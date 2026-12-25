/** PR 详情（T24）：过时标注、没有重跑 / 合并、分析只放进输入框、头提交变了就停下。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import i18n from "../../i18n";
import {
	getComposerDraft,
	patchComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import { PrChip } from "./PrChip";

const A = "a".repeat(40);
const B = "b".repeat(40);
const PULL: Schemas["ThreadPull"] = {
	repo: "o/r",
	number: 7,
	title: "修复登录",
	state: "open",
	draft: false,
	url: "https://github.com/o/r/pull/7",
	checks: "failure",
	listening: true,
};

function failed(sha: string, jobId?: number): Schemas["GitHubCommitChecks"] {
	return {
		sha,
		state: "failure",
		failureCount: 1,
		failures: [
			{
				id: `check_run:${sha}`,
				name: `job-${sha[0]}`,
				conclusion: "failure",
				url: "https://github.com/o/r/runs/1",
				...(jobId && { jobId }),
				steps: jobId ? ["Run tests"] : [],
			},
		],
	};
}

function detail(
	headSha: string,
	commits: Schemas["GitHubCommitChecks"][],
): Schemas["GitHubPullDetail"] {
	return {
		repo: "o/r",
		number: 7,
		title: "修复登录",
		url: PULL.url,
		state: "open",
		headSha,
		commits,
		reviews: {
			total: 1,
			incomplete: false,
			threads: [
				{
					id: "t1",
					path: "src/a.ts",
					line: 3,
					outdated: false,
					author: "alice",
					body: "看这里 ![x](https://evil.test/p.png)",
					url: `${PULL.url}#discussion_r1`,
					createdAt: 0,
					replies: 0,
				},
			],
		},
	};
}

/** 下一次详情请求的应答；日志应答固定。 */
let current: Schemas["GitHubPullDetail"];
let logStatus: { status: number; code: string } | null;
const requests: string[] = [];

function open() {
	render(
		<QueryClientProvider client={new QueryClient()}>
			<PrChip threadId="T-1" pull={PULL} />
		</QueryClientProvider>,
	);
	fireEvent.click(screen.getByTestId("pr-chip"));
	fireEvent.click(screen.getByRole("menuitem", { name: "详情" }));
}

const section = (name: RegExp) => screen.getByRole("region", { name });
const analyze = (name: RegExp) =>
	fireEvent.click(
		within(section(name)).getByRole("button", { name: "让当前线程分析" }),
	);

beforeEach(async () => {
	await i18n.changeLanguage("zh-CN");
	resetComposerDrafts();
	requests.length = 0;
	logStatus = null;
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			requests.push(`${req.method} ${new URL(req.url).pathname}`);
			if (!req.url.includes("/log")) return Response.json(current);
			if (logStatus)
				return Response.json(
					{ code: logStatus.code, message: "x" },
					{ status: logStatus.status },
				);
			return Response.json({ headSha: A, tail: "boom", truncated: false });
		}),
	);
});
afterEach(() => {
	vi.unstubAllGlobals();
	resetComposerDrafts();
});

describe("PullDetailDialog", () => {
	it("头提交的失败带步骤与日志；旧提交标「已过时」，里面没有任何按钮或链接；全程没有重跑与合并", async () => {
		current = detail(A, [failed(A, 1), failed(B)]);
		open();
		expect(await screen.findByTestId("pull-log")).toHaveTextContent("boom");
		expect(screen.getByTestId("pull-head")).toHaveTextContent("aaaaaaa");
		const checks = screen.getAllByTestId("pull-check");
		expect(checks).toHaveLength(1);
		expect(checks[0]).toHaveTextContent("失败步骤：Run tests");

		const stale = screen.getByTestId("pull-stale");
		expect(stale).toHaveTextContent("已过时");
		expect(stale).toHaveTextContent("job-b");
		expect(within(stale).queryAllByRole("button")).toEqual([]);
		expect(within(stale).queryAllByRole("link")).toEqual([]);

		const dialog = screen.getByRole("dialog");
		for (const el of [
			...within(dialog).getAllByRole("button"),
			...within(dialog).getAllByRole("link"),
		])
			expect(el.getAttribute("aria-label") ?? el.textContent).not.toMatch(
				/重跑|重新运行|合并|rerun|re-run|merge/i,
			);
		// 评审意见里的图直接显示，不带来源地址
		expect(dialog.querySelector("img")).toHaveAttribute(
			"referrerpolicy",
			"no-referrer",
		);
		expect(requests.every((r) => r.startsWith("GET "))).toBe(true);
	});

	it("让当前线程分析：重新查过后把链接、步骤与日志放进输入框并关掉对话框，不发送；同样的内容不重复放", async () => {
		current = detail(A, [failed(A, 1)]);
		open();
		await screen.findByTestId("pull-log");
		analyze(/^CI/);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		const text = getComposerDraft("T-1").insert?.text ?? "";
		expect(text).toContain(`PR：${PULL.url}`);
		expect(text).toContain("失败步骤：`Run tests`");
		expect(text).toContain("```text\nboom\n```");
		expect(requests.every((r) => r.startsWith("GET "))).toBe(true);

		// 输入区收下后再点一次
		patchComposerDraft("T-1", { insert: null, text });
		fireEvent.click(screen.getByTestId("pr-chip"));
		fireEvent.click(screen.getByRole("menuitem", { name: "详情" }));
		await screen.findByTestId("pull-log");
		analyze(/^CI/);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(getComposerDraft("T-1").insert).toBeNull();
	});

	it("点分析时头提交已经变了：不放进输入框，刷新内容，旧提交变成「已过时」且只出现一次", async () => {
		current = detail(A, [failed(A, 1)]);
		open();
		await screen.findByTestId("pull-log");
		current = detail(B, [failed(B, 2), failed(A)]);
		analyze(/^CI/);
		expect(await screen.findByText(/^PR 有了新的头提交/)).toBeInTheDocument();
		expect(getComposerDraft("T-1").insert).toBeNull();
		const stale = screen.getAllByTestId("pull-stale");
		expect(stale.map((e) => e.dataset.sha)).toEqual([A]);
		expect(screen.getByTestId("pull-head")).toHaveTextContent("bbbbbbb");
	});

	it("读日志时服务端报提交已过时：不放进输入框；日志只是读不到时照常放入并写明原因", async () => {
		current = detail(A, [failed(A, 1)]);
		logStatus = { status: 409, code: "check_outdated" };
		open();
		await screen.findByTestId("pull-check");
		analyze(/^CI/);
		expect(await screen.findByText(/^PR 有了新的头提交/)).toBeInTheDocument();
		expect(getComposerDraft("T-1").insert).toBeNull();

		logStatus = { status: 404, code: "log_unavailable" };
		await waitFor(() =>
			expect(
				within(section(/^CI/)).getByRole("button", { name: "让当前线程分析" }),
			).toBeEnabled(),
		);
		analyze(/^CI/);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(getComposerDraft("T-1").insert?.text).toContain(
			"日志读取失败：日志读不到",
		);
	});

	it("评审意见的分析只带意见，正文在引用块里", async () => {
		current = detail(A, [
			{ sha: A, state: "success", failureCount: 0, failures: [] },
		]);
		open();
		await screen.findByTestId("pull-review");
		analyze(/^未解决的评审意见/);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		const text = getComposerDraft("T-1").insert?.text ?? "";
		expect(text).toContain("`alice` 对 `src/a.ts:3` 的评审意见");
		expect(text).toContain("\n> 看这里");
	});
});
