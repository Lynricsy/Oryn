/**
 * 对话密钥（`@s:<id>`，见 `local://paste-design.md` 第 4 节）的查询与删除。设置页（全局 / 项目）与 `@` 菜单的 Secrets 作用域共用：
 * 列表键是 `["chat-secrets", projectId ?? ""]`，数据原样是 `ChatSecretList`；写入方让 `chatSecretKeys.all` 前缀失效，
 * 所有作用域的列表一起刷新。没有 WS 推送。
 */
import { useQuery } from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "./client";

export type ChatSecret = Schemas["ChatSecret"];
export type ChatSecretList = Schemas["ChatSecretList"];

export const chatSecretKeys = {
	all: ["chat-secrets"] as const,
	list: (projectId?: string) => ["chat-secrets", projectId ?? ""] as const,
};

/** 命名密钥：全局的，给了 `projectId` 时加上该项目的（按更新时间降序）。 */
export function useChatSecrets(projectId?: string) {
	return useQuery({
		queryKey: chatSecretKeys.list(projectId),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/chat-secrets", {
					params: { query: projectId ? { projectId } : {} },
				}),
			),
	});
}

export async function deleteChatSecret(secret: ChatSecret): Promise<void> {
	await unwrap(
		api.DELETE("/api/v1/chat-secrets/{id}", {
			params: {
				path: { id: secret.id },
				query:
					secret.scope === "project" && secret.projectId
						? { scope: "project", projectId: secret.projectId }
						: { scope: secret.scope },
			},
		}),
	);
}
