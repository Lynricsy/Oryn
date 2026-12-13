/**
 * mock 的浏览器 Profile 与 orb 桌面接口（M8，与控制面同形）：Profile 增删改查（M36：头像色、站点数、Agent 选用）、orb 选用 / 切换 / 解除 Profile
 * （独占被占用 → 409 `ProfileInUseConflict`；只读 → 只读副本；接管 → 原持有者降级为只读并推送它的 `orb`）、
 * 立即保存（修订 +1）、浏览器启停、桌面控制（接管 / 交还；回合与 `desktop_ask_user` 由 server 的脚本经
 * `turn` / `setAsk` 驱动，状态推导同 orbd）；新建线程时按 `browserProfileId` / `profileMode` 给新 orb 定 Profile。
 * 任务栏（M25）：有桌面的 orb 都带镜像清单里的 6 个应用（`seed` 给夹具 orb 摆好初始窗口），启动 300ms 后出现新窗口，
 * 窗口操作立即生效；agent 操作中两者都回 409 `control_agent`。图标是中性的占位 SVG（`iconDataUrl` 供 `<img>` 拦截用）。
 * 出口代理（M36）：增删改（凭据只记有无，响应不含 userinfo）、测试连通（约 0.8s；主机名含 `unreachable` / `badauth` /
 * `refused` / `noecho` 时回对应错误码）、仍被引用时删除回 409 `ProxyInUseConflict`（引用方是 `proxyId` 指向它的 Profile
 * 与临时覆盖它的 orb）。Profile 的 `proxyName` 按当前代理名给出。桌面出口 `OrbDesktop.proxy` 按「临时覆盖 > Profile 绑定 > 直连」
 * 算出，`PUT …/desktop/proxy` 改临时覆盖（不上报任务栏的旧 orbd 视为不支持出口代理 → 409 `orbd_outdated`），夹具里的出错由下一次切换清除。
 * 改动经 `setOrb` 写回内存并广播 `orb`。
 * 按屏（M45）：桌面接口的 `?screen=` 选屏（缺省 main），非 main 屏的镜像在 `orb.screens[]`；没有 `screens` 的 orb 给非 main 屏 → 409
 * `orbd_outdated`。控制、启动中的应用按屏的键（main 就是 orb id）记；Profile 租约另记持有者的屏，同一 Profile 同时只能被一块屏独占。
 * 非 main 屏的出口不上报。`GET orbs/{id}/desktop/ws?screen=` 是 mock 会话的「连接」：把 park 的屏拉起，就绪后才应答。
 */
import type { Orb, Project, Schemas } from "../api/client";
import { MAIN_SCREEN, screenDesktop, screenOf } from "../lib/desktop-screens";
import {
	browserProfiles,
	browserProxies,
	browserProxyOverrides,
	DESKTOP_THREADS,
	desktopProxyErrors,
} from "./fixtures";

type Json = Record<string, unknown>;
type Profile = Schemas["BrowserProfile"];
type Proxy = Schemas["BrowserProxy"];
type ProxyScheme = Schemas["BrowserProxyScheme"];
type Holder = Schemas["BrowserProfileHolder"];
type Mode = Schemas["BrowserProfileMode"];
type Desktop = Schemas["OrbDesktop"];
type Win = Schemas["OrbDesktopWindow"];

const AVATAR_COLORS: readonly string[] = [
	"red",
	"orange",
	"yellow",
	"green",
	"teal",
	"blue",
	"purple",
	"pink",
];

/**
 * 解析代理 URL（规则同控制面 `parseProxyURL` 的要点）：`http|https|socks5h`、端口必填、不带路径；
 * 返回去掉 userinfo 的 URL 与是否带凭据，非法时返回原因。
 */
function parseProxyUrl(
	raw: string,
): { url: string; scheme: ProxyScheme; auth: boolean } | string {
	const m =
		/^([a-z0-9]+):\/\/(?:([^@/]*)@)?([^/@:[\]]+|\[[^\]]+\]):(\d{1,5})$/i.exec(
			raw.trim(),
		);
	if (!m) return "url: want scheme://[user:pass@]host:port";
	const scheme = (m[1] ?? "").toLowerCase();
	if (scheme === "socks5") return "url: use socks5h";
	if (scheme !== "http" && scheme !== "https" && scheme !== "socks5h")
		return "url: scheme";
	const port = Number(m[4]);
	if (port < 1 || port > 65535) return "url: port";
	const userinfo = m[2];
	if (userinfo !== undefined && !userinfo.split(":")[0]) return "url: user";
	return {
		url: `${scheme}://${(m[3] ?? "").toLowerCase()}:${port}`,
		scheme,
		auth: userinfo !== undefined,
	};
}

/** 任务栏应用：与镜像的 `desktop-apps.json` 同序同名；`title` 是新窗口的标题，`glyph` 是占位图标里的线条。 */
const APPS = [
	{
		id: "chromium",
		name: "Chromium",
		title: "New Tab - Chromium",
		glyph: '<circle cx="24" cy="24" r="9"/>',
	},
	{
		id: "terminal",
		name: "Terminal",
		title: "lyn@orb: ~/workspace",
		glyph: '<path d="M15 18l7 6-7 6M25 31h9"/>',
	},
	{
		id: "vscode",
		name: "VS Code",
		title: "Welcome - Visual Studio Code",
		glyph: '<path d="M19 16l-8 8 8 8M29 16l8 8-8 8"/>',
	},
	{
		id: "files",
		name: "Files",
		title: "workspace",
		glyph: '<path d="M12 16h9l3 3h12v14H12z"/>',
	},
	{
		id: "editor",
		name: "Text Editor",
		title: "Untitled 1 - Mousepad",
		glyph: '<path d="M15 17h18M15 23h18M15 29h12"/>',
	},
	{
		id: "libreoffice",
		name: "LibreOffice",
		title: "LibreOffice",
		glyph: '<path d="M16 12h11l7 7v17H16z"/>',
	},
] as const;

/** 启动到窗口出现的延迟；`localStorage["oryn.mock.desktop-launch-ms"]` 可改（截图拉长它来截启动中的转圈）。 */
function launchMs(): number {
	const v = Number(
		globalThis.localStorage?.getItem("oryn.mock.desktop-launch-ms"),
	);
	return Number.isFinite(v) && v > 0 ? v : 300;
}

/** 非 main 屏从 park 到就绪的时间；`localStorage["oryn.mock.screen-start-ms"]` 可改（截图拉长它来截「正在启动这块屏」）。 */
function screenStartMs(): number {
	const v = Number(
		globalThis.localStorage?.getItem("oryn.mock.screen-start-ms"),
	);
	return Number.isFinite(v) && v > 0 ? v : 1200;
}

/** 屏的键：main 屏就是 orb id（单屏时的各表照旧），其余是 `<orb id>/<屏>`。 */
function deskKey(orbId: string, screen: string): string {
	return screen === MAIN_SCREEN ? orbId : `${orbId}/${screen}`;
}

/** 换掉 orb 上一块屏的桌面镜像；非 main 屏还没有时补一项已 park 的屏（main 一项由 server 的 `setOrb` 同步）。 */
function withScreenDesktop(orb: Orb, screen: string, desktop: Desktop): Orb {
	if (screen === MAIN_SCREEN) return { ...orb, desktop };
	const screens = orb.screens ?? [];
	return {
		...orb,
		screens: screens.some((s) => s.id === screen)
			? screens.map((s) => (s.id === screen ? { ...s, desktop } : s))
			: [...screens, { id: screen, state: "parked", desktop }],
	};
}

function iconSvg(glyph: string): string {
	return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 48 48"><rect x="3" y="3" width="42" height="42" rx="11" fill="#7d838c"/><g fill="none" stroke="#fff" stroke-width="3" stroke-linecap="round" stroke-linejoin="round">${glyph}</g></svg>`;
}

export interface DesktopDeps {
	orbs: Map<string, Orb>;
	setOrb(orb: Orb): void;
	projects(): Project[];
	threadTitle(id: string): string | undefined;
}

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

const err = (code: string, message: string, status: number) =>
	json({ code, message }, status);

export class MockDesktop {
	readonly profiles: Profile[] = structuredClone(browserProfiles);
	readonly proxies: Proxy[] = structuredClone(browserProxies);
	/** orb 的出口临时覆盖（`""` = 直连，`bpx_…` = 该代理；没有 = 跟随 Profile）与转发器最近的出错 */
	private readonly proxyOverrides = new Map(
		Object.entries(browserProxyOverrides),
	);
	private readonly proxyErrors = new Map(Object.entries(desktopProxyErrors));
	private seq = 0;
	/** 桌面控制：用户接管时间、回合中的 orb、待答的桌面请求（按 orb）。 */
	private readonly held = new Map<string, number>();
	private readonly working = new Set<string>();
	private readonly asks = new Map<string, Schemas["OrbDesktopAsk"]>();
	/** 演示录制（M47，按屏）：进行中，或已自动结束、还没被 stop 取走。 */
	private readonly demos = new Map<string, Schemas["OrbDesktopDemo"]>();
	/** 已发起启动、窗口还没出现的应用（按 orb）。 */
	private readonly launching = new Map<string, Set<string>>();
	/** 下一个窗口 id（X 窗口 id 的十进制）。 */
	private wid = 0x0400_0001;
	private readonly deps: DesktopDeps;

	constructor(deps: DesktopDeps) {
		this.deps = deps;
	}

	/** 按窗口与浏览器状态补上 `apps`（`chromium` 另外在浏览器运行时算运行中），连同 `windows` 一起返回。 */
	private withApps(orbId: string, desktop: Desktop, windows: Win[]): Desktop {
		const pending = this.launching.get(orbId);
		return {
			...desktop,
			apps: APPS.map((a) => ({
				id: a.id,
				name: a.name,
				running:
					windows.some((w) => w.appId === a.id) ||
					(a.id === "chromium" && desktop.browser === "running"),
				launching: pending?.has(a.id) ?? false,
			})),
			windows,
		};
	}

	/** 写入这块屏新的窗口列表（与浏览器状态）并推送；没有任务栏的屏不动。 */
	private pushWindows(
		orbId: string,
		screen: string,
		windows: Win[],
		browser?: Desktop["browser"],
	): Orb | undefined {
		const orb = this.deps.orbs.get(orbId);
		const cur = orb && screenDesktop(orb, screen);
		if (!orb || !cur?.apps) return orb;
		const desktop = browser ? { ...cur, browser } : cur;
		const next = withScreenDesktop(
			orb,
			screen,
			this.withApps(deskKey(orbId, screen), desktop, windows),
		);
		this.deps.setOrb(next);
		return next;
	}

	private newWindow(
		appId: string | undefined,
		title: string,
		active = true,
	): Win {
		return {
			id: String(this.wid++),
			...(appId ? { appId } : {}),
			title,
			active,
			minimized: false,
		};
	}

	/**
	 * 给夹具里有桌面的 orb 摆初始窗口（server 建好 orb 后调用一次，不广播）：浏览器在跑的有一个 Chromium 窗口；
	 * 主线程的 orb 另有两个终端（一个最小化）和一个不属于任何应用的窗口，任务栏的圆点、活动底色、多窗口菜单与「其它窗口」都看得到。
	 * Profile 被占用场景的 orb 保留为旧 orbd（不上报 apps）：没有任务栏，舞台中央仍是「启动浏览器」。
	 */
	seed() {
		for (const orb of this.deps.orbs.values()) {
			if (!orb.desktop) continue;
			if (orb.threadIds.includes(DESKTOP_THREADS.inUse)) {
				this.deps.orbs.set(orb.id, {
					...orb,
					desktop: this.withEgress(orb.id, orb.desktop),
				});
				continue;
			}
			const windows: Win[] = [];
			if (orb.desktop.browser === "running")
				windows.push(
					this.newWindow("chromium", "Pull requests · oryn - Chromium"),
				);
			if (orb.threadIds.includes(DESKTOP_THREADS.connected))
				windows.push(
					this.newWindow("terminal", "lyn@orb: ~/workspace/repo", false),
					{
						...this.newWindow("terminal", "bun run dev", false),
						minimized: true,
					},
					this.newWindow(undefined, "xclock", false),
				);
			this.deps.orbs.set(orb.id, {
				...orb,
				desktop: this.withEgress(
					orb.id,
					this.withApps(orb.id, orb.desktop, windows),
				),
			});
		}
	}

	/**
	 * 桌面出口：临时覆盖 > 所绑 Profile 的代理 > 直连。mock 里 orbd 总是立即确认（`applied`）；
	 * 不上报任务栏的旧 orbd（Profile 被占用场景）视为不支持出口代理。
	 */
	private withEgress(orbId: string, desktop: Desktop): Desktop {
		const override = this.proxyOverrides.get(orbId);
		const bound = desktop.profile
			? this.profiles.find((p) => p.id === desktop.profile?.id)?.proxyId
			: undefined;
		const pick = override ?? bound ?? "";
		const name = this.proxies.find((x) => x.id === pick)?.name;
		const error = this.proxyErrors.get(orbId);
		return {
			...desktop,
			proxy: {
				choice:
					override === undefined
						? "follow"
						: override === ""
							? "direct"
							: "proxy",
				...(override ? { proxyId: override } : {}),
				effective: {
					mode: pick ? "proxy" : "direct",
					...(pick ? { proxyId: pick } : {}),
					...(name ? { proxyName: name } : {}),
					source:
						override !== undefined ? "override" : bound ? "profile" : "default",
				},
				applied: true,
				supported: desktop.apps !== undefined,
				...(error ? { error } : {}),
			},
		};
	}

	/** 代理绑定或代理名变了：重算所有带出口的 orb 并推送。 */
	private refreshEgress() {
		for (const orb of [...this.deps.orbs.values()])
			if (orb.desktop?.proxy)
				this.deps.setOrb({
					...orb,
					desktop: this.withEgress(orb.id, orb.desktop),
				});
	}

	/** 对外的 Profile：`proxyName` 取所绑代理的当前名字（代理已不存在时省略）。 */
	private profileView(p: Profile): Profile {
		const { proxyName: _, ...rest } = p;
		const name = p.proxyId
			? this.proxies.find((x) => x.id === p.proxyId)?.name
			: undefined;
		return name ? { ...rest, proxyName: name } : rest;
	}

	/** `<img>` 的图标地址 → 占位 SVG 的 data: 地址；不是图标地址或应用不在清单里时返回 undefined。 */
	iconDataUrl(src: string): string | undefined {
		const m =
			/\/api\/v1\/orbs\/[^/]+\/desktop\/apps\/([^/]+)\/icon(?:\?.*)?$/.exec(
				src,
			);
		const app = m && APPS.find((a) => a.id === decodeURIComponent(m[1] ?? ""));
		return app
			? `data:image/svg+xml,${encodeURIComponent(iconSvg(app.glyph))}`
			: undefined;
	}

	/** 控制状态；`key` 是屏的键（main 屏就是 orb id）。 */
	private controlOf(key: string): Schemas["OrbDesktopControl"] {
		const since = this.held.get(key);
		const ask = this.asks.get(key);
		const state = ask
			? "ask"
			: since !== undefined
				? "user"
				: this.working.has(key)
					? "agent"
					: "idle";
		return {
			state,
			userHeld: since !== undefined,
			// mock 里回合进行中即模拟 agent 在操作桌面
			...(this.working.has(key) ? { agentUsing: true } : {}),
			...(since !== undefined ? { userSince: since } : {}),
			...(ask ? { ask } : {}),
			...(this.demos.has(key) ? { demo: this.demos.get(key) } : {}),
		};
	}

	/** 按当前数据重算这块屏的控制状态并推送；返回推送后的 orb。 */
	private pushControl(orbId: string, screen = MAIN_SCREEN): Orb | undefined {
		const orb = this.deps.orbs.get(orbId);
		const desktop = orb && screenDesktop(orb, screen);
		if (!orb || !desktop) return orb;
		const next = withScreenDesktop(orb, screen, {
			...desktop,
			control: this.controlOf(deskKey(orbId, screen)),
		});
		this.deps.setOrb(next);
		return next;
	}

	/** 交还控制；有演示录制在进行时先以 `control` 结束它（同 orbd，M47）。 */
	private releaseHeld(key: string): void {
		this.held.delete(key);
		const demo = this.demos.get(key);
		if (demo?.state === "recording")
			this.demos.set(key, {
				...demo,
				state: "stopped",
				durationMs: Date.now() - demo.startedAt,
				stoppedBy: "control",
			});
	}

	/**
	 * 演示录制（M47，`bots/{id}/computer/demo/start`）：代主人接管这块屏并开始录制；已在录 → 409 `already_recording`。
	 * 屏还没有桌面镜像（第一次用）时按 orbd 的 ensure 补一份空桌面。
	 */
	demoStart(orbId: string, screen: string): Response {
		const orb = this.deps.orbs.get(orbId);
		if (!orb?.desktop) return err("orbd_outdated", "no desktop", 409);
		const key = deskKey(orbId, screen);
		if (this.demos.get(key)?.state === "recording")
			return err("already_recording", "already recording", 409);
		if (!screenDesktop(orb, screen))
			this.deps.setOrb(
				withScreenDesktop(orb, screen, {
					displayReady: true,
					browser: "stopped",
				}),
			);
		if (!this.held.has(key)) this.held.set(key, Date.now());
		const startedAt = Date.now();
		this.demos.set(key, { state: "recording", startedAt });
		this.pushControl(orbId, screen);
		return json({ orbId, screen, startedAt });
	}

	/**
	 * 结束演示录制（已自动结束时取走那一次）并交还控制；没有 → 409 `not_recording`。返回结束的那一次的状态。
	 */
	demoStop(
		orbId: string,
		screen: string,
	):
		| Required<Pick<Schemas["OrbDesktopDemo"], "durationMs" | "stoppedBy">>
		| Response {
		const key = deskKey(orbId, screen);
		const demo = this.demos.get(key);
		if (!demo) return err("not_recording", "no demonstration", 409);
		this.demos.delete(key);
		this.held.delete(key);
		this.pushControl(orbId, screen);
		return demo.state === "recording"
			? { durationMs: Date.now() - demo.startedAt, stoppedBy: "owner" }
			: {
					durationMs: demo.durationMs ?? 0,
					stoppedBy: demo.stoppedBy ?? "control",
				};
	}

	/** 回合开始 / 结束（对应 orbd 看到的 agent_start / 终结的 agent_end）。 */
	turn(orbId: string | undefined, working: boolean) {
		if (!orbId) return;
		if (working) this.working.add(orbId);
		else this.working.delete(orbId);
		this.pushControl(orbId);
	}

	/** 登记 / 清除待答的 `desktop_ask_user` 请求。 */
	setAsk(orbId: string | undefined, ask: Schemas["OrbDesktopAsk"] | undefined) {
		if (!orbId) return;
		if (ask) this.asks.set(orbId, ask);
		else this.asks.delete(orbId);
		this.pushControl(orbId);
	}

	/**
	 * 持有者所在的屏（M45）：`Holder` 只有 orb id，同一台电脑上各屏的租约另记屏幕 id（缺省 main）。
	 * 独占持有按 Profile 记；只读登记按登记对象记。
	 */
	private readonly holderScreen = new Map<string, string>();
	private readonly readerScreen = new WeakMap<Holder, string>();

	/** 这块屏持有 `p` 的独占租约。 */
	private heldHere(p: Profile, orbId: string, screen: string): boolean {
		return (
			p.holder?.orbId === orbId &&
			(this.holderScreen.get(p.id) ?? MAIN_SCREEN) === screen
		);
	}

	private holderOf(orb: Orb, now = Date.now()): Holder {
		const threadId = orb.threadIds[0];
		return {
			orbId: orb.id,
			threadIds: orb.threadIds,
			...(threadId
				? { threadId, threadTitle: this.deps.threadTitle(threadId) }
				: {}),
			since: now,
		};
	}

	private conflict(p: Profile): Response {
		return json(
			{
				code: "profile_in_use",
				message: `profile ${p.name} is held by ${p.holder?.orbId}`,
				profileId: p.id,
				profileName: p.name,
				holder: p.holder,
			},
			409,
		);
	}

	private sorted(): Profile[] {
		return this.profiles
			.map((p) => this.profileView(p))
			.sort((a, b) => a.name.localeCompare(b.name));
	}

	/** 释放这块屏的租约与只读登记。 */
	private release(orbId: string, screen = MAIN_SCREEN) {
		for (const p of this.profiles) {
			if (this.heldHere(p, orbId, screen)) {
				delete p.holder;
				this.holderScreen.delete(p.id);
			}
			if (p.readers) {
				p.readers = p.readers.filter(
					(r) =>
						r.orbId !== orbId ||
						(this.readerScreen.get(r) ?? MAIN_SCREEN) !== screen,
				);
				if (p.readers.length === 0) delete p.readers;
			}
		}
	}

	/**
	 * 给 orb 的一块屏定 Profile，返回它的桌面 Profile 视图。`takeover`：原持有者先「保存」（修订 +1），
	 * 再降级为只读（`taken_over`）并推送它的 `orb`（原持有者可能是同一台电脑上的另一块屏）。
	 */
	private bind(
		orb: Orb,
		p: Profile,
		mode: Mode,
		screen = MAIN_SCREEN,
		now = Date.now(),
	): Schemas["OrbDesktopProfile"] {
		this.release(orb.id, screen);
		if (mode === "readonly") {
			const reader = this.holderOf(orb, now);
			this.readerScreen.set(reader, screen);
			p.readers = [...(p.readers ?? []), reader];
			return {
				id: p.id,
				name: p.name,
				status: "readonly",
				mode: "readonly",
				revision: p.revision,
				readonlyReason: "requested",
			};
		}
		const prev = p.holder;
		if (mode === "takeover" && prev && !this.heldHere(p, orb.id, screen)) {
			const prevScreen = this.holderScreen.get(p.id) ?? MAIN_SCREEN;
			p.revision += 1;
			p.savedAt = now;
			// 同一台电脑上的另一块屏：取最新的 orb（本屏的改动由调用方随后写入）
			const held = this.deps.orbs.get(prev.orbId);
			const heldDesk = held && screenDesktop(held, prevScreen);
			const me = this.holderOf(orb, now);
			const demoted = { ...prev, since: now };
			this.readerScreen.set(demoted, prevScreen);
			p.readers = [...(p.readers ?? []), demoted];
			if (held && heldDesk?.profile)
				this.deps.setOrb(
					withScreenDesktop(held, prevScreen, {
						...heldDesk,
						profile: {
							...heldDesk.profile,
							status: "readonly",
							mode: "readonly",
							readonlyReason: "taken_over",
							takenOverBy: {
								threadId: me.threadId,
								threadTitle: me.threadTitle,
								at: now,
							},
						},
					}),
				);
		}
		p.holder = this.holderOf(orb, now);
		this.holderScreen.set(p.id, screen);
		p.updatedAt = now;
		return {
			id: p.id,
			name: p.name,
			status: "attached",
			mode: "exclusive",
			revision: p.revision,
		};
	}

	/** 助手的电脑（M19）新建时的桌面：带全部应用、还没有窗口，浏览器未运行。 */
	computerDesktop(): Schemas["OrbDesktop"] {
		return this.withApps("", { displayReady: true, browser: "stopped" }, []);
	}

	/**
	 * 新建线程的 Profile：省略 = 项目默认；空串 = 不用。被占用（独占方式）→ 409；不存在 → 404。
	 * 返回给新 orb 用的 `desktop`（没有 Profile 时也有桌面），或错误响应。
	 */
	forNewOrb(b: Json): Response | ((orb: Orb) => Schemas["OrbDesktop"]) {
		const explicit =
			typeof b.browserProfileId === "string" ? b.browserProfileId : undefined;
		const projectId = typeof b.projectId === "string" ? b.projectId : undefined;
		const id =
			explicit ??
			this.deps.projects().find((x) => x.id === projectId)
				?.defaultBrowserProfileId ??
			"";
		const mode = (b.profileMode as Mode | undefined) ?? "exclusive";
		const base: Schemas["OrbDesktop"] = this.withApps(
			"",
			{ displayReady: true, browser: "stopped" },
			[],
		);
		if (!id) return (orb) => this.withEgress(orb.id, base);
		const p = this.profiles.find((x) => x.id === id);
		if (!p) return err("profile_not_found", id, 404);
		if (mode === "exclusive" && p.holder) return this.conflict(p);
		return (orb) =>
			this.withEgress(orb.id, { ...base, profile: this.bind(orb, p, mode) });
	}

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		const body = async (): Promise<Json> => {
			try {
				return (await req.json()) as Json;
			} catch {
				return {};
			}
		};
		if (p === "browser-profiles") {
			if (m === "GET") return json({ profiles: this.sorted() });
			if (m !== "POST") return null;
			const b = await body();
			const name = String(b.name ?? "").trim();
			if (!name || [...name].length > 40)
				return err("invalid_request", "name", 400);
			const color = b.avatarColor;
			if (color !== undefined && !AVATAR_COLORS.includes(String(color)))
				return err("invalid_request", "avatarColor", 400);
			if (this.profiles.some((x) => x.name === name))
				return err("profile_name_taken", name, 409);
			if (this.profiles.length >= 50) return err("profile_limit", "50", 409);
			const now = Date.now();
			const created: Profile = {
				id: `bpf_01MOCK${String(this.seq++).padStart(19, "0")}`,
				name,
				revision: 0,
				sizeBytes: 0,
				...(color ? { avatarColor: color as Profile["avatarColor"] } : {}),
				agentSelectable: false,
				createdAt: now,
				updatedAt: now,
			};
			this.profiles.push(created);
			return json(created, 201);
		}
		const one = /^browser-profiles\/([^/]+)$/.exec(p);
		if (one) {
			const i = this.profiles.findIndex((x) => x.id === one[1]);
			const cur = this.profiles[i];
			if (!cur) return err("profile_not_found", one[1] ?? "", 404);
			if (m === "PATCH") {
				const b = (await body()) as Schemas["BrowserProfilePatch"];
				if (Object.keys(b).length === 0)
					return err("invalid_request", "empty patch", 400);
				const name = b.name === undefined ? undefined : b.name.trim();
				if (name !== undefined) {
					if (!name || [...name].length > 40)
						return err("invalid_request", "name", 400);
					if (this.profiles.some((x) => x.name === name && x.id !== cur.id))
						return err("profile_name_taken", name, 409);
				}
				if (
					b.avatarColor !== undefined &&
					b.avatarColor !== "" &&
					!AVATAR_COLORS.includes(b.avatarColor)
				)
					return err("invalid_request", "avatarColor", 400);
				if (name !== undefined) cur.name = name;
				if (b.avatarColor === "") delete cur.avatarColor;
				else if (b.avatarColor !== undefined)
					cur.avatarColor = b.avatarColor as Profile["avatarColor"];
				if (b.agentSelectable !== undefined)
					cur.agentSelectable = b.agentSelectable;
				if (b.proxyId !== undefined && b.proxyId !== (cur.proxyId ?? "")) {
					if (b.proxyId && !this.proxies.some((x) => x.id === b.proxyId))
						return err("proxy_not_found", b.proxyId, 404);
					if (b.proxyId) cur.proxyId = b.proxyId;
					else delete cur.proxyId;
					this.refreshEgress();
				}
				cur.updatedAt = Date.now();
				return json(this.profileView(cur));
			}
			if (m === "DELETE") {
				if (cur.holder) return this.conflict(cur);
				this.profiles.splice(i, 1);
				for (const proj of this.deps.projects())
					if (proj.defaultBrowserProfileId === cur.id)
						delete proj.defaultBrowserProfileId;
				return new Response(null, { status: 204 });
			}
			return null;
		}
		if (p === "browser-proxies" || p.startsWith("browser-proxies/"))
			return this.proxyRoute(p, m, body);
		// M45：`?screen=` 选屏，缺省 main
		const screen = new URL(req.url).searchParams.get("screen") ?? MAIN_SCREEN;
		const appOp = /^orbs\/([^/]+)\/desktop\/apps\/([^/]+)\/(launch|icon)$/.exec(
			p,
		);
		const winOp =
			/^orbs\/([^/]+)\/desktop\/windows\/([^/]+)\/(activate|minimize|close)$/.exec(
				p,
			);
		if (appOp || winOp) return this.dock(m, appOp, winOp, screen);
		const dial = /^orbs\/([^/]+)\/desktop\/ws$/.exec(p);
		if (dial && m === "GET") return this.dial(dial[1] ?? "", screen);
		const desk =
			/^orbs\/([^/]+)\/desktop\/(profile|profile\/save|proxy|browser\/start|browser\/stop|control)$/.exec(
				p,
			);
		if (!desk) return null;
		const orb = this.deps.orbs.get(desk[1] ?? "");
		if (!orb) return err("not_found", "orb", 404);
		if (!orb.desktop) return err("orbd_outdated", "orbd has no desktop", 409);
		if (screen !== MAIN_SCREEN && !orb.screens)
			return err("orbd_outdated", "orbd has no desktop-screens", 409);
		const op = desk[2];
		if (op === "profile" && m === "PUT") {
			const b = (await body()) as Schemas["OrbDesktopProfilePut"];
			return this.setProfile(orb.id, screen, b.profileId, b.profileMode);
		}
		if (op === "proxy" && m === "PUT") {
			// 出口只在 main 屏（非 main 屏不上报 `proxy`）
			const desktop = orb.desktop;
			const b = (await body()) as Schemas["OrbDesktopProxyPut"];
			if (!desktop.apps)
				return err("orbd_outdated", "orbd has no browser-proxy", 409);
			if (b.choice === "proxy") {
				if (!b.proxyId || !this.proxies.some((x) => x.id === b.proxyId))
					return err("proxy_not_found", b.proxyId ?? "", 404);
				this.proxyOverrides.set(orb.id, b.proxyId);
			} else if (b.choice === "direct") this.proxyOverrides.set(orb.id, "");
			else if (b.choice === "follow") this.proxyOverrides.delete(orb.id);
			else return err("invalid_request", "choice", 400);
			// 出口变了：转发器的错误随之清除
			this.proxyErrors.delete(orb.id);
			const next: Orb = { ...orb, desktop: this.withEgress(orb.id, desktop) };
			this.deps.setOrb(next);
			return json(next);
		}
		const desktop = screenDesktop(orb, screen);
		if (!desktop) return err("screen_unavailable", screen, 409);
		const key = deskKey(orb.id, screen);
		if (op === "profile/save" && m === "POST") {
			const cur = desktop.profile;
			if (!cur) return err("no_profile", "no profile", 409);
			if (cur.mode === "readonly")
				return err("profile_readonly", "read-only copy", 409);
			const prof = this.profiles.find((x) => x.id === cur.id);
			if (!prof || !this.heldHere(prof, orb.id, screen))
				return err("no_profile", "not held", 409);
			prof.revision += 1;
			prof.savedAt = Date.now();
			delete prof.saveError;
			this.deps.setOrb(
				withScreenDesktop(orb, screen, {
					...desktop,
					profile: { ...cur, revision: prof.revision },
				}),
			);
			return json(this.profileView(prof));
		}
		if (op?.startsWith("browser/") && m === "POST") {
			const next = withScreenDesktop(
				orb,
				screen,
				this.withBrowser(
					key,
					desktop,
					op === "browser/start" ? "running" : "stopped",
				),
			);
			this.deps.setOrb(next);
			return json(next);
		}
		if (op === "control" && m === "POST") {
			const b = (await body()) as Schemas["OrbDesktopControlRequest"];
			if (b.action !== "take" && b.action !== "release")
				return err("invalid_request", "action", 400);
			if (b.action === "release") this.releaseHeld(key);
			else if (!this.held.has(key)) this.held.set(key, Date.now());
			return json(this.pushControl(orb.id, screen));
		}
		return null;
	}

	/**
	 * 给 orb 的一块屏选用 / 解除 Profile（`profileId` 空串 = 解除），浏览器随之关闭；同一 Profile 被别的屏独占 → 409。
	 * 非 main 屏还不存在时建成已 park 的屏（同 orbd 的 `PUT /desktop/profile?screen=`）。返回新的 orb 或错误响应。
	 * Bot 的 `PUT | DELETE bots/{id}/computer/profile`（M45）也走这里。
	 */
	setProfile(
		orbId: string,
		screen: string,
		profileId: string,
		mode: Mode = "exclusive",
	): Response {
		const orb = this.deps.orbs.get(orbId);
		if (!orb?.desktop) return err("not_found", "orb", 404);
		if (screen !== MAIN_SCREEN && !orb.screens)
			return err("orbd_outdated", "orbd has no desktop-screens", 409);
		const key = deskKey(orbId, screen);
		let profile: Schemas["OrbDesktopProfile"] | undefined;
		if (profileId) {
			const prof = this.profiles.find((x) => x.id === profileId);
			if (!prof) return err("profile_not_found", profileId, 404);
			if (
				mode === "exclusive" &&
				prof.holder &&
				!this.heldHere(prof, orbId, screen)
			)
				return this.conflict(prof);
			profile = this.bind(orb, prof, mode, screen);
		} else this.release(orbId, screen);
		// 接管可能刚改过同一台电脑上的另一块屏：在最新的 orb 上写
		const latest = this.deps.orbs.get(orbId) ?? orb;
		const { profile: _, ...rest } = screenDesktop(latest, screen) ?? {
			displayReady: false,
			browser: "stopped" as const,
		};
		const desktop = {
			...this.withBrowser(key, rest, "stopped"),
			...(profile ? { profile } : {}),
		};
		const next = withScreenDesktop(
			latest,
			screen,
			screen === MAIN_SCREEN ? this.withEgress(orbId, desktop) : desktop,
		);
		this.deps.setOrb(next);
		return json(next);
	}

	/**
	 * mock 的桌面连接（M45，`session.ts` 的 mock 会话以一次 GET 代替 WS 升级）：非 main 屏已 park 或还没有时先拉起
	 * （`starting`，`localStorage["oryn.mock.screen-start-ms"]` 毫秒后 `ready`，浏览器开着一个 Chromium 窗口），就绪后才应答。
	 * 不支持多屏的 orb 给非 main 屏 → 409（会话报 4409）。
	 */
	private async dial(orbId: string, screen: string): Promise<Response> {
		const orb = this.deps.orbs.get(orbId);
		if (!orb?.desktop) return err("not_found", "orb", 404);
		if (screen === MAIN_SCREEN) return new Response(null, { status: 204 });
		if (!orb.screens)
			return err("orbd_outdated", "orbd has no desktop-screens", 409);
		if (screenOf(orb, screen)?.state === "ready")
			return new Response(null, { status: 204 });
		const parked = screenDesktop(orb, screen);
		this.putScreen(orbId, screen, "starting", {
			...(parked ?? { browser: "stopped" }),
			displayReady: false,
		});
		await new Promise((r) => setTimeout(r, screenStartMs()));
		const cur = this.deps.orbs.get(orbId);
		if (!cur) return err("orb_unavailable", "orb is gone", 409);
		const key = deskKey(orbId, screen);
		this.putScreen(
			orbId,
			screen,
			"ready",
			this.withApps(
				key,
				{
					...(screenDesktop(cur, screen) ?? { browser: "stopped" }),
					displayReady: true,
					browser: "running",
					control: this.controlOf(key),
				},
				[this.newWindow("chromium", "cs.IR new - Chromium")],
			),
		);
		return new Response(null, { status: 204 });
	}

	/** 写一块非 main 屏的状态与桌面镜像并推送。 */
	private putScreen(
		orbId: string,
		screen: string,
		state: Schemas["OrbScreenState"],
		desktop: Desktop,
	) {
		const orb = this.deps.orbs.get(orbId);
		if (!orb) return;
		const entry: Schemas["OrbScreen"] = {
			id: screen,
			state,
			lastActiveAt: Date.now(),
			desktop,
		};
		const screens = orb.screens ?? [];
		this.deps.setOrb({
			...orb,
			screens: screens.some((s) => s.id === screen)
				? screens.map((s) => (s.id === screen ? entry : s))
				: [...screens, entry],
		});
	}

	/** 409 `proxy_in_use` 的引用方：绑定它的 Profile 与临时覆盖它的 orb（用代表线程标识）。 */
	private proxyRefs(id: string): Schemas["ProxyInUseConflict"] | null {
		const profiles = this.profiles
			.filter((p) => p.proxyId === id)
			.map((p) => ({ id: p.id, name: p.name }));
		const orbs = [...this.proxyOverrides]
			.filter(([, px]) => px === id)
			.map(([orbId]): Schemas["ProxyInUseOrb"] => {
				const threadId = this.deps.orbs.get(orbId)?.threadIds[0];
				const threadTitle = threadId
					? this.deps.threadTitle(threadId)
					: undefined;
				return {
					id: orbId,
					...(threadId ? { threadId } : {}),
					...(threadTitle ? { threadTitle } : {}),
				};
			});
		if (profiles.length === 0 && orbs.length === 0) return null;
		return {
			code: "proxy_in_use",
			message: `proxy ${id} is in use`,
			proxyId: id,
			profiles,
			orbs,
		};
	}

	/** 测试连通：主机名里的关键字决定失败方式，其余成功（出口 IP 由 id 定，延迟带一点抖动）。 */
	private async testProxy(px: Proxy): Promise<Response> {
		// tsconfig 的 lib 不含 Promise.withResolvers
		await new Promise((r) => setTimeout(r, 800));
		const host = px.url.split("://")[1] ?? "";
		const code = host.includes("unreachable")
			? "proxy_unreachable"
			: host.includes("badauth")
				? "proxy_auth_failed"
				: host.includes("refused")
					? "proxy_refused"
					: host.includes("noecho")
						? "ip_echo_failed"
						: undefined;
		const at = Date.now();
		const latencyMs = 120 + Math.round(Math.random() * 180);
		if (code) {
			px.lastTest = { at, error: code };
			return json({
				ok: false,
				latencyMs,
				error: { code, message: `mock ${code}` },
			} satisfies Schemas["BrowserProxyTestResult"]);
		}
		let n = 0;
		for (const ch of px.id) n = (n * 31 + ch.charCodeAt(0)) % 250;
		const exitIp = `203.0.113.${n + 1}`;
		px.lastTest = { at, exitIp };
		return json({
			ok: true,
			exitIp,
			latencyMs,
		} satisfies Schemas["BrowserProxyTestResult"]);
	}

	/** `browser-proxies[/{id}[/test]]`。 */
	private async proxyRoute(
		p: string,
		m: string,
		body: () => Promise<Json>,
	): Promise<Response | null> {
		if (p === "browser-proxies") {
			if (m === "GET")
				return json({
					proxies: [...this.proxies].sort((a, b) =>
						a.name.localeCompare(b.name),
					),
				});
			if (m !== "POST") return null;
			const b = await body();
			const name = String(b.name ?? "").trim();
			if (!name || [...name].length > 40)
				return err("invalid_request", "name", 400);
			const u = parseProxyUrl(String(b.url ?? ""));
			if (typeof u === "string") return err("invalid_request", u, 400);
			if (this.proxies.some((x) => x.name === name))
				return err("proxy_name_taken", name, 409);
			if (this.proxies.length >= 50) return err("proxy_limit", "50", 409);
			const now = Date.now();
			const created: Proxy = {
				id: `bpx_01MOCK${String(this.seq++).padStart(19, "0")}`,
				name,
				url: u.url,
				scheme: u.scheme,
				hasCredentials: u.auth,
				createdAt: now,
				updatedAt: now,
			};
			this.proxies.push(created);
			return json(created, 201);
		}
		const one = /^browser-proxies\/([^/]+)(\/test)?$/.exec(p);
		if (!one) return null;
		const i = this.proxies.findIndex((x) => x.id === one[1]);
		const cur = this.proxies[i];
		if (!cur) return err("proxy_not_found", one[1] ?? "", 404);
		if (one[2]) return m === "POST" ? this.testProxy(cur) : null;
		if (m === "PATCH") {
			const b = (await body()) as Schemas["BrowserProxyPatch"];
			if (Object.keys(b).length === 0)
				return err("invalid_request", "empty patch", 400);
			const name = b.name === undefined ? undefined : b.name.trim();
			if (name !== undefined) {
				if (!name || [...name].length > 40)
					return err("invalid_request", "name", 400);
				if (this.proxies.some((x) => x.name === name && x.id !== cur.id))
					return err("proxy_name_taken", name, 409);
			}
			const u = b.url === undefined ? undefined : parseProxyUrl(b.url);
			if (typeof u === "string") return err("invalid_request", u, 400);
			if (u?.auth && b.clearCredentials)
				return err("invalid_request", "url with credentials and clear", 400);
			if (name !== undefined) cur.name = name;
			// 地址或凭据变了：清空上次测试结果（同控制面）
			let changed = false;
			if (u) {
				changed = u.url !== cur.url || u.auth;
				cur.url = u.url;
				cur.scheme = u.scheme;
				if (u.auth) cur.hasCredentials = true;
			}
			if (b.clearCredentials && cur.hasCredentials) {
				cur.hasCredentials = false;
				changed = true;
			}
			if (changed) delete cur.lastTest;
			// 代理名出现在 Profile 与各 orb 的出口里
			if (name !== undefined) this.refreshEgress();
			cur.updatedAt = Date.now();
			return json(cur);
		}
		if (m === "DELETE") {
			const refs = this.proxyRefs(cur.id);
			if (refs) return json(refs, 409);
			this.proxies.splice(i, 1);
			return new Response(null, { status: 204 });
		}
		return null;
	}

	/** 浏览器启停时同步 Chromium 窗口：启动时没有就开一个，关闭时全部去掉（没有任务栏的屏只改 `browser`）。`key` 是屏的键。 */
	private withBrowser(
		key: string,
		desktop: Desktop,
		browser: Desktop["browser"],
	): Desktop {
		if (!desktop.apps) return { ...desktop, browser };
		const wins = desktop.windows ?? [];
		const windows =
			browser !== "running"
				? wins.filter((w) => w.appId !== "chromium")
				: wins.some((w) => w.appId === "chromium")
					? wins
					: [
							...wins.map((w) => ({ ...w, active: false })),
							this.newWindow("chromium", APPS[0].title),
						];
		return this.withApps(key, { ...desktop, browser }, windows);
	}

	/** 任务栏（M25）：启动应用、取图标、窗口操作；M45 起作用于 `screen`。 */
	private dock(
		m: string,
		appOp: RegExpExecArray | null,
		winOp: RegExpExecArray | null,
		screen: string,
	): Response | null {
		const orb = this.deps.orbs.get((appOp ?? winOp)?.[1] ?? "");
		if (!orb) return err("not_found", "orb", 404);
		if (screen !== MAIN_SCREEN && !orb.screens)
			return err("orbd_outdated", "orbd has no desktop-screens", 409);
		const desktop = screenDesktop(orb, screen);
		if (!desktop?.apps)
			return err("orbd_outdated", "orbd has no desktop apps", 409);
		const key = deskKey(orb.id, screen);
		if (appOp) {
			const id = appOp[2] ?? "";
			const app = APPS.find((a) => a.id === id);
			if (appOp[3] === "icon") {
				if (m !== "GET") return null;
				if (orb.state !== "ready")
					return err("orb_unavailable", "orb is not ready", 409);
				if (!app) return err("app_not_found", id, 404);
				return new Response(iconSvg(app.glyph), {
					headers: {
						"Content-Type": "image/svg+xml",
						"Cache-Control": "private, max-age=86400",
					},
				});
			}
			if (m !== "POST") return null;
			if (this.controlOf(key).state === "agent")
				return err("control_agent", "agent is using the desktop", 409);
			if (!app) return err("app_not_found", id, 404);
			const pending = this.launching.get(key) ?? new Set<string>();
			pending.add(app.id);
			this.launching.set(key, pending);
			const chromium = app.id === "chromium";
			setTimeout(() => {
				pending.delete(app.id);
				const now = this.deps.orbs.get(orb.id);
				const wins = (now && screenDesktop(now, screen)?.windows) ?? [];
				this.pushWindows(
					orb.id,
					screen,
					[
						...wins.map((w) => ({ ...w, active: false })),
						this.newWindow(app.id, app.title),
					],
					chromium ? "running" : undefined,
				);
			}, launchMs());
			return json(
				this.pushWindows(
					orb.id,
					screen,
					desktop.windows ?? [],
					chromium && desktop.browser !== "running" ? "starting" : undefined,
				),
			);
		}
		if (!winOp || m !== "POST") return null;
		if (this.controlOf(key).state === "agent")
			return err("control_agent", "agent is using the desktop", 409);
		const action = winOp[3];
		const wins = desktop.windows ?? [];
		const target = wins.find((w) => w.id === winOp[2]);
		if (!target) return err("window_not_found", winOp[2] ?? "", 404);
		const windows =
			action === "close"
				? wins.filter((w) => w !== target)
				: wins.map((w) =>
						w === target
							? {
									...w,
									active: action === "activate",
									minimized: action === "minimize",
								}
							: action === "activate"
								? { ...w, active: false }
								: w,
					);
		// 关掉最后一个 Chromium 窗口，浏览器随之退出
		const browserGone =
			target.appId === "chromium" &&
			!windows.some((w) => w.appId === "chromium");
		return json(
			this.pushWindows(
				orb.id,
				screen,
				windows,
				browserGone ? "stopped" : undefined,
			),
		);
	}
}
