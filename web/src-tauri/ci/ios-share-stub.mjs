#!/usr/bin/env node
// iOS 分享扩展的桩服务（M52 S3.5；开发机手动跑，不进 CI）。web/src-tauri/ci/x86sim-share-check.sh 在 x86Sim 所在主机上起它，
// 模拟器用宿主的网络，主 App 走真实的配对流程连到 http://127.0.0.1:<端口>，钥匙串里的设备令牌因此是主 App 自己写的，
// 扩展读到的也是同一份。
//
// 实现的接口（真实 HTTP，形状同 schema/openapi.yaml）：
//   GET  /healthz                              {ok, version}
//   POST /api/v1/devices/pair/start            立即可批准的配对码
//   POST /api/v1/devices/pair/poll             200 {deviceToken, device}（第一次轮询即批准）
//   POST /api/v1/auth/app-session              {code}；GET /auth/app?code=&next= 302 到 next
//   GET  /api/v1/intake/targets                全局助手、两条工作线程、一个主线未建的 Bot、一个 Space
//   GET  /api/v1/assistant/main、/api/v1/bots/{id}/main
//   GET  /api/v1/attachments/limits
//   POST /api/v1/attachments?name=、/api/v1/assistant/files?name=   流式读完请求体，记大小与 sha256
//   POST /api/v1/threads                       201 {thread}
//   POST /api/v1/threads/{id}/messages         202 {threadId, queued}；同一个 key 只记一次投递（duplicate 标出重发）
// 其余 /api/* 回 404；其它路径按单页应用静态服务 <静态目录>（ios-sim-build 里的 mock Web UI dist-e2e）。
// 每个请求追加一行 JSON 到 <日志>：{ts, method, path, query, ua, auth: ok|missing|wrong, bytes, sha256, status, body?, duplicate?}，
// body 只记 JSON 请求体（消息正文、key、附件 id）；ua 区分扩展（URLSession / CFNetwork）与主 App 的壳（reqwest）。令牌不写进日志。
// 场景开关：POST /__stub/mode {messages?: 202|500|401, uploads?: 201|500|401, targets?: 200|401, threads?: 201|500}（缺省全部成功）；
// GET /__stub/state 返回当前开关与已投递的 key。
//
// 用法：node ios-share-stub.mjs <端口> <日志.jsonl> [静态目录]
import { createHash, randomBytes } from "node:crypto";
import { appendFileSync, readFileSync, statSync } from "node:fs";
import { createServer } from "node:http";
import { extname, join, normalize } from "node:path";

const [portArg, logPath, staticDir] = process.argv.slice(2);
if (!portArg || !logPath) {
	console.error("用法：node ios-share-stub.mjs <端口> <日志.jsonl> [静态目录]");
	process.exit(2);
}
const port = Number(portArg);
// 令牌固定（可用环境变量 STUB_TOKEN 换）：桩重启后，已配对的 App 与扩展仍拿钥匙串里的同一个令牌访问
const token = process.env.STUB_TOKEN ?? "odt_stub_x86sim_share_check";
const mode = { messages: 202, uploads: 201, targets: 200, threads: 201 };
const delivered = new Map();
let seq = 0;

const threadA = "T-0193a1b2-0000-7000-8000-00000000a001";
const threadB = "T-0193a1b2-0000-7000-8000-00000000b002";
const assistant = "T-0193a1b2-0000-7000-8000-00000000c003";
const space = "T-0193a1b2-0000-7000-8000-00000000d004";
const botMain = "T-0193a1b2-0000-7000-8000-00000000e005";

const targets = {
	targets: [
		{ kind: "assistant", threadId: assistant, title: "Fox", avatar: { kind: "assistant" }, pool: "library" },
		{ kind: "thread", threadId: threadA, title: "x86Sim 分享测试", avatar: { kind: "thread", icon: "★", color: "blue" }, pool: "attachments" },
		{ kind: "thread", threadId: threadB, title: "", avatar: { kind: "thread", color: "green" }, pool: "attachments" },
		{ kind: "bot", botId: "bot_writer", title: "Writer", avatar: { kind: "assistant" }, pool: "library" },
		{ kind: "space", spaceId: "spc_team", threadId: space, title: "Team", avatar: { kind: "thread", color: "purple" }, pool: "library" },
	],
	projects: [{ id: "prj_oryn", name: "Oryn" }],
	limits: { attachmentBytes: 1024 * 1024 * 1024, libraryBytes: 100 * 1024 * 1024, maxFiles: 20 },
};

const types = {
	".html": "text/html; charset=utf-8",
	".js": "text/javascript",
	".css": "text/css",
	".json": "application/json",
	".svg": "image/svg+xml",
	".png": "image/png",
	".woff2": "font/woff2",
	".webmanifest": "application/manifest+json",
};

function log(entry) {
	appendFileSync(logPath, `${JSON.stringify({ ts: Date.now(), seq: ++seq, ...entry })}\n`);
}

function authOf(req) {
	const h = req.headers.authorization;
	if (!h) return "missing";
	return h === `Bearer ${token}` ? "ok" : "wrong";
}

function send(res, status, body, headers = {}) {
	const data = body === undefined ? "" : JSON.stringify(body);
	res.writeHead(status, { "content-type": "application/json", ...headers });
	res.end(data);
	return status;
}

const err = (res, status, code) => send(res, status, { code, message: code });

/** 流式读完请求体：只留 JSON 请求体的原文，二进制只算大小与 sha256。 */
function readBody(req, keepText) {
	return new Promise((resolve, reject) => {
		const hash = createHash("sha256");
		const chunks = [];
		let bytes = 0;
		req.on("data", (c) => {
			bytes += c.length;
			hash.update(c);
			if (keepText) chunks.push(c);
		});
		req.on("end", () => resolve({ bytes, sha256: hash.digest("hex"), text: Buffer.concat(chunks).toString("utf8") }));
		req.on("error", reject);
	});
}

function serveStatic(res, path) {
	if (!staticDir) return err(res, 404, "not_found");
	const safe = normalize(decodeURIComponent(path)).replace(/^(\.\.[/\\])+/, "");
	let file = join(staticDir, safe);
	try {
		if (!statSync(file).isFile()) file = join(staticDir, "index.html");
	} catch {
		file = join(staticDir, "index.html");
	}
	res.writeHead(200, { "content-type": types[extname(file)] ?? "application/octet-stream" });
	res.end(readFileSync(file));
	return 200;
}

async function handle(req, res, url) {
	const path = url.pathname;
	const json = req.headers["content-type"]?.startsWith("application/json") ?? false;
	const body = await readBody(req, json);
	const entry = {
		method: req.method, path, query: url.search, ua: req.headers["user-agent"] ?? "",
		auth: authOf(req), bytes: body.bytes, sha256: body.sha256,
	};
	let parsed;
	if (json && body.text) {
		try {
			parsed = JSON.parse(body.text);
			entry.body = parsed;
		} catch {
			entry.body = "<invalid json>";
		}
	}
	const authed = entry.auth === "ok";
	const status = await route(req, res, url, path, parsed, authed, entry);
	log({ ...entry, status });
}

async function route(req, res, url, path, body, authed, entry) {
	const m = req.method;
	if (path === "/__stub/mode" && m === "POST") {
		Object.assign(mode, body ?? {});
		return send(res, 200, mode);
	}
	if (path === "/__stub/state") return send(res, 200, { mode, delivered: [...delivered.keys()] });
	if (path === "/healthz") return send(res, 200, { ok: true, version: "stub" });
	if (path === "/api/v1/devices/pair/start" && m === "POST") {
		return send(res, 200, {
			code: "STUB-0001",
			verifier: "stub-verifier",
			verifyUrl: `http://127.0.0.1:${port}/pair`,
			expiresAt: Date.now() + 600_000,
			interval: 1,
		});
	}
	if (path === "/api/v1/devices/pair/poll" && m === "POST") {
		return send(res, 200, { deviceToken: token, device: { id: "dev_stub" } });
	}
	if (path === "/auth/app") {
		const next = url.searchParams.get("next") ?? "/";
		res.writeHead(302, { location: next.startsWith("/") ? next : "/" });
		res.end();
		return 302;
	}
	if (!path.startsWith("/api/")) return serveStatic(res, path);
	if (!authed) return err(res, 401, "unauthorized");

	if (path === "/api/v1/auth/app-session" && m === "POST") return send(res, 200, { code: "oac_stub" });
	if (path === "/api/v1/intake/targets" && m === "GET") {
		return mode.targets === 200 ? send(res, 200, targets) : err(res, mode.targets, "unauthorized");
	}
	if (path === "/api/v1/attachments/limits") return send(res, 200, { maxBytes: targets.limits.attachmentBytes });
	if (path === "/api/v1/assistant/main") return send(res, 200, { thread: { id: assistant } });
	const bot = path.match(/^\/api\/v1\/bots\/([^/]+)\/main$/);
	if (bot) return bot[1] === "bot_writer" ? send(res, 200, { thread: { id: botMain } }) : err(res, 404, "not_found");
	if ((path === "/api/v1/attachments" || path === "/api/v1/assistant/files") && m === "POST") {
		if (mode.uploads !== 201) return err(res, mode.uploads, mode.uploads === 401 ? "unauthorized" : "internal");
		const name = url.searchParams.get("name");
		if (!name) return err(res, 400, "invalid_request");
		const lib = path.endsWith("/files");
		const id = `${lib ? "afl" : "att"}_${randomBytes(6).toString("hex")}`;
		entry.uploaded = id;
		return send(res, 201, {
			id, name, mime: "application/octet-stream", size: entry.bytes, sha256: entry.sha256, createdAt: Date.now(),
			...(lib ? { scope: "thread", source: "upload" } : {}),
		});
	}
	if (path === "/api/v1/threads" && m === "POST") {
		if (mode.threads !== 201) return err(res, mode.threads, "internal");
		if (!body?.prompt || body?.executor?.kind !== "new_orb") return err(res, 400, "invalid_request");
		const id = `T-0193a1b2-0000-7000-8000-${randomBytes(6).toString("hex")}`;
		return send(res, 201, { thread: { id, title: "", state: "provisioning" } });
	}
	const msg = path.match(/^\/api\/v1\/threads\/([^/]+)\/messages$/);
	if (msg && m === "POST") {
		if (mode.messages !== 202) return err(res, mode.messages, mode.messages === 401 ? "unauthorized" : "internal");
		const key = body?.key ?? "";
		if (typeof body?.message !== "string" || !body.message || !/^[A-Za-z0-9_-]{8,64}$/.test(key)) {
			return err(res, 400, "invalid_request");
		}
		if (body.message.startsWith("/")) return err(res, 400, "invalid_request");
		if (delivered.has(key)) entry.duplicate = true;
		else delivered.set(key, { threadId: msg[1], body });
		return send(res, 202, { threadId: msg[1], queued: true });
	}
	return err(res, 404, "not_found");
}

createServer((req, res) => {
	const url = new URL(req.url ?? "/", `http://127.0.0.1:${port}`);
	handle(req, res, url).catch((e) => {
		log({ method: req.method, path: url.pathname, error: String(e) });
		if (!res.headersSent) err(res, 500, "internal");
	});
}).listen(port, "127.0.0.1", () => {
	console.log(`ios-share-stub listening on http://127.0.0.1:${port}`);
});
