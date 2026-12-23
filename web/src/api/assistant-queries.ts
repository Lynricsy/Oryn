/**
 * 全局助手设置（M19）的查询与写入：联网总开关、关掉的 MCP 服务器，以及全局 `mcp.json` 里服务器对助手的可用性。
 * 写入成功后直接写回设置缓存，并让 MCP 列表与全部 Bot 的「能碰到什么」重新拉取（`enabled` 随禁用表变化）。
 * 各 Bot 的主线备忘、技能与电脑（M44）在 `bot-queries.ts`。
 * 一台服务器的使用范围（普通线程与按 Bot 的规则）：PUT 成功后写回该服务器的缓存，并让服务器列表（摘要）与
 * 全部 Bot 的「能碰到什么」重新拉取。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type Edit, resolveEdit } from "../lib/patch";
import { botKeys } from "./bot-queries";
import { api, type Schemas, unwrap } from "./client";

export type AssistantSettings = Schemas["AssistantSettings"];
export type AssistantSettingsPatch = Schemas["AssistantSettingsPatch"];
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

const fetchSettings = () => unwrap(api.GET("/api/v1/settings/assistant"));

export function useAssistantSettings(enabled = true) {
	return useQuery({
		queryKey: assistantKeys.settings,
		enabled,
		staleTime: 30_000,
		queryFn: fetchSettings,
	});
}

export function useAssistantMcpServers() {
	return useQuery({
		queryKey: assistantKeys.mcpServers,
		staleTime: 30_000,
		queryFn: () => unwrap(api.GET("/api/v1/assistant/mcp-servers")),
	});
}

const fetchMcpAccess = (name: string) =>
	unwrap(
		api.GET("/api/v1/assistant/mcp-servers/{name}/access", {
			params: { path: { name } },
		}),
	);

/** 一台 MCP 服务器的使用范围。 */
export function useMcpServerAccess(name: string) {
	return useQuery({
		queryKey: assistantKeys.mcpAccess(name),
		queryFn: () => fetchMcpAccess(name),
	});
}

/** 写入一台 MCP 服务器的使用范围：接口整体替换名单与规则，`body` 按提交前取到的最新值给出，没改过的照旧。 */
export function usePutMcpServerAccess() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async ({
			name,
			body,
		}: {
			name: string;
			body: (latest: McpServerAccess) => McpServerAccessInput;
		}) =>
			unwrap(
				api.PUT("/api/v1/assistant/mcp-servers/{name}/access", {
					params: { path: { name } },
					body: body(await fetchMcpAccess(name)),
				}),
			),
		onSuccess: (saved, { name }) => {
			qc.setQueryData(assistantKeys.mcpAccess(name), saved);
			void qc.invalidateQueries({ queryKey: assistantKeys.mcpServers });
			void qc.invalidateQueries({ queryKey: botKeys.reaches });
		},
	});
}

/** 只改传入的字段（PATCH，见 `lib/patch.ts`）。 */
export function usePatchAssistantSettings() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (edit: Edit<AssistantSettings, AssistantSettingsPatch>) =>
			unwrap(
				api.PATCH("/api/v1/settings/assistant", {
					body: await resolveEdit(edit, fetchSettings),
				}),
			),
		onSuccess: (saved) => {
			qc.setQueryData(assistantKeys.settings, saved);
			void qc.invalidateQueries({ queryKey: assistantKeys.mcpServers });
			void qc.invalidateQueries({ queryKey: botKeys.reaches });
		},
	});
}
