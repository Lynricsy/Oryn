// typeon.ts <视口> <遍数> <fixed|human> <busy|idle>：【丢字】发送后马上接着打下一条，已经打进输入框的字不能没了
//   fixed = 草稿保存（PUT composer-draft）扣 1 秒，保存在途时发送，0.15 秒后接着打   human = 所有请求与连接单程慢 150 毫秒，停手 300～1100 毫秒后发送，再过 150～400 毫秒接着打
//   busy = agent 正在运行（插话）  idle = agent 空闲（对照，走先核对再清空的那条路）
// 只数后打的那句里最后在输入框、消息、草稿里都找不到的字。反例：FAKE=wipe 结束时清空输入框；FAKE=late 等第一条离开输入框才打（应通过）
import { FAKE, NAME, api, box, cell, done, has, maybe, miss, net, press, rel, retire, sendBtn, sleep, stopBtn, thread, until, users, type Kind } from "./k.ts";
const [kind, reps, mode, scene] = process.argv.slice(2) as [Kind, string, "fixed" | "human", "busy" | "idle"], ver = NAME.startsWith("p") ? "0.3.4" : "被测", lag = mode === "human" ? 150 : 0;
await cell(`接着打字 ${ver} ${mode} ${scene} ${kind}`, +reps, async (c) => {
	const t = await thread(`RUN-${c.id}o 开场`), h = `${c.id}h`, a = `RUN-${c.id}a 前一条`, b = "接着打的下一条内容一二三四五六七八九十"; c.tid = t.id; c.cleanup.push(() => retire(t.id), () => rel(h)); let puts = 0, live = 0, hold = false;
	const { page: p } = await c.open(kind, `/t/${t.id}`, { before: async (x) => { await net(x, lag); await x.route("**/composer-draft*", async (r) => { const put = r.request().method() === "PUT"; if (put) { puts++; live++; } try { if (put && hold) await sleep(1000); if (lag) await sleep(lag); const got = await r.fetch(); if (lag) await sleep(lag); await r.fulfill({ response: got }); } catch {} finally { if (put) live--; } }); } }); await box(p).waitFor(); await sleep(2000);
	if (scene === "busy") { await box(p).fill(`HOLD-${h} 正忙`); await sleep(100); await press(p, kind, sendBtn(p)); await until("忙起来", () => has(h, "start"), 40_000, 30); await stopBtn(p).waitFor({ timeout: 20_000 }); await sleep(2500); }
	await box(p).focus(); const n0 = puts; hold = mode === "fixed"; c.crit(); await p.keyboard.type(a, { delay: 40 }); const typed = Date.now(); let wait = 0;
	if (mode === "fixed") { await until("开始保存", () => puts > n0 && live > 0, 5000, 5); await sleep(120); } else { wait = 300 + Math.floor(Math.random() * 800); await sleep(wait); } c.data.发送时保存在途 = live > 0; c.data.停手ms = Date.now() - typed;
	if (kind === "touch") await press(p, kind, sendBtn(p)); else await p.keyboard.press("Enter"); const at = Date.now(); if (FAKE === "late") await until("离开输入框", async () => !(await box(p).inputValue()).includes(a), 8000, 10);
	await sleep(mode === "fixed" ? 150 : 150 + Math.floor(Math.random() * 250)); if (kind === "touch") await box(p).focus(); await box(p).press("Control+End"); c.data.接着打时前一条还在 = (await box(p).inputValue()).includes(a); c.data.发送到接着打ms = Date.now() - at; await p.keyboard.type(b, { delay: mode === "fixed" ? 40 : 60 }); c.hit(); await sleep(3500 + lag * 4); if (FAKE === "wipe") await box(p).fill(""); c.end();
	const left = await box(p).inputValue(), said = (await users(t.id)).join("\n"), d = JSON.stringify(await api("GET", `/api/v1/threads/${t.id}/composer-draft`).catch(() => "")); c.data.输入框 = left.replace(c.id, "<条>"); let kept = 0; for (let k = 0; k < b.length; k++) if (left.endsWith(b.slice(k)) && b.slice(k)) { kept = b.length - k; break; } if (left.includes(b)) kept = b.length; c.data.丢了几个字 = b.length - kept; c.data.别处找得到 = said.includes(b) || d.includes(b);
	if (scene === "busy") { await rel(h); if (!(await maybe(async () => (await users(t.id)).join("\n").includes(`${c.id}a`), 30_000, 200))) c.bad("前一条没有执行"); }
	if (kept < b.length && !c.data.别处找得到) c.bad(`接着打的 ${b.length} 个字丢了 ${b.length - kept} 个`); void miss;
}); await done();
