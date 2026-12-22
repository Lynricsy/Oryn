import { ApiError, api, type Schemas, unwrap } from "../api/client";
import type { operations } from "../api/schema";
import { isRecord } from "../tool-render/util";
import { dispositionName } from "./artifacts/download";

type ExportQuery = operations["exportThread"]["parameters"]["query"];
export type ThreadExportOptions = Omit<
	ExportQuery,
	"ackToken" | "acknowledgeFindings"
> &
	(
		| { acknowledgeFindings?: false; ackToken?: never }
		| { acknowledgeFindings: true; ackToken: string }
	);
export type ThreadExportConflict = Schemas["ThreadExportConflict"];

/** 仅扫描命中可以在确认后重发；其余错误仍交给通用错误处理。 */
export function isThreadExportConflict(
	error: unknown,
): error is ApiError & { body: ThreadExportConflict } {
	if (!(error instanceof ApiError) || error.status !== 409) return false;
	const body = error.body;
	return (
		isRecord(body) &&
		body.code === "secrets_found" &&
		typeof body.scanToken === "string" &&
		body.scanToken !== "" &&
		typeof body.untilSeq === "number" &&
		typeof body.message === "string" &&
		isRecord(body.scan) &&
		Array.isArray(body.scan.findings) &&
		typeof body.scan.scanned === "number" &&
		typeof body.scan.truncated === "boolean"
	);
}

/** 下载当前活动分支；即便是 JSON 也保留附件原始字节。失败抛 ApiError。 */
export async function exportThread(
	threadId: string,
	options: ThreadExportOptions,
	signal?: AbortSignal,
): Promise<{ blob: Blob; filename: string }> {
	const res = await api.GET("/api/v1/threads/{id}/export", {
		params: { path: { id: threadId }, query: options },
		parseAs: "blob",
		signal,
	});
	// Content-Length 为 0 时 openapi-fetch 跳过解析，响应体仍可直接读取。
	const blob =
		(await unwrap(Promise.resolve(res))) ?? (await res.response.blob());
	const filename =
		dispositionName(res.response.headers.get("Content-Disposition")) ??
		`${threadId}.${options.format}`;
	return { blob, filename };
}
