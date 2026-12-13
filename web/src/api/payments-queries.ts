import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "./client";

const statusKey = ["payments", "status"] as const;

export function usePayments() {
	return useQuery({
		queryKey: statusKey,
		queryFn: ({ signal }) => unwrap(api.GET("/api/v1/payments", { signal })),
		refetchOnWindowFocus: true,
		refetchInterval: ({ state: { data } }) => {
			if (!data) return false;
			const { alipay, link } = data;
			if (
				alipay.binary.install?.state === "running" ||
				link.binary.install?.state === "running"
			)
				return 1000;
			return link.login?.state === "pending" || link.server.state === "starting"
				? 3000
				: false;
		},
	});
}

/** 写操作返回完整状态：按请求顺序写回，避免较早发出的轮询覆盖新状态。 */
function useStatusMutation<T = void>(
	mutationFn: (body: T) => Promise<Schemas["PaymentsStatus"]>,
) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn,
		scope: { id: "payments" },
		onSuccess: async (status) => {
			await qc.cancelQueries({ queryKey: statusKey });
			qc.setQueryData(statusKey, status);
		},
	});
}

export function usePutPaymentsSettings() {
	return useStatusMutation((body: Schemas["PaymentsSettingsPatch"]) =>
		unwrap(api.PUT("/api/v1/payments/settings", { body })),
	);
}

export function useInstallAlipayCli() {
	return useStatusMutation(() =>
		unwrap(api.POST("/api/v1/payments/alipay/install")),
	);
}

export function useInstallLinkCli() {
	return useStatusMutation(() =>
		unwrap(api.POST("/api/v1/payments/link/install")),
	);
}

export function useBeginLinkLogin() {
	return useStatusMutation(() =>
		unwrap(api.POST("/api/v1/payments/link/login")),
	);
}

export function useCancelLinkLogin() {
	return useStatusMutation(() =>
		unwrap(api.DELETE("/api/v1/payments/link/login")),
	);
}

export function useSignOutLink() {
	return useStatusMutation(() =>
		unwrap(api.DELETE("/api/v1/payments/link/account")),
	);
}

/** 钱包回复只在当前页面展示，授权码和二维码不写回状态。 */
export function useAlipayWallet() {
	return useMutation({
		gcTime: 0,
		mutationFn: (body: Schemas["AlipayWalletRequest"]) =>
			unwrap(api.POST("/api/v1/payments/alipay/wallet", { body })),
	});
}
