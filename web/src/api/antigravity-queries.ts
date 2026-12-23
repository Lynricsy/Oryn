/**
 * Antigravity 订阅模型供应商（M50）的查询与写入：状态、选项、安装 `agy`、登录（授权地址 + 授权码）、登出、刷新额度。
 * 写入都返回最新状态，直接写回缓存。启用、停用、登录、登出与模型名单变化会改变注入的 provider：
 * 让模型目录与 AI 数据同意（新接收方 `model:antigravity@antigravity.google`）重新读取。
 */
import {
	type QueryClient,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { aiDataConsentKey } from "./ai-consent-queries";
import { api, type Schemas, unwrap } from "./client";
import { invalidateModelCatalog } from "./model-catalog-queries";

export type AntigravityStatus = Schemas["AntigravityStatus"];
export type AntigravityAccountState = Schemas["AntigravityAccountState"];
export type AntigravityCloakRule = Schemas["AntigravityCloakRule"];
export type AntigravityPlacement = Schemas["AntigravityPlacement"];
export type AntigravitySettingsPatch = Schemas["AntigravitySettingsPatch"];
export type AntigravityLoginStart = Schemas["AntigravityLoginStart"];
export type AntigravityQuotaBucket = Schemas["AntigravityQuotaBucket"];

export const antigravityKeys = {
	all: ["antigravity"] as const,
	status: ["antigravity", "status"] as const,
};

/** 安装进行中时每秒刷新一次（进度在状态里）。 */
const INSTALL_POLL_MS = 1000;

export function useAntigravity() {
	return useQuery({
		queryKey: antigravityKeys.status,
		queryFn: () => unwrap(api.GET("/api/v1/antigravity")),
		staleTime: 10_000,
		refetchOnWindowFocus: true,
		refetchInterval: (q) =>
			q.state.data?.binary.install?.state === "running"
				? INSTALL_POLL_MS
				: false,
	});
}

/** 注入的 provider 可能变了：模型目录与 AI 数据同意重新读取。 */
export function invalidateAntigravityConsumers(qc: QueryClient) {
	return Promise.all([
		invalidateModelCatalog(qc),
		qc.invalidateQueries({ queryKey: aiDataConsentKey }),
	]);
}

/** 写入成功后的回写：返回的状态写回缓存；`affectsProvider` 为真时让目录与接收方清单重新读取。 */
function useWriteBack() {
	const qc = useQueryClient();
	return (status: AntigravityStatus, affectsProvider: boolean) => {
		qc.setQueryData(antigravityKeys.status, status);
		if (affectsProvider) void invalidateAntigravityConsumers(qc);
	};
}

/** 改选项；启用、停用或撤回风险确认会改变注入的 provider。 */
export function usePutAntigravitySettings() {
	const writeBack = useWriteBack();
	return useMutation({
		mutationFn: (body: AntigravitySettingsPatch) =>
			unwrap(api.PUT("/api/v1/antigravity/settings", { body })),
		onSuccess: (status, body) =>
			writeBack(
				status,
				body.enabled !== undefined || body.acknowledgeRisk !== undefined,
			),
	});
}

export function useInstallAntigravityBinary() {
	const writeBack = useWriteBack();
	return useMutation({
		mutationFn: () => unwrap(api.POST("/api/v1/antigravity/binary")),
		onSuccess: (status) => writeBack(status, false),
	});
}

/** 开始登录：返回 Google 授权地址；进行中的登录 id 也会出现在状态里。 */
export function useBeginAntigravityLogin() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () => unwrap(api.POST("/api/v1/antigravity/login")),
		onSuccess: () => qc.invalidateQueries({ queryKey: antigravityKeys.all }),
	});
}

/** 提交授权码：成功后账号与名单都变了。 */
export function useFinishAntigravityLogin() {
	const writeBack = useWriteBack();
	return useMutation({
		mutationFn: ({ id, code }: { id: string; code: string }) =>
			unwrap(
				api.POST("/api/v1/antigravity/login/{id}/code", {
					params: { path: { id } },
					body: { code },
				}),
			),
		onSuccess: (status) => writeBack(status, true),
	});
}

export function useCancelAntigravityLogin() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (id: string) =>
			unwrap(
				api.DELETE("/api/v1/antigravity/login/{id}", {
					params: { path: { id } },
				}),
			),
		onSettled: () => qc.invalidateQueries({ queryKey: antigravityKeys.all }),
	});
}

export function useSignOutAntigravity() {
	const writeBack = useWriteBack();
	return useMutation({
		mutationFn: () => unwrap(api.DELETE("/api/v1/antigravity/account")),
		onSuccess: (status) => writeBack(status, true),
	});
}

export function useRefreshAntigravityQuota() {
	const writeBack = useWriteBack();
	return useMutation({
		mutationFn: () => unwrap(api.POST("/api/v1/antigravity/quota/refresh")),
		onSuccess: (status) => writeBack(status, false),
	});
}
