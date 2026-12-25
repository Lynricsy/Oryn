// mix.ts：五条混合消息的公共部分。1、3、5 主人从页面点发送，2、4 真实 Space 协调者 send_message（不写 steer，即默认 true）；img 时第 3 条带图
import { attach, bar, box, main, press, sendBtn, sleep, users, type Kind, type Page } from "./k.ts"; import { accepted, call, type Sp } from "./space.ts";
export const OWNER = [0, 2, 4], COORD = [1, 3];
export async function sendMix(p: Page, kind: Kind, sp: Sp, tid: string, m: string[], o: { img: boolean; pageOnly?: boolean; verb?: "RUN" | "HOLD" }) {
	for (const [k, x] of m.entries()) { const v = o.verb ?? "RUN"; if (k % 2 && !o.pageOnly) await call(sp.threadId, "send_message", { threadId: tid, message: `${v}-${x} 协调者派的 ${k + 1}` }); else { await box(p).fill(`${v}-${x} 页面发的 ${k + 1}`); if (k === 2 && o.img) await attach(p); else await sleep(120); await press(p, kind, sendBtn(p)); } await accepted(tid, x); }
}
/** 会话里（真实 omp 写的）执行的先后，用第几条表示 */
export const ranOrder = async (tid: string, m: string[]) => { const flat = (await users(tid)).join("\n"); return m.map((x, k) => [k, flat.indexOf(x)] as const).filter((x) => x[1] >= 0).sort((a, b) => a[1] - b[1]).map((x) => x[0]); };
/** 同一发送方内的先后对不对；返回乱掉的说明 */
export const sameSender = (order: number[], pageOnly = false) => (pageOnly ? [["主人", [0, 1, 2, 3, 4]]] : [["主人", OWNER], ["协调者", COORD]] as const).flatMap(([who, ks]) => { const got = order.filter((k) => (ks as readonly number[]).includes(k)); return got.some((k, i) => i && k < got[i - 1]!) ? [`${who}发的几条先后乱了：${got.map((k) => k + 1).join("→")}`] : []; });
/** 对话里显示的先后（只认气泡里的原文，不认回复里提到的） */
export const shownOrder = async (p: Page, m: string[], v = "RUN") => { const t = await main(p), q = await p.getByTestId("queue-bar").innerText().catch(() => ""), b = (await bar(p).allInnerTexts()).join("\n"); const s = t.replace(q, "").replace(b, ""); return m.map((x, k) => [k, s.search(new RegExp(`${v}-${x}`))] as const).filter((x) => x[1] >= 0).sort((a, c) => a[1] - c[1]).map((x) => x[0]); };
export const say = (o: number[]) => o.map((k) => k + 1).join("→");
