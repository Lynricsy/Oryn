/**
 * 用户气泡里 PR / issue 药丸的「当前仓库」：线程所属项目绑定的 GitHub 仓库（`owner/repo`）。
 * 同仓库的引用标签只写 `#N`，不同仓库写 `仓库名#N`（同输入框 `#` 引用菜单的规则）。
 * 转录按线程的项目提供；分享页（只读、匿名）不读项目列表，一律写全。
 */
import { useQuery } from "@tanstack/react-query";
import { createContext } from "react";
import { api, unwrap } from "../../api/client";
import { qk } from "../../api/queries";

export const TokenRepoContext = createContext<string | undefined>(undefined);

/** 项目绑定的 GitHub 仓库；没有项目或不读时 undefined。与 `useProjects` 共用缓存。 */
export function useProjectRepo(
	projectId: string | null | undefined,
): string | undefined {
	const q = useQuery({
		queryKey: qk.projects,
		queryFn: () => unwrap(api.GET("/api/v1/projects")),
		staleTime: 30_000,
		enabled: !!projectId,
		select: (d) => d.projects.find((p) => p.id === projectId)?.github?.fullName,
	});
	return q.data;
}
