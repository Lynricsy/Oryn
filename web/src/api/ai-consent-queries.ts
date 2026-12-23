/**
 * 会收到主人数据的第三方清单与助手联网的同意：`GET / PUT / DELETE /api/v1/settings/ai-data-consent`。
 *
 * 模型与记忆服务是主人自己配置的，服务端发往它们的请求不看同意；这里的清单只供展示。两份同意各管各的：
 * - 助手联网（`web:public`）：目标是任意公网网站，由服务端判定，记在服务器上；`required` 为真时各端都会问。
 * - iOS App 的 AI 数据共享同意（App Store 审核指南 5.1.2(i)）：App 首次使用前列出接收方并征得同意，只记在这台设备的
 *   localStorage 里（App 的页面源就是主人的服务器，换服务器会重新问），同意一次后不再问；服务端与其它客户端不受影响。
 *
 * 清单的刷新时机：窗口重新获得焦点时，以及模型配置、记忆、助手设置相关的查询刷新成功后。
 */
import {
	type QueryClient,
	type UseQueryResult,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useEffect } from "react";
import { host } from "../lib/host";
import { api, type Schemas, unwrap } from "./client";

export type AiDataConsent = Schemas["AiDataConsent"];
export type AiDataRecipient = Schemas["AiDataRecipient"];
export type AiDataPurpose = Schemas["AiDataPurpose"];

export const aiDataConsentKey = ["settings", "ai-data-consent"] as const;

/** 助手联网的接收方 id，唯一由服务端判定同意的一条。 */
export const WEB_RECIPIENT_ID = "web:public";

/** 刷新成功后可能改变接收方的查询（前缀匹配）：models.yml、模型目录、记忆与助手记忆设置、助手联网开关。 */
const SOURCE_KEYS: readonly (readonly string[])[] = [
	["agent-config", "files"],
	["agent-config", "text"],
	["model-catalog"],
	["memory", "settings"],
	["memory", "models"],
	["memory", "endpoints"],
	["owner-memory", "settings"],
	["settings", "assistant"],
];

/** 读取接收方清单与同意状态；窗口重新获得焦点时重新读取。 */
export function useAiDataConsent(): UseQueryResult<AiDataConsent> {
	return useQuery({
		queryKey: aiDataConsentKey,
		queryFn: () => unwrap(api.GET("/api/v1/settings/ai-data-consent")),
		staleTime: 60_000,
		refetchOnWindowFocus: true,
	});
}

/** 相关配置的查询刷新成功后让清单失效（AppShell 挂一次）。 */
export function useAiDataConsentInvalidation(): void {
	const qc = useQueryClient();
	useEffect(
		() =>
			qc.getQueryCache().subscribe((ev) => {
				if (
					ev.type !== "updated" ||
					ev.action.type !== "success" ||
					!SOURCE_KEYS.some((p) =>
						p.every((seg, i) => ev.query.queryKey[i] === seg),
					)
				)
					return;
				// 冷启动首次只读查询或同意状态已在途/刚新鲜返回时跳过重复失效，避免打开页面连发多次请求
				const consent = qc.getQueryCache().find({ queryKey: aiDataConsentKey });
				if (
					consent &&
					(consent.state.fetchStatus === "fetching" ||
						(ev.query.state.dataUpdateCount <= 1 &&
							Date.now() - consent.state.dataUpdatedAt < 10_000))
				)
					return;
				void qc.invalidateQueries({ queryKey: aiDataConsentKey });
			}),
		[qc],
	);
}

/** 服务器上记着的助手联网同意时间；没有同意为 null。 */
export function webConsentAt(data: AiDataConsent): number | null {
	return data.consentedRecipientIds.includes(WEB_RECIPIENT_ID)
		? data.consentedAt
		: null;
}

/** 同意助手联网。 */
export async function agreeWebAccess(qc: QueryClient): Promise<void> {
	await qc.cancelQueries({ queryKey: aiDataConsentKey });
	const saved = await unwrap(
		api.PUT("/api/v1/settings/ai-data-consent", {
			body: { recipientIds: [WEB_RECIPIENT_ID] },
		}),
	);
	qc.setQueryData(aiDataConsentKey, saved);
}

/** 清空服务器上的同意记录：助手不能再联网，询问随即出现。 */
export async function revokeServerConsent(qc: QueryClient): Promise<void> {
	await qc.cancelQueries({ queryKey: aiDataConsentKey });
	const saved = await unwrap(api.DELETE("/api/v1/settings/ai-data-consent"));
	qc.setQueryData(aiDataConsentKey, saved);
}

/** localStorage 键：这台设备的 iOS App 同意 AI 数据共享的时间（Unix 毫秒）。 */
export const IOS_CONSENT_STORAGE = "oryn.ios-ai-consent";
const iosConsentKey = ["host", "ios-ai-consent"] as const;

function readIosConsent(): number | null {
	try {
		return Number(localStorage.getItem(IOS_CONSENT_STORAGE)) || null;
	} catch {
		return null;
	}
}

/** 页面是否跑在 iOS App 里：只有它需要展示 App Store 审核要求的同意。 */
export function inIosApp(): boolean {
	return host.platform === "ios";
}

/** 这台设备的 iOS App 同意 AI 数据共享的时间；没有同意为 null。 */
export function useIosConsentAt(): number | null {
	return useQuery({
		queryKey: iosConsentKey,
		queryFn: readIosConsent,
		initialData: readIosConsent,
		staleTime: Number.POSITIVE_INFINITY,
	}).data;
}

/** 记下（null 为清除）这台设备的同意。 */
export function saveIosConsent(qc: QueryClient, at: number | null): void {
	try {
		if (at === null) localStorage.removeItem(IOS_CONSENT_STORAGE);
		else localStorage.setItem(IOS_CONSENT_STORAGE, String(at));
	} catch {
		// localStorage 不可用：只在本次会话生效
	}
	qc.setQueryData(iosConsentKey, at);
}

/**
 * 升级前同意过 AI 数据共享的时间；没有为 null。旧版本把模型与记忆的接收方 id 也记在服务器上，现在只写 `web:public`，
 * 所以记录里还有别的 id 就是主人早已同意过，iOS App 据此不再重复询问。
 */
export function earlierConsentAt(data: AiDataConsent): number | null {
	return data.consentedRecipientIds.some((id) => id !== WEB_RECIPIENT_ID)
		? data.consentedAt
		: null;
}
