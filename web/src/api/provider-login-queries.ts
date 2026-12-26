import {
	type QueryClient,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useRef } from "react";
import { aiDataConsentKey } from "./ai-consent-queries";
import { api, type Schemas, unwrap } from "./client";
import {
	invalidateModelCatalog,
	refreshModelCatalog,
} from "./model-catalog-queries";

const key = ["provider-logins"] as const;
const delayedRefresh = new WeakMap<QueryClient, number>();

/** `pollMs`：额度读数要跟着变的地方（统计页）定时重读；别处只在需要时读。 */
export function useProviderLogins(pollMs?: number) {
	const pollingUntil = useRef(0);
	return useQuery({
		queryKey: key,
		queryFn: ({ signal }) =>
			unwrap(api.GET("/api/v1/provider-logins", { signal, cache: "no-store" })),
		retry: false,
		refetchOnWindowFocus: true,
		// Core 在登录后异步更新模型。只在有账号、没有目录的短暂窗口轮询。
		refetchInterval: ({ state }) => {
			if (
				!state.data?.providers.some(
					(p) =>
						!p.models.length && p.accounts.some((account) => !account.disabled),
				)
			) {
				pollingUntil.current = 0;
				return pollMs ?? false;
			}
			const now = Date.now();
			if (!pollingUntil.current) pollingUntil.current = now + 30_000;
			return now < pollingUntil.current ? 3_000 : (pollMs ?? false);
		},
	});
}

export function useRefreshProviderLogins() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () => unwrap(api.POST("/api/v1/provider-logins/refresh")),
		onSuccess: async (data) => {
			await qc.cancelQueries({ queryKey: key });
			qc.setQueryData(key, data);
		},
	});
}

/** 写入后先让当前页面与接收方清单跟上；Core 网关重建后再强制重读一次中央目录。 */
export function providerCredentialsChanged(qc: QueryClient): void {
	void qc.invalidateQueries({ queryKey: key });
	void qc.invalidateQueries({ queryKey: aiDataConsentKey });
	void invalidateModelCatalog(qc);
	window.clearTimeout(delayedRefresh.get(qc));
	delayedRefresh.set(
		qc,
		window.setTimeout(() => {
			delayedRefresh.delete(qc);
			if (qc.getQueryState(key))
				void refreshModelCatalog(qc).catch(() => invalidateModelCatalog(qc));
		}, 12_000),
	);
}

export function useDeleteProviderAccount() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (path: { provider: string; id: number }) =>
			unwrap(
				api.DELETE("/api/v1/provider-logins/{provider}/accounts/{id}", {
					params: { path },
				}),
			),
		onSuccess: () => providerCredentialsChanged(qc),
	});
}

// 授权链接、回调、设备码和 API Key 都不放入 Query 或 Mutation 缓存。
export type LoginFlow = Schemas["ProviderLoginFlow"];
export const loginRequests = {
	begin: (provider: string) =>
		unwrap(api.POST("/api/v1/provider-logins/login", { body: { provider } })),
	poll: (id: string, signal: AbortSignal) =>
		unwrap(
			api.GET("/api/v1/provider-logins/login/{id}", {
				params: { path: { id } },
				cache: "no-store",
				signal,
			}),
		),
	submit: (id: string, code: string) =>
		unwrap(
			api.POST("/api/v1/provider-logins/login/{id}/code", {
				params: { path: { id } },
				body: { code },
			}),
		),
	cancel: (id: string) =>
		unwrap(
			api.DELETE("/api/v1/provider-logins/login/{id}", {
				params: { path: { id } },
			}),
		),
	saveKey: (apiKey: string) =>
		unwrap(
			api.POST("/api/v1/provider-logins/stencil/key", { body: { apiKey } }),
		),
};
