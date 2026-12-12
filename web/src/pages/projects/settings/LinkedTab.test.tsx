/**
 * 项目设置「关联项目」（M53）：添加带反向（两端都出现、请求体不带挂载名由服务端算）、改挂载名与另一条换算后
 * 同名时显示冲突。后端是 mock 的关联实现（projects-test-kit 的 `kit.links`），语义同服务端。
 */
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Project } from "../../../api/client";
import i18n from "../../../i18n";
import { kit, mount, ORYN, resetKit } from "../projects-test-kit";

const CORE_REPO: Project = {
	id: "prj_core",
	name: "oryn-core",
	repoUrl: "https://github.com/x/oryn-core.git",
	shallowClone: false,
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
