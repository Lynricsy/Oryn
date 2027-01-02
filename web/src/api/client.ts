/**
 * REST 客户端：openapi-fetch + 规格生成的类型。
 * - Cookie 会话；变更类请求自动带 `X-Oryn-CSRF: 1`。
 * - 401 时广播 `oryn:unauthorized`，由路由守卫跳转登录页。
 */
import createClient, { type Middleware } from "openapi-fetch";
import { noteServerDate } from "../lib/server-clock";
import type { components, paths } from "./schema";

export type Schemas = components["schemas"];
export type Thread = Schemas["Thread"];
export type ThreadState = Schemas["ThreadState"];
export type ThreadWorkState = Schemas["ThreadWorkState"];
export type Orb = Schemas["Orb"];
export type OrbState = Schemas["OrbState"];
export type Entry = Schemas["Entry"];
export type Project = Schemas["Project"];
export type Provider = Schemas["Provider"];
export type Device = Schemas["Device"];
export type SecretMeta = Schemas["SecretMeta"];
export type AgentConfigFile = Schemas["AgentConfigFile"];
export type AgentStatus = Schemas["AgentStatus"];
export type Me = Schemas["Me"];
export type ImageInput = Schemas["ImageContent"];
export type WsServerMessage = Schemas["WsServerMessage"];
export type WsClientMessage = Schemas["WsClientMessage"];
export type WsThreadSnapshot = Schemas["WsServerThreadSnapshot"];
export type WsEntries = Schemas["WsServerEntries"];
export type OmpFrameObject = Schemas["OmpFrame"];

export const UNAUTHORIZED_EVENT = "oryn:unauthorized";

/** 登录、初始化与恢复自己的 401 是「没通过」，不说明已有的会话失效了：不广播，免得清掉别的标签页的草稿。 */
const SIGN_IN_RE =
	/\/api\/v1\/auth\/(?:login\/|password\/login|recovery$|setup\/|password\/setup\/)/;

/** 服务端错误体 `{code, message}` 包装成的异常。 */
export class ApiError extends Error {
	readonly status: number;
	readonly code: string;
	/** 429 时 `Retry-After` 给出的秒数 */
	readonly retryAfter?: number;
	/** 原始错误体（带额外字段的错误，如 409 `ProfileInUseConflict` 的持有者） */
	readonly body?: unknown;
	constructor(
		status: number,
		code: string,
		message: string,
		retryAfter?: number,
		body?: unknown,
	) {
		super(message || code);
		this.name = "ApiError";
		this.status = status;
		this.code = code;
		this.retryAfter = retryAfter;
		this.body = body;
	}
}

export function isMutation(method: string): boolean {
	const m = method.toUpperCase();
	return m !== "GET" && m !== "HEAD" && m !== "OPTIONS";
}

const csrf: Middleware = {
	onRequest({ request }) {
		if (isMutation(request.method)) request.headers.set("X-Oryn-CSRF", "1");
		return request;
	},
	onResponse({ request, response }) {
		if (
			response.status === 401 &&
			typeof window !== "undefined" &&
			!SIGN_IN_RE.test(request.url)
		) {
			window.dispatchEvent(new Event(UNAUTHORIZED_EVENT));
		}
		return response;
	},
};

/** 默认 REST 读请求超时（防止 Mac 休眠 / NAT 静默断连后 WKWebView HTTP/2 半开连接让设置页与接口永久转圈）。 */
export const DEFAULT_GET_TIMEOUT_MS = 15_000;
/** 默认 REST 写请求超时（覆盖 repo/sync、orb swap、SSH/代理连通测试等较慢变更）。 */
export const DEFAULT_MUTATION_TIMEOUT_MS = 60_000;
/** WS 一次性票据请求超时（轻量本地签发，快速失败以便立即重连）。 */
export const WS_TICKET_TIMEOUT_MS = 8_000;
/** 与 `components/changes/git.ts` 的 `GIT_REQUEST_TIMEOUT_MS` 对齐，避免提前截断 git 请求自己的 30s 信号。 */
const GIT_TIMEOUT_MS = 30_000;
/** 服务端要跑很久才应答的写请求（主人记忆主题整理：Hindsight reflect 整体上限 300s；同步下载安装 1Password `op` CLI；
 * 核对、撤回、恢复一轮的文件改动，大仓库要逐个比对文件）。 */
const SLOW_MUTATION_TIMEOUT_MS = 360_000;
/** 导出（Chromium 样机 / PDF / Bot / 记忆导出）与大文件读取的宽松超时。 */
const LONG_READ_TIMEOUT_MS = 120_000;
/** 对话目录：服务端自己 20 秒到期并说明原因，网页要等得比它久。 */
const OUTLINE_TIMEOUT_MS = 25_000;
/** bodyless `rawFetch`（如设置里的 agent-config 文本文件）的默认超时。 */
const RAW_GET_TIMEOUT_MS = 30_000;

const WS_TICKET_RE = /\/api\/v1\/ws-ticket(?:$|\?)/;
const ORB_GIT_RE = /\/api\/v1\/orbs\/[^/]+\/git\//;
const LONG_READ_RE = /\/(?:export(?:$|\?)|exports\/|file(?:$|\?)|blobs\/)/;
const OUTLINE_RE = /\/api\/v1\/threads\/[^/]+\/outline(?:$|\?)/;
const SLOW_MUTATION_RE =
	/\/api\/v1\/(?:owner-memory\/curate|passwords\/onepassword\/install|orbs\/[^/]+\/git\/turn-undo(?:\/preview|\/restore)?)(?:$|\?)/;

function defaultTimeoutMs(method: string, url: string): number {
	if (WS_TICKET_RE.test(url)) return WS_TICKET_TIMEOUT_MS;
	if (ORB_GIT_RE.test(url))
		return SLOW_MUTATION_RE.test(url)
			? SLOW_MUTATION_TIMEOUT_MS
			: GIT_TIMEOUT_MS;
	if (OUTLINE_RE.test(url)) return OUTLINE_TIMEOUT_MS;
	if (!isMutation(method)) {
		return LONG_READ_RE.test(url)
			? LONG_READ_TIMEOUT_MS
			: DEFAULT_GET_TIMEOUT_MS;
	}
	return SLOW_MUTATION_RE.test(url)
		? SLOW_MUTATION_TIMEOUT_MS
		: DEFAULT_MUTATION_TIMEOUT_MS;
}

/**
 * 为底层 `fetch` 叠加可组合超时：同时尊重调用方自己的 `signal`（取消 / 卸载）与默认超时，
 * 超时时以标准 `TimeoutError`（`DOMException`）终止底层请求并释放半开连接。
 */
async function fetchWithTimeout(
	input: RequestInfo | URL,
	init: RequestInit | undefined,
	outerSignal: AbortSignal | null | undefined,
	timeoutMs: number,
): Promise<Response> {
	if (outerSignal?.aborted) {
		throw outerSignal.reason ?? new DOMException("Aborted", "AbortError");
	}
	const ac = new AbortController();
	const onOuterAbort = () => ac.abort(outerSignal?.reason);
	outerSignal?.addEventListener("abort", onOuterAbort, { once: true });
	let timedOut = false;
	const timer = setTimeout(() => {
		timedOut = true;
		ac.abort(new DOMException("Request timed out", "TimeoutError"));
	}, timeoutMs);
	try {
		return await globalThis.fetch(input, { ...init, signal: ac.signal });
	} catch (err) {
		if (timedOut) {
			throw new DOMException("Request timed out", "TimeoutError");
		}
		throw err;
	} finally {
		clearTimeout(timer);
		outerSignal?.removeEventListener("abort", onOuterAbort);
	}
}

// 每次调用时取 globalThis.fetch，便于 mock 模式与测试替换。
// baseUrl 用当前 origin 拼成绝对地址：浏览器里与相对路径等价，Node（测试）的 Request 不接受相对 URL。
export const api = createClient<paths>({
	baseUrl: globalThis.location?.origin ?? "",
	credentials: "same-origin",
	fetch: async (input: Request) => {
		const sentAt = Date.now();
		const res = await fetchWithTimeout(
			input,
			undefined,
			input.signal,
			defaultTimeoutMs(input.method, input.url),
		);
		// 只取写请求的：读请求可能命中 HTTP 缓存，`Date` 是旧的
		if (isMutation(input.method))
			noteServerDate(res.headers.get("Date"), sentAt, Date.now());
		return res;
	},
});
api.use(csrf);

interface FetchResult<T> {
	data?: T;
	error?: unknown;
	response: Response;
}

function toApiError(res: Response, error: unknown): ApiError {
	const status = res.status;
	const fallbackCode =
		status === 429
			? "rate_limited"
			: status === 401
				? "unauthorized"
				: "http_error";
	const ra = Number(res.headers.get("Retry-After"));
	const retryAfter = Number.isFinite(ra) && ra > 0 ? ra : undefined;
	if (error && typeof error === "object") {
		const code =
			"code" in error && typeof error.code === "string"
				? error.code
				: fallbackCode;
		const message =
			"message" in error && typeof error.message === "string"
				? error.message
				: `HTTP ${status}`;
		return new ApiError(status, code, message, retryAfter, error);
	}
	const message = typeof error === "string" && error ? error : `HTTP ${status}`;
	return new ApiError(status, fallbackCode, message, retryAfter);
}

/** 把 openapi-fetch 的 `{data, error}` 展开：失败抛 ApiError。 */
export async function unwrap<T>(p: Promise<FetchResult<T>>): Promise<T> {
	const { data, error, response } = await p;
	if (!response.ok || error !== undefined) throw toApiError(response, error);
	return data as T;
}

/** 不经 openapi-fetch 的原始请求（octet-stream 读写等）。 */
export async function rawFetch(
	path: string,
	init: RequestInit = {},
): Promise<Response> {
	const headers = new Headers(init.headers);
	const method = init.method ?? "GET";
	if (isMutation(method)) headers.set("X-Oryn-CSRF", "1");
	const reqInit: RequestInit = {
		credentials: "same-origin",
		...init,
		headers,
	};
	// 大文件上传（带 body）或二进制导出/blob 下载不强加短超时；普通只读读取（如设置里的配置文件）加上限防死等
	const res =
		!init.body && !isMutation(method) && !LONG_READ_RE.test(path)
			? await fetchWithTimeout(path, reqInit, init.signal, RAW_GET_TIMEOUT_MS)
			: await globalThis.fetch(path, reqInit);
	if (res.status === 401 && typeof window !== "undefined")
		window.dispatchEvent(new Event(UNAUTHORIZED_EVENT));
	if (!res.ok) {
		let body: unknown;
		try {
			body = await res.json();
		} catch {
			body = undefined;
		}
		throw toApiError(res, body);
	}
	return res;
}

/** agent-config 路径参数：`/` 编码为 `%2F`。 */
export function encodePathParam(path: string): string {
	return encodeURIComponent(path);
}

export function blobUrl(sha256: string): string {
	return `/api/v1/blobs/${sha256}`;
}

/** 控制面代取的网站图标（`getFavicon`）。 */
export function faviconUrl(host: string): string {
	return `/api/v1/favicon?host=${encodeURIComponent(host)}`;
}
