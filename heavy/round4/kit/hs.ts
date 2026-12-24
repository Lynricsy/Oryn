// hs.ts：假记忆服务（:7996，Hindsight 1.3.2 的最小接口）。/__key?k= 设置认的钥匙，/__calls?from=毫秒 看收到的请求（健康检查与版本不算）
const seen: { t: number; m: string; p: string }[] = []; let key = "";
Bun.serve({ hostname: "127.0.0.1", port: 7996, async fetch(req) {
	const u = new URL(req.url), J = (o: unknown, status = 200) => Response.json(o, { status }); if (u.pathname === "/__key") { key = u.searchParams.get("k") ?? ""; return J({}); } if (u.pathname === "/__calls") return J(seen.filter((x) => x.t >= Number(u.searchParams.get("from") ?? 0)));
	if (u.pathname === "/version") return J({ api_version: "1.3.2" }); if (u.pathname === "/health/ready") return J({ status: "ready" }); seen.push({ t: Date.now(), m: req.method, p: u.pathname }); await req.text().catch(() => ""); if (!key || req.headers.get("authorization") !== `Bearer ${key}`) return J({ detail: "unauthorized" }, 401);
	if (u.pathname.endsWith("/stats")) return J({ total_nodes: 0, total_documents: 0 }); if (u.pathname.endsWith("/recall")) return J({ results: [] }); if (req.method === "POST" && u.pathname.endsWith("/memories")) return J({ success: true, bank_id: "oryn", items_count: 1, async: true, operation_id: "op-1" }); if (req.method === "GET" && /\/(documents|mental-models|operations)$/.test(u.pathname)) return J({ items: [], total: 0, limit: 100, offset: 0 }); return J({});
} });
export {};
