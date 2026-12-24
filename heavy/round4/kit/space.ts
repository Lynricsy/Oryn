// space.ts：Space 协调者与全局助手。让它们真的调工具（只有模型端是假的）
import { api, log, until, post, state, sql, users } from "./k.ts"; let n = 0; const base = `q${process.pid.toString(36)}${(Date.now() % 1e6).toString(36)}`;
export interface Sp { id: string; threadId: string }
export const newSpace = async (): Promise<Sp> => { const s = await api("POST", "/api/v1/spaces", { name: `复测${base}${++n}` }); return s.space ?? s; };
export const newAssistant = async (): Promise<string> => { const r = await api("POST", "/api/v1/assistant/conversations", { prompt: `RUN-${base}w${++n} 你好` }); return (r.thread ?? r).id; };
export const callText = (tool: string, args: unknown) => { const id = `${base}k${++n}`; return { id, text: `请执行 CALL${JSON.stringify({ id, tool, args })}LLAC` }; };
export const result = async (id: string, tool: string, ms = 90_000) => { const r = await until(`工具 ${tool} 的结果`, async () => { const L = await log(id), bad = L.find((x) => x.e.includes("没有工具")); if (bad) throw new Error(bad.e); return L.find((x) => x.e === `toolres ${id}`); }, ms, 50); return { text: r.res!, back: r.t }; };
/** 让对话 conv 调一次工具，返回工具结果的原文 */
export const call = async (conv: string, tool: string, args: unknown, ms = 90_000) => { const c = callText(tool, args); await post(conv, c.text); return result(c.id, tool, ms); };
/** 协调者自己建一条线程，跑完开场后静止 */
export const dispatch = async (sp: Sp, mark: string) => { const r = await call(sp.threadId, "create_thread", { prompt: `RUN-${mark} 开场` }), id = /T-[0-9a-f-]{36}/.exec(r.text)?.[0]; if (!id) throw new Error(`没建成：${r.text.slice(0, 300)}`); await until("开场静止", async () => (await state(id)) === "idle", 90_000); return { id, orbId: (await api("GET", `/api/v1/threads/${id}`)).orbId as string }; };
/** 消息已受理：还没送达时正文在 thread_sends 里；送达后正文会清掉，改看会话记录 */
export const accepted = (tid: string, mark: string) => until(`受理 ${mark}`, async () => sql("SELECT state FROM thread_sends WHERE thread_id=? AND instr(frame,?)>0", tid, mark)[0] ?? ((await users(tid)).some((x) => x.includes(mark)) ? { state: "done" } : null), 15_000, 20) as Promise<{ state: string }>;
/** 协调者收到的回报里，说线程 tid 的消息没有送达（或无法确认）的各条原因；派来的消息没执行时还给的是它，不是主人的输入框 */
export const undelivered = async (conv: string, tid: string) => ((await api("GET", `/api/v1/threads/${conv}/entries?after=0&limit=500`)).entries as any[]).filter((x) => x.payload?.message?.role === "user").map((x) => JSON.stringify(x.payload.message.content)).filter((x) => x.includes("Oryn thread report") && x.includes(tid)).flatMap((x) => [...x.matchAll(/this message was[^"\\]*|[^"\\]*(?:unknown|cannot be confirmed|could not be confirmed)[^"\\]*/g)].map((m) => m[0]));
/** 派来的那条在库里的状态 */
export const sendState = (tid: string, key: string) => sql("SELECT state FROM thread_sends WHERE thread_id=? AND key=?", tid, key)[0]?.state as string | undefined;
export const keyOf = (tid: string, mark: string) => sql("SELECT key FROM thread_sends WHERE thread_id=? AND instr(frame,?)>0", tid, mark)[0]?.key as string;
