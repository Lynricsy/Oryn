/**
 * box 页（M23）：私有徽标；停止走确认；已删除时显示「找不到」页、其它错误原地显示不跳转；没有预览的 app 不挂预览触发；
 * 没有 live 的 app 行不写 commit、不能开线程；两个服务的 app「日志」是子菜单，打开的是 `<app>--<svc>` 的日志。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import {
	MemoryRouter,
	type NavigateFunction,
	Route,
	Routes,
	useLocation,
	useNavigate,
} from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Box, BoxApp } from "../api/box-queries";
import type { Schemas } from "../api/client";
import i18n from "../i18n";
import { uiStore } from "../state/ui";
import { answerConfirm } from "../test/confirm";
import { BoxPage } from "./BoxPage";

function svc(app: string, name: string): Schemas["OrbService"] {
	return {
		name: `${app}--${name}`,
		source: "app",
		app,
		command: "run",
		links: [],
		status: "running",
		restarts: 0,
	};
}

function app(name: string, p: Partial<BoxApp> = {}): BoxApp {
	return {
		name,
		url: `https://${name}.apps.oryn.test`,
		public: true,
		repo: `github.com/acme/${name}`,
		root: "",
		source: true,
		port: 30000,
		deploying: false,
		preview: false,
		services: [svc(name, "web")],
		createdAt: 1,
		updatedAt: 1,
		live: {
			id: `bxr_${name}`,
			commit: "c0ffee1234567",
			branch: "main",
			repo: `github.com/acme/${name}`,
			root: "",
			source: true,
			sizeBytes: 1,
			state: "live",
			createdAt: 1,
			activatedAt: Date.now() - 3_600_000,
		},
		...p,
	};
}

const BOX: Box = {
	id: "box_1",
	name: "workbench",
	orbId: "orb-box-1",
	state: "running",
	desired: "running",
	provider: "local",
	type: "medium",
	cpus: 4,
	memoryMB: 8192,
	createdAt: 1,
	apps: [
		app("bug-tracker", {
			services: [svc("bug-tracker", "web"), svc("bug-tracker", "worker")],
		}),
		app("team-wiki", { public: false }),
		app("tiny-crm", { live: undefined, deploying: true, services: [] }),
	],
};

let reply: () => Response;
let requests: { method: string; path: string }[];

beforeEach(() => {
	reply = () => Response.json(BOX);
	requests = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const method =
				(input instanceof Request ? input.method : init?.method) ?? "GET";
			const url = new URL(
				input instanceof Request ? input.url : String(input),
				"http://localhost",
			);
			const path = decodeURIComponent(url.pathname);
			requests.push({ method, path });
			if (path === "/api/v1/boxes/box_1" && method === "GET") return reply();
			if (path === "/api/v1/boxes/box_1/stop")
				return Response.json(BOX, { status: 202 });
			if (path === "/api/v1/boxes/box_1/activity")
				return Response.json({ items: [] });
			if (path === "/api/v1/boxes/box_1/usage")
				return Response.json({ days: [] });
			if (path.endsWith("/releases")) return Response.json({ releases: [] });
			if (path.includes("/services/")) return new Response("log line\n");
			return Response.json({ code: "not_found", message: "" }, { status: 404 });
		},
	);
});

afterEach(() => vi.unstubAllGlobals());

function Where() {
	return <span data-testid="where">{useLocation().pathname}</span>;
}

/** 测试里驱动路由的后退 / 前进（同一 BoxPage 实例换 boxId）。 */
let nav: NavigateFunction = () => undefined;
function NavGrab() {
	nav = useNavigate();
	return null;
}

function mount(
	qc = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
) {
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/boxes/box_1"]}>
				<Routes>
					<Route path="/boxes/:boxId" element={<BoxPage />} />
					<Route path="*" element={null} />
				</Routes>
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const row = async (name: string) => {
	const rows = await screen.findAllByTestId("box-app-row");
	const r = rows.find((x) => x.dataset.app === name);
	if (!r) throw new Error(`没有 ${name} 行`);
	return r;
};

describe("box 页", () => {
	it("私有 app 带「私有」徽标，公开的不带", async () => {
		mount();
		expect(await row("team-wiki")).toHaveTextContent(
			i18n.t("boxes.apps.private"),
		);
		expect(await row("bug-tracker")).not.toHaveTextContent(
			i18n.t("boxes.apps.private"),
		);
	});

	it("停止 box 先确认，确认后才发请求", async () => {
		mount();
		fireEvent.click(
			await screen.findByRole("button", { name: i18n.t("boxes.menu.label") }),
		);
		fireEvent.click(
			screen.getByRole("menuitem", { name: i18n.t("boxes.menu.stop") }),
		);
		const req = await answerConfirm(true);
		expect(req.title).toBe(
			i18n.t("boxes.confirm.stop.title", { name: "workbench" }),
		);
		await waitFor(() =>
			expect(requests).toContainEqual({
				method: "POST",
				path: "/api/v1/boxes/box_1/stop",
			}),
		);
	});

	it("取消停止不发请求", async () => {
		mount();
		fireEvent.click(
			await screen.findByRole("button", { name: i18n.t("boxes.menu.label") }),
		);
		fireEvent.click(
			screen.getByRole("menuitem", { name: i18n.t("boxes.menu.stop") }),
		);
		await answerConfirm(false);
		expect(requests.some((r) => r.path.endsWith("/stop"))).toBe(false);
	});

	it("Box 已删除：原地说明，点按钮回总览", async () => {
		reply = () =>
			Response.json(
				{ code: "box_not_found", message: "gone" },
				{ status: 404 },
			);
		mount();
		expect(
			await screen.findByText("找不到这个 Box，可能已经删除"),
		).toBeVisible();
		expect(screen.getByTestId("where")).toHaveTextContent("/boxes/box_1");
		fireEvent.click(screen.getByRole("button", { name: "回 Boxes" }));
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent(/^\/boxes$/),
		);
	});

	it("500 原地显示错误，不跳转", async () => {
		reply = () =>
			Response.json({ code: "internal", message: "boom" }, { status: 500 });
		mount();
		expect(await screen.findByText(/服务器出错了/)).toBeVisible();
		expect(screen.getByRole("button", { name: "重试" })).toBeVisible();
		expect(screen.getByTestId("where")).toHaveTextContent("/boxes/box_1");
	});

	it("preview 为假时不挂预览触发", async () => {
		mount();
		await row("bug-tracker");
		expect(
			screen.queryByRole("button", {
				name: i18n.t("boxes.preview.label", { app: "bug-tracker" }),
			}),
		).toBeNull();
	});

	it("没有 live 的 app：不写 commit，开线程按钮禁用，菜单只有取消部署", async () => {
		mount();
		const r = await row("tiny-crm");
		expect(r).toHaveTextContent(i18n.t("boxes.apps.firstDeploy"));
		expect(r).not.toHaveTextContent("c0ffee1");
		expect(
			within(r).getByRole("button", { name: i18n.t("boxes.apps.newThread") }),
		).toBeDisabled();
		fireEvent.click(
			within(r).getByRole("button", {
				name: i18n.t("boxes.apps.menu", { app: "tiny-crm" }),
			}),
		);
		const items = screen.getAllByRole("menuitem").map((m) => m.textContent);
		expect(items).toEqual([i18n.t("boxes.apps.cancelDeploy")]);
		// 有 live 的行写出短 sha
		expect(await row("bug-tracker")).toHaveTextContent("c0ffee1");
	});

	it("在应用上开线程：不弹确认，直接带着这个应用回到首屏", async () => {
		uiStore.setState({ homeSeed: null });
		mount();
		fireEvent.click(
			within(await row("bug-tracker")).getByRole("button", {
				name: i18n.t("boxes.apps.newThread"),
			}),
		);
		await waitFor(() =>
			expect(uiStore.getState().homeSeed?.executor).toEqual({
				kind: "box",
				boxId: "box_1",
				app: "bug-tracker",
			}),
		);
		expect(screen.queryByRole("dialog")).toBeNull();
	});

	it("手机上开线程在行菜单里带着字，不再是一个单独的加号", async () => {
		vi.stubGlobal("innerWidth", 390);
		uiStore.setState({ homeSeed: null });
		mount();
		const r = await row("bug-tracker");
		const name = i18n.t("boxes.apps.newThread");
		expect(within(r).queryByRole("button", { name })).toBeNull();
		fireEvent.click(
			within(r).getByRole("button", {
				name: i18n.t("boxes.apps.menu", { app: "bug-tracker" }),
			}),
		);
		fireEvent.click(screen.getByRole("menuitem", { name }));
		await waitFor(() =>
			expect(uiStore.getState().homeSeed?.executor).toEqual({
				kind: "box",
				boxId: "box_1",
				app: "bug-tracker",
			}),
		);
	});

	it("两个服务的 app：日志是子菜单，打开的是 <app>--<svc>", async () => {
		mount();
		const r = await row("bug-tracker");
		fireEvent.click(
			within(r).getByRole("button", {
				name: i18n.t("boxes.apps.menu", { app: "bug-tracker" }),
			}),
		);
		fireEvent.click(
			screen.getByRole("menuitem", { name: i18n.t("boxes.apps.logs") }),
		);
		fireEvent.click(screen.getByRole("menuitem", { name: "worker" }));
		expect(
			await screen.findByRole("dialog", {
				name: i18n.t("services.logTitle", { name: "bug-tracker--worker" }),
			}),
		).toBeInTheDocument();
		await waitFor(() =>
			expect(
				requests.some((q) =>
					q.path.startsWith(
						"/api/v1/orbs/orb-box-1/services/bug-tracker--worker/log",
					),
				),
			).toBe(true),
		);
	});

	it("填密钥时应用从列表里消失：对话框与写到一半的值还在", async () => {
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		mount(qc);
		fireEvent.click(
			within(await row("bug-tracker")).getByRole("button", {
				name: i18n.t("boxes.apps.menu", { app: "bug-tracker" }),
			}),
		);
		fireEvent.click(
			screen.getByRole("menuitem", { name: i18n.t("boxes.apps.secrets") }),
		);
		const value = () =>
			within(screen.getByRole("dialog")).getByLabelText(
				i18n.t("boxes.secrets.value"),
			);
		fireEvent.change(value(), { target: { value: "写到一半的值" } });
		reply = () => Response.json({ ...BOX, apps: [] });
		await act(() => qc.invalidateQueries());
		await waitFor(() => expect(screen.queryByTestId("box-app-row")).toBeNull());
		expect(value()).toHaveValue("写到一半的值");
	});
});

describe("对话框只对打开它的那台 Box 生效（WP1-03）", () => {
	const A: Box = {
		...BOX,
		id: "box_A",
		name: "alpha",
		orbId: "orb-a",
		apps: [],
		schedule: { on: "09:00", off: "18:00", tz: "UTC" },
	};
	const B: Box = {
		...BOX,
		id: "box_B",
		name: "bravo",
		orbId: "orb-b",
		apps: [],
		schedule: { on: "00:00", off: "23:30", tz: "UTC" },
	};
	let patches: { path: string; body: unknown }[];
	/** 删除请求的应答等它放行 */
	let deleting: Promise<void> | undefined;

	beforeEach(() => {
		patches = [];
		deleting = undefined;
		vi.stubGlobal(
			"fetch",
			async (input: RequestInfo | URL, init?: RequestInit) => {
				const req =
					input instanceof Request ? input : new Request(String(input), init);
				const path = decodeURIComponent(
					new URL(req.url, "http://localhost").pathname,
				);
				const box = path.startsWith("/api/v1/boxes/box_A")
					? A
					: path.startsWith("/api/v1/boxes/box_B")
						? B
						: null;
				if (req.method === "PATCH") {
					patches.push({ path, body: await req.json() });
					return Response.json(box);
				}
				if (box && req.method === "DELETE") {
					await deleting;
					return new Response(null, { status: 204 });
				}
				if (box && path === `/api/v1/boxes/${box.id}`)
					return Response.json(box);
				if (path.endsWith("/activity")) return Response.json({ items: [] });
				if (path.endsWith("/usage")) return Response.json({ days: [] });
				return Response.json(
					{ code: "not_found", message: "" },
					{ status: 404 },
				);
			},
		);
	});

	const heading = (name: string) =>
		waitFor(() =>
			expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(name),
		);

	/** 历史里先 B 后 A：先停在 B（载入缓存），再前进到 A。 */
	async function mountBThenA() {
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		render(
			<QueryClientProvider client={qc}>
				<MemoryRouter
					initialEntries={["/boxes/box_B", "/boxes/box_A"]}
					initialIndex={0}
				>
					<NavGrab />
					<Routes>
						<Route path="/boxes/:boxId" element={<BoxPage />} />
						<Route path="*" element={null} />
					</Routes>
				</MemoryRouter>
			</QueryClientProvider>,
		);
		await heading("bravo");
		act(() => nav(1));
		await heading("alpha");
	}

	async function openFromMenu(item: string) {
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("boxes.menu.label") }),
		);
		fireEvent.click(await screen.findByRole("menuitem", { name: item }));
		return screen.findByRole("dialog");
	}

	/** 后退到已缓存的 B；对话框若还开着就点保存。B 不应收到任何 PATCH。 */
	async function backToBAndSave() {
		act(() => nav(-1));
		await heading("bravo");
		const still = screen.queryByRole("dialog");
		if (still)
			fireEvent.click(
				within(still).getByRole("button", { name: i18n.t("common.save") }),
			);
		await act(() => new Promise((r) => setTimeout(r, 30)));
		expect(patches.filter((p) => p.path === "/api/v1/boxes/box_B")).toEqual([]);
	}

	it("运行时段：A 的草稿在后退到已缓存的 B 后不会保存到 B", async () => {
		await mountBThenA();
		const dlg = await openFromMenu(i18n.t("boxes.menu.schedule"));
		fireEvent.change(within(dlg).getByLabelText(i18n.t("boxes.schedule.on")), {
			target: { value: "07:00" },
		});
		fireEvent.change(within(dlg).getByLabelText(i18n.t("boxes.schedule.off")), {
			target: { value: "07:30" },
		});
		await backToBAndSave();
	});

	it("删除 A 在途时后退到 B：结果回来后仍在 B，不被带去列表页", async () => {
		await mountBThenA();
		let release = () => {};
		deleting = new Promise<void>((r) => {
			release = r;
		});
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("boxes.menu.label") }),
		);
		fireEvent.click(
			await screen.findByRole("menuitem", {
				name: i18n.t("boxes.menu.delete"),
			}),
		);
		await answerConfirm(true);
		act(() => nav(-1));
		await heading("bravo");
		await act(async () => {
			release();
			await new Promise((r) => setTimeout(r, 30));
		});
		expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
			"bravo",
		);
	});

	it("改名：A 的改名草稿在后退到已缓存的 B 后不会保存到 B", async () => {
		await mountBThenA();
		const dlg = await openFromMenu(i18n.t("boxes.menu.rename"));
		fireEvent.change(within(dlg).getByRole("textbox"), {
			target: { value: "alpha2" },
		});
		await backToBAndSave();
	});
});
