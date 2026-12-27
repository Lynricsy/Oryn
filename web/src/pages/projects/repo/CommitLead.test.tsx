/** 同一条线程，左侧栏与仓库页认出来的必须是同一个人：名字、头像都一样。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import type { Schemas, Thread } from "../../../api/client";
import { identityKeys } from "../../../api/identity-queries";
import { ThreadFace } from "../../../components/rail/thread-face";
import { CommitLead } from "./CommitLead";

afterEach(cleanup);

const COMMIT = {
	sha: "a".repeat(40),
	shortSha: "aaaaaaa",
	subject: "x",
	authorName: "Ann",
	authorEmail: "ann@example.com",
	ts: 1,
} satisfies Schemas["ProjectRepoCommitSummary"];

function faces(
	thread: Pick<Thread, "agentRole" | "modelRole" | "modelRoleAlias">,
	role: Schemas["ProjectRepoRole"],
) {
	const qc = new QueryClient({
		defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY } },
	});
	qc.setQueryData(identityKeys.roles, {
		roles: [
			{ role: "Cyrene", inCycle: true, avatarIcon: "🌸" },
			{ role: "plain", inCycle: true },
		],
	});
	qc.setQueryData(identityKeys.agents, {
		agents: [{ name: "task", source: "bundled", avatarIcon: "🛠️" }],
	});
	const { container } = render(
		<QueryClientProvider client={qc}>
			<ThreadFace thread={thread} size={20} />
			<CommitLead commit={{ ...COMMIT, role }} size={20} />
		</QueryClientProvider>,
	);
	const [side, repo] = [...container.children] as HTMLElement[];
	const got = [side, repo].map((e) => [
		e?.title,
		e?.querySelector("span, img, svg")?.outerHTML,
	]);
	expect(got[1]).toEqual(got[0]);
	return `${got[0]?.[0]} ${side?.textContent}`;
}

it("agent 与 role 都有时两边都认 agent", () => {
	expect(
		faces(
			{ agentRole: "task", modelRole: "Cyrene" },
			{ role: "task", agent: true },
		),
	).toBe("task 🛠️");
});

it("agent 是 default 就是没有指定，两边都认 role", () => {
	expect(
		faces({ agentRole: "default", modelRole: "Cyrene" }, { role: "Cyrene" }),
	).toBe("Cyrene 🌸");
	cleanup();
	// 没有 role 时也不写 default
	expect(
		render(
			<QueryClientProvider client={new QueryClient()}>
				<ThreadFace thread={{ agentRole: "default" }} size={20} />
			</QueryClientProvider>,
		).container.querySelector("[title]"),
	).toHaveAttribute("title", "Agent");
});

it("role 自己没设头像：指向的别名有就用别名的；都没有时是默认头像、自己的名字", () => {
	expect(
		faces(
			{ modelRole: "slow", modelRoleAlias: "Cyrene" },
			{ role: "slow", alias: "Cyrene" },
		),
	).toBe("Cyrene 🌸");
	cleanup();
	expect(faces({ modelRole: "plain" }, { role: "plain" })).toMatch(/^plain /);
});
