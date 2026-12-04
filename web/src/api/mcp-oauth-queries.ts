/**
 * MCP 授权（M42）的查询与写入：控制面统一做 OAuth 的 MCP 服务器列表、开始授权、断开、登记客户端。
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

/** 开始授权：返回授权服务器的授权地址（由调用方经 `openAuthorizeUrl` 打开）。 */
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

/** 登记客户端：`clientId` 空串 = 清除登记；`clientSecret` 省略且 `clientId` 未变 = 保留原值。 */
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
