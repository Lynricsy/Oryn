#!/usr/bin/env bun
/**
 * M6 真机验收（计划「验证」D1–D15，另加 D16 无系统标题栏，Linux x64）：自建一套隔离环境，逐项打印 `D<n> PASS|FAIL` 与证据，退出时清理。
 *
 * 用法（web/ 目录）：bun run accept:m6 [-- --only D2,D5]
 *   `accept:m6` 把本脚本包在 `dbus-run-session -- xvfb-run …` 里：私有 D-Bus 会话总线 + Xvfb，宿主的会话与显示不受影响。
 *
 * 前置（一次，见 docs/desktop.md「本机验收」）：
 *   sudo pacman -S --needed libayatana-appindicator dunst gnome-keyring patchelf
 *   make web && make build                                   # bin/orynd bin/orbd bin/oryn bin/fakeomp
 *   go run ./dev/tlsproxy -init -dir .dev/tls                # 本机 CA 与 localhost 证书
 *   sudo trust anchor --store .dev/tls/ca.crt                # 让 WebKitGTK / reqwest 信任该 CA（CA 带名称约束，只能签 localhost；验收后 --remove）
 *   cd web && bun run tauri build --no-bundle                # 或让 D1 构建全部安装包
 *
 * 隔离环境（全部在临时目录 $TMP 下）：
 *   orynd（listen 127.0.0.1:7610，public_url https://localhost:7643，data_dir $TMP/data）；
 *   dev/tlsproxy（127.0.0.1:7643 → 7610，证书目录 .dev/tls，`-static $TMP/updates` 供 D11）；
 *   provider（driver: process，orbd = bin/orbd，agent = bin/fakeomp，orb 根目录 $TMP/orbs）；
 *   gnome-keyring-daemon（HOME / XDG_* 指向 $TMP/keyring，只挂在私有会话总线上）；dunst（所有通知 timeout = 0）；
 *   PATH 前置一个只把参数写进 $TMP/xdg-open.log 的假 xdg-open；XDG_RUNTIME_DIR = $TMP/run。
 *   App 一律带 XDG_CONFIG_HOME / XDG_DATA_HOME / XDG_CACHE_HOME = $TMP/<app>/* 与 ORYN_DESKTOP_EVENT_LOG=$TMP/events.jsonl 启动；
 *   观察面 = 事件日志（web/src-tauri/src/eventlog.rs）+ 服务端 API / 库表 + xdotool / dunstctl / secret-tool。
 *
 * 环境变量：
 *   ORYN_DESKTOP_BIN  App 二进制（默认 web/src-tauri/target/release/oryn-desktop）
 *   ORYN_URL          App 连接的服务器 origin（默认 https://localhost:7643；改成已有真实证书的域名时，该域名须反代到 127.0.0.1:7610，
 *                     此时 D12 的断网步骤不再有效）
 *   M6_WM             先启动的窗口管理器（如 openbox；没有窗口管理器时 xdotool 的窗口操作不生效再设；D16 必须设）
 *   M6_D11_TARGET     D11 两次签名构建用的 CARGO_TARGET_DIR（默认 .dev/m6-d11-target，与正式构建隔离、跨次复用）
 *   M6_NO_STRIP=1     构建 AppImage 时设 NO_STRIP=true（Arch 上 linuxdeploy 的 strip 失败时）
 *   M6_TAG            D14 / D15 检查的 tag（默认 v<Cargo.toml 版本>-rc.1；需先推送该 tag，脚本不推送）
 *   M6_OUT            结果与日志的保存目录（默认 /tmp/oryn-m6-accept/<run>）
 *   M6_KEEP=1         不删除 $TMP（排查用）
 *
 * 场景之间的依赖：D3 / D6–D10 / D12 需要已配对的主 App（`--only` 单跑时自动先配对，不做 D2 的断言）；D6 / D8 / D12 共用线程 $T；
 * D11 会先退出主 App（同一总线上单实例），D12 再把它启动起来；D12 吊销设备后，再跑需要主 App 的场景会重新配对。
 * D16 先退出主 App，用一个未配对的 App（目录 chrome，停在连接页）测按钮 / 拖动 / 边缘拉伸 / 关闭，再回到主 App 测远程页面。
 * D17（M52）不等 orb 就绪，在 Oryn orb 里也能跑（嵌套的 orbd 出站端口与宿主冲突，依赖 orb 的场景跑不了）；跑之前 unset 宿主注入的 ORYN_*。
 * D18（M52 S4 桌面分享进来）同样不等 orb：先退出主 App，带文件路径冷启动，再在运行中带路径起第二个实例，最后在选择页用键盘选工作线程。
 * D19（桌面端本机 Agent）不用 provider：主 App 打开 localAgent 后从 orynd 取内嵌的 orbd（需先 `make build`，它把本机平台的 orbd
 *   嵌进 orynd），以设备令牌登记 runner 并托管 `orbd run --runner --managed --any-dir --terminal`；App 的 HOME 指向 $TMP/app/home，
 *   orbd 的出站代理改到 127.0.0.1:17811（避开宿主 orbd 占着的 7811），agent 用 bin/fakeomp。
 * D20（快速提问小窗）需 M6_WM=openbox：openbox 用去掉 Alt+Space 窗口菜单绑定的配置副本启动（见 wmCommand），
 *   测预热、Alt+Space 唤起 / 收起、底部居中的位置、`--quick`、Esc 与改快捷键后重新注册。
 */
import {
	appendFileSync,
	chmodSync,
	copyFileSync,
	cpSync,
	existsSync,
	mkdirSync,
	mkdtempSync,
	openSync,
	readdirSync,
	readFileSync,
	readlinkSync,
	rmSync,
	statSync,
	writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import type { Subprocess } from "bun";
import { BRIDGE } from "../src/lib/host.ts";
import { buildManifest } from "./updater-manifest.ts";

const ROOT = `${import.meta.dir}/../..`;
const BIN = `${ROOT}/bin`;
const APP =
	process.env.ORYN_DESKTOP_BIN ??
	`${ROOT}/web/src-tauri/target/release/oryn-desktop`;
const IDENT = "com.lynricsy.oryn";
const ORYND_PORT = 7610;
const TLS_PORT = 7643;
const BASE = `http://127.0.0.1:${ORYND_PORT}`;
const LOCAL_ORIGIN = `https://localhost:${TLS_PORT}`;
const ORIGIN = process.env.ORYN_URL ?? LOCAL_ORIGIN;
const TLS_DIR = `${ROOT}/.dev/tls`;
const RUN = Math.random().toString(36).slice(2, 6);
const TMP = mkdtempSync(`${tmpdir()}/oryn-m6-`);
const OUT = process.env.M6_OUT ?? `/tmp/oryn-m6-accept/${RUN}`;
const DB = `${TMP}/data/oryn.db`;
const EVENTS = `${TMP}/events.jsonl`;
const XDG_LOG = `${TMP}/xdg-open.log`;
const LOGS = `${TMP}/logs`;
const VERSION = cargoVersion();

const onlyArg = process.argv.indexOf("--only");
const ONLY =
	onlyArg >= 0 ? new Set((process.argv[onlyArg + 1] ?? "").split(",")) : null;

for (const d of [LOGS, `${TMP}/run`, `${TMP}/fakebin`, `${TMP}/updates`])
	mkdirSync(d, { recursive: true });
chmodSync(`${TMP}/run`, 0o700);

type Env = Record<string, string | undefined>;
/** 所有子进程的基础环境：私有运行时目录；会话总线与 DISPLAY 继承自 dbus-run-session / xvfb-run。 */
const ENV: Env = { ...process.env, XDG_RUNTIME_DIR: `${TMP}/run` };

// ---------------------------------------------------------------- 工具

const sleep = (ms: number) => Bun.sleep(ms);
const q = (s: string) => `'${s.replaceAll("'", "'\\''")}'`;

function cargoVersion(): string {
	const toml = readFileSync(`${ROOT}/web/src-tauri/Cargo.toml`, "utf8");
	const pkg = toml.split(/^\[/m).find((s) => s.startsWith("package]")) ?? "";
	const m = pkg.match(/^version\s*=\s*"([^"]+)"/m);
	if (!m?.[1]) throw new Error("读不到 web/src-tauri/Cargo.toml 的版本");
	return m[1];
}

function sh(
	cmd: string,
	opts: { env?: Env; cwd?: string; timeoutMs?: number } = {},
): { code: number; out: string; stdout: string } {
	const r = Bun.spawnSync(["bash", "-c", cmd], {
		cwd: opts.cwd ?? ROOT,
		env: opts.env ?? ENV,
		timeout: opts.timeoutMs,
	});
	return {
		code: r.exitCode ?? -1,
		out: (r.stdout.toString() + r.stderr.toString()).trim(),
		stdout: r.stdout.toString().trim(),
	};
}

function have(tool: string): boolean {
	return sh(`command -v ${tool}`).code === 0;
}

interface Bg {
	name: string;
	proc: Subprocess;
	log: string;
}
const bgs: Bg[] = [];

/** 后台进程，stdout / stderr 追加到 $TMP/logs/<name>.log；退出时统一清理。 */
function bg(
	name: string,
	cmd: string[],
	opts: { env?: Env; cwd?: string; stdin?: "pipe" | "ignore" } = {},
): Bg {
	const log = `${LOGS}/${name}.log`;
	const fd = openSync(log, "a");
	const proc = Bun.spawn(cmd, {
		cwd: opts.cwd ?? ROOT,
		env: opts.env ?? ENV,
		stdin: opts.stdin ?? "ignore",
		stdout: fd,
		stderr: fd,
	});
	const b = { name, proc, log };
	bgs.push(b);
	return b;
}

const alive = (p: Subprocess) => p.exitCode === null && p.signalCode === null;

async function exited(p: Subprocess, ms: number): Promise<number | null> {
	const r = await Promise.race([p.exited, sleep(ms).then(() => "timeout")]);
	return r === "timeout" ? null : (r as number);
}

async function stop(b: Bg | undefined, ms = 5000) {
	if (!b || !alive(b.proc)) return;
	b.proc.kill("SIGTERM");
	if ((await exited(b.proc, ms)) === null) b.proc.kill("SIGKILL");
	await b.proc.exited;
}

function sql<T = Record<string, unknown>>(qs: string): T[] {
	const r = Bun.spawnSync(["sqlite3", "-json", DB, qs]);
	const s = r.stdout.toString().trim();
	return s ? (JSON.parse(s) as T[]) : [];
}

async function waitFor<T>(
	what: string,
	fn: () =>
		| Promise<T | undefined | null | false>
		| T
		| undefined
		| null
		| false,
	timeoutMs: number,
	intervalMs = 250,
): Promise<T> {
	const deadline = Date.now() + timeoutMs;
	let last: unknown;
	while (Date.now() < deadline) {
		try {
			const v = await fn();
			if (v) return v;
		} catch (e) {
			last = e;
		}
		await sleep(intervalMs);
	}
	throw new Error(
		`超时（${timeoutMs}ms）：${what}${last ? `；最后错误 ${String(last)}` : ""}`,
	);
}

let CLI = "";
let WEB = "";

interface ApiRes {
	status: number;
	json: unknown;
	text: string;
	headers: Headers;
}

async function api(
	method: string,
	path: string,
	body?: unknown,
	headers?: Record<string, string>,
): Promise<ApiRes> {
	const res = await fetch(`${BASE}${path}`, {
		method,
		headers: {
			...(headers ?? { Authorization: `Bearer ${CLI}` }),
			"X-Oryn-CSRF": "1",
			...(body !== undefined ? { "Content-Type": "application/json" } : {}),
		},
		body: body !== undefined ? JSON.stringify(body) : undefined,
		redirect: "manual",
	});
	const text = await res.text();
	let json: unknown = null;
	try {
		json = JSON.parse(text);
	} catch {
		// 非 JSON 体
	}
	return { status: res.status, json, text, headers: res.headers };
}

function cli(args: string) {
	return sh(`${q(`${BIN}/oryn`)} ${args}`, {
		env: { ...ENV, ORYN_API_URL: BASE, ORYN_API_TOKEN: CLI },
	});
}

// ---------------------------------------------------------------- 结果

type Verdict = "PASS" | "FAIL";
const results: { id: string; verdict: Verdict; evidence: string[] }[] = [];
let evidence: string[] = [];
const note = (s: string) => {
	evidence.push(s);
	console.log(`    · ${s}`);
};
const check = (ok: boolean, what: string) => {
	note(`${ok ? "✓" : "✗"} ${what}`);
	if (!ok) throw new Error(`断言失败：${what}`);
};

function screenshot(name: string) {
	if (!have("import")) return;
	mkdirSync(OUT, { recursive: true });
	const p = `${OUT}/${name}.png`;
	if (sh(`import -window root ${q(p)}`).code === 0) note(`截图 ${p}`);
}

// ---------------------------------------------------------------- 事件日志

interface Ev {
	ts: number;
	event: string;
	/** 在事件日志里的行号（0 起） */
	i: number;
	[k: string]: unknown;
}

function events(): Ev[] {
	if (!existsSync(EVENTS)) return [];
	const out: Ev[] = [];
	for (const line of readFileSync(EVENTS, "utf8").split("\n")) {
		if (!line.trim()) continue;
		try {
			out.push({ ...(JSON.parse(line) as Ev), i: out.length });
		} catch {
			// 写了一半的行
		}
	}
	return out;
}

/** 当前事件条数：之后 `ev(..., {after})` 只看这之后的事件。 */
const mark = () => events().length;

function since(after: number, name?: string): Ev[] {
	return events().filter((e) => e.i >= after && (!name || e.event === name));
}

const show = (e: Ev) => {
	const { i: _i, ts: _ts, ...rest } = e;
	return JSON.stringify(rest);
};

/** 在事件日志里等到 `name`（默认 15 秒）。 */
async function ev(
	name: string,
	opts: { after?: number; where?: (e: Ev) => boolean; timeoutMs?: number } = {},
): Promise<Ev> {
	const e = await waitFor(
		`事件 ${name}`,
		() =>
			since(opts.after ?? 0, name).find((x) => !opts.where || opts.where(x)),
		opts.timeoutMs ?? 15_000,
		200,
	);
	note(`事件 ${show(e)}`);
	return e;
}

// ---------------------------------------------------------------- App 进程

interface App {
	name: string;
	bin: string;
	env: Env;
	proc: Subprocess;
	/** 启动时的事件条数 */
	start: number;
}

function appEnv(name: string, extra: Env = {}): Env {
	const base = `${TMP}/${name}`;
	return {
		...ENV,
		XDG_CONFIG_HOME: `${base}/config`,
		XDG_DATA_HOME: `${base}/data`,
		XDG_CACHE_HOME: `${base}/cache`,
		ORYN_DESKTOP_EVENT_LOG: EVENTS,
		PATH: `${TMP}/fakebin:${process.env.PATH ?? ""}`,
		// Xvfb 下 WebKitGTK 的 DMA-BUF / 合成渲染不可用
		WEBKIT_DISABLE_DMABUF_RENDERER: "1",
		WEBKIT_DISABLE_COMPOSITING_MODE: "1",
		NO_AT_BRIDGE: "1",
		...extra,
	};
}

const cfgDir = (name: string) => `${TMP}/${name}/config/${IDENT}`;

function readConfig(name: string): Record<string, unknown> {
	return JSON.parse(readFileSync(`${cfgDir(name)}/config.json`, "utf8"));
}

function writeConfig(name: string, cfg: Record<string, unknown>) {
	mkdirSync(cfgDir(name), { recursive: true });
	writeFileSync(`${cfgDir(name)}/config.json`, JSON.stringify(cfg, null, 2));
}

let appSeq = 0;
function launch(
	name: string,
	args: string[] = [],
	opts: { bin?: string; extra?: Env } = {},
): App {
	const env = appEnv(name, opts.extra);
	const bin = opts.bin ?? APP;
	const start = mark();
	const b = bg(`app-${name}-${++appSeq}`, [bin, ...args], { env });
	return { name, bin, env, proc: b.proc, start };
}

/** 跑一次（第二实例、`--quit` 等）并等它退出。 */
async function once(
	name: string,
	args: string[],
	opts: { bin?: string; extra?: Env; timeoutMs?: number } = {},
): Promise<{ code: number | null; ms: number }> {
	const t0 = Date.now();
	const a = launch(name, args, opts);
	const code = await exited(a.proc, opts.timeoutMs ?? 10_000);
	if (code === null) a.proc.kill("SIGKILL");
	return { code, ms: Date.now() - t0 };
}

/** `--quit` 让运行中的实例正常退出；返回它的退出码（不是自己启动的进程时返回 null）。 */
async function quit(app: App | undefined, timeoutMs = 20_000) {
	if (!app) return null;
	await once(app.name, ["--quit"], { bin: app.bin, extra: pick(app.env) });
	if (!alive(app.proc)) return app.proc.exitCode;
	const code = await exited(app.proc, timeoutMs);
	if (code === null) {
		note(`${app.name} 没有响应 --quit，强制结束`);
		app.proc.kill("SIGKILL");
	}
	return code;
}

/** appEnv 之外的那部分（如单独的总线地址），让第二实例与第一实例在同一环境。 */
function pick(env: Env): Env {
	const keys = ["DBUS_SESSION_BUS_ADDRESS", "APPIMAGE_EXTRACT_AND_RUN"];
	return Object.fromEntries(keys.map((k) => [k, env[k]]).filter(([, v]) => v));
}

function pids(): number[] {
	const r = sh("pgrep -x oryn-desktop");
	return r.stdout ? r.stdout.split("\n").map(Number) : [];
}

function windowId(): string {
	for (const flag of ["--onlyvisible ", ""]) {
		const r = sh(`xdotool search ${flag}--name '^Oryn$'`);
		const id = r.stdout.split("\n")[0]?.trim();
		if (id) return id;
	}
	throw new Error("找不到标题为 Oryn 的窗口");
}

// ---------------------------------------------------------------- 线程

interface Thread {
	id: string;
	state: string;
	unread: boolean;
	title: string;
	orbId?: string | null;
}

async function getThread(tid: string): Promise<Thread> {
	const r = await api("GET", `/api/v1/threads/${tid}`);
	if (r.status !== 200) throw new Error(`GET threads/${tid} ${r.status}`);
	return r.json as Thread;
}

async function createThread(body: Record<string, unknown>): Promise<string> {
	const r = await api("POST", "/api/v1/threads", body);
	if (r.status !== 201) throw new Error(`建线程失败 ${r.status} ${r.text}`);
	const j = r.json as { thread?: { id: string }; id?: string };
	const id = j.thread?.id ?? j.id;
	if (!id) throw new Error(`建线程的应答里没有 id：${r.text}`);
	return id;
}

function entryCount(tid: string): number {
	return (
		sql<{ c: number }>(
			`select count(*) c from entries where thread_id='${tid}'`,
		)[0]?.c ?? 0
	);
}

async function waitTurn(tid: string, before: number, timeoutMs = 120_000) {
	return waitFor(
		`线程 ${tid} 这一轮结束`,
		async () => {
			if (entryCount(tid) < before + 2) return undefined;
			const t = await getThread(tid);
			return t.state === "idle" ? t : undefined;
		},
		timeoutMs,
		500,
	);
}

async function notificationCount(): Promise<number> {
	const r = await api("GET", "/api/v1/notifications?limit=100");
	if (r.status !== 200) throw new Error(`GET notifications ${r.status}`);
	return (r.json as { notifications: unknown[] }).notifications.length;
}

function secretEntries(): string[] {
	const r = sh(`secret-tool search --all service ${IDENT}`);
	return r.out.split("\n").filter((l) => /^secret = odt_/.test(l.trim()));
}

// ---------------------------------------------------------------- 环境

let TLS: Bg | undefined;
let MAIN: App | undefined;
let DEVICE = "";
let T = "";

function writeFiles() {
	writeFileSync(
		`${TMP}/orynd.yaml`,
		`listen: ["127.0.0.1:${ORYND_PORT}"]
public_url: "${ORIGIN}"
portal_domain: ""
data_dir: "${TMP}/data"
log_level: "info"
idle: { agent_idle: "30m", user_idle: "30m", stop_after_frozen: "24h", wake_on_focus: true }
orb_defaults: { provider: "local", type: "" }
`,
	);
	writeFileSync(
		`${TMP}/provider.yaml`,
		`url: "${BASE}"
token_file: "${TMP}/provider.token"
orb_url: "${BASE}"
driver: process
`,
	);
	writeFileSync(
		`${TMP}/fakebin/xdg-open`,
		`#!/bin/sh\nprintf '%s\\n' "$*" >> ${q(XDG_LOG)}\n`,
	);
	chmodSync(`${TMP}/fakebin/xdg-open`, 0o755);
	// 所有紧急级别都不自动消失，便于 dunstctl 读取与触发
	writeFileSync(
		`${TMP}/dunstrc`,
		"[global]\n    monitor = 0\n[urgency_low]\n    timeout = 0\n[urgency_normal]\n    timeout = 0\n[urgency_critical]\n    timeout = 0\n",
	);
}

function startTls() {
	TLS = bg("tlsproxy", [
		`${TMP}/bin/tlsproxy`,
		"-listen",
		`127.0.0.1:${TLS_PORT}`,
		"-target",
		BASE,
		"-dir",
		TLS_DIR,
		"-static",
		`${TMP}/updates`,
	]);
	return waitFor(
		"tlsproxy 就绪",
		() =>
			sh(
				`curl -sk -o ${q(`${TMP}/curl.out`)} -w '%{http_code}' ${LOCAL_ORIGIN}/healthz`,
			).stdout === "200",
		15_000,
	);
}

async function hasBusName(name: string, env: Env = ENV) {
	const r = sh(
		`gdbus call --session --dest org.freedesktop.DBus --object-path /org/freedesktop/DBus --method org.freedesktop.DBus.NameHasOwner ${name}`,
		{ env },
	);
	return r.stdout.includes("true");
}

async function setup() {
	if (!process.env.DISPLAY || !process.env.DBUS_SESSION_BUS_ADDRESS)
		throw new Error(
			"需要在 dbus-run-session + xvfb-run 里运行：cd web && bun run accept:m6",
		);
	const missing = [
		"curl",
		"sqlite3",
		"go",
		"gdbus",
		"dbus-daemon",
		"gnome-keyring-daemon",
		"secret-tool",
		"dunst",
		"dunstctl",
		"xdotool",
		"xdg-mime",
		"ar",
		"rg",
	].filter((t) => !have(t));
	if (missing.length) throw new Error(`缺少工具：${missing.join(" ")}`);
	for (const b of ["orynd", "orbd", "oryn", "fakeomp"])
		if (!existsSync(`${BIN}/${b}`))
			throw new Error(`缺少 ${BIN}/${b}：先 make web && make build`);
	writeFiles();

	if (process.env.M6_WM) bg("wm", wmCommand(process.env.M6_WM));
	if (process.env.M6_COMPOSITOR === "picom") bg("compositor", picomCommand());

	// 私有凭据库：HOME / XDG_* 都在 $TMP，只注册在本脚本的会话总线上；空口令解锁
	const kr = `${TMP}/keyring`;
	for (const d of ["data", "config", "cache"])
		mkdirSync(`${kr}/${d}`, { recursive: true });
	const keyring = bg(
		"gnome-keyring",
		[
			"gnome-keyring-daemon",
			"--foreground",
			"--unlock",
			"--components=secrets",
		],
		{
			env: {
				...ENV,
				HOME: kr,
				XDG_DATA_HOME: `${kr}/data`,
				XDG_CONFIG_HOME: `${kr}/config`,
				XDG_CACHE_HOME: `${kr}/cache`,
			},
			stdin: "pipe",
		},
	);
	// 口令必须非空：空口令时守护进程不会自建 login 集合，而是去调图形提示器（Xvfb 下无显示可用），
	// 结果 Secret Service 没有默认集合，App 只能回退到文件。
	const stdin = keyring.proc.stdin;
	if (stdin && typeof stdin !== "number") {
		stdin.write("oryn-accept");
		stdin.end();
	}
	// 名字没被我们的守护进程占上就停：否则 App 的调用会经 D-Bus 激活一个读写真实 HOME 的实例
	await waitFor(
		"gnome-keyring 占用 org.freedesktop.secrets",
		() => hasBusName("org.freedesktop.secrets"),
		10_000,
	);

	bg("dunst", ["dunst", "-config", `${TMP}/dunstrc`]);
	await waitFor(
		"dunst 就绪",
		() => hasBusName("org.freedesktop.Notifications"),
		10_000,
	);

	bg("orynd", [`${BIN}/orynd`, "--config", `${TMP}/orynd.yaml`]);
	await waitFor(
		"orynd 就绪",
		async () => (await fetch(`${BASE}/healthz`)).ok,
		30_000,
	);

	const build = sh(`go build -o ${q(`${TMP}/bin/tlsproxy`)} ./dev/tlsproxy`);
	if (build.code !== 0) throw new Error(`构建 tlsproxy 失败：${build.out}`);
	await startTls();
	// 系统信任库里没有本机 CA 时，WebKitGTK 与 App 的 reqwest 都会拒绝 https://localhost:7643
	if (
		ORIGIN === LOCAL_ORIGIN &&
		sh(`curl -s -o ${q(`${TMP}/curl.out`)} ${LOCAL_ORIGIN}/healthz`).code !== 0
	)
		console.warn(
			`!! 系统不信任 ${TLS_DIR}/ca.crt：先 sudo trust anchor --store ${TLS_DIR}/ca.crt`,
		);

	const admin = (args: string) =>
		sh(`${q(`${BIN}/orynd`)} --config ${q(`${TMP}/orynd.yaml`)} admin ${args}`);
	const dev = admin("create-device --name accept --kind cli");
	if (dev.code !== 0) throw new Error(`create-device 失败：${dev.out}`);
	CLI = dev.stdout;
	const ses = admin("create-web-session --user-agent m6-accept");
	if (ses.code !== 0) throw new Error(`create-web-session 失败：${ses.out}`);
	WEB = ses.stdout;

	const prov = cli("provider create local");
	if (prov.code !== 0) throw new Error(`provider create 失败：${prov.out}`);
	writeFileSync(`${TMP}/provider.token`, `${prov.stdout}\n`, { mode: 0o600 });
	bg(
		"provider",
		[`${BIN}/oryn`, "provider", "run", "--config", `${TMP}/provider.yaml`],
		{
			env: {
				...ENV,
				ORYN_ORBD_BIN: `${BIN}/orbd`,
				ORYN_AGENT_BIN: `${BIN}/fakeomp`,
				ORYN_PROCESS_ROOT: `${TMP}/orbs`,
			},
		},
	);
}

/** 结束 cwd 落在 $TMP 下的残余进程（process 驱动起的 orbd / fakeomp 等）。 */
function killStragglers() {
	for (const pid of readdirSync("/proc")) {
		if (!/^\d+$/.test(pid) || Number(pid) === process.pid) continue;
		try {
			if (readlinkSync(`/proc/${pid}/cwd`).startsWith(TMP))
				process.kill(Number(pid), "SIGKILL");
		} catch {
			// 已退出或无权限
		}
	}
}

let cleaned = false;
async function cleanup() {
	if (cleaned) return;
	cleaned = true;
	for (const b of bgs.filter((x) => x.name.startsWith("app-")))
		if (alive(b.proc)) b.proc.kill("SIGTERM");
	// 自更新重启出来的实例不是本脚本的子进程
	for (const pid of pids()) {
		try {
			if (readFileSync(`/proc/${pid}/environ`, "utf8").includes(EVENTS))
				process.kill(pid, "SIGTERM");
		} catch {
			// 已退出
		}
	}
	for (const b of [...bgs].reverse()) await stop(b, 3000);
	killStragglers();
	try {
		mkdirSync(OUT, { recursive: true });
		for (const f of [EVENTS, XDG_LOG])
			if (existsSync(f)) copyFileSync(f, `${OUT}/${f.split("/").pop()}`);
		cpSync(LOGS, `${OUT}/logs`, { recursive: true });
		writeFileSync(`${OUT}/results.json`, JSON.stringify(results, null, 2));
	} catch (e) {
		console.warn(`保存结果失败：${String(e)}`);
	}
	if (process.env.M6_KEEP === "1") console.log(`保留临时目录 ${TMP}`);
	else rmSync(TMP, { recursive: true, force: true });
}

for (const sig of ["SIGINT", "SIGTERM"] as const)
	process.on(sig, () => {
		void cleanup().then(() => process.exit(130));
	});

// ---------------------------------------------------------------- 夹具

/** 在 name 目录下用 `--server` 启动并完成配对（`--only` 单跑时复用），返回设备号与启动前的事件位置。 */
async function pairApp(name: string, extra: Env = {}) {
	const after = mark();
	const app = launch(name, ["--server", ORIGIN], { extra });
	const started = await ev("pair.started", { after, timeoutMs: 30_000 });
	const r = await api(
		"POST",
		"/api/v1/devices/pair/approve",
		{ code: started.code },
		{ Cookie: `__Host-oryn_session=${WEB}` },
	);
	if (r.status >= 300) throw new Error(`批准配对失败 ${r.status} ${r.text}`);
	note(`已批准配对 ${String(started.code)}`);
	const approved = await ev("pair.approved", { after, timeoutMs: 30_000 });
	return { app, deviceId: String(approved.deviceId), started, after };
}

/** 主 App（目录 app）已配对并进入远程页面。 */
async function ensureMain(): Promise<App> {
	if (MAIN && alive(MAIN.proc) && DEVICE) return MAIN;
	if (!DEVICE) {
		const p = await pairApp("app");
		MAIN = p.app;
		DEVICE = p.deviceId;
		await ev("web.ready", { after: p.after, timeoutMs: 30_000 });
		return MAIN;
	}
	MAIN = launch("app");
	await ev("web.ready", { after: MAIN.start, timeoutMs: 30_000 });
	return MAIN;
}

/** 主 App 窗口当前是否可见（本进程启动后没有 window 事件 = 刚启动，可见）。 */
function mainVisible(): boolean {
	const last = since(MAIN?.start ?? 0, "window").pop();
	return last ? last.visible === true : true;
}

async function ensureVisible() {
	if (mainVisible()) return;
	const a = mark();
	await once("app", []); // 第二实例 → 显示并聚焦主窗口
	await ev("window", { after: a, where: (e) => e.visible === true });
}

async function ensureHidden() {
	if (!mainVisible()) return;
	const a = mark();
	sh(`xdotool windowquit ${windowId()}`);
	await ev("window", { after: a, where: (e) => e.visible === false });
}

/** 线程 $T：「回复 ok」跑完、未读。 */
async function ensureThread(): Promise<string> {
	if (T) return T;
	T = await createThread({
		prompt: "回复 ok",
		executor: { kind: "new_orb", provider: "local" },
	});
	note(`线程 ${T}`);
	await waitFor(
		`线程 ${T} idle 且未读`,
		async () => {
			const t = await getThread(T);
			return t.state === "idle" && t.unread ? t : undefined;
		},
		180_000,
		1000,
	);
	return T;
}

function orbOf(tid: string): string {
	const r = sql<{ orb_id: string | null }>(
		`select orb_id from threads where id='${tid}'`,
	)[0];
	if (!r?.orb_id) throw new Error(`线程 ${tid} 没有 orb`);
	return r.orb_id;
}

// ---------------------------------------------------------------- D1–D15

/**
 * 生成一把一次性更新签名密钥（只放在本次运行的临时目录 dir 里，跑完随 $TMP 删除）。
 * 验收从不读取发版密钥：发版私钥只存在于离线备份与 CI secret 中。
 */
function oneShotUpdaterKey(dir: string): UpdaterKey {
	mkdirSync(dir, { recursive: true });
	const pw = `m6-${RUN}`;
	const gen = sh(
		`bun run tauri signer generate --ci -p ${q(pw)} -w ${q(`${dir}/updater.key`)}`,
		{ cwd: `${ROOT}/web` },
	);
	check(gen.code === 0, `一次性更新密钥${gen.code ? `：${gen.out}` : ""}`);
	return {
		dir,
		key: readFileSync(`${dir}/updater.key`, "utf8").trim(),
		pub: readFileSync(`${dir}/updater.key.pub`, "utf8").trim(),
		pw,
	};
}

type UpdaterKey = { dir: string; key: string; pub: string; pw: string };

/**
 * 用一次性密钥签名运行 `tauri build`：写一份 `--config` 覆盖文件，把 plugins.updater.pubkey 换成该密钥的公钥
 * （其余字段与 tauri.conf.json 深合并），私钥与口令只经环境变量交给这一次构建。
 */
function signedBuild(
	k: UpdaterKey,
	name: string,
	override: Record<string, unknown>,
	args: string,
	env: Env = {},
) {
	const updater = (override.plugins as { updater?: object } | undefined)
		?.updater;
	const conf = `${k.dir}/tauri.${name}.json`;
	writeFileSync(
		conf,
		JSON.stringify({
			...override,
			plugins: {
				...(override.plugins as object | undefined),
				updater: { ...updater, pubkey: k.pub },
			},
		}),
	);
	return sh(`bun run tauri build ${args} --config ${q(conf)}`.trim(), {
		cwd: `${ROOT}/web`,
		env: {
			...ENV,
			...env,
			TAURI_SIGNING_PRIVATE_KEY: k.key,
			TAURI_SIGNING_PRIVATE_KEY_PASSWORD: k.pw,
			...(process.env.M6_NO_STRIP === "1" ? { NO_STRIP: "true" } : {}),
		},
		timeoutMs: 60 * 60_000,
	});
}

async function D1() {
	// tauri.conf.json 配了更新公钥且 createUpdaterArtifacts=true，打包必须有对应私钥才能产出 .sig。
	// 本机用一次性密钥并经 --config 覆盖公钥（CI 用 secrets）；产出的包只供验收，不对外分发。
	const r = signedBuild(oneShotUpdaterKey(`${TMP}/d1-key`), "d1", {}, "");
	check(
		r.code === 0,
		`tauri build 退出码 ${r.code}${r.code ? `：${r.out.slice(-2000)}` : ""}`,
	);
	const bundle = `${ROOT}/web/src-tauri/target/release/bundle`;
	const deb = `${bundle}/deb/Oryn_${VERSION}_amd64.deb`;
	for (const f of [
		deb,
		`${bundle}/rpm/Oryn-${VERSION}-1.x86_64.rpm`,
		`${bundle}/appimage/Oryn_${VERSION}_amd64.AppImage`,
		`${bundle}/appimage/Oryn_${VERSION}_amd64.AppImage.sig`,
	])
		check(existsSync(f), `产物 ${f.slice(bundle.length + 1)}`);
	const x = `${TMP}/deb`;
	mkdirSync(x, { recursive: true });
	const desk = sh(
		`cd ${q(x)} && ar x ${q(deb)} && tar -xf data.tar.* && cat usr/share/applications/*.desktop`,
	);
	check(
		desk.code === 0 && /MimeType=.*x-scheme-handler\/oryn/.test(desk.stdout),
		`deb 的 .desktop 含 x-scheme-handler/oryn（${desk.stdout.split("\n").find((l) => l.startsWith("MimeType")) ?? desk.out.slice(0, 200)}）`,
	);
	const smoke = await once("smoke", ["--smoke"], { timeoutMs: 45_000 });
	check(smoke.code === 0, `--smoke 退出码 ${smoke.code}（${smoke.ms}ms）`);
}

async function D2() {
	if (MAIN) await quit(MAIN);
	rmSync(`${TMP}/app`, { recursive: true, force: true });
	const { app, deviceId, started, after } = await pairApp("app");
	MAIN = app;
	DEVICE = deviceId;
	const verifyUrl = String(started.verifyUrl);
	check(verifyUrl === `${ORIGIN}/pair`, `verifyUrl = ${verifyUrl}`);
	await waitFor(
		"假 xdg-open 收到 verifyUrl",
		() =>
			existsSync(XDG_LOG) &&
			readFileSync(XDG_LOG, "utf8")
				.split("\n")
				.some((l) => l.trim() === verifyUrl),
		10_000,
	);
	note(`xdg-open.log 含 ${verifyUrl}`);
	let cur = after;
	const seq: Ev[] = [];
	for (const name of [
		"pair.approved",
		"token.stored",
		"session.minted",
		"web.ready",
	]) {
		const e = await ev(name, { after: cur, timeoutMs: 30_000 });
		seq.push(e);
		cur = e.i + 1;
	}
	check(
		seq[1]?.store === "keyring",
		`token.stored.store = ${String(seq[1]?.store)}`,
	);
	check(
		seq[3]?.origin === ORIGIN && seq[3]?.bridge === BRIDGE,
		`web.ready origin = ${String(seq[3]?.origin)}、bridge = ${String(seq[3]?.bridge)}`,
	);
	const dev = await waitFor(
		"设备列表里有该桌面设备且 lastSeenAt 非空",
		async () => {
			const r = await api("GET", "/api/v1/devices");
			const list = (r.json as { devices: Record<string, unknown>[] }).devices;
			const d = list.find((x) => x.id === deviceId);
			return d?.kind === "desktop" && d.lastSeenAt ? d : undefined;
		},
		10_000,
	);
	note(`设备 ${JSON.stringify(dev)}`);
	const n = sql<{ c: number }>(
		`select count(*) c from web_sessions where device_id='${deviceId}'`,
	)[0]?.c;
	check(n === 1, `web_sessions where device_id = ${n} 行`);
}

async function D3() {
	await ensureMain();
	const s = secretEntries();
	check(
		s.length === 1,
		`secret-tool search 找到 ${s.length} 条 odt_ 令牌（值不打印）`,
	);
	const g = sh(`grep -rl odt_ ${q(`${TMP}/app`)} ${q(EVENTS)}`);
	check(
		g.stdout === "",
		`配置目录与事件日志里没有 odt_${g.stdout ? `：${g.stdout}` : ""}`,
	);
}

/** 不带任何 service 目录的私有会话总线：上面没有 Secret Service，也不会被 D-Bus 激活出来。 */
async function bareBus(): Promise<string> {
	const sock = `${TMP}/run/bus-bare`;
	writeFileSync(
		`${TMP}/bus-bare.conf`,
		`<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:path=${sock}</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`,
	);
	bg("dbus-bare", [
		"dbus-daemon",
		"--nofork",
		`--config-file=${TMP}/bus-bare.conf`,
	]);
	await waitFor("私有总线就绪", () => existsSync(sock), 10_000);
	const addr = `unix:path=${sock}`;
	check(
		!(await hasBusName("org.freedesktop.secrets", {
			...ENV,
			DBUS_SESSION_BUS_ADDRESS: addr,
		})),
		"新总线上没有 org.freedesktop.secrets",
	);
	return addr;
}

async function D4() {
	// 「停掉 gnome-keyring」= 让 App 连到一条没有 Secret Service 的会话总线（不碰其它场景正在用的凭据库）
	const bus = await bareBus();
	rmSync(`${TMP}/app2`, { recursive: true, force: true });
	const { app, after } = await pairApp("app2", {
		DBUS_SESSION_BUS_ADDRESS: bus,
	});
	try {
		const st = await ev("token.stored", { after, timeoutMs: 30_000 });
		check(st.store === "file", `token.stored.store = ${String(st.store)}`);
		const cred = `${cfgDir("app2")}/credentials.json`;
		const mode = existsSync(cred)
			? (statSync(cred).mode & 0o777).toString(8)
			: "不存在";
		check(mode === "600", `${cred.slice(TMP.length + 1)} 权限 ${mode}`);
		const ts = readConfig("app2").tokenStore;
		check(ts === "file", `config.json tokenStore = ${String(ts)}`);
	} finally {
		await quit(app);
	}
}

async function D5() {
	const admin = sh(
		`${q(`${BIN}/orynd`)} --config ${q(`${TMP}/orynd.yaml`)} admin create-device --name b --kind desktop`,
	);
	check(admin.code === 0, "admin create-device --kind desktop");
	const D = admin.stdout;
	const mint = await api("POST", "/api/v1/auth/app-session", undefined, {
		Authorization: `Bearer ${D}`,
	});
	check(
		mint.status === 200,
		`desktop 令牌 POST auth/app-session → ${mint.status}`,
	);
	const code = (mint.json as { code: string }).code;
	const redeem = () =>
		fetch(
			`${BASE}/auth/app?code=${encodeURIComponent(code)}&next=${encodeURIComponent("/t/x")}`,
			{
				redirect: "manual",
			},
		);
	const r1 = await redeem();
	const cookies1 = r1.headers.getSetCookie();
	const sess = cookies1.find((c) => c.startsWith("__Host-oryn_session="));
	check(
		r1.status === 302 && r1.headers.get("location") === "/t/x",
		`兑换 → ${r1.status} Location: ${r1.headers.get("location")}`,
	);
	check(
		!!sess && /;\s*Secure/i.test(sess) && /;\s*HttpOnly/i.test(sess),
		`Set-Cookie: ${sess?.replace(/=[^;]+/, "=…") ?? "无"}`,
	);
	const cookieVal = sess?.split(";")[0] ?? "";
	const approve = await api(
		"POST",
		"/api/v1/devices/pair/approve",
		{ code: "ABCD-EFGH" },
		{ Cookie: cookieVal },
	);
	check(approve.status === 403, `App 会话批准配对 → ${approve.status}`);
	const cliMint = await api("POST", "/api/v1/auth/app-session");
	check(
		cliMint.status === 403 &&
			(cliMint.json as { code?: string })?.code === "app_session_unsupported",
		`CLI 令牌 → ${cliMint.status} ${cliMint.text}`,
	);
	const r2 = await redeem();
	const again = r2.headers
		.getSetCookie()
		.filter((c) => c.startsWith("__Host-oryn_session="));
	check(
		r2.status === 302 && again.length === 0,
		`同一个码再兑换 → ${r2.status}，Set-Cookie ${again.length} 条`,
	);
}

async function D6() {
	await ensureMain();
	const tid = await ensureThread();
	check((await getThread(tid)).unread === true, "线程未读");
	const a = mark();
	const second = await once("app", [`oryn://thread/${tid}`], {
		timeoutMs: 10_000,
	});
	check(
		second.code === 0 && second.ms <= 3000,
		`第二个进程退出码 ${second.code}，用时 ${second.ms}ms`,
	);
	const ps = pids();
	check(ps.length === 1, `pgrep -x oryn-desktop = ${ps.join(",") || "无"}`);
	await ev("instance.second", { after: a });
	await ev("deeplink", { after: a, where: (e) => e.path === `/t/${tid}` });
	await ev("open", {
		after: a,
		where: (e) => e.path === `/t/${tid}` && e.delivered === true,
	});
	await waitFor(
		"线程被页面打开后 unread = false",
		async () => (await getThread(tid)).unread === false,
		5_000,
	);
	note("unread = false");
	const mime = sh("xdg-mime query default x-scheme-handler/oryn", {
		env: MAIN?.env,
	});
	check(mime.stdout !== "", `xdg-mime 默认处理程序 = ${mime.stdout || "空"}`);

	const b = mark();
	const bad = await once("app", ["oryn://thread/../../settings"]);
	check(bad.code === 0, `非法链接的第二实例退出码 ${bad.code}`);
	await ev("deeplink", { after: b, where: (e) => e.path == null });
	await sleep(2000);
	const opens = since(b, "open");
	check(
		opens.length === 0,
		`非法链接之后没有新的 open（${opens.map(show).join(" ")}）`,
	);
}

async function D7() {
	await ensureMain();
	await ensureVisible();
	const tid = await ensureThread();
	// 托盘图标按「待处理 + 未读 > 0」切换：先让 $T 被页面打开（清未读），单跑 D7 时图标才会从 normal 起步
	if ((await getThread(tid)).unread) {
		await once("app", [`oryn://thread/${tid}`], { timeoutMs: 10_000 });
		await waitFor(
			"$T 未读被清",
			async () => ((await getThread(tid)).unread ? undefined : true),
			10_000,
		);
	}
	await waitFor(
		"托盘当前为 normal",
		() => (since(0, "tray").at(-1)?.icon === "normal" ? true : undefined),
		10_000,
	);
	const a = mark();
	sh(`xdotool windowquit ${windowId()}`);
	await ev("window", { after: a, where: (e) => e.visible === false });
	await sleep(1000);
	check(!!MAIN && alive(MAIN.proc), "关窗后进程仍在");

	const b = mark();
	const t2 = await createThread({
		prompt: "ask：请选一个选项",
		executor: { kind: "orb", orbId: orbOf(tid) },
	});
	note(`线程 ${t2}（挂在 $T 的 orb 上）`);
	await waitFor(
		`线程 ${t2} awaiting_input`,
		async () => (await getThread(t2)).state === "awaiting_input",
		120_000,
		500,
	);
	await ev("status", {
		after: b,
		where: (e) => e.awaiting === 1,
		timeoutMs: 30_000,
	});
	await ev("tray", { after: b, where: (e) => e.icon === "attention" });

	const c = mark();
	const p = await api("PATCH", `/api/v1/threads/${t2}`, { archived: true });
	check(p.status === 200, `归档 ${t2} → ${p.status}`);
	await ev("status", {
		after: c,
		where: (e) => e.awaiting === 0,
		timeoutMs: 30_000,
	});
	await ev("tray", { after: c, where: (e) => e.icon === "normal" });
}

interface DunstEntry {
	appname: string;
	summary: string;
}

function dunstHistory(): DunstEntry[] {
	const r = sh("dunstctl history");
	const j = JSON.parse(r.stdout || "{}") as {
		data?: Record<string, { data: unknown }>[][];
	};
	return (j.data?.[0] ?? []).map((n) => ({
		appname: String(n.appname?.data ?? ""),
		summary: String(n.summary?.data ?? ""),
	}));
}

async function D8() {
	await ensureMain();
	const tid = await ensureThread();
	await ensureHidden();
	sh("dunstctl close-all");
	const title = (await getThread(tid)).title;

	const a = mark();
	let before = entryCount(tid);
	check(
		cli(`thread send ${tid} ${q("数到 3")}`).code === 0,
		"oryn thread send",
	);
	await waitTurn(tid, before);
	const shown = await ev("notify.shown", {
		after: a,
		where: (e) => e.path === `/t/${tid}`,
		timeoutMs: 30_000,
	});
	const displayed = Number(sh("dunstctl count displayed").stdout);
	check(displayed >= 1, `dunst 正在显示 ${displayed} 条通知`);

	const b = mark();
	sh("dunstctl action 0");
	let clicked = await ev("notify.clicked", {
		after: b,
		timeoutMs: 5_000,
	}).catch(() => null);
	if (!clicked) {
		note("dunstctl action 0 没有触发点击，改用 D-Bus NotificationAction");
		sh(
			"gdbus call --session --dest org.freedesktop.Notifications --object-path /org/freedesktop/Notifications --method org.dunstproject.cmd0.NotificationAction 0",
		);
		clicked = await ev("notify.clicked", { after: b, timeoutMs: 10_000 });
	}
	await ev("window", { after: b, where: (e) => e.visible === true });
	await ev("open", {
		after: b,
		where: (e) => e.path === `/t/${tid}` && e.delivered === true,
	});
	sh("dunstctl close-all");
	const hit = dunstHistory().find(
		(n) => n.appname === "Oryn" && n.summary === String(shown.title),
	);
	check(
		!!hit && (!title || hit.summary.includes(title)),
		`dunst 历史：${hit ? JSON.stringify(hit) : JSON.stringify(dunstHistory().slice(0, 3))}（线程标题 ${JSON.stringify(title)}）`,
	);

	// 窗口可见且停在该线程页：不应再有系统通知，服务端也不生成通知
	await sleep(2000);
	const n0 = await notificationCount();
	const c = mark();
	before = entryCount(tid);
	check(cli(`thread send ${tid} ${q("数到 3")}`).code === 0, "再发一次");
	await waitTurn(tid, before);
	await sleep(10_000);
	const again = since(c, "notify.shown");
	check(
		again.length === 0,
		`可见时没有新的 notify.shown（${again.map(show).join(" ")}）`,
	);
	const n1 = await notificationCount();
	check(n1 === n0, `GET notifications 条数 ${n0} → ${n1}`);
}

async function D9() {
	await ensureMain();
	await ensureVisible();
	const w = windowId();
	// 有窗口管理器时要经 _NET_ACTIVE_WINDOW 激活（openbox 会忽略直接设焦点）；没有 WM 时退回 windowfocus
	sh(
		`xdotool windowactivate --sync ${w} 2>/dev/null || xdotool windowraise ${w} windowfocus ${w}`,
	);
	await sleep(500);
	const a = mark();
	sh("xdotool key ctrl+alt+space");
	await ev("shortcut.fired", { after: a });
	await ev("window", { after: a, where: (e) => e.visible === false });
	const b = mark();
	sh("xdotool key ctrl+alt+space");
	await ev("shortcut.fired", { after: b });
	await ev("window", { after: b, where: (e) => e.visible === true });

	const code = await quit(MAIN);
	note(`--quit 后退出码 ${code}`);
	const cfg = readConfig("app");
	writeConfig("app", { ...cfg, shortcut: "Control+Alt+K" });
	MAIN = launch("app");
	const s = await ev("shortcut", {
		after: MAIN.start,
		where: (e) => e.accelerator === "Control+Alt+K",
	});
	check(
		s.ok === true,
		`shortcut.ok = ${String(s.ok)}${s.error ? `（${String(s.error)}）` : ""}`,
	);
	await ev("web.ready", { after: MAIN.start, timeoutMs: 30_000 });
}

async function D10() {
	await ensureMain();
	await ensureVisible();
	const w = windowId();
	sh(`xdotool windowsize ${w} 1000 700`);
	sh(`xdotool windowmove ${w} 120 80`);
	await sleep(1500);
	note(
		`xdotool：${sh(`xdotool getwindowgeometry ${w}`).stdout.replaceAll("\n", " ")}`,
	);
	const code = await quit(MAIN);
	check(code === 0, `--quit 后主进程退出码 ${code}`);
	const ws = `${cfgDir("app")}/.window-state.json`;
	check(existsSync(ws), `${ws.slice(TMP.length + 1)} 存在`);
	MAIN = launch("app");
	const r = await ev("window.restored", {
		after: MAIN.start,
		timeoutMs: 30_000,
	});
	const near = (k: string, v: number) => Math.abs(Number(r[k]) - v) <= 2;
	check(
		near("width", 1000) &&
			near("height", 700) &&
			near("x", 120) &&
			near("y", 80),
		`恢复为 ${String(r.width)}×${String(r.height)} @ ${String(r.x)},${String(r.y)}`,
	);
	await ev("web.ready", { after: MAIN.start, timeoutMs: 30_000 });
}

/** D11：用一次性密钥签名构建一个版本的 AppImage，返回其路径与签名。 */
function buildSigned(k: UpdaterKey, version: string) {
	const target = process.env.M6_D11_TARGET ?? `${ROOT}/.dev/m6-d11-target`;
	const r = signedBuild(
		k,
		version,
		{
			version,
			bundle: { createUpdaterArtifacts: true },
			plugins: {
				updater: { endpoints: [`${LOCAL_ORIGIN}/updates/latest.json`] },
			},
		},
		"--bundles appimage",
		{ CARGO_TARGET_DIR: target },
	);
	if (r.code !== 0)
		throw new Error(`构建 ${version} 失败：${r.out.slice(-2000)}`);
	const name = `Oryn_${version}_amd64.AppImage`;
	const built = `${target}/release/bundle/appimage/${name}`;
	const out = `${k.dir}/${name}`;
	copyFileSync(built, out);
	chmodSync(out, 0o755);
	const sig = readFileSync(`${built}.sig`, "utf8");
	note(`构建 ${name}`);
	return { name, path: out, sig };
}

async function D11() {
	// 需要一份已配对的配置；随后退出主 App：同一总线上的单实例会把 0.0.1 当成第二实例
	await quit(await ensureMain());
	MAIN = undefined;
	const k = oneShotUpdaterKey(`${TMP}/upd`);
	const v1 = buildSigned(k, "0.0.1");
	const v2 = buildSigned(k, "0.0.2");

	const publish = (tamper: boolean) => {
		const bytes = readFileSync(v2.path);
		writeFileSync(`${TMP}/updates/${v2.name}`, bytes);
		if (tamper) appendFileSync(`${TMP}/updates/${v2.name}`, "\0");
		const m = buildManifest(
			[{ name: v2.name, url: `${LOCAL_ORIGIN}/updates/${v2.name}` }],
			{ [`${v2.name}.sig`]: v2.sig },
			"0.0.2",
			new Date().toISOString(),
		);
		writeFileSync(`${TMP}/updates/latest.json`, JSON.stringify(m, null, 2));
	};
	// 已配对的配置（同一凭据库条目）+ 下载后自动安装
	const cfg = existsSync(`${cfgDir("app")}/config.json`)
		? readConfig("app")
		: {};
	if (!cfg.serverUrl) throw new Error("没有已配对的主 App 配置（先跑 D2）");
	const run = `${TMP}/upd/run/Oryn.AppImage`;
	mkdirSync(`${TMP}/upd/run`, { recursive: true });
	const extra = { APPIMAGE_EXTRACT_AND_RUN: "1" };
	const quitAll = async () => {
		await once("app3", ["--quit"], { bin: run, extra, timeoutMs: 20_000 });
		await waitFor(
			"所有 oryn-desktop 进程退出",
			() => pids().length === 0,
			30_000,
		);
	};

	// 第一遍：签名正确 → 下载、安装、自行重启为 0.0.2
	publish(false);
	copyFileSync(v1.path, run);
	chmodSync(run, 0o755);
	rmSync(`${TMP}/app3`, { recursive: true, force: true });
	writeConfig("app3", { ...cfg, autoUpdate: true });
	const a = mark();
	launch("app3", [], { bin: run, extra });
	try {
		await ev("app.start", {
			after: a,
			where: (e) => e.version === "0.0.1",
			timeoutMs: 30_000,
		});
		const ready = await ev("update", {
			after: a,
			where: (e) => e.state === "ready" && e.version === "0.0.2",
			timeoutMs: 120_000,
		});
		await ev("app.start", {
			after: ready.i + 1,
			where: (e) => e.version === "0.0.2",
			timeoutMs: 60_000,
		});
	} finally {
		await quitAll();
	}

	// 第二遍：更新包末尾多一个字节 → 签名校验失败，不安装
	publish(true);
	copyFileSync(v1.path, run);
	chmodSync(run, 0o755);
	const b = mark();
	launch("app3", [], { bin: run, extra });
	try {
		const err = await ev("update", {
			after: b,
			where: (e) => e.state === "error",
			timeoutMs: 120_000,
		});
		check(
			/signature|签名|verif|minisign/i.test(String(err.error)),
			`update.error = ${String(err.error)}`,
		);
		await sleep(5000);
		const starts = since(b, "app.start").map((e) => String(e.version));
		check(
			starts.length > 0 && starts.every((v) => v === "0.0.1"),
			`app.start 版本 ${starts.join(",")}`,
		);
	} finally {
		await quitAll();
	}
}

async function D12() {
	await ensureMain();
	const tid = await ensureThread();
	const a = mark();
	await once("app", [`oryn://thread/${tid}`]);
	await ev("open", {
		after: a,
		where: (e) => e.path === `/t/${tid}` && e.delivered === true,
	});
	await ensureVisible();
	await sleep(2000);

	if (ORIGIN !== LOCAL_ORIGIN)
		note(`!! ORYN_URL=${ORIGIN}：停 tlsproxy 不会切断 App 的连接`);
	await stop(TLS);
	note("tlsproxy 已停");
	await sleep(10_000);
	check(!!MAIN && alive(MAIN.proc), "停机期间 App 进程仍在");
	await startTls();
	note("tlsproxy 已恢复");
	await sleep(30_000);
	const b = mark();
	const before = entryCount(tid);
	check(
		cli(`thread send ${tid} ${q("数到 3")}`).code === 0,
		"oryn thread send",
	);
	await waitTurn(tid, before);
	await sleep(8000);
	const t = await getThread(tid);
	check(
		t.unread === false,
		`这一轮结束后 unread = ${t.unread}（WebSocket 已重连并重发 focus）`,
	);
	const shown = since(b, "notify.shown");
	check(
		shown.length === 0,
		`没有新的 notify.shown（${shown.map(show).join(" ")}）`,
	);

	const c = mark();
	const del = await api("DELETE", `/api/v1/devices/${DEVICE}`);
	check(del.status === 204, `吊销 ${DEVICE} → ${del.status}`);
	await ev("reauth", { after: c, timeoutMs: 30_000 });
	await ev("disconnect", {
		after: c,
		where: (e) => e.reason === "revoked",
		timeoutMs: 30_000,
	});
	const s = secretEntries();
	check(s.length === 0, `secret-tool search 剩 ${s.length} 条`);
	const n = sql<{ c: number }>(
		`select count(*) c from web_sessions where device_id='${DEVICE}'`,
	)[0]?.c;
	check(n === 0, `web_sessions where device_id = ${n} 行`);
	DEVICE = "";
	await quit(MAIN);
	MAIN = undefined;
}

async function D13() {
	const dirs = [
		`${ROOT}/web/dist/assets`,
		`${ROOT}/internal/webui/dist/assets`,
	].filter(existsSync);
	check(dirs.length > 0, "有 Web 构建产物（先 make web）");
	for (const d of dirs) {
		const r = sh(`rg -l 'addon-webgl|WebglAddon|webglcontextlost' ${q(d)}`);
		check(
			r.stdout === "",
			`${d.slice(ROOT.length + 1)} 无 WebGL 渲染器代码${r.stdout ? `：${r.stdout}` : ""}`,
		);
	}
	const t = sh(
		"bunx vitest run src/components/terminal/xterm-renderer.test.ts",
		{
			cwd: `${ROOT}/web`,
		},
	);
	check(
		t.code === 0,
		`xterm-renderer.test.ts${t.code ? `：${t.out.slice(-1000)}` : " 通过"}`,
	);
}

const TAG = process.env.M6_TAG ?? `v${VERSION}-rc.1`;

interface GhJob {
	databaseId: number;
	name: string;
	conclusion: string;
	steps: { name: string; conclusion: string }[];
}

function releaseRun(): { id: number; jobs: GhJob[] } {
	const list = sh(
		`gh run list --workflow release.yml --event push --branch ${q(TAG)} --limit 5 --json databaseId,status,conclusion,headBranch`,
	);
	if (list.code !== 0) throw new Error(`gh run list 失败：${list.out}`);
	const runs = JSON.parse(list.stdout) as {
		databaseId: number;
		status: string;
		conclusion: string;
	}[];
	const run = runs[0];
	if (!run)
		throw new Error(
			`没有 ${TAG} 触发的 release 工作流（先推送该 tag：git push origin ${TAG}）`,
		);
	check(
		run.status === "completed" && run.conclusion === "success",
		`工作流 #${run.databaseId} ${run.status}/${run.conclusion}`,
	);
	const view = sh(`gh run view ${run.databaseId} --json jobs`);
	return {
		id: run.databaseId,
		jobs: (JSON.parse(view.stdout) as { jobs: GhJob[] }).jobs,
	};
}

async function D14() {
	const { jobs } = releaseRun();
	for (const name of [
		// 桌面构建在 release.yml 调用的 desktop.yml 里，job 名带调用方前缀
		"desktop / build-release (linux)",
		"desktop / build-release (windows)",
		"desktop / build-release (macos)",
		"publish",
	]) {
		const j = jobs.find((x) => x.name === name);
		check(
			j?.conclusion === "success",
			`job ${name}：${j?.conclusion ?? "不存在"}`,
		);
		for (const s of j?.steps.filter((x) => x.name.startsWith("冒烟启动")) ?? [])
			if (s.conclusion !== "skipped")
				check(
					s.conclusion === "success",
					`${name} / ${s.name}：${s.conclusion}`,
				);
	}
	const rel = sh(
		`gh release view ${q(TAG)} --json assets,isPrerelease,isDraft`,
	);
	check(rel.code === 0, `gh release view ${TAG}`);
	const info = JSON.parse(rel.stdout) as {
		assets: { name: string }[];
		isPrerelease: boolean;
		isDraft: boolean;
	};
	check(!info.isDraft, "Release 已发布（非草稿）");
	const names = info.assets.map((x) => x.name);
	note(`资产：${names.join(" ")}`);
	for (const suf of [
		".AppImage",
		".deb",
		".rpm",
		"-setup.exe",
		".msi",
		".dmg",
		".app.tar.gz",
	])
		check(
			names.some((n) => n.endsWith(suf)),
			`有 *${suf}`,
		);
	const sigs = names.filter((n) => n.endsWith(".sig"));
	if (sigs.length === 0)
		note("没有 .sig：本次构建未配置更新私钥，不检查 latest.json");
	else {
		for (const suf of [".AppImage.sig", "-setup.exe.sig", ".app.tar.gz.sig"])
			check(
				sigs.some((n) => n.endsWith(suf)),
				`有 *${suf}`,
			);
		const m = sh(`gh release download ${q(TAG)} -p latest.json -O -`);
		check(m.code === 0, "有 latest.json");
		const keys = Object.keys(
			(JSON.parse(m.stdout) as { platforms: object }).platforms,
		).sort();
		check(
			keys.join(",") ===
				"darwin-aarch64,darwin-x86_64,linux-x86_64,windows-x86_64",
			`latest.json 平台键 ${keys.join(",")}`,
		);
	}
	// 更新通道只由 publish 的「刷新更新通道」步骤改写：预发布时它必须被跳过，正式发布时必须执行成功。
	// 不拿通道版本和 tag 比较：Cargo 版本只写 x.y.z、rc 后缀只在 tag 上，误发布的 0.1.0 与 0.1.0-rc.1 永远不相等。
	const step = jobs
		.find((x) => x.name === "publish")
		?.steps.find((s) => s.name === "刷新更新通道 desktop-updater");
	const want = info.isPrerelease ? "skipped" : "success";
	check(
		step?.conclusion === want,
		`「刷新更新通道」步骤 ${step?.conclusion ?? "（未找到）"}，${info.isPrerelease ? "预发布" : "正式发布"}应为 ${want}`,
	);
}

async function D15() {
	const { jobs } = releaseRun();
	const mac = jobs.find((x) => x.name === "desktop / build-release (macos)");
	check(
		mac?.conclusion === "success",
		`macOS job：${mac?.conclusion ?? "不存在"}`,
	);
	const log = sh(`gh run view --job ${mac?.databaseId} --log`, {
		timeoutMs: 120_000,
	}).stdout;
	const line = log.split("\n").find((l) => l.includes("代码签名")) ?? "";
	note(`签名配置：${line.replace(/^.*?代码签名/, "代码签名")}`);
	if (line.includes("已签名并公证")) {
		check(
			log.includes("The validate action worked!"),
			"stapler validate：The validate action worked!",
		);
		check(/accepted/.test(log), "spctl：accepted");
		check(
			log.includes("source=Notarized Developer ID"),
			"spctl：source=Notarized Developer ID",
		);
	} else if (line.includes("未签名（ad-hoc）")) {
		note("没有 Apple secrets：ad-hoc 签名，job 成功即通过");
	} else {
		check(false, "签名状态既不是「已签名并公证」也不是「未签名（ad-hoc）」");
	}
}

// ---------------------------------------------------------------- D16 无系统标题栏

interface Geo {
	x: number;
	y: number;
	w: number;
	h: number;
}

function geometry(w: string): Geo {
	const out = sh(`xdotool getwindowgeometry --shell ${w}`).stdout;
	const v = (k: string) =>
		Number(out.match(new RegExp(`^${k}=(-?\\d+)`, "m"))?.[1]);
	return { x: v("X"), y: v("Y"), w: v("WIDTH"), h: v("HEIGHT") };
}

const showGeo = (g: Geo) => `${g.w}×${g.h} @ ${g.x},${g.y}`;

/** 在窗口内坐标 (x, y) 处单击（xdotool 合成的真实指针事件，经窗口管理器与 WebKitGTK 到页面）。 */
function clickAt(w: string, x: number, y: number, repeat = 1) {
	sh(
		`xdotool mousemove --window ${w} ${Math.round(x)} ${Math.round(y)} click --repeat ${repeat} --delay 90 1`,
	);
}

/**
 * 从窗口内 (x, y) 按下左键，先挪 6px（页面在移动超过 3px 时才把拖动交给窗口管理器），停一下等窗口管理器接手，
 * 再相对移动 (dx, dy) 后松开。
 */
function dragFrom(w: string, x: number, y: number, dx: number, dy: number) {
	sh(
		`xdotool mousemove --window ${w} ${Math.round(x)} ${Math.round(y)} sleep 0.2 mousedown 1 sleep 0.2 mousemove_relative --sync 6 0 sleep 0.5 mousemove_relative --sync ${dx} ${dy} sleep 0.4 mouseup 1`,
	);
}

/** 等 `window.state` 报告最大化状态为 `max`，再等窗口几何稳定。 */
async function waitMaximized(w: string, after: number, max: boolean) {
	await ev("window.state", { after, where: (e) => e.maximized === max });
	await sleep(800);
	const g = geometry(w);
	note(`${max ? "最大化" : "还原"}后 ${showGeo(g)}`);
	return g;
}

/**
 * D16：无系统标题栏（Linux / openbox）。
 * 连接页：没有窗口管理器的标题栏框（_NET_FRAME_EXTENTS 全 0、_MOTIF_WM_HINTS 不要装饰）、按钮在右上（Xvfb 下没有
 * XSettings，GTK 默认布局 menu:minimize,maximize,close）、点最大化 / 还原窗口尺寸跟着变、双击拖动区切换最大化、
 * 拖动区能拖走窗口、右缘能拉宽窗口、关闭按钮按「关闭时隐藏到托盘」把窗口藏起来；
 * 远程页面（主 App 首页）：右上同样有按钮，点最大化生效。按钮坐标按布局算：贴顶条 / 页头 48px 高、按钮 32px、间距 2px。
 */
async function D16() {
	check(
		!!process.env.M6_WM,
		`有窗口管理器（M6_WM=${process.env.M6_WM ?? ""}）`,
	);
	if (MAIN && alive(MAIN.proc))
		note(`先退出主 App：--quit 退出码 ${await quit(MAIN)}`);

	const app = launch("chrome");
	const chrome = await ev("window.chrome", {
		after: app.start,
		timeoutMs: 30_000,
	});
	check(
		chrome.controls === "custom-right" &&
			JSON.stringify(chrome.buttons) === '["minimize","maximize","close"]',
		`布局 controls=${String(chrome.controls)} buttons=${JSON.stringify(chrome.buttons)}`,
	);
	await ev("launcher.ready", { after: app.start, timeoutMs: 30_000 });
	const w = await waitFor("连接页窗口", () => windowId(), 15_000);
	sh(
		`xdotool windowactivate --sync ${w} 2>/dev/null || xdotool windowraise ${w} windowfocus ${w}`,
	);
	sh(`xdotool windowsize --sync ${w} 900 640 windowmove --sync ${w} 100 80`);
	await sleep(1500);
	const frame = sh(`xprop -id ${w} _NET_FRAME_EXTENTS _MOTIF_WM_HINTS`).stdout;
	note(`xprop：${frame.replaceAll("\n", "；")}`);
	check(
		/_NET_FRAME_EXTENTS\(CARDINAL\) = 0, 0, 0, 0/.test(frame),
		"窗口管理器没有画标题栏与边框（_NET_FRAME_EXTENTS = 0, 0, 0, 0）",
	);
	const g0 = geometry(w);
	note(`初始 ${showGeo(g0)}`);
	screenshot("D16-launcher");

	// 连接页贴顶条：px-2，按钮 32px、间距 2px → 关闭中心 W-24、最大化 W-58、最小化 W-92，纵向中线 24
	let a = mark();
	clickAt(w, g0.w - 58, 24);
	const gMax = await waitMaximized(w, a, true);
	check(
		gMax.w > g0.w + 100 && gMax.h > g0.h + 100,
		`点「最大化」后窗口变大（${showGeo(g0)} → ${showGeo(gMax)}）`,
	);
	screenshot("D16-launcher-maximized");
	a = mark();
	clickAt(w, gMax.w - 58, 24);
	const gRestored = await waitMaximized(w, a, false);
	check(
		Math.abs(gRestored.w - g0.w) <= 4 && Math.abs(gRestored.h - g0.h) <= 4,
		`点「还原」后回到 ${showGeo(gRestored)}`,
	);

	// 双击拖动区（贴顶条的空白处）切换最大化
	a = mark();
	clickAt(w, 300, 24, 2);
	await waitMaximized(w, a, true);
	a = mark();
	clickAt(w, 300, 24, 2);
	const gBack = await waitMaximized(w, a, false);
	note(`双击拖动区：最大化后又还原为 ${showGeo(gBack)}`);

	// 拖动区拖走窗口
	const before = geometry(w);
	dragFrom(w, 300, 24, 90, 60);
	await sleep(800);
	const moved = geometry(w);
	check(
		Math.abs(moved.x - before.x - 90) <= 12 &&
			Math.abs(moved.y - before.y - 60) <= 12,
		`拖动顶栏后窗口从 ${before.x},${before.y} 移到 ${moved.x},${moved.y}`,
	);

	// 交互元素不被拖动区吃掉：在按钮上按下拖动，窗口不动
	dragFrom(w, moved.w - 92, 24, 80, 50);
	await sleep(800);
	const still = geometry(w);
	check(
		still.x === moved.x && still.y === moved.y,
		`在「最小化」按钮上按下拖动不移动窗口（${still.x},${still.y}）`,
	);
	// 刚才按下又在按钮外松开，click 不成立：窗口仍可见
	check(
		since(app.start, "window").pop()?.visible !== false,
		"按钮外松开不触发最小化",
	);

	// 右缘拉宽（Tauri 在 WebView 上保留 5px 的边缘拉伸）
	dragFrom(w, still.w - 2, still.h / 2, 120, 0);
	await sleep(800);
	const wider = geometry(w);
	check(wider.w >= still.w + 80, `拖右缘后宽度 ${still.w} → ${wider.w}`);

	// 关闭按钮 = 原生关闭：托盘可用且开着「关闭时隐藏到托盘」时只是藏起来，进程还在
	a = mark();
	clickAt(w, wider.w - 24, 24);
	await ev("window", { after: a, where: (e) => e.visible === false });
	check(alive(app.proc), "点「关闭」后窗口藏到托盘，进程仍在");
	note(`--quit 退出码 ${await quit(app)}`);

	// 远程页面：主 App 打开首页，宽屏三栏里首页纸面离窗口右 / 上缘 8px，页头 px-2 →
	// 最大化按钮中心 x = W-8-8-32-2-16 = W-66、y = 8+24 = 32
	await ensureMain();
	await ensureVisible();
	const m = windowId();
	sh(`xdotool windowsize --sync ${m} 1100 720`);
	a = mark();
	await once("app", ["oryn://"]);
	await ev("open", { after: a, where: (e) => e.path === "/" });
	await sleep(2500);
	const r0 = geometry(m);
	screenshot("D16-remote");
	a = mark();
	clickAt(m, r0.w - 66, 32);
	const rMax = await waitMaximized(m, a, true);
	check(
		rMax.w > r0.w + 100,
		`远程页面点「最大化」：${showGeo(r0)} → ${showGeo(rMax)}`,
	);
	screenshot("D16-remote-maximized");
	a = mark();
	clickAt(m, rMax.w - 66, 32);
	const rBack = await waitMaximized(m, a, false);
	check(
		Math.abs(rBack.w - r0.w) <= 4,
		`远程页面点「还原」后回到 ${showGeo(rBack)}`,
	);
}

/**
 * D17 分享出去（M52 S1）：Linux 没有系统分享面板，`host_share_sheet` 回 `unsupported`，页面退到自绘菜单。
 * 主 App 打开线程页，点页头「更多操作」→「分享链接…」：事件日志出现 `share_sheet.result{result: "unsupported"}`，
 * 截图里是自绘菜单（复制链接、用邮件发送、显示二维码）。坐标按 1100×720 的宽屏三栏布局算。
 */
async function D17() {
	// 隔离环境没有所有者，AI 数据同意存不下：关掉全局助手联网，接收方为空就不弹同意框（挡住页头）
	const cur = (await api("GET", "/api/v1/settings/assistant")).json as Record<
		string,
		unknown
	>;
	const put = await api("PUT", "/api/v1/settings/assistant", {
		...cur,
		webAccess: false,
	});
	check(put.status === 200, `关闭助手联网 ${put.status}`);
	await ensureMain();
	await ensureVisible();
	// 只要线程页本身：不等 orb 就绪（嵌套在 orb 里跑时 orbd 的出站端口与宿主冲突，起不来也不影响页头菜单）
	const tid =
		T ||
		(await createThread({
			prompt: "回复 ok",
			executor: { kind: "new_orb", provider: "local" },
		}));
	note(`线程 ${tid}`);
	const m = windowId();
	sh(`xdotool windowsize --sync ${m} 1100 720`);
	let a = mark();
	await once("app", [`oryn://thread/${tid}`]);
	await ev("open", { after: a, where: (e) => e.path === `/t/${tid}` });
	await sleep(3000);
	const g = geometry(m);
	screenshot("D17-thread");
	clickAt(m, g.w - D17_MORE_RIGHT, D17_MORE_Y);
	await sleep(800);
	screenshot("D17-menu");
	a = mark();
	clickAt(m, g.w - D17_MORE_RIGHT - D17_ITEM_DX, D17_ITEM_Y);
	const r = await ev("share_sheet.result", { after: a, timeoutMs: 10_000 });
	check(r.result === "unsupported", `share_sheet.result = ${String(r.result)}`);
	await sleep(800);
	screenshot("D17-fallback");
	note("自绘菜单见截图 D17-fallback");
}

/** D17 的点击位置（窗口坐标，1100×720 宽屏三栏）：页头「更多操作」离窗口右缘与顶边的距离，菜单里「分享链接…」相对它的位置。 */
const D17_MORE_RIGHT = 466;
const D17_MORE_Y = 32;
const D17_ITEM_DX = 80;
const D17_ITEM_Y = 360;

/**
 * D18 桌面分享进来（M52 S4）：带文件路径冷启动 → 页面就绪后壳下发元数据（`share.delivered{shape: meta}`），出现选择页；
 * 已运行时再带路径起第二个实例 → 同一个进程收到（`instance.second` 后 `share.received`，进程仍只有一个），新分享取代旧的；
 * 选择页里用键盘选工作线程 → 壳按附件池上传（`share.import{pool: attachments}`，服务端多一条未绑定的附件，内容一致），
 * 页面进入该线程并预填，随后 `share.ack`。选择页与预填见截图 D18-*。
 */
async function D18() {
	// 同 D17：关掉助手联网，免得同意框挡住选择页
	const cur = (await api("GET", "/api/v1/settings/assistant")).json as Record<
		string,
		unknown
	>;
	await api("PUT", "/api/v1/settings/assistant", { ...cur, webAccess: false });
	await ensureMain();
	const tid = await createThread({
		prompt: "D18 分享落点",
		executor: { kind: "new_orb", provider: "local" },
	});
	note(`落点线程 ${tid}`);
	const dir = `${TMP}/d18`;
	mkdirSync(dir, { recursive: true });
	const a = `${dir}/冷启动 a.txt`;
	const b = `${dir}/b.md`;
	const c = `${dir}/second-${RUN}.txt`;
	writeFileSync(a, "D18 cold a\n");
	writeFileSync(b, "# D18 cold b\n");
	const body = `D18 second instance ${RUN}\n`;
	writeFileSync(c, body);

	// 1. 带文件路径冷启动：页面就绪前收下，就绪后下发
	await quit(MAIN);
	MAIN = launch("app", [a, b, `${dir}/不存在.txt`]);
	const got = await ev("share.received", {
		after: MAIN.start,
		where: (e) => e.source === "open",
		timeoutMs: 20_000,
	});
	check(got.files === 2, `冷启动收下 2 个文件（${String(got.files)}）`);
	const ready = await ev("web.ready", { after: MAIN.start, timeoutMs: 30_000 });
	check(ready.bridge === BRIDGE, `页面 bridge = ${String(ready.bridge)}`);
	const first = await ev("share.delivered", {
		after: MAIN.start,
		where: (e) => e.shape === "meta",
		timeoutMs: 20_000,
	});
	check(got.i < ready.i, "分享早于页面就绪到达，就绪后才下发");
	await sleep(2500);
	screenshot("D18-cold-picker");

	// 2. 运行中再带路径起第二个实例：转给同一个进程，取代上一次
	const before = pids();
	const m = mark();
	const r = await once("app", [c]);
	check(r.code === 0, `第二实例退出码 ${String(r.code)}`);
	await ev("instance.second", { after: m });
	const second = await ev("share.received", {
		after: m,
		where: (e) => e.source === "open" && e.files === 1,
	});
	const delivered = await ev("share.delivered", {
		after: second.i,
		where: (e) => e.shape === "meta",
	});
	check(delivered.id !== first.id, "新分享取代了冷启动的那次");
	check(
		before.length === 1 && pids().join() === before.join(),
		`仍是同一个进程 ${pids().join(",")}`,
	);
	await sleep(2500);
	screenshot("D18-second-picker");

	// 3. 选择页里选工作线程：焦点从「新线程」开始，依次是项目选择（有项目时）与落点列表
	const targets = (
		await api("GET", "/api/v1/intake/targets", undefined, {
			Cookie: `__Host-oryn_session=${WEB}`,
		})
	).json as { targets: { threadId?: string }[]; projects: unknown[] };
	const at = targets.targets.findIndex((x) => x.threadId === tid);
	if (at < 0) throw new Error(`落点列表里没有 ${tid}`);
	const tabs = (targets.projects.length > 0 ? 1 : 0) + 1 + at;
	const w = windowId();
	sh(
		`xdotool windowactivate --sync ${w} 2>/dev/null || xdotool windowraise ${w} windowfocus ${w}`,
	);
	await sleep(500);
	const pickAt = mark();
	sh(`xdotool key --delay 150 ${Array(tabs).fill("Tab").join(" ")} Return`);
	const imp = await ev("share.import", {
		after: pickAt,
		where: (e) => e.id === delivered.id,
		timeoutMs: 20_000,
	});
	check(
		imp.pool === "attachments" && imp.ok === 1 && imp.failed === 0,
		`按附件池导入 ${show(imp)}`,
	);
	await ev("share.ack", {
		after: pickAt,
		where: (e) => e.id === delivered.id,
		timeoutMs: 20_000,
	});
	const name = c.split("/").pop() ?? "";
	const rows = sql<{ thread_id: string | null; size: number; sha256: string }>(
		`select thread_id, size, sha256 from attachments where name='${name}'`,
	);
	const sha = new Bun.CryptoHasher("sha256").update(body).digest("hex");
	check(
		rows.length === 1 &&
			rows[0].thread_id === null &&
			rows[0].size === body.length &&
			rows[0].sha256 === sha,
		`服务端有一条未绑定的附件 ${JSON.stringify(rows)}`,
	);
	await sleep(2000);
	screenshot("D18-thread-prefilled");
	note(
		"选择页与预填见截图 D18-cold-picker / D18-second-picker / D18-thread-prefilled",
	);
}

/** 本机 Agent 的 orbd 缓存目录（`<app_data_dir>/local-agent`）。 */
const localAgentDir = (name: string) =>
	`${TMP}/${name}/data/${IDENT}/local-agent`;

/** D19 启动主 App 用的额外环境：独立 HOME、改过端口的出站代理、假 agent。 */
const d19Env = (): Env => ({
	HOME: `${TMP}/app/home`,
	ORYN_AGENT_BIN: `${BIN}/fakeomp`,
	ORYN_EGRESS_ADDR: "127.0.0.1:17811",
});

interface RunnerRow {
	id: string;
	orbId: string;
	online: boolean;
	features: string[];
	deviceId?: string;
}

async function deviceRunners(): Promise<RunnerRow[]> {
	const r = await api("GET", "/api/v1/runners");
	if (r.status !== 200) throw new Error(`GET runners ${r.status} ${r.text}`);
	const j = r.json as { runners?: RunnerRow[] } | RunnerRow[];
	const all = Array.isArray(j) ? j : (j.runners ?? []);
	return all.filter((x) => x.deviceId === DEVICE);
}

/** 可执行文件在 dir 之下、或工作目录在 cwd 之下的进程（本机 Agent 的 orbd 与它拉起的 agent）。 */
function localAgentPids(dir: string, cwd: string): number[] {
	const out: number[] = [];
	for (const pid of readdirSync("/proc")) {
		if (!/^\d+$/.test(pid)) continue;
		try {
			const exe = readlinkSync(`/proc/${pid}/exe`);
			const wd = readlinkSync(`/proc/${pid}/cwd`);
			if (exe.startsWith(dir) || wd.startsWith(cwd)) out.push(Number(pid));
		} catch {
			// 已退出或无权限
		}
	}
	return out;
}

/**
 * D19 桌面端本机 Agent：config.localAgent = true 启动主 App → 60 秒内 `localagent{state: running}`，缓存的 orbd 与
 * `GET /api/v1/runner-dist` 里本平台的 sha256 一致 → 绑定本设备的 runner 在线、带 any-dir 与 terminal → 在声明目录之外的
 * 任意绝对路径建 runner 线程，目录被建出、orbd 登记了该线程 → 退出 App 后 runner 离线、不留进程 → 再启动重新上线且仍是同一台 runner。
 */
async function D19() {
	await ensureMain();
	await quit(MAIN);
	const home = `${TMP}/app/home`;
	mkdirSync(home, { recursive: true });
	writeConfig("app", { ...readConfig("app"), localAgent: true });
	MAIN = launch("app", [], { extra: d19Env() });
	const running = await ev("localagent", {
		after: MAIN.start,
		where: (e) => e.state === "running",
		timeoutMs: 60_000,
	});
	const runnerId = String(running.runnerId);

	// 缓存的 orbd 与服务器清单一致
	const plat = `linux-${process.arch === "x64" ? "x64" : process.arch}`;
	const dist = (await api("GET", "/api/v1/runner-dist")).json as {
		version: string;
		platforms: { platform: string; sha256: string }[];
	};
	const want = dist.platforms.find((p) => p.platform === plat)?.sha256;
	check(Boolean(want), `runner-dist 有 ${plat}（${dist.version}）`);
	const dir = localAgentDir("app");
	const cached = readdirSync(dir).filter((f) => f.startsWith("orbd-"));
	check(cached.length === 1, `缓存目录只有一个 orbd：${cached.join(",")}`);
	const sha = new Bun.CryptoHasher("sha256")
		.update(readFileSync(`${dir}/${cached[0]}`))
		.digest("hex");
	check(sha === want, `缓存的 orbd sha256 与清单一致 ${sha.slice(0, 16)}`);

	// 绑定本设备的 runner 在线
	const runner = await waitFor(
		"本设备的 runner 上线",
		async () => (await deviceRunners()).find((r) => r.online),
		30_000,
		500,
	);
	check(runner.id === runnerId, `runner ${runner.id} 与事件里的一致`);
	check(
		runner.features.includes("any-dir") && runner.features.includes("terminal"),
		`features = ${runner.features.join(",")}`,
	);

	// 任意绝对路径建线程
	const work = `${TMP}/work-any`;
	const tid = await createThread({
		prompt: "D19 本机 Agent",
		executor: { kind: "runner", runnerId, dir: work },
	});
	note(`线程 ${tid}`);
	await waitFor(
		`${work} 被建出、orbd 登记了线程`,
		() => {
			const reg = `${home}/.oryn/orbd/threads.json`;
			return existsSync(work) &&
				existsSync(reg) &&
				readFileSync(reg, "utf8").includes(tid)
				? true
				: undefined;
		},
		10_000,
		200,
	);
	const t = (await api("GET", `/api/v1/threads/${tid}`)).json as Record<
		string,
		unknown
	>;
	check(t.error === undefined, `线程没有 error：${JSON.stringify(t.error)}`);

	// 退出 App：runner 离线，不留进程
	await quit(MAIN);
	await waitFor(
		"runner 离线",
		async () =>
			(await deviceRunners()).find((r) => r.id === runnerId && !r.online),
		40_000,
		500,
	);
	const left = await waitFor(
		"orbd 与 agent 全部退出",
		() => (localAgentPids(dir, work).length === 0 ? true : undefined),
		10_000,
		200,
	).catch(() => localAgentPids(dir, work));
	check(left === true, `没有残留进程 ${left === true ? "" : String(left)}`);

	// 再启动：同一台 runner 重新上线，没有新建第二台
	MAIN = launch("app", [], { extra: d19Env() });
	const again = await ev("localagent", {
		after: MAIN.start,
		where: (e) => e.state === "running",
		timeoutMs: 60_000,
	});
	check(String(again.runnerId) === runnerId, `再启动沿用 runner ${runnerId}`);
	await waitFor(
		"runner 重新上线",
		async () =>
			(await deviceRunners()).find((r) => r.id === runnerId && r.online),
		30_000,
		500,
	);
	const all = await deviceRunners();
	check(all.length === 1, `本设备只有一台 runner（${all.length}）`);
}

/**
 * 窗口管理器的启动命令。openbox 的默认配置把 Alt+Space 绑给窗口菜单（XGrabKey 抢先，App 的快速提问快捷键就注册不上）：
 * 用去掉这一条的配置副本启动，其余绑定不变。
 */
function wmCommand(wm: string): string[] {
	const rc = "/etc/xdg/openbox/rc.xml";
	if (wm !== "openbox" || !existsSync(rc)) return [wm];
	const path = `${TMP}/openbox-rc.xml`;
	writeFileSync(
		path,
		readFileSync(rc, "utf8").replace(
			/<keybind key="A-space">[\s\S]*?<\/keybind>/,
			"",
		),
	);
	return [wm, "--config-file", path];
}

/**
 * 合成器（M6_COMPOSITOR=picom）：有它浮窗才是透明玻璃，没有时实色、圆角靠裁窗口形状。
 * 开背景模糊，就像开了 blur 的桌面；xrender 后端，Xvfb 里没有可靠的 GL。
 */
function picomCommand(): string[] {
	const path = `${TMP}/picom.conf`;
	writeFileSync(
		path,
		[
			'backend = "xrender";',
			"vsync = false;",
			"shadow = false;",
			"fading = false;",
			"blur-background = true;",
			'blur: { method = "box"; size = 12; };',
			"",
		].join("\n"),
	);
	return ["picom", "--config", path];
}

/** 快速提问小窗的 X 窗口几何（`xdotool getwindowgeometry --shell`）；找不到时为 null。 */
function quickGeometry(): {
	x: number;
	y: number;
	width: number;
	height: number;
} | null {
	const id = sh("xdotool search --onlyvisible --name '^Oryn Quick$'")
		.stdout.split("\n")[0]
		?.trim();
	if (!id) return null;
	const out = sh(`xdotool getwindowgeometry --shell ${id}`).stdout;
	const v = (k: string) =>
		Number(out.match(new RegExp(`^${k}=(-?\\d+)`, "m"))?.[1]);
	return { x: v("X"), y: v("Y"), width: v("WIDTH"), height: v("HEIGHT") };
}

/**
 * D20：快速提问小窗（bridge 19，需 M6_WM=openbox：没有窗口管理器时焦点语义不成立）。
 * 主页面握手后预热建好小窗；Alt+Space 唤起输入条（鼠标所在屏底部居中、底边离工作区底 96px，屏幕 1440×900 无面板），
 * 再按收起；`--quick` 交给已运行的实例唤起，Esc 收起；改配置里的 quickShortcut 后重启按新组合注册。
 * 发消息不在这里测（验收环境的 agent 是 fakeomp，助手不一定可用），由 vitest 与真机清单覆盖。
 */
async function D20() {
	check(
		!!process.env.M6_WM,
		`有窗口管理器（M6_WM=${process.env.M6_WM ?? ""}）`,
	);
	const main = await ensureMain();
	await ensureVisible();
	await ev("quick.ready", { after: main.start, timeoutMs: 30_000 });

	const a = mark();
	sh("xdotool key alt+space");
	await ev("shortcut.fired", {
		after: a,
		where: (e) => e.slot === "quick",
	});
	await ev("quick.show", { after: a, where: (e) => e.mode === "bar" });
	let last: { x: number; y: number; width: number; height: number } | null =
		null;
	const g = await waitFor(
		"输入条摆到底部居中",
		() => {
			const g = quickGeometry();
			last = g;
			return g &&
				g.width === 720 &&
				Math.abs(g.x + 360 - 720) <= 2 &&
				Math.abs(g.y + g.height - (900 - 96)) <= 2
				? g
				: null;
		},
		5_000,
	).catch((e) => {
		note(`最后量到的几何 ${JSON.stringify(last)}`);
		throw e;
	});
	note(`输入条几何 ${JSON.stringify(g)}`);
	await sleep(1500); // 等改尺寸后的重绘（有合成器时更慢），截图才是实际画面
	screenshot("D20-bar");

	// X11 上按键抓取会先让小窗失焦（reason 可能是 blur）；无论哪种，之后都不能又弹出来
	const b = mark();
	sh("xdotool key alt+space");
	await ev("quick.hide", { after: b });
	await sleep(600);
	check(
		since(b, "quick.show").length === 0 && !quickGeometry(),
		"再按快捷键收起后没有重新弹出",
	);

	const c = mark();
	const r = await once("app", ["--quick"]);
	check(r.code === 0, `--quick 第二实例退出码 ${String(r.code)}`);
	await ev("quick.show", { after: c });
	await sleep(300);
	const d = mark();
	sh("xdotool key Escape");
	await ev("quick.hide", { after: d });

	const code = await quit(MAIN);
	note(`--quit 后退出码 ${code}`);
	writeConfig("app", { ...readConfig("app"), quickShortcut: "Control+Alt+J" });
	MAIN = launch("app");
	const s = await ev("shortcut", {
		after: MAIN.start,
		where: (e) => e.slot === "quick" && e.accelerator === "Control+Alt+J",
	});
	check(
		s.ok === true,
		`quick shortcut.ok = ${String(s.ok)}${s.error ? `（${String(s.error)}）` : ""}`,
	);
	await ev("web.ready", { after: MAIN.start, timeoutMs: 30_000 });
}

const TESTS: [string, () => Promise<void>][] = [
	["D1", D1],
	["D2", D2],
	["D3", D3],
	["D4", D4],
	["D5", D5],
	["D6", D6],
	["D7", D7],
	["D8", D8],
	["D9", D9],
	["D10", D10],
	["D11", D11],
	["D12", D12],
	["D13", D13],
	["D14", D14],
	["D15", D15],
	["D16", D16],
	["D17", D17],
	["D18", D18],
	["D19", D19],
	["D20", D20],
];

// ---------------------------------------------------------------- 主流程

try {
	await setup();
	console.log(
		`M6 验收 run=${RUN} tmp=${TMP} origin=${ORIGIN} app=${APP} version=${VERSION}`,
	);
	for (const [id, fn] of TESTS) {
		if (ONLY && !ONLY.has(id)) continue;
		if (
			id !== "D1" &&
			(Number(id.slice(1)) <= 12 ||
				id === "D16" ||
				id === "D17" ||
				id === "D18" ||
				id === "D19" ||
				id === "D20") &&
			!existsSync(APP) &&
			id !== "D5"
		) {
			console.log(
				`── ${id}\n    · 错误：缺少 ${APP}（先构建，或跑 D1）\n${id} FAIL`,
			);
			results.push({ id, verdict: "FAIL", evidence: [`缺少 ${APP}`] });
			continue;
		}
		evidence = [];
		console.log(`── ${id}`);
		const t0 = Date.now();
		try {
			await fn();
			console.log(`${id} PASS (${((Date.now() - t0) / 1000).toFixed(1)}s)`);
			results.push({ id, verdict: "PASS", evidence });
		} catch (e) {
			note(`错误：${e instanceof Error ? e.message : String(e)}`);
			screenshot(`${id}-FAIL`);
			console.log(`${id} FAIL (${((Date.now() - t0) / 1000).toFixed(1)}s)`);
			results.push({ id, verdict: "FAIL", evidence });
		}
	}
} catch (e) {
	console.error(`环境准备失败：${e instanceof Error ? e.message : String(e)}`);
	results.push({ id: "setup", verdict: "FAIL", evidence: [String(e)] });
} finally {
	await cleanup();
}

console.log("\n汇总");
for (const r of results) console.log(`${r.id} ${r.verdict}`);
console.log(`结果与日志：${OUT}`);
process.exit(
	results.length === 0 || results.some((r) => r.verdict === "FAIL") ? 1 : 0,
);
