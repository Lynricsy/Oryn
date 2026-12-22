/**
 * 消息附件（M3 计划 5.4）：上传到控制面（`POST attachments`，原始字节，单文件上限由 orynd.yaml 的
 * `attachments.max_mb` 配置，经 `GET attachments/limits` 取得），发消息时以 `orynAttachments` 携带 id，
 * 控制面投递进 orb 后在消息末尾追加 `<oryn-attachments>` 块。
 * 全局助手对话（M13）没有 orb：文件传进助手文件库（`POST assistant/files`，单文件 ≤100MiB），发消息时以 `orynFiles` 携带库文件 id。
 */
import { api, rawFetch, type Schemas, unwrap } from "../api/client";
import { xhrUpload } from "./file-source";

export type Attachment = Schemas["Attachment"];
export type AssistantFile = Schemas["AssistantFile"];

/** 助手文件库的单文件上限（与服务端 `library.MaxBytes` 一致，超限 413 too_large）。 */
export const MAX_LIBRARY_FILE_BYTES = 100 * 1024 * 1024;
/** 每条消息最多可带的附件数。 */
export const MAX_ATTACHMENTS_PER_MESSAGE = 20;

/** 已取到的单个附件上限；null = 尚未取到或取失败。 */
let maxBytes: number | null = null;
let loading = false;

/** 取单个附件上限（`GET attachments/limits`，取到后不再请求；失败时下次重试）。输入区挂上时预取。 */
export function loadAttachmentLimits(): void {
	if (maxBytes !== null || loading) return;
	loading = true;
	void unwrap(api.GET("/api/v1/attachments/limits"))
		.then(
			(r) => {
				maxBytes = r.maxBytes;
			},
			() => undefined,
		)
		.finally(() => {
			loading = false;
		});
}

/** 服务端等 agent 就绪的上限（threads `Config.CallTimeout`）。 */
const SERVER_READY_WAIT_MS = 2 * 60_000;
/** 服务端附件投递的时限：基数 + 每 MiB 1 秒（与 internal/attachments 的 deliverBase / deliverMinRate 一致）。 */
const SERVER_DELIVER_BASE_MS = 30 * 60_000;
const SERVER_DELIVER_MS_PER_MIB = 1000;
/** 附件入队后 agent 应答的余量（同 realtime 命令的默认时限）。 */
const REPLY_MARGIN_MS = 120_000;

/**
 * 带线程附件的消息命令的应答时限（毫秒）。服务端先等 agent 就绪、再把附件投递进 orb，之后命令才入队、agent 才应答，
 * 大附件在慢链路上远超 realtime 的默认 120 秒。时限覆盖服务端的全部上限：投递真失败时由服务端的失败应答结束，
 * 客户端不会先于服务端报超时（随后命令却送达）。
 */
export function attachmentSendTimeoutMs(totalBytes: number): number {
	return (
		SERVER_READY_WAIT_MS +
		SERVER_DELIVER_BASE_MS +
		Math.ceil(totalBytes / (1024 * 1024)) * SERVER_DELIVER_MS_PER_MIB +
		REPLY_MARGIN_MS
	);
}

/** 已取到的单个附件上限；null 时客户端不预检，由服务端校验（超限 413 too_large）。 */
export function attachmentMaxBytes(): number | null {
	return maxBytes;
}

export interface UploadOptions {
	/** 直接绑定到该线程（线程输入区）；缺省 = 暂不绑定（新建线程框，随 `POST threads` 绑定）。 */
	threadId?: string;
	/** 输入框草稿里这个条目的 key：服务端据此知道这份内容是不是已经不可发送（T28）。 */
	itemKey?: string;
	onProgress?(sent: number, total: number): void;
	signal?: AbortSignal;
}

/** POST 原始字节；mock 模式只拦截 fetch（XHR 不经过假服务端），改用 fetch，进度只在完成时报告。 */
function postBytes<T>(
	url: string,
	file: File,
	{ onProgress, signal }: UploadOptions,
): Promise<T> {
	if (import.meta.env.VITE_MOCK === "1")
		return rawFetch(url, { method: "POST", body: file, signal }).then(
			async (res) => {
				onProgress?.(file.size, file.size);
				return (await res.json()) as T;
			},
		);
	return xhrUpload<T>({
		method: "POST",
		url,
		body: file,
		headers: {},
		signal,
		onProgress,
	});
}

function uploadQuery(file: File, { threadId, itemKey }: UploadOptions): string {
	const q = new URLSearchParams({ name: file.name || "file" });
	if (threadId) q.set("threadId", threadId);
	if (itemKey) q.set("itemKey", itemKey);
	return q.toString();
}

export function uploadAttachment(
	file: File,
	opts: UploadOptions = {},
): Promise<Attachment> {
	return postBytes<Attachment>(
		`/api/v1/attachments?${uploadQuery(file, opts)}`,
		file,
		opts,
	);
}

/**
 * 上传到全局助手文件库（`afl_…`）。`threadId` 是所属助手对话；缺省 = 首屏新建助手对话时随
 * `createAssistantConversation` 的 `files` 绑定。24h 内没随消息发出的上传由服务端回收。
 */
export function uploadAssistantFile(
	file: File,
	opts: UploadOptions = {},
): Promise<AssistantFile> {
	return postBytes<AssistantFile>(
		`/api/v1/assistant/files?${uploadQuery(file, opts)}`,
		file,
		opts,
	);
}

export async function deleteAssistantFile(id: string): Promise<void> {
	await unwrap(
		api.DELETE("/api/v1/assistant/files/{id}", { params: { path: { id } } }),
	);
}

/** 附件内容地址；`inline` 只对安全的栅格图片生效（服务端判定），其余一律以附件下载。 */
export function attachmentContentUrl(id: string, inline = false): string {
	const base = `/api/v1/attachments/${encodeURIComponent(id)}/content`;
	return inline ? `${base}?inline=true` : base;
}

/** 图片地址指向附件或文件库文件时取出它的 id（标注副本据此登记来源）；别的地址返回 undefined。 */
export function fileIdOfSrc(src: string): string | undefined {
	return /\/api\/v1\/(?:attachments|assistant\/files)\/((?:att|afl)_[0-9A-Z]+)\/content(?:\?|$)/.exec(
		src,
	)?.[1];
}

export async function listThreadAttachments(
	threadId: string,
): Promise<Attachment[]> {
	const res = await unwrap(
		api.GET("/api/v1/threads/{id}/attachments", {
			params: { path: { id: threadId } },
		}),
	);
	return res.attachments;
}

export async function deleteAttachment(id: string): Promise<void> {
	await unwrap(
		api.DELETE("/api/v1/attachments/{id}", { params: { path: { id } } }),
	);
}

/** 用户消息里解析出的附件（来自控制面追加的附件块）。 */
export interface MessageAttachment {
	/** `att_…`；路径不符合约定时为 null（只显示名称）。 */
	id: string | null;
	/** 助手文件库的 `afl_…`（全局助手对话以 `orynFiles` 发送的文件，路径同 `library.SandboxPath`）；不是文件库文件时缺省。 */
	fileId?: string;
	name: string;
	path: string;
	mime: string;
	size: number;
}

const BLOCK_RE =
	/(?:\n\n)?<oryn-attachments>\n([\s\S]*?)<\/oryn-attachments>\s*$/;
const LINE_RE = /^- (.+) \(([^,()]+), (\d+) bytes\)$/;
const ID_RE = /\/(att_[0-9A-Z]{26})\/[^/]+$/;
const FILE_ID_RE = /\/(afl_[0-9A-Z]{26})\/[^/]+$/;

/**
 * 把用户消息末尾的 `<oryn-attachments>…</oryn-attachments>` 块拆出来：返回去掉该块的正文与附件列表；
 * 没有附件块时原样返回正文。
 */
export function parseAttachmentBlock(text: string): {
	text: string;
	attachments: MessageAttachment[];
} {
	const m = BLOCK_RE.exec(text);
	if (!m) return { text, attachments: [] };
	const attachments: MessageAttachment[] = [];
	for (const line of (m[1] ?? "").split("\n")) {
		const l = LINE_RE.exec(line);
		if (!l) continue;
		const path = l[1] ?? "";
		const fileId = FILE_ID_RE.exec(path)?.[1];
		attachments.push({
			id: ID_RE.exec(path)?.[1] ?? null,
			...(fileId ? { fileId } : {}),
			name: path.slice(path.lastIndexOf("/") + 1),
			path,
			mime: l[2] ?? "",
			size: Number(l[3]),
		});
	}
	return { text: text.slice(0, m.index), attachments };
}
