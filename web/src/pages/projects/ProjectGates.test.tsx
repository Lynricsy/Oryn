/**
 * 推送、开 PR 前的检查（M15，项目设置「GitHub」分组）：开关点了就存，命令与标题走保存条；两边互不影响，
 * 别处改过的命令不被旧值盖掉；保存时命令去空白、空命令省略、标题去 `##` 与空行。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Project } from "../../api/client";
import i18n from "../../i18n";
import { normalizeGates, ProjectGatesCard } from "./ProjectGates";

const T = (k: string) => i18n.t(k as "common.copy");

const PROJECT: Project = {
	id: "prj_1",
	name: "widgets",
	repoUrl: "https://github.com/acme/widgets",
	shallowClone: false,
	keepUnpushed: true,
	snapshots: true,
	warmOrbs: 0,
	untrustedCredentials: [],
	createdAt: 1,
	updatedAt: 1,
	github: {
		repoId: 42,
		fullName: "acme/widgets",
		bound: true,
		listen: { reviews: true, comments: true, ci: true },
	},
};

/** 服务端上的项目；PATCH 按发来的改，`updatedAt` 对不上时和真的一样回 409。 */
let server: Project;
let patches: Record<string, unknown>[];
let fail = false;

function renderCard(project: Project) {
	server = structuredClone(project);
	patches = [];
	fail = false;
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: Request) => {
			if (input.method === "GET") return Response.json(server);
			if (fail)
				return Response.json(
					{ code: "internal", message: "boom" },
					{ status: 500 },
				);
			const { ifUpdatedAt, ...body } =
				(await input.json()) as Partial<Project> & {
					ifUpdatedAt?: number;
				};
			if (ifUpdatedAt !== server.updatedAt)
				return Response.json(
					{ code: "project_changed", message: "changed" },
					{ status: 409 },
				);
			patches.push(body);
			server = { ...server, ...body, updatedAt: server.updatedAt + 1 };
			return Response.json(server);
		}),
	);
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<ProjectGatesCard project={project} />
		</QueryClientProvider>,
	);
}

const save = () => screen.getByRole("button", { name: T("common.save") });
const toggle = (k: string) => screen.getByRole("switch", { name: T(k) });
const area = (k: string) => screen.getByRole("textbox", { name: T(k) });
const noArea = (k: string) =>
	expect(screen.queryByRole("textbox", { name: T(k) })).toBeNull();
const type = (k: string, value: string) =>
	fireEvent.change(area(k), { target: { value } });

const ON: Project = {
	...PROJECT,
	githubGates: {
		push: true,
		pr: false,
		fixCmd: "bun run format",
		checkCmd: "bun run check",
		prHeadings: ["Summary"],
		requireClosingRef: true,
	},
};

afterEach(() => {
	vi.unstubAllGlobals();
});

describe("推送和开 PR 前先检查", () => {
	it("两个都关着：只有两行开关，没有命令框，也没有保存", () => {
		renderCard(PROJECT);
		expect(toggle("github.gates.push")).not.toBeChecked();
		expect(toggle("github.gates.pr")).not.toBeChecked();
		noArea("github.gates.checkCmd");
		expect(screen.queryByTestId("save-bar")).toBeNull();
	});

	it("开关点了就存，存过的命令原样带上；打开后才出现用得上的几行", async () => {
		renderCard({
			...PROJECT,
			githubGates: { push: false, pr: false, checkCmd: "make check" },
		});
		fireEvent.click(toggle("github.gates.push"));
		await waitFor(() => expect(patches).toHaveLength(1));
		expect(patches[0]?.githubGates).toMatchObject({
			push: true,
			pr: false,
			checkCmd: "make check",
		});
		await waitFor(() =>
			expect(area("github.gates.checkCmd")).toHaveValue("make check"),
		);
		noArea("github.gates.testCmd");
		fireEvent.click(toggle("github.gates.pr"));
		await waitFor(() => expect(patches).toHaveLength(2));
		expect(patches[1]?.githubGates).toMatchObject({ push: true, pr: true });
		expect(area("github.gates.testCmd")).toBeInTheDocument();
		expect(toggle("github.gates.requireClosingRef")).not.toBeChecked();
	});

	it("命令写到一半去点开关：只存开关，字留着，保存条写明是哪一项", async () => {
		renderCard(ON);
		type("github.gates.checkCmd", "  make check  ");
		expect(screen.getByTestId("save-bar")).toHaveTextContent(
			T("github.gates.checkCmd"),
		);
		fireEvent.click(toggle("github.gates.push"));
		await waitFor(() => expect(patches).toHaveLength(1));
		expect(patches[0]?.githubGates).toMatchObject({
			push: false,
			checkCmd: "bun run check",
		});
		// 两个都关了，没存的那几行也还在
		await waitFor(() => expect(toggle("github.gates.push")).not.toBeChecked());
		expect(area("github.gates.checkCmd")).toHaveValue("  make check  ");
		fireEvent.click(save());
		await waitFor(() => expect(patches).toHaveLength(2));
		expect(patches[1]?.githubGates).toMatchObject({
			push: false,
			checkCmd: "make check",
		});
		await waitFor(() => noArea("github.gates.checkCmd"));
	});

	it("别处刚改过命令：点开关不会把旧命令写回去", async () => {
		renderCard(ON);
		server = {
			...server,
			updatedAt: 9,
			githubGates: { ...server.githubGates, checkCmd: "make lint" } as never,
		};
		fireEvent.click(toggle("github.gates.pr"));
		await waitFor(() => expect(patches).toHaveLength(1));
		expect(patches[0]?.githubGates).toMatchObject({
			pr: true,
			checkCmd: "make lint",
		});
	});

	it("开关没存成：弹回去，并写出原因", async () => {
		renderCard(ON);
		fail = true;
		fireEvent.click(toggle("github.gates.pr"));
		expect(await screen.findByRole("alert")).toBeInTheDocument();
		expect(toggle("github.gates.pr")).not.toBeChecked();
	});

	it("清空命令后保存时省略该命令；标题去掉 ## 与空行", async () => {
		renderCard({
			...ON,
			githubGates: { ...ON.githubGates, pr: true } as never,
		});
		expect(area("github.gates.prHeadings")).toHaveValue("Summary");
		type("github.gates.fixCmd", "");
		type("github.gates.prHeadings", "## Repro\n\nCause\n  Fix  ");
		fireEvent.click(save());
		await waitFor(() => expect(patches).toHaveLength(1));
		expect(patches[0]?.githubGates).toEqual({
			push: true,
			pr: true,
			checkCmd: "bun run check",
			prHeadings: ["Repro", "Cause", "Fix"],
			requireClosingRef: true,
		});
	});

	it("清空测试命令还没保存就关掉开 PR 前：那几行留着，和保存条一致，还原后再收", async () => {
		renderCard({
			...ON,
			githubGates: {
				push: false,
				pr: true,
				testCmd: "bun run test",
			} as never,
		});
		type("github.gates.testCmd", "");
		fireEvent.click(toggle("github.gates.pr"));
		await waitFor(() => expect(patches).toHaveLength(1));
		await waitFor(() => expect(toggle("github.gates.pr")).not.toBeChecked());
		expect(area("github.gates.testCmd")).toHaveValue("");
		expect(screen.getByTestId("save-bar")).toHaveTextContent(
			T("github.gates.testCmd"),
		);
		fireEvent.click(screen.getByRole("button", { name: T("saveBar.reset") }));
		await waitFor(() => noArea("github.gates.testCmd"));
	});

	it("打开了检查却一条命令都没有：写明还没填，存了命令才消失", async () => {
		renderCard({ ...ON, githubGates: undefined });
		const hint = () => screen.queryByText(T("github.gates.noCmd"));
		expect(hint()).toBeNull();
		fireEvent.click(toggle("github.gates.push"));
		await waitFor(() => expect(hint()).toBeInTheDocument());
		type("github.gates.checkCmd", "make check");
		expect(hint()).toBeInTheDocument();
		fireEvent.click(save());
		await waitFor(() => expect(hint()).toBeNull());
	});

	it("非 GitHub 项目：没有这张卡", () => {
		const { github: _g, ...plain } = PROJECT;
		renderCard({ ...plain, repoUrl: "https://gitlab.com/acme/widgets" });
		expect(screen.queryByTestId("project-gates")).toBeNull();
	});
});

describe("normalizeGates", () => {
	it("命令去空白、空命令省略；标题去掉 ## 前缀与空行", () => {
		expect(
			normalizeGates({
				push: false,
				pr: true,
				fixCmd: "   ",
				testCmd: " t ",
				prHeadings: ["### Why", "", " ## How "],
			}),
		).toEqual({
			push: false,
			pr: true,
			testCmd: "t",
			prHeadings: ["Why", "How"],
			requireClosingRef: false,
		});
	});
});
