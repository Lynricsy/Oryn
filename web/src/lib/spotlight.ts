import { api, type Entry, type Schemas, unwrap } from "../api/client";
import { isRecord } from "../tool-render/util";
import { orbFileSource } from "./file-source";
import { localUrlPath } from "./local-url";
import { threadOrb } from "./thread-orb";

/** Core 把调用统计记在 custom 条目里，而把原文引用记在工具结果上。只在出现记录时分配索引。 */
export interface SpotlightRecord {
	file: string;
	seq?: number;
	shape?: { calls: number; failures: number; causes: string[] };
	find?: { ranked: boolean; candidates: number; read: number; failed: boolean };
}

export function indexSpotlight(
	index: Map<string, SpotlightRecord> | undefined,
	e: Entry,
	resultId?: string,
): Map<string, SpotlightRecord> | undefined {
	const p = e.payload;
	if (!isRecord(p)) return index;
	const record = (id: string) => {
		const old = index?.get(id);
		if (old?.file === e.file) return old;
		const item: SpotlightRecord = { file: e.file };
		index ??= new Map();
		index.set(id, item);
		return item;
	};
	if (
		resultId &&
		isRecord(p.message) &&
		isRecord(p.message.details) &&
		isRecord(p.message.details.spotlight)
	) {
		record(resultId).seq = e.seq;
	} else if (e.type === "custom" && isRecord(p.data)) {
		const data = p.data;
		if (typeof data.toolCallId !== "string") return index;
		const usage = data.spotlight;
		if (
			p.customType === "spotlight:shape" &&
			isRecord(usage) &&
			typeof usage.calls === "number" &&
			typeof usage.failures === "number"
		) {
			record(data.toolCallId).shape = {
				calls: usage.calls,
				failures: usage.failures,
				causes: isRecord(usage.failureCauses)
					? Object.keys(usage.failureCauses)
					: [],
			};
		} else if (
			p.customType === "spotlight:find" &&
			typeof data.candidates === "number" &&
			typeof data.read === "number"
		) {
			record(data.toolCallId).find = {
				ranked: data.ranker === "spotlight",
				candidates: data.candidates,
				read: data.read,
				failed: Boolean(data.spotlightError),
			};
		}
	}
	return index;
}

/** 已落库时按序号读取，停机时使用离线预览。在途结果尚无序号，普通 orb 可直接从对应会话读。 */
export async function readSpotlightText(
	threadId: string,
	seq: number | undefined,
	file: string | undefined,
	details: unknown,
	url: string,
	signal: AbortSignal,
): Promise<Schemas["SpotlightText"]> {
	const trace = isRecord(details) ? details.spotlight : undefined;
	const original = isRecord(trace) ? trace.original : undefined;
	if (
		!isRecord(original) ||
		!/^local:\/\/\d+\.log$/.test(url) ||
		(url !== original.url && url !== original.shapedUrl)
	)
		throw new Error("Invalid Spotlight reference");
	const orb = threadOrb(threadId);
	if (seq && !orb?.offline) {
		return unwrap(
			api.GET("/api/v1/threads/{id}/entries/{seq}/spotlight", {
				params: {
					path: { id: threadId, seq },
					query: { variant: url === original.url ? "original" : "shaped" },
				},
				signal,
			}),
		);
	}
	const path = localUrlPath(threadId, file, url);
	if (!orb || !path) throw new Error("Spotlight log unavailable");
	return orbFileSource(orb.orbId, threadId, { offline: orb.offline }).readText(
		path,
		4 << 20,
		signal,
	);
}
