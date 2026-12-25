/**
 * 公开分享与文件发布的 REST 读写（M5 计划 5.3）。键都在 `["shares", …]` 下：任一变更后整组失效，
 * 线程对话框、附件对话框与设置页总览一起刷新。附件列表（`["attachments", threadId]`）带 `publicUrl`，发布 / 撤回后同样失效。
 */
import {
	type QueryClient,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "./client";

export type ShareMode = Schemas["ShareMode"];
export type ThreadShare = Schemas["ThreadShare"];
export type ShareProtectionItem = Schemas["ShareProtectionItem"];
export type ShareScan = Schemas["ShareScan"];
export type ShareFinding = Schemas["ShareFinding"];
export type PublishedFile = Schemas["PublishedFile"];
export type PublicShare = Schemas["PublicShare"];

export const shareQk = {
	all: ["shares"] as const,
	thread: (threadId: string) => ["shares", "thread", threadId] as const,
	overview: ["shares", "overview"] as const,
	protection: (id: string) => ["shares", "protection", id] as const,
};

/**
 * 新建分享或改已有分享的结果：成功，或选了按原文公开、有密钥还没给主人看过（409 `secrets_found`）。
 * 看过清单后带 `ackToken` 重发；期间又出现新的密钥时再回一次，只列新增的。
 */
export type ShareResult =
	| { kind: "done"; share: ThreadShare }
	| { kind: "findings"; scan: ShareScan; ackToken?: string };

async function shareResult(res: {
	data?: ThreadShare;
	error?: unknown;
	response: Response;
}): Promise<ShareResult> {
	const err = res.error as Partial<Schemas["ShareScanConflict"]> | undefined;
	if (res.response.status === 409 && err?.code === "secrets_found" && err.scan)
		return { kind: "findings", scan: err.scan, ackToken: err.ackToken };
	return { kind: "done", share: await unwrap(Promise.resolve(res)) };
}

function invalidateShares(qc: QueryClient, attachments = false) {
	void qc.invalidateQueries({ queryKey: shareQk.all });
	if (attachments) void qc.invalidateQueries({ queryKey: ["attachments"] });
}

export function useThreadShares(threadId: string) {
	return useQuery({
		queryKey: shareQk.thread(threadId),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/threads/{id}/shares", {
					params: { path: { id: threadId } },
				}),
			),
	});
}

export function useCreateShare(threadId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async ({
			mode,
			reveal = false,
			ackToken,
		}: {
			mode: ShareMode;
			reveal?: boolean;
			ackToken?: string;
		}) =>
			shareResult(
				await api.POST("/api/v1/threads/{id}/shares", {
					params: { path: { id: threadId } },
					body: { mode, reveal, ackToken },
				}),
			),
		onSuccess: (r) => {
			if (r.kind === "done") invalidateShares(qc);
		},
	});
}

/** 让已有的分享按原文公开看过清单的密钥（升级后先遮住了的旧分享用），链接不变。 */
export function useRevealShare(id: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (ackToken?: string) =>
			shareResult(
				await api.POST("/api/v1/shares/{id}/reveal", {
					params: { path: { id } },
					body: { ackToken },
				}),
			),
		onSuccess: (r) => {
			if (r.kind === "done") invalidateShares(qc);
		},
	});
}

/** 改回遮住全部密钥；开着的分享页随即重新加载。 */
export function useRemaskShare(id: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () =>
			unwrap(
				api.DELETE("/api/v1/shares/{id}/reveal", { params: { path: { id } } }),
			),
		onSuccess: () => invalidateShares(qc),
	});
}

export function useRevokeShare() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (id: string) => {
			await unwrap(
				api.DELETE("/api/v1/shares/{id}", { params: { path: { id } } }),
			);
		},
		onSuccess: () => invalidateShares(qc),
	});
}

/** 逐项列出一个分享里被遮住的密钥（服务端重新检查全部内容，展开时才取）。 */
export function useShareProtection(id: string, enabled: boolean) {
	return useQuery({
		queryKey: shareQk.protection(id),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/shares/{id}/protection", {
					params: { path: { id } },
				}),
			),
		enabled,
	});
}

export function useShareOverview() {
	return useQuery({
		queryKey: shareQk.overview,
		queryFn: () => unwrap(api.GET("/api/v1/shares")),
	});
}

/** 发布附件（幂等：已发布则返回现有的那条）。 */
export function usePublishAttachment() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (attachmentId: string) =>
			unwrap(
				api.POST("/api/v1/attachments/{id}/publish", {
					params: { path: { id: attachmentId } },
				}),
			),
		onSuccess: () => invalidateShares(qc, true),
	});
}

/** 把 orb 里的文件复制成附件并发布：发布的是此刻的副本，之后 orb 里的修改不影响它。 */
export function usePublishOrbFile(orbId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: ({ path, threadId }: { path: string; threadId: string }) =>
			unwrap(
				api.POST("/api/v1/orbs/{id}/fs/publish", {
					params: { path: { id: orbId } },
					body: { path, threadId },
				}),
			),
		onSuccess: () => invalidateShares(qc, true),
	});
}

export function useRevokePublishedFile() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (id: string) => {
			await unwrap(
				api.DELETE("/api/v1/published-files/{id}", {
					params: { path: { id } },
				}),
			);
		},
		onSuccess: () => invalidateShares(qc, true),
	});
}
