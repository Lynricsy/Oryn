// setup.ts：新栈第一次起来后做一次——模型指向假模型端、同意数据接收方、关掉首次引导。跑完建一条线程确认真实 omp 能答
import { api, auth, BASE, thread, done, LLM } from "./k.ts";
const put = async (n: string, body: string) => { const r = await fetch(`${BASE}/api/v1/agent-config/files/${n}`, { method: "PUT", headers: { Authorization: `Bearer ${auth.token}`, "X-Oryn-CSRF": "1", "content-type": "text/plain" }, body }); if (!r.ok) throw new Error(`${n} ${r.status} ${await r.text()}`); };
// 工作线程用 fake：apiKey 写环境变量名，不带 Oryn 密钥的本机上游不改写到出站代理，omp 从一开始就直连假模型端（同 #417 的夹具）
// 助手与 Space 用 fakec（orynd.yaml 的 coordinator.model）：它们关在自己的网络命名空间里，只能走出站代理，所以要写成带密钥的（假密钥）
const p = (n: string, key: string) => `  ${n}:\n    baseUrl: ${LLM}/v1\n    apiKey: ${key}\n    api: openai-completions\n    models:\n      - {id: fake-model, name: Fake, input: [text, image], contextWindow: 1000000, maxTokens: 1000}\n`;
await put("models.yml", `providers:\n${p("fake", "FAKE_MODEL_KEY")}${p("fakec", "not-a-real-key-0123456789")}`);
await put("config.yml", "modelRoles:\n  default: fake/fake-model\ngoal:\n  continuationModes: [interactive, rpc]\n");
const c = await api("GET", "/api/v1/settings/ai-data-consent"); await api("PUT", "/api/v1/settings/ai-data-consent", { recipientIds: c.recipients.map((r: any) => r.id) });
const t = await thread("你好，真实 Core"); console.log("SETUP_OK", t.id); await done();
