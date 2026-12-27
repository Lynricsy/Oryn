import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "./client";

export type RelayQuota = Schemas["RelayQuota"];
export type RelayQuotaAccount = Schemas["RelayQuotaAccount"];
export type RelayQuotaReading = Schemas["RelayQuotaReading"];

const key = ["relay-quotas"] as const;

/** 反代的订阅额度。控制面在后台重读的时候隔两秒再问一次，读完为止。 */
export function useRelayQuotas(pollMs?: number) {
	return useQuery({
		queryKey: key,
		queryFn: ({ signal }) =>
			unwrap(api.GET("/api/v1/relay-quotas", { signal, cache: "no-store" })),
		retry: false,
		refetchOnWindowFocus: true,
		refetchInterval: ({ state }) =>
			state.data?.providers.some((p) => p.checking) ? 2_000 : (pollMs ?? false),
	});
}

export function useRefreshRelayQuotas() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () => unwrap(api.POST("/api/v1/relay-quotas/refresh")),
		onSuccess: async (data) => {
			await qc.cancelQueries({ queryKey: key });
			qc.setQueryData(key, data);
		},
	});
}

/** 要提交的内容由 `body` 现取，不作为 mutate 的参数，用完也不留缓存：里面有令牌。 */
export function useSaveRelayQuota(
	provider: string,
	body: () => Schemas["RelayQuotaUpdate"],
) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () =>
			unwrap(
				api.PUT("/api/v1/relay-quotas/{provider}", {
					params: { path: { provider } },
					body: body(),
				}),
			),
		gcTime: 0,
		onSuccess: () => qc.invalidateQueries({ queryKey: key }),
	});
}

/** 按还没保存的设置读一次；`body` 同上 */
export function useTryRelayQuota(
	provider: string,
	body: () => Schemas["RelayQuotaTry"],
) {
	return useMutation({
		mutationFn: () =>
			unwrap(
				api.POST("/api/v1/relay-quotas/{provider}/try", {
					params: { path: { provider } },
					body: body(),
				}),
			),
		gcTime: 0,
	});
}
