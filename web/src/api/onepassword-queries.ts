/**
 * 1Password 代填登录的查询与写入：`op` CLI 状态、连接 / 更换账号、断开、安装或更新 `op`。
 * 写操作返回完整状态，按请求顺序写回缓存，避免较早发出的读请求覆盖新状态。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "./client";

export type OnePasswordStatus = Schemas["OnePasswordStatus"];
export type OnePasswordAccountInput = Schemas["OnePasswordAccountInput"];

const statusKey = ["onepassword", "status"] as const;

export function useOnePassword() {
	return useQuery({
		queryKey: statusKey,
		queryFn: ({ signal }) =>
			unwrap(api.GET("/api/v1/passwords/onepassword", { signal })),
		refetchOnWindowFocus: true,
	});
}

function useStatusMutation<T = void>(
	mutationFn: (body: T) => Promise<OnePasswordStatus>,
) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn,
		scope: { id: "onepassword" },
		onSuccess: async (status) => {
			await qc.cancelQueries({ queryKey: statusKey });
			qc.setQueryData(statusKey, status);
		},
	});
}

/** 连接或更换账号：控制面先用这些信息登录一次，成功才保存。 */
export function usePutOnePasswordAccount() {
	return useStatusMutation((body: OnePasswordAccountInput) =>
		unwrap(api.PUT("/api/v1/passwords/onepassword", { body })),
	);
}

export function useDeleteOnePasswordAccount() {
	return useStatusMutation(() =>
		unwrap(api.DELETE("/api/v1/passwords/onepassword")),
	);
}

/** 安装或更新 `op`：同步下载并校验，装完才应答。 */
export function useInstallOnePasswordCli() {
	return useStatusMutation(() =>
		unwrap(api.POST("/api/v1/passwords/onepassword/install")),
	);
}
