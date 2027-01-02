/** 项目表单的「从 GitHub 选择」（M14）：选中填入仓库地址与默认分支（已有默认分支不覆盖）；我的账号未连接时不出现。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Project } from "../../api/client";
import type { GitHubIdentity, GitHubStatus } from "../../api/github-queries";
import i18n from "../../i18n";
import { ProjectCreateForm } from "./ProjectCreateForm";
import type { GitHubRepo } from "./RepoPicker";
import { OverviewTab } from "./settings/OverviewTab";

const T = (k: string) => i18n.t(k as "common.copy");

const OCTO: GitHubIdentity = {
	login: "octo",
	githubId: 1,
	avatarUrl: "",
	status: "ok",
	connectedAt: 1,
};

const STATUS: GitHubStatus = {
	oauthApp: { clientId: "Ov23liTEST" },
	identities: { user: OCTO },
	automationIdentity: "user",
	callbackUrl: "https://oryn.example/api/v1/public/github/oauth/callback",
	webhookBase: "https://oryn.example",
	webUrl: "https://github.com",
};

const REPOS: GitHubRepo[] = [
	{
		id: 42,
		fullName: "acme/widgets",
		private: true,
		defaultBranch: "trunk",
		pushedAt: 2,
	},
	{ id: 43, fullName: "acme/docs", private: false, defaultBranch: "main" },
];

let repoQueries: string[];

const patch = vi.fn();

function renderEditor(status: GitHubStatus, project?: Project) {
	patch.mockClear();
	repoQueries = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: Request) => {
			const u = new URL(input.url);
			if (input.method === "PATCH") {
				patch(await input.json());
				return Response.json(project);
			}
			if (u.pathname === "/api/v1/github") return Response.json(status);
			if (u.pathname === "/api/v1/github/repos") {
				const q = u.searchParams.get("q") ?? "";
				repoQueries.push(q);
				return Response.json({
					repos: REPOS.filter((r) => r.fullName.includes(q)),
				});
			}
			if (u.pathname === "/api/v1/providers")
				return Response.json({ providers: [] });
			if (u.pathname === "/api/v1/browser-profiles")
				return Response.json({ profiles: [] });
			return Response.json({});
		}),
	);
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter>
				{project ? (
					<OverviewTab project={project} />
				) : (
					<ProjectCreateForm
						onSaved={() => undefined}
						onCancel={() => undefined}
					/>
				)}
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const repoInput = () =>
	screen.getByPlaceholderText("https://github.com/…") as HTMLInputElement;
const branchInput = () =>
	screen.getByPlaceholderText("main") as HTMLInputElement;

afterEach(() => {
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

describe("RepoPicker", () => {
	const repoUrl = "https://github.com/acme/widgets";
	function paused(bindStatus: NonNullable<Project["github"]>["bindStatus"]) {
		renderEditor(STATUS, {
			id: "prj_1",
			name: "widgets",
			repoUrl,
			shallowClone: false,
			keepUnpushed: true,
			snapshots: true,
			warmOrbs: 0,
			untrustedCredentials: [],
			createdAt: 1,
			updatedAt: 1,
			github: {
				repoId: 7,
				fullName: "acme/widgets",
				bound: false,
				bindStatus,
				listen: { comments: true, reviews: true, ci: true },
			},
		});
	}

	it.each(["org_restricted", "sso_required"] as const)(
		"概览按暂停原因引导恢复访问：%s",
		(reason) => {
			paused(reason);
			expect(screen.getByText(T(`errors.github_${reason}`))).toBeVisible();
			expect(screen.queryByText(T("github.project.moved"))).toBeNull();
		},
	);

	it("暂停时明确选择同名仓库才会提交新编号，手动改地址不沿用选择", async () => {
		paused("not_found");
		expect(screen.getByText(T("github.project.moved"))).toBeVisible();
		const save = () => screen.getByRole("button", { name: T("common.save") });
		const pick = async () => {
			fireEvent.click(
				await screen.findByRole("button", {
					name: T("github.repoPicker.button"),
				}),
			);
			fireEvent.click(
				await screen.findByRole("button", { name: /acme\/widgets/ }),
			);
		};
		await pick();
		fireEvent.click(save());
		await waitFor(() =>
			expect(patch).toHaveBeenCalledWith(
				expect.objectContaining({ repoUrl, confirmRepoId: 42 }),
			),
		);
		await pick();
		fireEvent.change(repoInput(), { target: { value: `${repoUrl}-new` } });
		fireEvent.click(save());
		await waitFor(() => expect(patch).toHaveBeenCalledTimes(2));
		expect(patch.mock.calls[1]?.[0]).not.toHaveProperty("confirmRepoId");
	});

	it("选中仓库：填入仓库地址与默认分支", async () => {
		renderEditor(STATUS);
		fireEvent.click(
			await screen.findByRole("button", {
				name: T("github.repoPicker.button"),
			}),
		);
		fireEvent.click(
			await screen.findByRole("button", { name: /acme\/widgets/ }),
		);
		expect(repoInput().value).toBe("https://github.com/acme/widgets");
		expect(branchInput().value).toBe("trunk");
		// 选中即关闭弹层
		expect(screen.queryByTestId("repo-picker")).toBeNull();
	});

	it("已有默认分支时不覆盖", async () => {
		renderEditor(STATUS);
		fireEvent.change(branchInput(), { target: { value: "release" } });
		fireEvent.click(
			await screen.findByRole("button", {
				name: T("github.repoPicker.button"),
			}),
		);
		fireEvent.click(await screen.findByRole("button", { name: /acme\/docs/ }));
		expect(repoInput().value).toBe("https://github.com/acme/docs");
		expect(branchInput().value).toBe("release");
	});

	it("搜索词防抖后作为 q 发出，私有仓库带私有徽标", async () => {
		renderEditor(STATUS);
		fireEvent.click(
			await screen.findByRole("button", {
				name: T("github.repoPicker.button"),
			}),
		);
		expect(
			await screen.findByRole("button", { name: /acme\/widgets/ }),
		).toHaveTextContent(T("github.repoPicker.private"));
		fireEvent.change(
			screen.getByRole("searchbox", { name: T("github.repoPicker.search") }),
			{ target: { value: "doc" } },
		);
		// 防抖 200ms 后才发 q=doc；结果到了 widgets 才会消失
		await waitFor(() =>
			expect(
				screen.queryByRole("button", { name: /acme\/widgets/ }),
			).toBeNull(),
		);
		expect(screen.getByRole("button", { name: /acme\/docs/ })).toBeVisible();
		expect(repoQueries).toEqual(["", "doc"]);
	});

	it("我的账号未连接：没有选择按钮", async () => {
		renderEditor({ ...STATUS, identities: {} });
		// 等状态查询落定
		await act(async () => {
			await new Promise((r) => setTimeout(r, 50));
		});
		expect(
			screen.queryByRole("button", { name: T("github.repoPicker.button") }),
		).toBeNull();
	});

	it("我的账号需要重新授权：同样没有选择按钮", async () => {
		renderEditor({
			...STATUS,
			identities: { user: { ...OCTO, status: "reauth" } },
		});
		await act(async () => {
			await new Promise((r) => setTimeout(r, 50));
		});
		expect(
			screen.queryByRole("button", { name: T("github.repoPicker.button") }),
		).toBeNull();
	});
});
