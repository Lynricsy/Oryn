/**
 * 项目关联（M53）的查询与写入。键挂在 `["projects", id]` 下，项目查询失效时一并失效。
 * 一条关联的变化影响两端（对方的「关联了本项目的项目」、`reverse` 建的反向关联），写入成功后让两端的查询都失效。
 * 别处（助手、另一个标签页）的变化经 WS `project_links.changed`（两端项目各一条）推送，
 * `useRealtimeProjectLinksSync` 据此让该项目的关联查询失效；WS 每次重新连上时让全部项目的关联查询失效。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useEffect } from "react";
import { describeError } from "../components/ui/primitives";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { ApiError, api, type Schemas, unwrap } from "./client";
import { invalidateRealtime } from "./realtime-sync";

export type ProjectLink = Schemas["ProjectLink"];
export type ProjectLinkRef = Schemas["ProjectLinkRef"];
export type PutProjectLinkRequest = Schemas["PutProjectLinkRequest"];

/** 每个项目最多关联的项目数（同服务端 `links.MaxPerProject`）。 */
export const MAX_PROJECT_LINKS = 8;

export const projectLinkKeys = {
	list: (projectId: string) => ["projects", projectId, "links"] as const,
};

/** 项目的关联；`enabled` 为假时不查询（首屏只在新 orb 的工作线程选了项目时才读）。 */
export function useProjectLinks(projectId: string, enabled = true) {
	return useQuery({
		queryKey: projectLinkKeys.list(projectId),
		staleTime: 30_000,
		enabled: enabled && projectId !== "",
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/links", {
					params: { path: { id: projectId } },
				}),
			),
	});
}

/**
 * 关联查询与服务端对账：收到 `project_links.changed` 时让该项目的关联查询失效；WS（重新）连上时（null）
 * 让各项目的关联查询失效。在调 `realtime.connect()` 的应用壳里调用一次。
 */
export function useRealtimeProjectLinksSync(
	client: Pick<RealtimeClient, "onProjectLinksChanged"> = realtime,
): void {
	const qc = useQueryClient();
	useEffect(
		() =>
			client.onProjectLinksChanged((projectId) => {
				invalidateRealtime(
					qc,
					client,
					projectId
						? { queryKey: projectLinkKeys.list(projectId) }
						: {
								predicate: (q) =>
									q.queryKey[0] === "projects" && q.queryKey[2] === "links",
							},
				);
			}),
		[client, qc],
	);
}

interface LinkTarget {
	projectId: string;
	linkedProjectId: string;
}

/** 两端的关联查询都失效（反向关联、对方的「关联了本项目的项目」随之更新）。 */
function useInvalidateBoth(): (v: LinkTarget) => Promise<unknown> {
	const qc = useQueryClient();
	return (v) =>
		Promise.all([
			qc.invalidateQueries({ queryKey: projectLinkKeys.list(v.projectId) }),
			qc.invalidateQueries({
				queryKey: projectLinkKeys.list(v.linkedProjectId),
			}),
		]);
}

/** 新建或修改一条关联；错误由调用方就地显示（`linkErrorText`）。应答先写回列表：之后的重取失败也不会退回旧值。 */
export function usePutProjectLink() {
	const qc = useQueryClient();
	const invalidate = useInvalidateBoth();
	return useMutation({
		mutationFn: (v: LinkTarget & { body: PutProjectLinkRequest }) =>
			unwrap(
				api.PUT("/api/v1/projects/{id}/links/{linkedProjectId}", {
					params: {
						path: { id: v.projectId, linkedProjectId: v.linkedProjectId },
					},
					body: v.body,
				}),
			),
		onSuccess: (saved, v) => {
			qc.setQueryData<Schemas["ProjectLinkList"]>(
				projectLinkKeys.list(v.projectId),
				(now) =>
					now && {
						...now,
						links: now.links.map((l) =>
							l.linkedProjectId === saved.linkedProjectId ? saved : l,
						),
					},
			);
			return invalidate(v);
		},
	});
}

/** 删掉一个方向的关联（对方项目里的不动）。 */
export function useDeleteProjectLink() {
	const invalidate = useInvalidateBoth();
	return useMutation({
		mutationFn: (v: LinkTarget) =>
			unwrap(
				api.DELETE("/api/v1/projects/{id}/links/{linkedProjectId}", {
					params: {
						path: { id: v.projectId, linkedProjectId: v.linkedProjectId },
					},
				}),
			),
		onSettled: (_, __, v) => invalidate(v),
	});
}

const LINK_ERRORS = {
	mount_name_conflict: "projectLinks.errors.mountNameConflict",
	invalid: "projectLinks.errors.invalid",
	link_limit: "projectLinks.errors.linkLimit",
} as const;

/** 关联写入失败的文案：关联特有的错误码各有说明，其余走通用的 `describeError`。 */
export function linkErrorText(e: unknown, t: TFunction): string {
	const key =
		e instanceof ApiError && Object.hasOwn(LINK_ERRORS, e.code)
			? LINK_ERRORS[e.code as keyof typeof LINK_ERRORS]
			: undefined;
	return key ? t(key) : describeError(e, t);
}
