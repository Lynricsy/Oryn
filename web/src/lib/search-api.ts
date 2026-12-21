import { api, type Schemas, unwrap } from "../api/client";
import type { operations } from "../api/schema";

export type ContentSearchResult = Schemas["ContentSearchResult"];
export type OrbSearchQuery =
	operations["searchOrbFiles"]["parameters"]["query"] &
		({ root?: never } | { mount?: never });
export type ProjectSearchQuery =
	operations["searchProjectFiles"]["parameters"]["query"];

/** 搜索当前工作区（含未提交内容），不唤醒停机的 orb。 */
export function searchOrbFiles(
	id: string,
	query: OrbSearchQuery,
	signal?: AbortSignal,
): Promise<ContentSearchResult> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/fs/search", {
			params: { path: { id }, query },
			signal,
		}),
	);
}

/** 搜索项目镜像的指定提交、分支或标签。 */
export function searchProjectFiles(
	id: string,
	query: ProjectSearchQuery,
	signal?: AbortSignal,
): Promise<ContentSearchResult> {
	return unwrap(
		api.GET("/api/v1/projects/{id}/search", {
			params: { path: { id }, query },
			signal,
		}),
	);
}
