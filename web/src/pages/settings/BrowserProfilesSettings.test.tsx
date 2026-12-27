/**
 * 设置 → 网站登录：空态说明、「新建」对话框（名字校验，默认颜色不发 avatarColor）、列表（头像、绑定的代理名、站点数、Agent 可选、大小、
 * 保存时间、空闲 / 使用中 · 线程链接 / 只读副本 / 保存失败原因）、「管理」弹层（取代原来的行内重命名：改名 / 颜色 / 出口代理 / Agent 开关只发改动的字段；
 * 删除经确认，被持有时禁用并说明持有方）；出口代理分组（新增后自动测试、编辑时留空保留凭据、清除凭据、测试成功与失败、
 * 删除时 409 列出引用方）；代理 URL 输入框的密码掩码与编辑映射。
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
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import { validProfileName } from "../../components/desktop/ProfileCreateDialog";
import i18n from "../../i18n";
import { answerConfirm } from "../../test/confirm";
import { pickOption } from "../../test/select";
import {
	applyMaskedEdit,
	hasUserinfo,
	maskPassword,
	passwordRange,
} from "./ProxyEditDialog";
import WebLoginsSettings from "./WebLoginsSettings";

type Profile = Schemas["BrowserProfile"];
type Proxy = Schemas["BrowserProxy"];
type TestResult = Schemas["BrowserProxyTestResult"];

let profiles: Profile[];
let proxies: Proxy[];
let requests: { method: string; path: string; body: unknown }[];
let testReply: (id: string) => TestResult;

const WORK: Profile = {
	id: "bpf_01JCZ8M3W4X5Y6Z7A8B9C0DWRK",
	name: "工作账号",
	revision: 3,
	sizeBytes: 18_874_368,
	avatarColor: "blue",
	siteCount: 14,
	agentSelectable: true,
	proxyId: "bpx_01JD36M36000000000000HOME",
	proxyName: "家里宽带",
	savedAt: Date.now() - 12 * 60_000,
	holder: {
		orbId: "orb-a",
		threadIds: ["T-main"],
		threadId: "T-main",
		threadTitle: "🔧 WS: 重构重连",
		since: 1,
	},
	readers: [{ orbId: "orb-b", threadIds: ["T-b"], since: 1 }],
	createdAt: 1,
	updatedAt: 1,
};

const SHOP: Profile = {
	id: "bpf_01JCZ8M3W4X5Y6Z7A8B9C0DSHP",
	name: "淘宝采购",
	revision: 0,
	sizeBytes: 0,
	agentSelectable: false,
	saveError: "too_large",
	createdAt: 1,
	updatedAt: 1,
};

const HOME: Proxy = {
	id: "bpx_01JD36M36000000000000HOME",
	name: "家里宽带",
	url: "socks5h://home.example.net:1080",
	scheme: "socks5h",
	hasCredentials: true,
	lastTest: { at: Date.now() - 60_000, exitIp: "203.0.113.24" },
	createdAt: 1,
	updatedAt: 1,
};

const CORP: Proxy = {
	id: "bpx_01JD36M36000000000000CORP",
	name: "公司出口",
	url: "http://proxy.corp.example:3128",
	scheme: "http",
	hasCredentials: false,
	createdAt: 1,
	updatedAt: 1,
};

/** 删除家里宽带时的 409 体：一个绑定它的 Profile、一台临时覆盖它的 orb。 */
const IN_USE: Schemas["ProxyInUseConflict"] = {
	code: "proxy_in_use",
	message: "in use",
	proxyId: HOME.id,
	profiles: [{ id: WORK.id, name: "工作账号" }],
	orbs: [{ id: "orb-a", threadId: "T-main", threadTitle: "🔧 WS: 重构重连" }],
};

beforeEach(() => {
	requests = [];
	profiles = [WORK, SHOP];
	proxies = [HOME, CORP];
	testReply = () => ({ ok: true, exitIp: "198.51.100.7", latencyMs: 87 });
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
				if (body.name === "工作账号")
					return Response.json(
						{ code: "profile_name_taken", message: "taken" },
						{ status: 409 },
					);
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
			if (one && req.method === "DELETE") {
				profiles = profiles.filter((p) => p.id !== one[1]);
				return new Response(null, { status: 204 });
			}
			if (path === "/api/v1/browser-proxies" && req.method === "GET")
				return Response.json({ proxies });
			if (path === "/api/v1/browser-proxies" && req.method === "POST") {
				const p: Proxy = {
					id: "bpx_NEW",
					name: body.name,
					url: String(body.url).replace(/\/\/[^@]*@/, "//"),
					scheme: "socks5h",
					hasCredentials: String(body.url).includes("@"),
					createdAt: 2,
					updatedAt: 2,
				};
				proxies = [...proxies, p];
				return Response.json(p, { status: 201 });
			}
			const test = /^\/api\/v1\/browser-proxies\/([^/]+)\/test$/.exec(path);
			if (test && req.method === "POST")
				return Response.json(testReply(test[1] ?? ""));
			const px = /^\/api\/v1\/browser-proxies\/([^/]+)$/.exec(path);
			if (px && req.method === "PATCH") {
				proxies = proxies.map((p) =>
					p.id === px[1]
						? {
								...p,
								...(body.name ? { name: body.name } : {}),
								...(body.url ? { url: body.url } : {}),
								...(body.clearCredentials ? { hasCredentials: false } : {}),
							}
						: p,
				);
				return Response.json(proxies.find((p) => p.id === px[1]));
			}
			if (px && req.method === "DELETE") {
				if (px[1] === HOME.id) return Response.json(IN_USE, { status: 409 });
				proxies = proxies.filter((p) => p.id !== px[1]);
				return new Response(null, { status: 204 });
			}
			return new Response(null, { status: 404 });
		}),
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

function mount() {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<WebLoginsSettings />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** 行标识在标题上（`GroupRow` 不带属性），取整行 li。 */
const rowOf = async (name: string, testId = "browser-profile-row") =>
	(await screen.findAllByTestId(testId))
		.map((r) => r.closest("li") as HTMLElement)
		.find((r) => r.textContent?.includes(name)) as HTMLElement;

const proxyRowOf = (name: string) => rowOf(name, "browser-proxy-row");

const openManage = async (name: string) => {
	fireEvent.click(
		within(await rowOf(name)).getByRole("button", {
			name: i18n.t("browserProfiles.manageNamed", { name }),
		}),
	);
	return screen.findByRole("dialog", {
		name: i18n.t("browserProfiles.manageTitle"),
	});
};

const openProxyEdit = async (name: string) => {
	fireEvent.click(
		within(await proxyRowOf(name)).getByRole("button", {
			name: i18n.t("browserProfiles.more", { name }),
		}),
	);
	fireEvent.click(
		await screen.findByRole("menuitem", {
			name: i18n.t("browserProfiles.proxy.edit"),
		}),
	);
	return screen.findByRole("dialog", {
		name: i18n.t("browserProfiles.proxy.editTitle"),
	});
};

const urlInput = (dialog: HTMLElement) =>
	within(dialog).getByRole("textbox", {
		name: i18n.t("browserProfiles.proxy.url"),
	}) as HTMLInputElement;

describe("validProfileName", () => {
	it("trim 后 1–40 个字符、不含控制字符", () => {
		expect(validProfileName("  工作  ")).toBe(true);
		expect(validProfileName("   ")).toBe(false);
		expect(validProfileName("a".repeat(40))).toBe(true);
		expect(validProfileName("a".repeat(41))).toBe(false);
		expect(validProfileName("a\tb")).toBe(false);
		expect(validProfileName("😀".repeat(40))).toBe(true);
	});
});

describe("代理 URL 的密码掩码", () => {
	const url = "socks5h://lyn:s3cr@t@proxy.example:1080";
	it("密码段（最后一个 @ 之前、用户名冒号之后）按单元替换成掩码，长度不变", () => {
		expect(passwordRange(url)).toEqual([14, 20]);
		expect(maskPassword(url)).toBe("socks5h://lyn:••••••@proxy.example:1080");
		expect(maskPassword(url)).toHaveLength(url.length);
		expect(maskPassword("http://proxy:3128")).toBe("http://proxy:3128");
		expect(maskPassword("http://lyn@proxy:3128")).toBe("http://lyn@proxy:3128");
		expect(hasUserinfo("http://lyn@proxy:3128")).toBe(true);
		expect(hasUserinfo("http://proxy:3128")).toBe(false);
	});

	it("对显示串的编辑按编辑后的光标映射回实际值：在掩码中输入、删除、改掩码之外、整体粘贴", () => {
		const shown = maskPassword(url);
		// 在密码末尾（@ 前）输入一个字符，光标停在它之后
		const typed = `${shown.slice(0, 20)}9${shown.slice(20)}`;
		expect(applyMaskedEdit(url, shown, typed, 21)).toBe(
			"socks5h://lyn:s3cr@t9@proxy.example:1080",
		);
		// 拿不到光标时退回比较前后缀，同样能定位
		expect(applyMaskedEdit(url, shown, typed, null)).toBe(
			"socks5h://lyn:s3cr@t9@proxy.example:1080",
		);
		// 退格删掉密码的第一个字符：一串相同的掩码里靠光标分辨是哪一个
		const deleted = shown.slice(0, 14) + shown.slice(15);
		expect(applyMaskedEdit(url, shown, deleted, 14)).toBe(
			"socks5h://lyn:3cr@t@proxy.example:1080",
		);
		// 在掩码中间插入
		const inserted = `${shown.slice(0, 16)}x${shown.slice(16)}`;
		expect(applyMaskedEdit(url, shown, inserted, 17)).toBe(
			"socks5h://lyn:s3xcr@t@proxy.example:1080",
		);
		// 改主机名（掩码之外）
		const host = shown.replace("proxy.example", "p2.example");
		expect(applyMaskedEdit(url, shown, host, 23)).toBe(
			"socks5h://lyn:s3cr@t@p2.example:1080",
		);
		expect(applyMaskedEdit("", "", url, url.length)).toBe(url);
	});
});

describe("BrowserProfilesSettings", () => {
	it("空列表：说明 Profile 是什么、同一时间只在一台 orb 上写回", async () => {
		profiles = [];
		mount();
		const group = screen.getByRole("region", {
			name: i18n.t("browserProfiles.title"),
		});
		await waitFor(() =>
			expect(group).toHaveTextContent(i18n.t("browserProfiles.emptyTitle")),
		);
		fireEvent.click(
			within(group).getByRole("button", {
				name: i18n.t("ui.tipOf", { name: i18n.t("browserProfiles.title") }),
			}),
		);
		expect(await screen.findByRole("tooltip")).toHaveTextContent(
			"同一时间只有一台 orb 能写回",
		);
	});

	it("行：头像、Agent 可选、站点数、使用中 · 线程（链接）、只读副本数、大小与保存时间；保存失败给原因", async () => {
		mount();
		const work = await rowOf("工作账号");
		const link = within(work).getByRole("link", {
			name: i18n.t("browserProfiles.inUse", { thread: "重构重连" }),
		});
		expect(link).toHaveAttribute("href", "/t/T-main");
		expect(within(work).getByTestId("profile-avatar")).toHaveAttribute(
			"data-color",
			"blue",
		);
		expect(work).toHaveTextContent(i18n.t("browserProfiles.agentBadge"));
		expect(work).toHaveTextContent("家里宽带");
		expect(work).toHaveTextContent(
			i18n.t("deskPanel.card.sites", { count: 14 }),
		);
		expect(work).toHaveTextContent(
			i18n.t("browserProfiles.readers", { count: 1 }),
		);
		expect(work).toHaveTextContent("18");
		const shop = await rowOf("淘宝采购");
		expect(shop).not.toHaveTextContent(i18n.t("browserProfiles.agentBadge"));
		expect(shop).toHaveTextContent(i18n.t("browserProfiles.idle"));
		expect(shop).toHaveTextContent(
			i18n.t("browserProfiles.saveFailed", {
				reason: i18n.t("browserProfiles.saveError.too_large"),
			}),
		);
		expect(shop).toHaveTextContent(i18n.t("browserProfiles.neverSaved"));
	});

	it("新建：名字非法时禁用；重名错误留在对话框里；成功后关闭并出现在列表里", async () => {
		mount();
		await rowOf("工作账号");
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("browserProfiles.add") }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: i18n.t("browserProfiles.new"),
		});
		const input = within(dialog).getByRole("textbox", {
			name: i18n.t("browserProfiles.name"),
		});
		const create = within(dialog).getByRole("button", {
			name: i18n.t("common.create"),
		});
		fireEvent.change(input, { target: { value: "   " } });
		expect(create).toBeDisabled();
		fireEvent.change(input, { target: { value: "工作账号" } });
		await act(async () => {
			fireEvent.click(create);
		});
		expect(
			await within(dialog).findByText(i18n.t("errors.profile_name_taken")),
		).toBeInTheDocument();
		fireEvent.change(input, { target: { value: " 新账号 " } });
		await act(async () => {
			fireEvent.click(create);
		});
		// 颜色保持「自动」时不发 avatarColor
		expect(requests).toContainEqual({
			method: "POST",
			path: "/api/v1/browser-profiles",
			body: { name: "新账号" },
		});
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(await rowOf("新账号")).toBeInTheDocument();
	});

	it("新建：选了颜色时随请求发出", async () => {
		mount();
		await rowOf("工作账号");
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("browserProfiles.add") }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: i18n.t("browserProfiles.new"),
		});
		fireEvent.change(
			within(dialog).getByRole("textbox", {
				name: i18n.t("browserProfiles.name"),
			}),
			{ target: { value: "私人" } },
		);
		fireEvent.click(
			within(dialog).getByRole("radio", { name: i18n.t("color.purple") }),
		);
		await act(async () => {
			fireEvent.click(
				within(dialog).getByRole("button", { name: i18n.t("common.create") }),
			);
		});
		expect(requests).toContainEqual({
			method: "POST",
			path: "/api/v1/browser-profiles",
			body: { name: "私人", avatarColor: "purple" },
		});
	});

	it("管理取代行内重命名：行上没有 ⋯；改名、颜色与 Agent 开关一次 PATCH，只带改动的字段", async () => {
		mount();
		const shop = await rowOf("淘宝采购");
		expect(
			within(shop).queryByRole("button", {
				name: i18n.t("browserProfiles.more", { name: "淘宝采购" }),
			}),
		).toBeNull();
		const dialog = await openManage("淘宝采购");
		// 没有指定颜色的 Profile 选中的是「自动」
		expect(
			within(dialog).getByRole("radio", {
				name: i18n.t("browserProfiles.colorAuto"),
			}),
		).toBeChecked();
		expect(dialog).toHaveTextContent(
			i18n.t("browserProfiles.agentSelectableHint"),
		);
		fireEvent.change(
			within(dialog).getByRole("textbox", {
				name: i18n.t("browserProfiles.name"),
			}),
			{ target: { value: "采购" } },
		);
		fireEvent.click(
			within(dialog).getByRole("radio", { name: i18n.t("color.green") }),
		);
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
			path: `/api/v1/browser-profiles/${SHOP.id}`,
			body: { name: "采购", avatarColor: "green", agentSelectable: true },
		});
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(await rowOf("采购")).toHaveTextContent(
			i18n.t("browserProfiles.agentBadge"),
		);
	});

	it("管理：出口代理下拉列出直连与各代理；改绑定只发 proxyId，解除绑定发空串", async () => {
		mount();
		let dialog = await openManage("淘宝采购");
		const select = () =>
			within(dialog).getByRole("combobox", {
				name: i18n.t("browserProfiles.proxyBinding"),
			});
		expect(select()).toHaveTextContent(i18n.t("browserProfiles.proxyNone"));
		// 代理列表（与同页的代理分组共用一份缓存）到达后才有各代理的选项
		await screen.findAllByTestId("browser-proxy-row");
		pickOption(select(), "公司出口");
		await act(async () => {
			fireEvent.click(
				within(dialog).getByRole("button", { name: i18n.t("common.save") }),
			);
		});
		expect(requests).toContainEqual({
			method: "PATCH",
			path: `/api/v1/browser-profiles/${SHOP.id}`,
			body: { proxyId: CORP.id },
		});
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

		dialog = await openManage("工作账号");
		expect(select()).toHaveTextContent("家里宽带");
		pickOption(select(), i18n.t("browserProfiles.proxyNone"));
		await act(async () => {
			fireEvent.click(
				within(dialog).getByRole("button", { name: i18n.t("common.save") }),
			);
		});
		expect(requests).toContainEqual({
			method: "PATCH",
			path: `/api/v1/browser-profiles/${WORK.id}`,
			body: { proxyId: "" },
		});
	});

	it("管理：颜色改回「自动」发空串、关掉 Agent 选用；什么都没改时不发请求", async () => {
		mount();
		let dialog = await openManage("工作账号");
		fireEvent.click(
			within(dialog).getByRole("button", { name: i18n.t("common.save") }),
		);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(requests.filter((r) => r.method === "PATCH")).toHaveLength(0);

		dialog = await openManage("工作账号");
		expect(
			within(dialog).getByRole("radio", { name: i18n.t("color.blue") }),
		).toBeChecked();
		fireEvent.click(
			within(dialog).getByRole("radio", {
				name: i18n.t("browserProfiles.colorAuto"),
			}),
		);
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
			body: { avatarColor: "", agentSelectable: false },
		});
	});

	it("管理 → 删除：被持有时禁用并说明持有方；空闲的确认后 DELETE", async () => {
		mount();
		let dialog = await openManage("工作账号");
		expect(
			within(dialog).getByRole("button", { name: i18n.t("common.delete") }),
		).toHaveAttribute("aria-disabled", "true");
		expect(dialog).toHaveTextContent(
			i18n.t("browserProfiles.deleteHeldBy", { thread: "重构重连" }),
		);
		fireEvent.click(
			within(dialog).getByRole("button", { name: i18n.t("common.cancel") }),
		);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

		dialog = await openManage("淘宝采购");
		await act(async () => {
			fireEvent.click(
				within(dialog).getByRole("button", { name: i18n.t("common.delete") }),
			);
		});
		expect((await answerConfirm(true)).title).toBe(
			i18n.t("browserProfiles.deleteConfirm", { name: "淘宝采购" }),
		);
		expect(requests).toContainEqual({
			method: "DELETE",
			path: `/api/v1/browser-profiles/${SHOP.id}`,
			body: undefined,
		});
		await waitFor(() =>
			expect(screen.getAllByTestId("browser-profile-row")).toHaveLength(1),
		);
	});
});

describe("出口代理分组", () => {
	it("列表：名字、带凭据徽标、去凭据的 URL、上次测试结果或「未测试」", async () => {
		mount();
		const home = await proxyRowOf("家里宽带");
		expect(home).toHaveTextContent("socks5h://home.example.net:1080");
		expect(home).toHaveTextContent(i18n.t("browserProfiles.proxy.withAuth"));
		expect(home).toHaveTextContent("203.0.113.24");
		const corp = await proxyRowOf("公司出口");
		expect(corp).not.toHaveTextContent(
			i18n.t("browserProfiles.proxy.withAuth"),
		);
		expect(corp).toHaveTextContent(i18n.t("browserProfiles.proxy.untested"));
	});

	it("新增：URL 里的密码掩码显示，原样发给服务端；保存后自动测试一次并显示出口 IP 与延迟", async () => {
		mount();
		await proxyRowOf("家里宽带");
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("browserProfiles.proxy.add") }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: i18n.t("browserProfiles.proxy.newTitle"),
		});
		fireEvent.change(
			within(dialog).getByRole("textbox", {
				name: i18n.t("browserProfiles.proxy.name"),
			}),
			{ target: { value: "机场" } },
		);
		const url = urlInput(dialog);
		fireEvent.change(url, {
			target: { value: "socks5h://lyn:hunter2@new.example:1080" },
		});
		expect(url.value).toBe("socks5h://lyn:•••••••@new.example:1080");
		await act(async () => {
			fireEvent.click(
				within(dialog).getByRole("button", { name: i18n.t("common.create") }),
			);
		});
		expect(requests).toContainEqual({
			method: "POST",
			path: "/api/v1/browser-proxies",
			body: { name: "机场", url: "socks5h://lyn:hunter2@new.example:1080" },
		});
		await waitFor(() =>
			expect(requests).toContainEqual({
				method: "POST",
				path: "/api/v1/browser-proxies/bpx_NEW/test",
				body: undefined,
			}),
		);
		const row = await proxyRowOf("机场");
		await waitFor(() =>
			expect(row).toHaveTextContent(
				i18n.t("browserProfiles.proxy.testOk", {
					ip: "198.51.100.7",
					ms: 87,
				}),
			),
		);
	});

	it("编辑：凭据留空表示保留，请求体只带不含 userinfo 的新地址", async () => {
		mount();
		const dialog = await openProxyEdit("家里宽带");
		expect(dialog).toHaveTextContent(
			i18n.t("browserProfiles.proxy.urlKeepHint"),
		);
		const url = urlInput(dialog);
		expect(url.value).toBe("socks5h://home.example.net:1080");
		fireEvent.change(url, {
			target: { value: "socks5h://home2.example.net:1080" },
		});
		await act(async () => {
			fireEvent.click(
				within(dialog).getByRole("button", { name: i18n.t("common.save") }),
			);
		});
		const patch = requests.find((r) => r.method === "PATCH");
		expect(patch).toEqual({
			method: "PATCH",
			path: `/api/v1/browser-proxies/${HOME.id}`,
			body: { url: "socks5h://home2.example.net:1080" },
		});
		expect(JSON.stringify(patch?.body)).not.toContain("@");
		// 保存后自动测试
		await waitFor(() =>
			expect(requests).toContainEqual({
				method: "POST",
				path: `/api/v1/browser-proxies/${HOME.id}/test`,
				body: undefined,
			}),
		);
	});

	it("编辑：勾选「清除凭据」只发 clearCredentials；地址里写了新凭据时不能同时勾选", async () => {
		mount();
		const dialog = await openProxyEdit("家里宽带");
		const clear = within(dialog).getByRole("checkbox", {
			name: i18n.t("browserProfiles.proxy.clearCredentials"),
		});
		const url = urlInput(dialog);
		fireEvent.change(url, {
			target: { value: "socks5h://a:b@home.example.net:1080" },
		});
		expect(clear).toBeDisabled();
		fireEvent.change(url, {
			target: { value: "socks5h://home.example.net:1080" },
		});
		expect(clear).toBeEnabled();
		fireEvent.click(clear);
		await act(async () => {
			fireEvent.click(
				within(dialog).getByRole("button", { name: i18n.t("common.save") }),
			);
		});
		expect(requests).toContainEqual({
			method: "PATCH",
			path: `/api/v1/browser-proxies/${HOME.id}`,
			body: { clearCredentials: true },
		});
	});

	it("测试：失败显示错误码对应的文案，成功显示出口 IP 与延迟", async () => {
		testReply = (id) =>
			id === CORP.id
				? {
						ok: false,
						latencyMs: 30,
						error: { code: "proxy_auth_failed", message: "407" },
					}
				: { ok: true, exitIp: "192.0.2.9", latencyMs: 142 };
		mount();
		const corp = await proxyRowOf("公司出口");
		await act(async () => {
			fireEvent.click(
				within(corp).getByRole("button", {
					name: i18n.t("browserProfiles.proxy.testNamed", { name: "公司出口" }),
				}),
			);
		});
		await waitFor(() =>
			expect(corp).toHaveTextContent(
				i18n.t("browserProfiles.proxy.testError.proxy_auth_failed"),
			),
		);
		const home = await proxyRowOf("家里宽带");
		await act(async () => {
			fireEvent.click(
				within(home).getByRole("button", {
					name: i18n.t("browserProfiles.proxy.testNamed", { name: "家里宽带" }),
				}),
			);
		});
		await waitFor(() =>
			expect(home).toHaveTextContent(
				i18n.t("browserProfiles.proxy.testOk", { ip: "192.0.2.9", ms: 142 }),
			),
		);
		// 另一行的结果不受影响
		expect(corp).toHaveTextContent(
			i18n.t("browserProfiles.proxy.testError.proxy_auth_failed"),
		);
	});

	it("删除：确认后 409 时在行下列出引用方（Profile 名与 orb 的代表线程）；未被引用的直接删掉", async () => {
		mount();
		const home = await proxyRowOf("家里宽带");
		fireEvent.click(
			within(home).getByRole("button", {
				name: i18n.t("browserProfiles.more", { name: "家里宽带" }),
			}),
		);
		await act(async () => {
			fireEvent.click(
				await screen.findByRole("menuitem", { name: i18n.t("common.delete") }),
			);
		});
		expect((await answerConfirm(true)).title).toBe(
			i18n.t("browserProfiles.proxy.deleteConfirm", { name: "家里宽带" }),
		);
		const alert = await within(home).findByRole("alert");
		expect(alert).toHaveTextContent(i18n.t("browserProfiles.proxy.inUse"));
		expect(alert).toHaveTextContent(
			i18n.t("browserProfiles.proxy.usedByProfile", { name: "工作账号" }),
		);
		expect(
			within(alert).getByRole("link", {
				name: i18n.t("browserProfiles.proxy.usedByThread", {
					thread: "重构重连",
				}),
			}),
		).toHaveAttribute("href", "/t/T-main");

		const corp = await proxyRowOf("公司出口");
		fireEvent.click(
			within(corp).getByRole("button", {
				name: i18n.t("browserProfiles.more", { name: "公司出口" }),
			}),
		);
		await act(async () => {
			fireEvent.click(
				await screen.findByRole("menuitem", { name: i18n.t("common.delete") }),
			);
		});
		await answerConfirm(true);
		await waitFor(() =>
			expect(screen.getAllByTestId("browser-proxy-row")).toHaveLength(1),
		);
	});
});
