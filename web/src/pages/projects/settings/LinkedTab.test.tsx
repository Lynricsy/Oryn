/**
 * 项目设置「关联项目」（M53）：添加带反向（两端都出现、请求体不带挂载名由服务端算）、改挂载名与另一条换算后
 * 同名时显示冲突。后端是 mock 的关联实现（projects-test-kit 的 `kit.links`），语义同服务端。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { BrowserRouter, Link, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Project } from "../../../api/client";
import { LeaveGuard } from "../../../components/layout/LeaveGuard";
import i18n from "../../../i18n";
import { losesOnUnload } from "../../../lib/leave-page";
import { answerConfirm } from "../../../test/confirm";
import { kit, mount, ORYN, resetKit } from "../projects-test-kit";
import { LinkedTab } from "./LinkedTab";

const CORE_REPO: Project = {
	id: "prj_core",
	name: "oryn-core",
	repoUrl: "https://github.com/x/oryn-core.git",
	shallowClone: false,
	keepUnpushed: true,
	snapshots: true,
	warmOrbs: 0,
	untrustedCredentials: [],
	createdAt: 3,
	updatedAt: 3,
};
const NOTES: Project = {
	...CORE_REPO,
	id: "prj_notes",
	name: "Oryn Core",
	repoUrl: undefined,
	hosted: true,
};
/** 没有仓库：不在候选里 */
const BARE: Project = {
	...CORE_REPO,
	id: "prj_bare",
	name: "bare",
	repoUrl: undefined,
};

let width: number;
beforeEach(() => {
	resetKit();
	kit.projects = [ORYN, CORE_REPO, NOTES, BARE];
	width = window.innerWidth;
	window.innerWidth = 1280;
});

afterEach(() => {
	window.innerWidth = width;
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

const linksOf = async (id: string) =>
	(await (await fetch(`/api/v1/projects/${id}/links`)).json()) as {
		links: { linkedProjectId: string; mountName: string; autoMount: boolean }[];
		linkedBy: { projectId: string }[];
	};

describe("项目设置：关联项目", () => {
	it("添加关联：候选排除自己与没有仓库的，预填缺省挂载名，勾着反向时对方也关联本项目", async () => {
		mount(`/projects/${ORYN.id}/settings/linked`);
		const add = await screen.findByRole("button", {
			name: i18n.t("projectLinks.add"),
		});
		await waitFor(() => expect(add).toBeEnabled());
		fireEvent.click(add);
		const dialog = await screen.findByTestId("project-link-add");
		fireEvent.click(
			within(dialog).getByRole("combobox", {
				name: i18n.t("projectLinks.project"),
			}),
		);
		await waitFor(() =>
			expect(
				screen.getAllByRole("option").map((o) => o.textContent?.trim()),
			).toEqual(["oryn-core", "Oryn Core"]),
		);
		fireEvent.click(screen.getByRole("option", { name: "oryn-core" }));
		// 字段的可读名称含下方的说明（挂载路径预览）
		expect(
			within(dialog).getByRole("textbox", {
				name: `${i18n.t("projectLinks.mountName")} ${i18n.t("projectLinks.mountNameHint", { name: "oryn-core" })}`,
			}),
		).toHaveValue("oryn-core");
		fireEvent.click(
			screen.getAllByRole("button", {
				name: i18n.t("projectLinks.add"),
			})[1] as HTMLElement,
		);
		const row = await screen.findByTestId("project-link-row");
		expect(row).toHaveAttribute("data-mount", "oryn-core");
		expect(screen.queryByTestId("project-link-add")).toBeNull();
		// 没改挂载名就不发，由服务端按同一规则算；缺省挂载与反向缺省勾选
		expect(kit.writes).toEqual([
			{
				method: "PUT",
				path: `/api/v1/projects/${ORYN.id}/links/${CORE_REPO.id}`,
				body: { autoMount: true, reverse: true },
			},
		]);
		const other = await linksOf(CORE_REPO.id);
		expect(other.links).toEqual([
			expect.objectContaining({
				linkedProjectId: ORYN.id,
				mountName: "oryn",
				autoMount: false,
			}),
		]);
		expect(other.linkedBy.map((r) => r.projectId)).toEqual([ORYN.id]);
	});

	it("改挂载名与另一条换算成环境变量名后同名：显示冲突，输入保留", async () => {
		await fetch(`/api/v1/projects/${ORYN.id}/links/${CORE_REPO.id}`, {
			method: "PUT",
			body: JSON.stringify({}),
		});
		await fetch(`/api/v1/projects/${ORYN.id}/links/${NOTES.id}`, {
			method: "PUT",
			body: JSON.stringify({}),
		});
		kit.writes = [];
		mount(`/projects/${ORYN.id}/settings/linked`);
		// 托管项目用项目名：「Oryn Core」→ oryn-core 已占用 → oryn-core-2
		const input = await screen.findByRole("textbox", {
			name: i18n.t("projectLinks.mountNameFor", { name: "Oryn Core" }),
		});
		expect(input).toHaveValue("oryn-core-2");
		fireEvent.change(input, { target: { value: "oryn_core" } });
		fireEvent.blur(input);
		expect(
			await screen.findByText(i18n.t("projectLinks.errors.mountNameConflict")),
		).toBeVisible();
		expect(input).toHaveValue("oryn_core");
		expect(kit.writes).toEqual([
			{
				method: "PUT",
				path: `/api/v1/projects/${ORYN.id}/links/${NOTES.id}`,
				body: { mountName: "oryn_core" },
			},
		]);
		expect((await linksOf(ORYN.id)).links.map((l) => l.mountName)).toEqual([
			"oryn-core",
			"oryn-core-2",
		]);
	});
});

describe("关联项目说明：存成之前离开都先问", () => {
	const link = `/api/v1/projects/${ORYN.id}/links/${CORE_REPO.id}`;
	/** 对这条关联的写入：`fail` 回 500；`held` 时等放行才应答 */
	let fail: boolean;
	let held: Promise<void> | null;
	const open = async () => {
		await fetch(link, { method: "PUT", body: "{}" });
		const send = globalThis.fetch;
		vi.stubGlobal("fetch", async (input: Request) => {
			if (input.method !== "PUT") return send(input);
			if (fail)
				return Response.json(
					{ code: "internal", message: "写入失败" },
					{ status: 500 },
				);
			const res = await send(input);
			await held;
			return res;
		});
		window.history.pushState(null, "", "/linked");
		render(
			<QueryClientProvider
				client={
					new QueryClient({ defaultOptions: { queries: { retry: false } } })
				}
			>
				<BrowserRouter>
					<LeaveGuard>
						<Link to="/away">去别处</Link>
						<Routes>
							<Route path="/linked" element={<LinkedTab project={ORYN} />} />
							<Route path="*" element={<p>别处的页面</p>} />
						</Routes>
					</LeaveGuard>
				</BrowserRouter>
			</QueryClientProvider>,
		);
		return screen.findByRole("textbox", {
			name: i18n.t("projectLinks.noteFor", { name: "oryn-core" }),
		});
	};
	beforeEach(() => {
		fail = false;
		held = null;
	});

	it("保存失败：点链接先问，取消后说明还在；刷新也拦；重试存成后直接走", async () => {
		const note = await open();
		const text = "这个仓库放共用组件。".repeat(20);
		fail = true;
		fireEvent.change(note, { target: { value: text } });
		fireEvent.blur(note);
		await screen.findByText(/服务器出错了/);
		expect(losesOnUnload()).toBe(true);
		fireEvent.click(screen.getByText("去别处"));
		await answerConfirm(false);
		expect(screen.queryByText("别处的页面")).toBeNull();
		expect(note).toHaveValue(text);

		// 同一行的别的项存成了，说明仍算没保存
		fail = false;
		fireEvent.click(
			screen.getByRole("switch", { name: i18n.t("projectLinks.autoMount") }),
		);
		await waitFor(async () =>
			expect((await linksOf(ORYN.id)).links[0]?.autoMount).toBe(true),
		);
		expect(note).toHaveValue(text);
		expect(losesOnUnload()).toBe(true);

		fireEvent.blur(note);
		await waitFor(() => expect(losesOnUnload()).toBe(false));
		expect(note).toHaveValue(text);
		fireEvent.click(screen.getByText("去别处"));
		expect(await screen.findByText("别处的页面")).toBeInTheDocument();
	});

	it("保存途中又接着写：应答回来后还在，仍算没保存", async () => {
		const note = await open();
		let release = () => {};
		held = new Promise((r) => {
			release = r;
		});
		fireEvent.change(note, { target: { value: "先写一半" } });
		fireEvent.blur(note);
		await waitFor(() => expect(losesOnUnload()).toBe(true));
		fireEvent.change(note, { target: { value: "先写一半，再补一句" } });
		release();
		// 等应答与随后的重取落到页面上
		await new Promise((r) => setTimeout(r, 50));
		expect(note).toHaveValue("先写一半，再补一句");
		expect(losesOnUnload()).toBe(true);
	});

	it("添加关联写了说明：关掉先问", async () => {
		await open();
		kit.projects = [ORYN, CORE_REPO, NOTES];
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("projectLinks.add") }),
		);
		const dialog = await screen.findByTestId("project-link-add");
		const note = within(dialog).getByRole("textbox", {
			name: i18n.t("projectLinks.note"),
		});
		fireEvent.change(note, { target: { value: "新关联的说明" } });
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("common.cancel") }),
		);
		await answerConfirm(false);
		expect(note).toHaveValue("新关联的说明");
	});
});
