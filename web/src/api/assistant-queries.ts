/**
 * 全局助手设置（M19）的查询与写入：联网总开关、关掉的 MCP 服务器，以及全局 `mcp.json` 里服务器对助手的可用性。
 * 写入成功后直接写回设置缓存，并让 MCP 列表与全部 Bot 的「能碰到什么」重新拉取（`enabled` 随禁用表变化）。
 * 各 Bot 的主线备忘、技能与电脑（M44）在 `bot-queries.ts`。
 * 一台服务器的使用范围（普通线程与按 Bot 的规则）：PUT 成功后写回该服务器的缓存，并让服务器列表（摘要）与
 * 全部 Bot 的「能碰到什么」重新拉取。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { botKeys } from "./bot-queries";
import { api, type Schemas, unwrap } from "./client";

export type AssistantSettings = Schemas["AssistantSettings"];
export type AssistantMcpServer = Schemas["AssistantMcpServer"];
export type McpServerAccess = Schemas["McpServerAccess"];
export type McpServerAccessInput = Schemas["McpServerAccessInput"];
export type McpToolAccess = Schemas["McpToolAccess"];

export const assistantKeys = {
	settings: ["settings", "assistant"] as const,
	mcpServers: ["assistant", "mcp-servers"] as const,
	/** 不在 `mcpServers` 之下：改助手设置时列表要重拉，开着的使用范围对话框不该跟着重来 */
	mcpAccess: (name: string) => ["assistant", "mcp-access", name] as const,
};

export function useAssistantSettings(enabled = true) {
	return useQuery({
		queryKey: assistantKeys.settings,
		enabled,
		staleTime: 30_000,
		queryFn: () => unwrap(api.GET("/api/v1/settings/assistant")),
	});
}

export function useAssistantMcpServers() {
	return useQuery({
		queryKey: assistantKeys.mcpServers,
		staleTime: 30_000,
		queryFn: () => unwrap(api.GET("/api/v1/assistant/mcp-servers")),
	});
}

/** 一台 MCP 服务器的使用范围。 */
export function useMcpServerAccess(name: string) {
	return useQuery({
		queryKey: assistantKeys.mcpAccess(name),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/assistant/mcp-servers/{name}/access", {
					params: { path: { name } },
				}),
			),
	});
}

/** 写入一台 MCP 服务器的使用范围（工具规则整体替换）。 */
export function usePutMcpServerAccess() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: ({
			name,
			body,
		}: {
			name: string;
			body: McpServerAccessInput;
		}) =>
			unwrap(
				api.PUT("/api/v1/assistant/mcp-servers/{name}/access", {
					params: { path: { name } },
					body,
				}),
			),
		onSuccess: (saved, { name }) => {
			qc.setQueryData(assistantKeys.mcpAccess(name), saved);
			void qc.invalidateQueries({ queryKey: assistantKeys.mcpServers });
			void qc.invalidateQueries({ queryKey: botKeys.reaches });
		},
	});
}

/** 整体写入设置（PUT 是全量替换，调用方在当前值上改一处再提交）。 */
export function usePutAssistantSettings() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (body: AssistantSettings) =>
			unwrap(api.PUT("/api/v1/settings/assistant", { body })),
		onSuccess: (saved) => {
			qc.setQueryData(assistantKeys.settings, saved);
			void qc.invalidateQueries({ queryKey: assistantKeys.mcpServers });
			void qc.invalidateQueries({ queryKey: botKeys.reaches });
		},
	});
}
