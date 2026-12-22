/**
 * github_ci_wait / github_ci_ack 卡片：按 Contract 的 CIWaitDetails 渲染。
 * 运行中（部分结果）列出进行中 / 排队的检查与已运行时长；结束后按结局给读数与说明，失败项置顶并附日志尾；
 * 检查多时收起通过的；details 缺失时退回文本。确认卡列出记下的与被忽略的 id。
 */
import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import i18n from "../../i18n";
import { resolveToolRenderer } from "../registry";
import { ToolView } from "../ToolView";
import type { ToolResultLike } from "../types";
import { githubCiAckRenderer, githubCiWaitRenderer } from "./github-ci";

const T0 = Date.parse("2026-12-07T09:00:00Z");
const PR_URL = "https://github.com/o/r/pull/42";

type Check = Record<string, unknown>;

function check(
	id: number,
	name: string,
	status: string,
	conclusion?: string,
	extra: Check = {},
): Check {
	return {
		id: `check_run:${id}`,
		name,
		workflow: "CI",
		status,
		...(conclusion ? { conclusion } : {}),
		url: `https://github.com/o/r/actions/runs/1/job/${id}`,
		...extra,
	};
}

function counts(checks: readonly Check[]): Record<string, number> {
	const c = {
		total: checks.length,
		queued: 0,
		inProgress: 0,
		success: 0,
		failure: 0,
		skipped: 0,
		neutral: 0,
	};
	for (const x of checks) {
		if (x.status === "queued") c.queued++;
		else if (x.status === "in_progress") c.inProgress++;
		else if (x.conclusion === "success") c.success++;
		else if (x.conclusion === "skipped") c.skipped++;
		else if (x.conclusion === "neutral") c.neutral++;
		else c.failure++;
	}
	return c;
}

function details(
	phase: string,
	state: string,
	checks: Check[],
	extra: Record<string, unknown> = {},
): Record<string, unknown> {
	return {
		repo: "o/r",
		number: 42,
		title: "rpc: resume subscriptions",
		url: PR_URL,
		headSha: "8b0d4e7a91c2f00e1234",
		prState: "open",
		state,
		version: "v1",
		checks,
		counts: counts(checks),
		phase,
		startedAt: T0,
		elapsedMs: 95_000,
		...extra,
	};
}

const res = (text: string, d?: unknown, isError = false): ToolResultLike => ({
	content: [{ type: "text", text }],
	details: d,
	isError,
});

const q = (c: HTMLElement, sel: string) => c.querySelector(sel);

beforeEach(() => {
	i18n.changeLanguage("zh-CN");
});

describe("github_ci_wait 卡片", () => {
	it("注册到各自的渲染器", () => {
		expect(resolveToolRenderer("github_ci_wait")).toBe(githubCiWaitRenderer);
		expect(resolveToolRenderer("github_ci_ack")).toBe(githubCiAckRenderer);
	});

	it("等待中：部分结果列出进行中与排队的检查、已运行时长，读数是进度", () => {
		const checks = [
			check(2, "unit", "in_progress", undefined, { startedAt: T0 + 5_000 }),
			check(3, "e2e", "queued"),
			check(1, "lint", "completed", "success", {
				startedAt: T0,
				completedAt: T0 + 41_000,
			}),
		];
		const { container } = render(
			<ToolView
				name="github_ci_wait"
				args={{ number: 42 }}
				running
				partialResult={res(
					"o/r#42: 1/3 done",
					details("waiting", "pending", checks),
				)}
				defaultOpen
			/>,
		);
		expect(q(container, ".tv-sum")).toHaveTextContent("o/r#42");
		expect(q(container, ".tv-meta")).toHaveTextContent("1/3");
		expect(
			screen.getByRole("img", { name: "1/3 项检查已结束" }),
		).toBeInTheDocument();
		expect(q(container, ".tv-ci-head")).toHaveTextContent("等待中");
		expect(q(container, ".tv-ci-head")).toHaveTextContent("8b0d4e7");
		expect(q(container, ".tv-ci-head")).toHaveTextContent("已等待 1m 35s");
		expect(
			screen.getByRole("link", { name: /rpc: resume subscriptions/ }),
		).toHaveAttribute("href", PR_URL);
		const rows = container.querySelectorAll(".tv-ci-check");
		expect([...rows].map((r) => r.textContent)).toEqual([
			expect.stringContaining("unit"),
			expect.stringContaining("e2e"),
			expect.stringContaining("lint"),
		]);
		expect(rows[0]).toHaveTextContent("已运行 1m 30s");
		expect(rows[2]).toHaveTextContent("41s");
		expect(screen.getByRole("img", { name: "进行中" })).toBeInTheDocument();
		expect(screen.getByRole("img", { name: "排队中" })).toBeInTheDocument();
		expect(q(container, ".tv-ci-counts")).toHaveTextContent("1 项排队");
		// 运行中没有模型报告
		expect(q(container, ".tv-rawreport")).toBeNull();
	});

	it("等 GitHub 额度恢复：写明恢复时刻，仍列出用尽前的检查", () => {
		const until = new Date(2026, 11, 22, 11, 29).getTime();
		const { container } = render(
			<ToolView
				name="github_ci_wait"
				args={{ number: 42 }}
				running
				partialResult={res(
					"quota",
					details("waiting", "pending", [check(2, "unit", "in_progress")], {
						rateLimitedUntil: until,
					}),
				)}
				defaultOpen
			/>,
		);
		expect(q(container, ".tv-note")).toHaveTextContent(
			"GitHub API 额度用尽，11:29 恢复后自动继续",
		);
		expect(container.querySelectorAll(".tv-ci-check")).toHaveLength(1);
	});

	it("全部通过：读数是结局，附模型收到的报告", () => {
		const checks = [
			check(1, "lint", "completed", "success"),
			check(2, "unit", "completed", "success"),
			check(3, "docs", "completed", "skipped"),
		];
		const { container } = render(
			<ToolView
				name="github_ci_wait"
				args={{}}
				result={res(
					"CI passed for o/r#42.",
					details("done", "success", checks),
				)}
				defaultOpen
			/>,
		);
		expect(q(container, ".tv-meta .tv-meta-ok")).toHaveTextContent("全部通过");
		expect(q(container, ".tv-ci-head")).toHaveTextContent("全部通过");
		expect(q(container, ".tv-ci-counts")).toHaveTextContent("2 项通过");
		expect(q(container, ".tv-ci-counts")).toHaveTextContent("1 项跳过");
		expect(q(container, ".tv-ci-logs")).toBeNull();
		expect(q(container, ".tv-rawreport")).toHaveTextContent(
			"CI passed for o/r#42.",
		);
	});

	it("失败：失败项置顶高亮，日志尾等宽可读，截断与没有日志都写明", () => {
		const checks = [
			check(1, "lint", "completed", "success"),
			check(3, "e2e", "completed", "failure"),
			check(4, "build (arm64)", "completed", "timed_out"),
		];
		const failures = [
			{
				id: "check_run:3",
				name: "e2e",
				conclusion: "failure",
				url: "https://github.com/o/r/actions/runs/1/job/3",
				logTail:
					"FAIL e2e/reconnect.spec.ts\n  expected 3 entries, got 2\nError: Process completed with exit code 1.",
				logTruncated: true,
			},
			{
				id: "check_run:4",
				name: "build (arm64)",
				conclusion: "timed_out",
				url: "https://github.com/o/r/actions/runs/1/job/4",
			},
		];
		const { container } = render(
			<ToolView
				name="github_ci_wait"
				args={{ number: 42, repo: "o/r" }}
				result={res(
					"2 checks failed on o/r#42.",
					details("done", "failure", checks, { failures }),
				)}
				defaultOpen
			/>,
		);
		expect(q(container, ".tv-meta .tv-meta-err")).toHaveTextContent("2 个失败");
		const rows = container.querySelectorAll(".tv-ci-check");
		// Contract 的顺序之外再保证失败在前（稳定排序）
		expect(rows[0]).toHaveTextContent("e2e");
		expect(rows[1]).toHaveTextContent("build (arm64)");
		expect(rows[1]).toHaveTextContent("超时");
		expect(rows[2]).toHaveTextContent("lint");
		expect(rows[0]).toHaveClass("tv-gh-job--err");
		const logs = q(container, ".tv-ci-logs");
		expect(logs).toHaveAccessibleName("失败日志");
		const [first, second] = container.querySelectorAll(".tv-ci-log");
		expect(first?.querySelector("pre")).toHaveTextContent(
			"expected 3 entries, got 2",
		);
		expect(first).toHaveTextContent("日志较长，只显示末尾");
		expect(screen.getByRole("link", { name: "完整日志" })).toHaveAttribute(
			"href",
			"https://github.com/o/r/actions/runs/1/job/3",
		);
		expect(second).toHaveTextContent("没有附日志");
	});

	it("长日志尾默认只露末尾（失败原因所在），前面的行可展开", () => {
		const logTail = Array.from({ length: 30 }, (_, i) => `line ${i + 1}`).join(
			"\n",
		);
		const failures = [
			{ id: "check_run:3", name: "e2e", conclusion: "failure", logTail },
		];
		const { container } = render(
			<ToolView
				name="github_ci_wait"
				args={{}}
				result={res(
					"1 failed.",
					details(
						"done",
						"failure",
						[check(3, "e2e", "completed", "failure")],
						{
							failures,
						},
					),
				)}
				defaultOpen
			/>,
		);
		const pre = () => container.querySelector(".tv-ci-log pre");
		expect(pre()).toHaveTextContent("line 30");
		expect(pre()).not.toHaveTextContent("line 16");
		fireEvent.click(screen.getByRole("button", { name: /还有 16 行/ }));
		expect(pre()).toHaveTextContent("line 1");
		expect(pre()?.textContent?.split("\n")).toHaveLength(30);
	});

	it("超时：读数标黄，写明仍有检查没跑完", () => {
		const checks = [
			check(1, "lint", "completed", "success"),
			check(2, "e2e", "in_progress", undefined, { startedAt: T0 }),
		];
		const { container } = render(
			<ToolView
				name="github_ci_wait"
				args={{ timeout_minutes: 5 }}
				result={res(
					"Timed out.",
					details("timeout", "pending", checks, { elapsedMs: 300_000 }),
				)}
				defaultOpen
			/>,
		);
		expect(q(container, ".tv-meta .tv-meta-warn")).toHaveTextContent(
			"等待超时",
		);
		expect(q(container, ".tv-note--warn")).toHaveTextContent(
			"等到超时，仍有检查没跑完",
		);
		expect(q(container, ".tv-kv, .tv-kvgrid") ?? container).toHaveTextContent(
			"5 分钟",
		);
	});

	it("转入后台：快照不写「等待中」，说明最终结论看后台任务，头部带任务标记", () => {
		const checks = [
			check(1, "lint", "completed", "success"),
			check(2, "e2e", "in_progress", undefined, { startedAt: T0 }),
		];
		const { container } = render(
			<ToolView
				name="github_ci_wait"
				args={{}}
				result={res(
					"[backgrounded as bg_1 (incoming message)]",
					details("waiting", "pending", checks, {
						async: { state: "running", jobId: "bg_1", type: "extension" },
					}),
				)}
				job={{
					id: "bg_1",
					status: "completed",
					output: "CI passed on 8b0d4e7",
				}}
				defaultOpen
			/>,
		);
		expect(q(container, ".tv-ci-head")).toHaveTextContent("已转入后台");
		expect(q(container, ".tv-ci-head")).not.toHaveTextContent("等待中");
		expect(q(container, ".tv-note")).toHaveTextContent("最终结论看后台任务");
		expect(q(container, ".tv-job")).toHaveTextContent("后台已完成");
		expect(q(container, ".tv-jobout")).toHaveTextContent(
			"CI passed on 8b0d4e7",
		);
	});

	it("头提交变了 / PR 已合并：按 closed 的原因说明", () => {
		const checks = [check(1, "lint", "completed", "success")];
		const { container, rerender } = render(
			<ToolView
				name="github_ci_wait"
				args={{}}
				result={res(
					"Head changed.",
					details("closed", "pending", checks, { headChanged: true }),
				)}
				defaultOpen
			/>,
		);
		expect(q(container, ".tv-meta")).toHaveTextContent("头提交已变");
		expect(q(container, ".tv-note")).toHaveTextContent("有新提交推上来");
		rerender(
			<ToolView
				name="github_ci_wait"
				args={{}}
				result={res(
					"Merged.",
					details("closed", "success", checks, { prState: "merged" }),
				)}
				defaultOpen
			/>,
		);
		expect(q(container, ".tv-meta")).toHaveTextContent("PR 已合并");
		expect(q(container, ".tv-note")).toHaveTextContent("PR 已合并，不再等待");
	});

	it("检查很多时收起通过的，失败的始终列出，可展开", () => {
		const checks = [
			check(99, "e2e", "completed", "failure"),
			...Array.from({ length: 10 }, (_, i) =>
				check(i + 1, `unit ${i + 1}`, "completed", "success"),
			),
		];
		const { container } = render(
			<ToolView
				name="github_ci_wait"
				args={{}}
				result={res("1 failed.", details("done", "failure", checks))}
				defaultOpen
			/>,
		);
		expect(container.querySelectorAll(".tv-ci-check")).toHaveLength(1);
		const toggle = screen.getByRole("button", {
			name: "显示其余 10 项通过 / 跳过的检查",
		});
		expect(toggle).toHaveAttribute("aria-expanded", "false");
		fireEvent.click(toggle);
		expect(container.querySelectorAll(".tv-ci-check")).toHaveLength(11);
		expect(
			screen.getByRole("button", { name: "收起通过的检查" }),
		).toHaveAttribute("aria-expanded", "true");
	});

	it("details 缺失：结果退回文本，运行中显示进度行，错误照错误显示", () => {
		const done = render(
			<ToolView
				name="github_ci_wait"
				args={{}}
				result={res("CI passed for o/r#42.")}
				defaultOpen
			/>,
		);
		expect(done.container.querySelector(".tv-body")).toHaveTextContent(
			"CI passed for o/r#42.",
		);
		expect(q(done.container, ".tv-sum")).toHaveTextContent("当前 PR");
		expect(q(done.container, ".tv-meta")?.textContent ?? "").toBe("");
		done.unmount();

		const live = render(
			<ToolView
				name="github_ci_wait"
				args={{ number: 7 }}
				running
				partialResult={res("o/r#7: waiting for checks")}
				defaultOpen
			/>,
		);
		expect(live.container).toHaveTextContent("o/r#7: waiting for checks");
		live.unmount();

		const failed = render(
			<ToolView
				name="github_ci_wait"
				args={{}}
				result={res("ambiguous_pr: 2 open PRs", undefined, true)}
				defaultOpen
			/>,
		);
		expect(q(failed.container, ".tv-errblock")).toHaveTextContent(
			"ambiguous_pr",
		);
	});

	it("还没有任何检查：等待中提示检查尚未出现", () => {
		const { container } = render(
			<ToolView
				name="github_ci_wait"
				args={{}}
				running
				partialResult={res("waiting", details("waiting", "none", []))}
				defaultOpen
			/>,
		);
		expect(container).toHaveTextContent("等待检查出现…");
	});
});

describe("github_ci_ack 卡片", () => {
	it("列出记下的与被忽略的 id，读数给两边的数量", () => {
		const { container } = render(
			<ToolView
				name="github_ci_ack"
				args={{ number: 42, ids: ["check_run:3", "check_run:1"] }}
				result={res("recorded 1, ignored 1", {
					recorded: ["check_run:3"],
					ignored: ["check_run:1"],
				})}
				defaultOpen
			/>,
		);
		expect(q(container, ".tv-sum")).toHaveTextContent("#42");
		expect(q(container, ".tv-sum")).toHaveTextContent("2 项检查");
		expect(q(container, ".tv-meta .tv-meta-ok")).toHaveTextContent("记录 1 项");
		expect(q(container, ".tv-meta .tv-meta-warn")).toHaveTextContent(
			"忽略 1 项",
		);
		const [recorded, ignored] = container.querySelectorAll(".tv-ci-ack");
		expect(recorded).toHaveTextContent("已记录");
		expect(recorded).toHaveTextContent("check_run:3");
		expect(ignored).toHaveTextContent("已忽略");
		expect(ignored).toHaveTextContent("check_run:1");
	});

	it("details 缺失时退回文本", () => {
		const { container } = render(
			<ToolView
				name="github_ci_ack"
				args={{ ids: ["status:9"] }}
				result={res("recorded status:9")}
				defaultOpen
			/>,
		);
		expect(container.querySelector(".tv-body")).toHaveTextContent(
			"recorded status:9",
		);
	});
});
