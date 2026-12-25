// 真跑 oryn-orb.ts 对提问结果的改写：没有回答时说明主人没有选，答过的、出错的原样。成功时打印 OK。
import { resolve } from "node:path";

type Result = { content?: { text: string }[] } | undefined;
const handlers: ((e: unknown) => unknown)[] = [];
const chain: unknown = new Proxy(() => chain, { get: () => chain, apply: () => chain });
const pi = new Proxy(
	{
		zod: chain,
		on: (event: string, h: (e: unknown) => unknown) => {
			if (event === "tool_result") handlers.push(h);
		},
		getAllTools: () => [],
		getActiveTools: () => [],
	} as Record<string, unknown>,
	{ get: (o, k: string) => (k in o ? o[k] : () => undefined) },
);
const mod = (await import(resolve(process.argv[2] ?? ""))) as { default: (pi: unknown) => void };
mod.default(pi);

async function text(details: object, isError = false): Promise<string | undefined> {
	for (const h of handlers) {
		const r = (await h({ type: "tool_result", toolName: "ask", toolCallId: "c", input: {}, content: [], details, isError })) as Result;
		if (r?.content) return r.content.map((c) => c.text).join("\n");
	}
	return undefined;
}
const answer = { name: "x", question: "选哪个", answer: "甲方案" };
const declined = await text({ answers: [answer], timedOut: true });
if (!declined?.includes("nothing was chosen") || !declined.includes("选哪个: 甲方案")) throw new Error(`没有改写：${declined}`);
if ((await text({ answers: [], timedOut: true }))?.includes("Preselected")) throw new Error("没有预选也列了预选");
if ((await text({ answers: [answer] })) !== undefined) throw new Error("答过的不该改写");
if ((await text({}, true)) !== undefined) throw new Error("出错的不该改写");
console.log("OK");
