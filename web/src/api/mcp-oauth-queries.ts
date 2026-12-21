/**
 * MCP 授权（M43）的查询与写入：控制面统一做 OAuth 的 MCP 服务器列表、开始授权、粘贴回调链接完成手动授权、
 * 断开、登记客户端（含回调方式）。
 * 变更成功后让 `mcpOAuthKeys.all` 与全局助手的 MCP 列表（显示授权状态）失效；
 * 授权在另一个标签页 / 系统浏览器里完成，回到本页时靠窗口重新聚焦时的重新请求拿到新状态。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { assistantKeys } from "./assistant-queries";
import { api, type Schemas, unwrap } from "./client";

export type McpOAuthServer = Schemas["McpOAuthServer"];
export type McpOAuthStatus = Schemas["McpOAuthStatus"];
export type McpOAuthClient = Schemas["McpOAuthClient"];
export type McpOAuthClientInput = Schemas["McpOAuthClientInput"];
export type McpServerRef = Schemas["McpServerRef"];
export type McpOAuthAuthorizeResult = Schemas["McpOAuthAuthorizeResult"];
export type McpOAuthCallback = Schemas["McpOAuthCallback"];
export type McpOAuthCallbackMode = Schemas["McpOAuthCallbackMode"];

export const mcpOAuthKeys = {
	all: ["mcp-oauth"] as const,
	list: ["mcp-oauth", "list"] as const,
};

export function useMcpOAuthServers() {
	return useQuery({
		queryKey: mcpOAuthKeys.list,
		queryFn: () => unwrap(api.GET("/api/v1/mcp/oauth")),
		staleTime: 10_000,
		refetchOnWindowFocus: true,
	});
}

function useInvalidateMcpOAuth() {
	const qc = useQueryClient();
	return () =>
		Promise.all([
			qc.invalidateQueries({ queryKey: mcpOAuthKeys.all }),
			qc.invalidateQueries({ queryKey: assistantKeys.mcpServers }),
		]);
}

/**
 * 开始授权：返回授权服务器的授权地址（由调用方经 `openAuthorizeUrl` 打开）。
 * `manual` 为真时这次用 loopback 回调：主人同意后要把浏览器地址栏的链接经 `useFinishMcpOAuthManual` 粘贴回来。
 */
export function useAuthorizeMcpOAuthServer() {
	const invalidate = useInvalidateMcpOAuth();
	return useMutation({
		mutationFn: (key: string) =>
			unwrap(
				api.POST("/api/v1/mcp/oauth/{key}/authorize", {
					params: { path: { key } },
				}),
			),
		onSuccess: () => invalidate(),
	});
}

/**
 * 手动回调：把授权后浏览器地址栏里的完整链接交给控制面兑换令牌，返回更新后的服务器。
 * 400 `callback_invalid` / `issuer_mismatch` / `access_denied` 不消费 state，可改正后重贴；`state_invalid` 须重新授权。
 */
export function useFinishMcpOAuthManual() {
	const invalidate = useInvalidateMcpOAuth();
	return useMutation({
		mutationFn: ({ key, callbackUrl }: { key: string; callbackUrl: string }) =>
			unwrap(
				api.POST("/api/v1/mcp/oauth/{key}/callback", {
					params: { path: { key } },
					body: { callbackUrl },
				}),
			),
		onSuccess: () => invalidate(),
	});
}

/** 断开：删除令牌（授权服务器声明了吊销端点时控制面先尽力吊销）。 */
export function useDisconnectMcpOAuthServer() {
	const invalidate = useInvalidateMcpOAuth();
	return useMutation({
		mutationFn: (key: string) =>
			unwrap(
				api.DELETE("/api/v1/mcp/oauth/{key}", { params: { path: { key } } }),
			),
		onSuccess: () => invalidate(),
	});
}

/**
 * 登记客户端：`clientId` 空串 = 清除登记（对非主人登记的客户端是空操作）；`clientSecret` 省略且 `clientId` 未变 = 保留原值；
 * `callbackMode` 省略 = 回调方式不变。
 */
export function usePutMcpOAuthClient() {
	const invalidate = useInvalidateMcpOAuth();
	return useMutation({
		mutationFn: ({ key, body }: { key: string; body: McpOAuthClientInput }) =>
			unwrap(
				api.PUT("/api/v1/mcp/oauth/{key}/client", {
					params: { path: { key } },
					body,
				}),
			),
		onSuccess: () => invalidate(),
	});
}

/**
 * 打开授权地址：网页里开新标签页；桌面壳与移动壳接管了 `window.open`，交给系统浏览器（`lib/host.ts`）。
 * 授权完成后回调落在 `<public_url>/settings/mcp`，原页面不跳走（助手对话里的授权卡片还要作答）。
 */
export function openAuthorizeUrl(url: string): void {
	window.open(url, "_blank", "noopener");
}
