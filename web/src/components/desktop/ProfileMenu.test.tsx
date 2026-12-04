/**
 * Desktop 面板的 Profile 菜单（M36）：触发钮是当前 Profile 的头像；头部卡片按站点数（有 / 0 / 未知）与是否有 Profile 显示；
 * 头部的「管理」关掉菜单并打开管理弹层（PATCH 只带改动的字段）；「新建 Profile…」建好后照常走切换确认，再对本 orb 发 PUT。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import i18n from "../../i18n";
import { ConfirmHost } from "../ui/ConfirmHost";
import { ProfileMenu, useOrbProfileChoice } from "./ProfileMenu";
import type { OrbDesktopProfile } from "./profile-status";

type Profile = Schemas["BrowserProfile"];

const ORB = "orb-menu00000000000000000001";

const WORK: Profile = {
	id: "bpf_01JCZ8M3W4X5Y6Z7A8B9C0DWRK",
	name: "工作账号",
	revision: 3,
	sizeBytes: 1,
	avatarColor: "teal",
	siteCount: 14,
	agentSelectable: false,
	holder: { orbId: ORB, threadIds: ["T-1"], since: 1 },
	createdAt: 1,
	updatedAt: 1,
};

const FRESH: Profile = {
	id: "bpf_01JCZ8M3W4X5Y6Z7A8B9C0DFRS",
	name: "新号",
	revision: 0,
	sizeBytes: 0,
	agentSelectable: false,
	createdAt: 1,
	updatedAt: 1,
};

const attached = (p: Profile): OrbDesktopProfile => ({
	id: p.id,
	name: p.name,
	status: "attached",
	mode: "exclusive",
	revision: p.revision,
});

let profiles: Profile[];
let requests: { method: string; path: string; body: unknown }[];

beforeEach(() => {
	requests = [];
	profiles = [WORK, FRESH];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL) => {
			const req = input as Request;
			const path = new URL(req.url).pathname;
			const text = req.method === "GET" ? "" : await req.text();
			const body = text ? JSON.parse(text) : undefined;
			requests.push({ method: req.method, path, body });
			if (path === "/api/v1/browser-profiles" && req.method === "GET")
				return Response.json({ profiles });
			if (path === "/api/v1/browser-profiles" && req.method === "POST") {
				const p: Profile = {
					id: "bpf_NEW",
					name: body.name,
					revision: 0,
					sizeBytes: 0,
					agentSelectable: false,
					createdAt: 2,
					updatedAt: 2,
				};
				profiles = [...profiles, p];
				return Response.json(p, { status: 201 });
			}
			const one = /^\/api\/v1\/browser-profiles\/(.+)$/.exec(path);
			if (one && req.method === "PATCH") {
				profiles = profiles.map((p) =>
					p.id === one[1] ? { ...p, ...body } : p,
				);
				return Response.json(profiles.find((p) => p.id === one[1]));
			}
			if (path === `/api/v1/orbs/${ORB}/desktop/profile`)
				return Response.json({
					id: ORB,
					state: "ready",
					stateChangedAt: 1,
					threadIds: ["T-1"],
				});
			return new Response(null, { status: 404 });
		}),
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

function Harness({
	current,
	browserRunning,
}: {
	current: OrbDesktopProfile | undefined;
	browserRunning: boolean;
}) {
	const choice = useOrbProfileChoice(ORB);
	return (
		<>
			<ProfileMenu
				orbId={ORB}
				current={current}
				browserRunning={browserRunning}
				choice={choice}
				onSave={() => {}}
				saving={false}
			/>
			{choice.dialog}
		</>
	);
}

function mount(current: OrbDesktopProfile | undefined, browserRunning = true) {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<Harness current={current} browserRunning={browserRunning} />
				<ConfirmHost />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** 打开菜单并等列表到达（各 Profile 菜单项出现），返回头部卡片。 */
async function openMenu(): Promise<HTMLElement> {
	fireEvent.click(screen.getByTestId("desktop-profile-menu"));
	await screen.findByRole("menuitemradio", { name: /新号/ });
	return screen.getByTestId("profile-card");
}

describe("ProfileMenu", () => {
	it("触发钮显示当前 Profile 的头像；头部卡片：头像、名字、约 N 个站点与「管理」", async () => {
		mount(attached(WORK));
		const trigger = screen.getByTestId("desktop-profile-menu");
		await waitFor(() =>
			expect(within(trigger).getByTestId("profile-avatar")).toHaveAttribute(
				"data-color",
				"teal",
			),
		);
		const card = await openMenu();
		expect(card).toHaveTextContent("工作账号");
		expect(within(card).getByTestId("profile-card-sites")).toHaveTextContent(
			i18n.t("deskPanel.card.sites", { count: 14 }),
		);
		expect(
			within(card).getByRole("button", {
				name: i18n.t("deskPanel.card.manage"),
			}),
		).toBeInTheDocument();
		// 菜单项依次：各 Profile、不使用、新建、立即保存、管理
		const labels = [
			...screen.getByRole("menu").querySelectorAll("[role^='menuitem']"),
		].map((el) => el.textContent ?? "");
		expect(labels[2]).toContain(i18n.t("deskPanel.menu.none"));
		expect(labels[3]).toContain(i18n.t("deskPanel.menu.new"));
		expect(labels.at(-1)).toContain(i18n.t("deskPanel.menu.manage"));
	});

	it("站点数为 0 显示「未登录任何站点」，未知时不显示这一行", async () => {
		profiles = [{ ...WORK, siteCount: 0 }, FRESH];
		mount(attached(WORK));
		let card = await openMenu();
		expect(card).toHaveTextContent(i18n.t("deskPanel.card.noSites"));
		cleanup();

		const { siteCount: _, ...unknown } = WORK;
		profiles = [unknown, FRESH];
		mount(attached(WORK));
		card = await openMenu();
		await waitFor(() =>
			expect(within(card).queryByTestId("profile-card-sites")).toBeNull(),
		);
		expect(card).toHaveTextContent("工作账号");
	});

	it("没有 Profile：卡片说明「不使用 Profile」，没有「管理」", async () => {
		mount(undefined, false);
		const card = await openMenu();
		expect(card).toHaveTextContent(i18n.t("deskPanel.menu.none"));
		expect(card).toHaveTextContent(i18n.t("deskPanel.card.noneHint"));
		expect(within(card).queryByRole("button")).toBeNull();
	});

	it("「管理」关掉菜单、打开管理弹层；保存只发改动的字段", async () => {
		mount(attached(WORK));
		const card = await openMenu();
		fireEvent.click(
			within(card).getByRole("button", {
				name: i18n.t("deskPanel.card.manage"),
			}),
		);
		const dialog = await screen.findByRole("dialog", {
			name: i18n.t("browserProfiles.manageTitle"),
		});
		expect(screen.queryByRole("menu")).toBeNull();
		expect(
			within(dialog).getByRole("textbox", {
				name: i18n.t("browserProfiles.name"),
			}),
		).toHaveValue("工作账号");
		// 本 orb 正持有它：删除禁用
		expect(
			within(dialog).getByRole("button", { name: i18n.t("common.delete") }),
		).toBeDisabled();
		fireEvent.click(
			within(dialog).getByRole("switch", {
				name: i18n.t("browserProfiles.agentSelectable"),
			}),
		);
		await act(async () => {
			fireEvent.click(
				within(dialog).getByRole("button", { name: i18n.t("common.save") }),
			);
		});
		expect(requests).toContainEqual({
			method: "PATCH",
			path: `/api/v1/browser-profiles/${WORK.id}`,
			body: { agentSelectable: true },
		});
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
	});

	it("「新建 Profile…」：建好后经切换确认，对本 orb 选用新 Profile", async () => {
		mount(attached(WORK));
		await openMenu();
		fireEvent.click(
			screen.getByRole("menuitem", { name: i18n.t("deskPanel.menu.new") }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: i18n.t("browserProfiles.new"),
		});
		fireEvent.change(
			within(dialog).getByRole("textbox", {
				name: i18n.t("browserProfiles.name"),
			}),
			{ target: { value: "测试号" } },
		);
		await act(async () => {
			fireEvent.click(
				within(dialog).getByRole("button", { name: i18n.t("common.create") }),
			);
		});
		expect(requests).toContainEqual({
			method: "POST",
			path: "/api/v1/browser-profiles",
			body: { name: "测试号" },
		});
		// 浏览器在跑：先确认会关闭当前浏览器
		expect(
			await screen.findByText(i18n.t("deskPanel.menu.switchConfirm")),
		).toBeInTheDocument();
		expect(requests.filter((r) => r.method === "PUT")).toHaveLength(0);
		await act(async () => {
			fireEvent.click(screen.getByTestId("confirm-ok"));
		});
		await waitFor(() =>
			expect(requests).toContainEqual({
				method: "PUT",
				path: `/api/v1/orbs/${ORB}/desktop/profile`,
				body: { profileId: "bpf_NEW" },
			}),
		);
	});
});
