// k.ts：公用。连到 up.sh 起的栈（RV=名字）、页面与触摸、假模型日志、断线、重启，以及每一遍的判定与留证
import { chromium, webkit, type BrowserContext, type Page } from "@playwright/test"; import { Database } from "bun:sqlite";
import { appendFileSync, cpSync, existsSync, mkdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
export type { Page }; export type Kind = "desktop" | "touch";
export const NAME = process.env.RV ?? "m1", T = `/var/tmp/oryn-rv-${NAME}`, K = "/tmp/rv/kit", LLM = `http://127.0.0.1:${process.env.LP ?? 7998}`;
export const auth = JSON.parse(readFileSync(`${T}/auth.json`, "utf8")) as { port: number; token: string; session: string }, BASE = `http://localhost:${auth.port}`;
export const sleep = (ms: number) => Bun.sleep(ms);
/** 反例：FAKE=名字 时造一个假故障，脚本必须报失败（或没碰到） */
export const FAKE = process.env.FAKE ?? "";
export async function api<R = any>(method: string, path: string, body?: unknown): Promise<R> {
	const r = await fetch(BASE + path, { method, headers: { Authorization: `Bearer ${auth.token}`, "X-Oryn-CSRF": "1", ...(body === undefined ? {} : { "Content-Type": "application/json" }) }, body: body === undefined ? undefined : JSON.stringify(body) }), t = await r.text();
	if (r.status >= 300) throw new Error(`${method} ${path} → ${r.status} ${t.slice(0, 400)}`); try { return JSON.parse(t); } catch { return t as R; }
}
export async function until<R>(what: string, f: () => Promise<R> | R, ms = 60_000, step = 100): Promise<NonNullable<R>> {
	const end = Date.now() + ms; let last: unknown; while (Date.now() < end) { try { const v = await f(); if (v) return v as NonNullable<R>; } catch (e) { last = e; } await sleep(step); } throw new Error(`等不到：${what}（${ms / 1000} 秒）${last ? `（${last}）` : ""}`);
}
/** 同 until，等不到时返回 null */
export const maybe = <R>(f: () => Promise<R> | R, ms: number, step = 50) => until("", f, ms, step).catch(() => null);

// ---- 页面 ----
/** BROWSER=webkit：苹果的内核。它在 http 上不收 __Host- 会话 Cookie，所以隔一层本机转发，由转发补上会话、改回 Host 与 Origin；页面与接口仍是真的 */
export const WK = process.env.BROWSER === "webkit"; interface WkData { url: string; proto: string; ws?: WebSocket; q: (string | Buffer)[] } let wkPort = 0; /** 转发收到请求、交给控制面之前先等它（苹果内核里页面级拦截看不到草稿保存） */ export const wkHook: { hold: ((method: string, path: string) => Promise<void>) | null } = { hold: null };
const wkBase = () => { const up = `localhost:${auth.port}`, headers = (h: Headers) => { const x = new Headers(h); x.set("host", up); if (x.has("origin")) x.set("origin", `http://${up}`); if (x.has("referer")) x.set("referer", `http://${up}/`); x.set("cookie", `__Host-oryn_session=${auth.session}`); x.delete("accept-encoding"); return x; };
	if (!wkPort) wkPort = (Bun.serve as any)({ hostname: "127.0.0.1", port: 0, idleTimeout: 0, async fetch(req: Request, srv: any) { const u = new URL(req.url); if (req.headers.get("upgrade") === "websocket") { const proto = req.headers.get("sec-websocket-protocol") ?? ""; return srv.upgrade(req, { data: { url: `ws://${up}${u.pathname}${u.search}`, proto, q: [] }, ...(proto ? { headers: { "sec-websocket-protocol": proto.split(",")[0]!.trim() } } : {}) }) ? undefined : new Response("ws", { status: 400 }); } const body = req.body ? await req.arrayBuffer() : undefined; await wkHook.hold?.(req.method, u.pathname); const r = await fetch(`http://${up}${u.pathname}${u.search}`, { method: req.method, headers: headers(req.headers), body, redirect: "manual" }); const h = new Headers(r.headers); h.delete("content-encoding"); h.delete("content-length"); return new Response(r.body, { status: r.status, headers: h }); },
		websocket: { open(c: { data: WkData; send(x: any): void; close(): void }) { const w = new WebSocket(c.data.url, { headers: { origin: `http://${up}`, cookie: `__Host-oryn_session=${auth.session}` }, ...(c.data.proto ? { protocols: c.data.proto.split(",").map((x) => x.trim()) } : {}) } as any); w.binaryType = "arraybuffer"; c.data.ws = w; w.onopen = () => { for (const m of c.data.q.splice(0)) w.send(m as any); }; w.onmessage = (e) => { c.send(e.data as any); }; w.onclose = () => c.close(); }, message(c: { data: WkData }, m: string | Buffer) { const w = c.data.ws; if (w?.readyState === 1) w.send(m as any); else c.data.q.push(m); }, close(c: { data: WkData }) { c.data.ws?.close(); } } }).port; return `http://localhost:${wkPort}`; };
let browser: Awaited<ReturnType<typeof chromium.launch>> | null = null; const pointers: Record<string, number> = {};
/** 1440×900，或 390×844 触屏；已登录。触屏全程只许真实触摸：出现鼠标按下就记下来，那一遍作废 */
export async function open(kind: Kind, path = "/", o: { auth?: boolean; url?: string; before?: (p: Page) => Promise<void> } = {}): Promise<{ page: Page; ctx: BrowserContext }> {
	browser ??= WK ? await webkit.launch() : await chromium.launch({ executablePath: "/usr/bin/chromium", args: ["--no-sandbox"] });
	if (NAME.startsWith("p") && o.auth !== false) { const g = await api("GET", "/api/v1/settings/ai-data-consent"); await api("PUT", "/api/v1/settings/ai-data-consent", { recipientIds: g.recipients.map((r: any) => r.id) }); } // 0.3.4 起栈后接收方名单还会多出一家，同意窗会再弹
	const ctx = await browser.newContext({ locale: "zh-CN", timezoneId: "Asia/Shanghai", ...(kind === "desktop" ? { viewport: { width: 1440, height: 900 } } : { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true, deviceScaleFactor: 1 }) });
	if (o.auth !== false && !WK) await ctx.addCookies([{ name: "__Host-oryn_session", value: auth.session, domain: "localhost", path: "/", secure: true, httpOnly: true, sameSite: "Lax" }]);
	await ctx.exposeFunction("__ptr", (t: string) => { const k = `${kind}:${t}`; pointers[k] = (pointers[k] ?? 0) + 1; });
	await ctx.addInitScript(() => { const w = window as any; addEventListener("pointerdown", (e) => { if (e.isTrusted) w.__ptr?.(e.pointerType); }, true); if (top !== window) return; w.__toasts = [];
		const see = () => { for (const e of document.querySelectorAll("[data-sonner-toast],[role=status],[role=alert]")) { const s = (e as HTMLElement).innerText?.trim(); if (s && !w.__toasts.includes(s)) w.__toasts.push(s); } }; addEventListener("DOMContentLoaded", () => new MutationObserver(see).observe(document.body, { childList: true, subtree: true, characterData: true })); });
	const page = await ctx.newPage(); page.on("pageerror", (e) => console.log("页面异常", String(e).slice(0, 200))); page.setDefaultTimeout(15_000); await o.before?.(page); await page.goto(o.url ?? (WK ? wkBase() : BASE) + path); return { page, ctx };
}
export const done = async () => { await browser?.close(); process.exit(process.exitCode ?? 0); };
/** 桌面点击，触屏真实触摸（touchstart / touchend） */
export const press = async (p: Page, k: Kind, l: any, o: any = {}) => (k === "touch" ? l.tap(o) : l.click(o));
export const pressAt = (p: Page, k: Kind, x: number, y: number) => (k === "touch" ? p.touchscreen.tap(x, y) : p.mouse.click(x, y));
export const box = (p: Page) => p.locator("textarea").last(), main = (p: Page) => p.locator("main").innerText().catch(() => "");
export const cards = (p: Page) => p.getByTestId("composer-conflicts").locator("section"), bar = (p: Page) => p.getByTestId("waiting-bar");
export const stopBtn = (p: Page) => p.getByRole("button", { name: "中断", exact: true }), sendBtn = (p: Page) => p.getByRole("button", { name: /^(发送|引导)/ }).last(), forceBtn = (p: Page) => p.getByRole("button", { name: "仍然停止正在运行的" });
export const toasts = (p: Page) => p.evaluate(() => (window as any).__toasts ?? []).catch(() => []) as Promise<string[]>;
export const tidy = (x: string) => x.replace(/(HOLD|RUN|SLOW|ERR|AGAIN)-\S+/g, "<条>").replace(/尾巴\S+/g, "").replace(/T-[0-9a-f-]{36}/g, "<线程>").replace(/\s+/g, " ").slice(0, 160);
/** 打字并发送；桌面回车键不用，两端都点发送按钮 */
export const send = async (p: Page, k: Kind, text: string) => { await box(p).fill(text); await sleep(120); await press(p, k, sendBtn(p)); };
export const PNG = `${K}/img.png`;
export const attach = async (p: Page, file = PNG) => { await p.locator("input[type=file]").first().setInputFiles(file); await p.getByText(file.split("/").at(-1)!).first().waitFor(); await until("图传完", () => sendBtn(p).isEnabled().then(async (x) => x || !!(await box(p).inputValue()) === false), 20_000); await sleep(900); };
/** 页面自己的连接：drop 时两个方向都收不到；eat 里的命令发出后被吞掉 */
export const net = async (p: Page, lat = 0) => { const n = { drop: false, /** 页面以为线程空闲：把写明插话的帧换成没写明方式的 */ plain: false, /** 反例用：强行写明插话 */ steer: false, eat: null as RegExp | null, /** 让这类命令 1.5 秒后被拒（不交给控制面） */ fail: null as RegExp | null, cur: null as any, sent: [] as { t: number; x: string }[], got: [] as { t: number; x: string }[], opened: 0 };
	await p.routeWebSocket(/.*/, (ws) => { n.cur = ws; n.opened++; const s = ws.connectToServer(), go = (f: () => void) => (lat ? void setTimeout(f, lat) : f());
		ws.onMessage((m) => { const x = String(m); if (/"(abort|prompt|follow_up|steer)"|stop\.|waiting\./.test(x)) n.sent.push({ t: Date.now(), x: x.slice(0, 1500) }); if (n.fail?.test(x)) { const j = JSON.parse(x); setTimeout(() => ws.send(JSON.stringify({ type: "res", id: j.id, response: { type: "response", command: j.frame.type, success: false, error: "复测：命令被拒" } })), 1500); return; } if (!n.drop && !n.eat?.test(x)) go(() => s.send(typeof m !== "string" ? m : n.steer ? m.replace('"type":"prompt"', '"type":"steer"') : n.plain ? m.replace('"type":"steer"', '"type":"prompt"') : m)); });
		s.onMessage((m) => { const x = String(m); if (/"agent\.turn"|stop\.ticket/.test(x)) n.got.push({ t: Date.now(), x: x.slice(0, 1500) }); if (!n.drop) go(() => ws.send(m)); }); }); return n; };

// ---- 控制面、环境、假模型 ----
export const sql = (q: string, ...a: any[]) => { const d = new Database(`${T}/data/oryn.db`); d.run("PRAGMA busy_timeout=5000"); try { return d.query(q).all(...a) as any[]; } finally { d.close(); } };
export const sends = (id: string) => sql("SELECT key,seq,state,resumes,stopped,length(frame) f,attachments,created_at FROM thread_sends WHERE thread_id=? ORDER BY seq", id);
export const state = async (id: string) => (await api("GET", `/api/v1/threads/${id}`)).state as string, idle = (id: string, ms = 60_000) => until("线程静止", async () => (await state(id)) === "idle", ms);
export interface Th { id: string; orbId: string }
export async function thread(prompt = "预热", o: { orbId?: string; wait?: boolean } = {}): Promise<Th> {
	const id = (await api("POST", "/api/v1/threads", { prompt, executor: o.orbId ? { kind: "orb", orbId: o.orbId } : { kind: "new_orb", provider: "local" } })).thread.id;
	const t = await until("线程就绪", async () => { const t = await api("GET", `/api/v1/threads/${id}`); return t.orbId && (o.wait === false || t.state === "idle") ? t : null; }, 120_000); return { id, orbId: t.orbId };
}
export const orbHome = (orb: string) => `${T}/orbs/orbs/${orb}/home`;
export const stopOrb = async (orb: string) => { await api("POST", `/api/v1/orbs/${orb}/pause`, { mode: "stop" }); await until("停机", async () => (await api("GET", `/api/v1/orbs/${orb}`)).state === "stopped", 30_000); await sleep(800); };
export const retire = async (id?: string) => { if (!id) return; const o = await api("GET", `/api/v1/threads/${id}`).catch(() => null); if (o?.orbId) await api("POST", `/api/v1/orbs/${o.orbId}/pause`, { mode: "stop" }).catch(() => {}); };
export const users = async (id: string) => ((await api("GET", `/api/v1/threads/${id}/entries?after=0&limit=500`)).entries as any[]).filter((x) => x.payload?.message?.role === "user").map((x) => JSON.stringify(x.payload.message.content));
export const post = (id: string, message: string) => api("POST", `/api/v1/threads/${id}/messages`, { key: crypto.randomUUID(), message });
export type L = { t: number; e: string; imgs?: number; marks?: string[]; res?: string };
export const log = async (q = "") => (await (await fetch(`${LLM}/log?q=${q}`)).json()) as L[], rel = (n: string) => fetch(`${LLM}/release?n=${n}`), imgs = async (n: string) => (await (await fetch(`${LLM}/imgs?n=${n}`)).json()) as string[];
export const started = async (n: string) => (await log(n)).filter((x) => x.e === `start ${n}`), has = async (n: string, what: string) => (await log(n)).find((x) => x.e === `${what} ${n}`);
export const ctl = (f: "fail" | "delay", v?: string | number) => (v === undefined ? rmSync(`${T}/ctl/${f}`, { force: true }) : writeFileSync(`${T}/ctl/${f}`, String(v)));
export const restart = (sig = "TERM", what = "both") => { const r = Bun.spawnSync(["bash", `${K}/restart.sh`, NAME, sig, what], { stdout: "pipe", stderr: "inherit" }); if (r.exitCode) throw new Error(`控制面重启失败：${r.stdout}`); };
/** orbd 到控制面的链路，见 linkproxy.ts */
export const link = async (q: string) => (await fetch(`http://127.0.0.1:${auth.port + 501}/${q}`)).json() as Promise<any>;
/** agent 的进程号，从控制面日志取 */
export const pidOf = (id: string) => +(/pid=(\d+)/.exec(readFileSync(`${T}/logs/orynd.log`, "utf8").split("\n").filter((l) => l.includes("agent 已启动") && l.includes(id)).at(-1) ?? "")?.[1] ?? 0);
export const uid = (p: string) => p + process.pid.toString(36) + (Date.now() % 1e6).toString(36);
let seq = 0;
/** 以线程身份执行 artifact 操作（真实 oryn 命令行） */
export function art(t: Th, op: string, params: unknown): any {
	mkdirSync("/tmp/rv/calls", { recursive: true }); const f = `/tmp/rv/calls/${process.pid}-${++seq}.json`; writeFileSync(f, JSON.stringify(params)); const h = orbHome(t.orbId);
	const run = () => Bun.spawnSync(["env", "-i", "PATH=/usr/local/bin:/usr/bin:/bin", `HOME=${h}`, "ORYN_ORB=1", `ORYN_THREAD_ID=${t.id}`, "/tmp/rv/bin/oryn", "artifact", "call", op, "--params-file", f, "--json"], { cwd: h });
	let r = run(); for (let i = 0; i < 40 && r.exitCode !== 0 && /orbd is not connected/.test(`${r.stderr}`); i++) { Bun.sleepSync(1000); r = run(); } // 连着重启控制面后，环境要隔十来秒才连回来
	if (r.exitCode !== 0) throw new Error(`${op}: ${r.stderr}${r.stdout}`); const j = JSON.parse(r.stdout.toString()); try { return JSON.parse(j.text); } catch { return j.text; }
}

// ---- 一条消息的去向 ----
export interface Dest { 执行: number; 模型看到: number; 退回: number; 无法确认: number; 输入框: boolean; 发送中: boolean; 图在: boolean; 卡片: string; /** 会话里它后面紧跟着被中断的回复：停在发给模型之前 */ 停在请求前: boolean }
/** 记号 mark 的消息现在在哪。执行 = 会话记录里的条数（真实 omp 写的）；一条消息只能有一个去向 */
export async function where(p: Page, id: string, mark: string): Promise<Dest> {
	const c = (await cards(p).allInnerTexts()).filter((x) => x.includes(mark)), m = await main(p);
	const ms = ((await api("GET", `/api/v1/threads/${id}/entries?after=0&limit=500`)).entries as any[]).map((x) => x.payload?.message).filter((x) => x?.role === "user" || x?.role === "assistant"), at = ms.findIndex((x) => x.role === "user" && JSON.stringify(x.content).includes(mark));
	return { 停在请求前: at >= 0 && ms[at + 1]?.role === "assistant" && ms[at + 1].stopReason === "aborted", 执行: (await users(id)).filter((x) => x.includes(mark)).length, 模型看到: await (await fetch(`${LLM}/seen?n=${mark}`)).json() as number,
		退回: c.filter((x) => !/无法确认/.test(x)).length, 无法确认: c.filter((x) => /无法确认/.test(x)).length, 输入框: (await box(p).inputValue().catch(() => "")).includes(mark), 发送中: /发送中/.test(m), 图在: /img\.png/.test(c.join() + m), 卡片: c.join(" | ").replace(/\s+/g, " ").slice(0, 200) };
}
/** 恰好一个去向：执行一次、退回一份，或标明无法确认；返回去向，不合格时 bad 写明原因 */
export const oneOf = (d: Dest): { to: string; bad?: string } => { const back = d.退回 + (d.输入框 ? 1 : 0);
	if (d.执行 > 1) return { to: "执行多次", bad: `执行了 ${d.执行} 次` }; if (d.无法确认) return d.无法确认 === 1 && !back && !d.执行 ? { to: "无法确认" } : { to: "乱", bad: `标了无法确认，又执行 ${d.执行}、退回 ${back}` };
	if (d.执行 && back) return { to: "执行又退回", bad: "已经执行，又还给主人" }; if (d.执行 && !d.模型看到 && d.停在请求前) return { to: "进了会话就被停" }; if (d.执行) return d.模型看到 ? { to: "执行一次" } : { to: "进了会话没到模型", bad: "进了会话，模型没看到" }; if (d.模型看到) return { to: "到了模型不在会话", bad: "模型看到了，会话里没有" };
	if (back === 1) return { to: "完整退回" }; if (back > 1) return { to: "退回多份", bad: `退回 ${back} 份` }; return { to: "没了", bad: d.发送中 ? "一直显示发送中" : "哪里都找不到" }; };

// ---- 每一遍的判定 ----
class Miss extends Error {}
export const miss = (why: string): never => { throw new Miss(why); };
export const RUN = process.env.RUN ?? "smoke", OUT = `${process.env.HOME}/orb-backup/round4/results/${RUN}`; mkdirSync(OUT, { recursive: true });
const BEAT = "/tmp/rv/logs/disk.beat"; const beatAge = () => (existsSync(BEAT) ? Date.now() - statSync(BEAT).mtimeMs : Infinity);
export const stalls = (from: number, to = Date.now()) => (existsSync("/tmp/rv/logs/disk.log") ? readFileSync("/tmp/rv/logs/disk.log", "utf8").trim().split("\n").map((l) => l.split(" ")).filter((x) => +x[0]! + +x[2]! >= from && +x[0]! <= to).map((x) => ({ t: +x[0]!, ms: +x[2]! })) : []);
/** 一遍的上下文。crit() 起算关键时段；hit() 表示要测的情形已经碰到，之后出错或等不到都算失败，不算作废 */
export class Pass { readonly begin = Date.now(); from = Date.now(); to = 0; reached = false; /** 停顿只会让这一格更难通过时设为真：通过照算，失败仍单列 */ stallOk = false; bads: string[] = []; data: Record<string, any> = {}; tid?: string; pages: Page[] = []; cleanup: (() => unknown)[] = [];
	constructor(readonly i: number, readonly id: string) {}
	crit() { this.from = Date.now(); } end() { this.to = Date.now(); } hit() { this.reached = true; } bad(why: string) { this.bads.push(why); } check(ok: unknown, why: string) { if (!ok) this.bads.push(why); }
	async open(k: Kind, path = "/", o: Parameters<typeof open>[2] = {}) { const r = await open(k, path, o); this.pages.push(r.page); this.cleanup.push(() => r.ctx.close()); return r; } }
type Row = { cell: string; i: number; v: string; why?: string };
const rows = (cell: string): Row[] => (existsSync(`${OUT}/verdict.jsonl`) ? readFileSync(`${OUT}/verdict.jsonl`, "utf8").trim().split("\n").filter(Boolean).map((l) => JSON.parse(l)).filter((r) => r.cell === cell) : []);
async function keep(cell: string, c: Pass) { const d = `${OUT}/evidence/${cell.replace(/[^\w\u4e00-\u9fff-]+/g, "_")}-${c.i}-${c.begin}`; mkdirSync(d, { recursive: true });
	for (const [n, p] of c.pages.entries()) if (!p.isClosed()) { await p.screenshot({ path: `${d}/page${n}.png` }).catch(() => {}); writeFileSync(`${d}/page${n}.txt`, `${p.url()}\n${await main(p)}\n---提示\n${(await toasts(p)).join("\n---\n")}`); }
	Bun.spawnSync(["sqlite3", `${T}/data/oryn.db`, `.timeout 5000`, `.backup ${d}/oryn.db`]); Bun.spawnSync(["gzip", "-f", `${d}/oryn.db`]); for (const f of ["orynd", "provider", "proxy"]) Bun.spawnSync(["bash", "-c", `tail -c 3000000 ${T}/logs/${f}.log | gzip > ${d}/${f}.log.gz`]); writeFileSync(`${d}/llm.json`, JSON.stringify(await log(c.id).catch(() => [])));
	if (c.tid) { const o = (await api("GET", `/api/v1/threads/${c.tid}`).catch(() => null))?.orbId; for (const s of o ? [`${orbHome(o)}/.oryn/threads/${c.tid}`, `${orbHome(o)}/.omp/logs`] : []) if (existsSync(s)) cpSync(s, `${d}/${s.split("/").at(-1)}`, { recursive: true }); } return d; }
/** 冒烟（RUN 以 smoke 开头）只跑一遍、不补跑。正式跑时把 body 跑到有 want 遍有效（通过 + 失败）为止，最多 3 倍。没碰到、作废、关键时段停顿 ≥1 秒的不计入，但每一遍都落一行。
 *  重跑同一格时接着原来的数。有 /tmp/rv/yield 时跑完当前这遍就停（退出码 75）；有失败就停（退出码 1），CONT=1 时接着跑。 */
export async function cell(cellName: string, want: number, body: (c: Pass) => Promise<void>) {
	const base = NAME.startsWith("o") && !cellName.startsWith("1 旧环境") ? `旧环境 ${cellName}` : cellName, name = FAKE ? `反例:${FAKE} ${base}` : base; let i = rows(name).length; const ok = () => rows(name).filter((r) => r.v === "通过" || r.v === "失败").length; const once = RUN.startsWith("smoke") || !!process.env.ONEPASS, cap = i + (once ? 1 : want * 3), id0 = uid(cellName.replace(/[^a-z]/g, "").slice(0, 1) || "c");
	while ((once || ok() < want) && i < cap) { if (existsSync("/tmp/rv/yield")) { console.log("让出：停在", name, ok(), "/", want); process.exitCode = 75; return; } if (beatAge() > 15_000) throw new Error("磁盘停顿记录器没在跑（bun disk.ts）");
		const c = new Pass(++i, `${id0}n${i}n`); let v = "", why = ""; for (const k in pointers) delete pointers[k];
		try { await body(c); v = c.bads.length ? "失败" : c.reached ? "通过" : "没碰到"; why = c.bads.join("；"); } catch (e) { const m = String((e as Error).message ?? e).slice(0, 400); if (e instanceof Miss) { v = "没碰到"; why = m; } else if (c.reached) { v = "失败"; why = [...c.bads, m].join("；"); } else { v = "作废"; why = m; } }
		const to = c.to || Date.now(); await maybe(() => existsSync(BEAT) && statSync(BEAT).mtimeMs > to, 60_000); const big = stalls(c.from, to).filter((x) => x.ms >= 1000), wrong = v; if (pointers["touch:mouse"]) { v = "作废"; why = `触屏里出现鼠标按下 ${pointers["touch:mouse"]} 次；${why}`; } else if (big.length && (v === "失败" || (v === "通过" && !c.stallOk))) v = v === "失败" ? "停顿时失败" : "停顿不计";
		const at = v === "失败" || v === "停顿时失败" || v === "作废" || (once && v === "没碰到") ? await keep(name, c).catch((e) => `留证失败：${e}`) : undefined; for (const f of c.cleanup.reverse()) try { await f(); } catch {}
		const row = { at: new Date().toISOString().slice(0, 19), cell: name, i, v, why: why || undefined, 原判: wrong === v ? undefined : wrong, 秒: Math.round((Date.now() - c.begin) / 1000), 负载: readFileSync("/proc/loadavg", "utf8").split(" ")[0], 停顿: big.map((x) => x.ms), 指针: { ...pointers }, tid: c.tid, 等满时限次数: c.tid ? timedOut(c.tid) : undefined, ...c.data, 留证: at }; appendFileSync(`${OUT}/verdict.jsonl`, `${JSON.stringify(row)}\n`); console.log(JSON.stringify(row));
		if (v === "失败" && !process.env.CONT) { process.exitCode = 1; break; } }
	const n: Record<string, number> = {}; for (const r of rows(name)) n[r.v] = (n[r.v] ?? 0) + 1; console.log(`## ${name} 要 ${want} 遍：${JSON.stringify(n)}`); if (!once && ok() < want && !process.exitCode) { console.log(`!! ${name} 有效遍数不够（${ok()}/${want}），不能当作通过`); process.exitCode = 3; }
}
/** 反例用：往输入框里塞正文 */
export const inBox = async (p: Page, text: string) => { await box(p).fill(text); await sleep(300); };

/** 连发乱序：不含 #463 的程序上（NO463=1）是已知问题，单独计数；其余一律算失败。只用于「先后」，去向、重复、丢失、作用对象不受影响 */
export const disorder = (c: Pass, why: string) => { if (process.env.NO463) c.data.已知_连发乱序 = [...(c.data.已知_连发乱序 ?? []), why]; else c.bad(why); };

/** 消息写给 agent 的时刻，减去它之前最近一次「orb link 已连接」；没写出或没有连接记录时为 null */
export const waited = (orb: string, tid: string, mark: string): number | null => { const w = sql("SELECT written_at w FROM thread_sends WHERE thread_id=? AND instr(frame,?)>0", tid, mark)[0]?.w as number | undefined; if (!w) return null; const at = readFileSync(`${T}/logs/orynd.log`, "utf8").split("\n").filter((l) => l.includes("orb link 已连接") && l.includes(orb)).map((l) => Date.parse(/time=(\S+)/.exec(l)?.[1] ?? "")).filter((x) => x <= w + 1).at(-1); return at ? w - at : null; };
/** 这条线程等满 5 秒才放行的次数（控制面日志里的告警） */
export const timedOut = (tid: string) => readFileSync(`${T}/logs/orynd.log`, "utf8").split("\n").filter((l) => l.includes("没等到状态") && l.includes(tid)).length;
/** 这台环境连上控制面的次数 */
export const linked = (orb: string) => readFileSync(`${T}/logs/orynd.log`, "utf8").split("\n").filter((l) => l.includes("orb link 已连接") && l.includes(orb)).length;
