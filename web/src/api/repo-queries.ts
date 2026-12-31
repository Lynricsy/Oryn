/**
 * 项目仓库镜像（M24 阶段 ②）的查询：状态与同步、分支 / 标签、提交与提交详情、diff、目录树，以及文件内容地址。
 * 控制面在后台克隆或拉取，状态变化经 WS `project_repo.changed`（带项目 id）推送；`useRealtimeRepoSync` 据此让该项目的
 * 仓库查询失效，WS 每次重新连上时让全部项目的仓库查询失效。
 */
import {
	queryOptions,
	useInfiniteQuery,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useEffect } from "react";
import { browserZone } from "../lib/schedule";
import { type RealtimeClient, realtime } from "../realtime/socket";
import {
	ApiError,
	api,
	encodePathParam,
	type Project,
	type Schemas,
	unwrap,
} from "./client";
import { qk } from "./queries";
import { invalidateRealtime } from "./realtime-sync";

export type RepoStatus = Schemas["ProjectRepoStatus"];
export type RepoRef = Schemas["ProjectRepoRef"];
export type RepoRefKind = Schemas["ProjectRepoRefKind"];
export type RepoCommit = Schemas["ProjectRepoCommit"];
export type RepoCommitDetail = Schemas["ProjectRepoCommitDetail"];
export type RepoBranch = Schemas["ProjectRepoBranch"];
export type RepoBranchList = Schemas["ProjectRepoBranchList"];
export type RepoPull = Schemas["ProjectRepoPull"];
export type RepoTag = Schemas["ProjectRepoTag"];
export type RepoTagList = Schemas["ProjectRepoTagList"];
export type RepoComparison = Schemas["ProjectRepoComparison"];
export type RepoReleaseNotes = Schemas["ProjectRepoReleaseNotes"];
export type RepoTree = Schemas["ProjectRepoTree"];
export type RepoTreeEntry = Schemas["ProjectRepoTreeEntry"];
export type RepoCleanupLog = Schemas["ProjectRepoCleanupLog"];
export type RepoCleanupItem = Schemas["ProjectRepoCleanupItem"];
export type RepoCleanupBranch = Schemas["ProjectRepoCleanupBranch"];

/** 提交列表的条件；空串等同不给。 */
export interface RepoCommitsOptions {
	ref?: string;
	/** 只列改过这个文件或目录的 */
	path?: string;
	/** 只沿第一个父提交走：一次合入算一条 */
	firstParent?: boolean;
	/** 只列这个合并提交带进来的 */
	merge?: string;
	q?: string;
	/** `ProjectRepoPersonActivity.key` */
	who?: string;
	/** 带上改动大小 */
	stats?: boolean;
	/** 从这个 cursor 开始列（跳到某一天） */
	from?: string;
}

export const repoKeys = {
	all: (projectId: string) => ["projectRepo", projectId] as const,
	status: (projectId: string) =>
		[...repoKeys.all(projectId), "status"] as const,
	refs: (projectId: string, kind: RepoRefKind) =>
		[...repoKeys.all(projectId), "refs", kind] as const,
	commits: (projectId: string, opts: RepoCommitsOptions) =>
		[...repoKeys.all(projectId), "commits", opts] as const,
	commit: (projectId: string, sha: string) =>
		[...repoKeys.all(projectId), "commit", sha] as const,
	diff: (projectId: string, sha: string, path: string, oldPath?: string) =>
		[...repoKeys.all(projectId), "diff", sha, path, oldPath ?? ""] as const,
	tree: (
		projectId: string,
		ref: string | undefined,
		path: string,
		lastCommits: boolean,
	) =>
		[...repoKeys.all(projectId), "tree", ref ?? "", path, lastCommits] as const,
};

/**
 * 仓库查询与服务端对账：收到 `project_repo.changed` 时让该项目的仓库查询失效；WS（重新）连上时（null）让全部项目的
 * 仓库查询失效。托管项目（M24 阶段 ③）的推送后 Webhook 最近投递在项目对象里，所以托管项目另让项目列表失效
 * （只对托管项目多一次列表请求，镜像项目每次同步不拉列表）。在调 `realtime.connect()` 的应用壳里调用一次。
 */
export function useRealtimeRepoSync(
	client: Pick<RealtimeClient, "onProjectRepoChanged"> = realtime,
): void {
	const qc = useQueryClient();
	useEffect(
		() =>
			client.onProjectRepoChanged((projectId) => {
				invalidateRealtime(qc, client, {
					queryKey: projectId ? repoKeys.all(projectId) : ["projectRepo"],
				});
				if (!projectId) return;
				const list = qc.getQueryData<{ projects: Project[] }>(qk.projects);
				if (list?.projects.some((p) => p.id === projectId && p.hosted))
					invalidateRealtime(qc, client, { queryKey: qk.projects });
			}),
		[client, qc],
	);
}

/** 确定性的错误（参数不对、不存在、镜像不可用、过大、没有 git）不重试；其余至多重试 2 次。 */
export function repoRetry(failures: number, error: unknown): boolean {
	return (
		!(
			error instanceof ApiError &&
			[400, 404, 409, 413, 503].includes(error.status)
		) && failures < 2
	);
}

/** 镜像状态；克隆或拉取进行中每 5 秒轮询一次（WS 推送丢失时的兜底）。 */
export function useRepoStatus(projectId: string, enabled = true) {
	return useQuery({
		queryKey: repoKeys.status(projectId),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo", {
					params: { path: { id: projectId } },
				}),
			),
		staleTime: 10_000,
		retry: repoRetry,
		refetchInterval: (q) => {
			const s = q.state.data;
			return s && (s.state === "cloning" || s.syncing) ? 5_000 : false;
		},
	});
}

/** 立即克隆或拉取；成功后直接用返回的状态替换缓存。 */
export function useSyncRepo(projectId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () =>
			unwrap(
				api.POST("/api/v1/projects/{id}/repo/sync", {
					params: { path: { id: projectId } },
				}),
			),
		onSuccess: (status) => {
			qc.setQueryData(repoKeys.status(projectId), status);
		},
	});
}

/** 每页的分支 / 标签数（服务端上限 200）。 */
export const REPO_REFS_PAGE = 50;

/** 分支或标签（按最近提交倒序，默认分支第一）；下一页用 `nextCursor`。 */
export function useRepoRefs(
	projectId: string,
	kind: RepoRefKind,
	enabled = true,
) {
	return useInfiniteQuery({
		queryKey: repoKeys.refs(projectId, kind),
		enabled: enabled && Boolean(projectId),
		initialPageParam: undefined as string | undefined,
		queryFn: ({ pageParam }) =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/refs", {
					params: {
						path: { id: projectId },
						query: {
							kind,
							limit: REPO_REFS_PAGE,
							...(pageParam !== undefined ? { cursor: pageParam } : {}),
						},
					},
				}),
			),
		getNextPageParam: (last) => last.nextCursor,
		staleTime: 30_000,
		retry: repoRetry,
	});
}

/** 每页的提交数（服务端上限 100）。 */
export const REPO_COMMITS_PAGE = 30;

/** 提交（新到旧；ref 缺省 = 基线分支，path 过滤到某个文件或目录）；下一页用 `nextCursor`。 */
export function useRepoCommits(
	projectId: string,
	{ from, ...rest }: RepoCommitsOptions = {},
) {
	// 去掉空条件：同一份列表在各处用同一个 key
	const query: Omit<RepoCommitsOptions, "from"> = Object.fromEntries(
		Object.entries(rest).filter(([, v]) => v),
	);
	return useInfiniteQuery({
		queryKey: repoKeys.commits(projectId, from ? { ...query, from } : query),
		initialPageParam: from,
		queryFn: ({ pageParam }) =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/commits", {
					params: {
						path: { id: projectId },
						query: {
							limit: REPO_COMMITS_PAGE,
							...query,
							...(pageParam !== undefined ? { cursor: pageParam } : {}),
						},
					},
				}),
			),
		getNextPageParam: (last) => last.nextCursor,
		staleTime: 30_000,
		retry: repoRetry,
	});
}

/** 提交详情（改动文件与关联线程）。 */
export function useRepoCommit(projectId: string, sha: string) {
	return useQuery({
		queryKey: repoKeys.commit(projectId, sha),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/commits/{sha}", {
					params: { path: { id: projectId, sha } },
				}),
			),
		staleTime: 60_000,
		retry: repoRetry,
	});
}

/** 空头像列表的新鲜期：与服务端失败缓存（10 分钟）对齐 */
const AVATARS_EMPTY_STALE_MS = 600_000;

/**
 * 提交作者与共同作者在 GitHub 上的头像（服务端按邮箱对账号，查不到为空列表）；`enabled` 为假时不请求
 * （例如人人都是 noreply 邮箱、前端已能推出头像）。查到的缓存一小时；空列表可能是身份未连接或限流（服务端只把失败
 * 记 10 分钟），所以空结果至多 10 分钟就重新问。
 */
export function useRepoCommitAvatars(
	projectId: string,
	sha: string,
	enabled = true,
) {
	return useQuery({ ...repoAvatarsQuery(projectId, sha), enabled });
}

/** {@link useRepoCommitAvatars} 的查询参数；一次问好几个提交时直接用。 */
export function repoAvatarsQuery(projectId: string, sha: string) {
	return queryOptions({
		queryKey: [...repoKeys.commit(projectId, sha), "avatars"] as const,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/commits/{sha}/avatars", {
					params: { path: { id: projectId, sha } },
				}),
			),
		staleTime: (q) =>
			q.state.data?.avatars.length ? 3_600_000 : AVATARS_EMPTY_STALE_MS,
		retry: false,
	});
}

/** 提交里一个文件的 diff，`context` 是上下文行数；提交不可变，缓存永不过期。 */
export function repoCommitDiffQuery(
	projectId: string,
	sha: string,
	file: Pick<Schemas["GitFileChange"], "path" | "oldPath">,
	context?: number,
) {
	return queryOptions({
		queryKey: [
			...repoKeys.diff(projectId, sha, file.path, file.oldPath),
			context,
		],
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/commits/{sha}/diff", {
					params: {
						path: { id: projectId, sha },
						query: {
							path: file.path,
							...(file.oldPath ? { oldPath: file.oldPath } : {}),
							...(context === undefined ? {} : { context }),
						},
					},
				}),
			),
		staleTime: Number.POSITIVE_INFINITY,
		retry: repoRetry,
	});
}

/** 主线按天汇总：每天几次合入、改了多少行、最近是谁在做；日期按浏览器时区切。 */
export function useRepoActivity(
	projectId: string,
	{ ref, who, enabled }: { ref: string; who?: string; enabled: boolean },
) {
	const tz = browserZone();
	return useQuery({
		queryKey: [
			...repoKeys.all(projectId),
			"activity",
			ref,
			who ?? "",
			tz,
		] as const,
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/activity", {
					params: {
						path: { id: projectId },
						query: { tz, ...(ref ? { ref } : {}), ...(who ? { who } : {}) },
					},
				}),
			),
		staleTime: 30_000,
		retry: repoRetry,
	});
}

/** 分支与各自的状态：头提交、领先落后、最近的 PR 与检查。 */
export function useRepoBranches(projectId: string) {
	return useQuery({
		queryKey: [...repoKeys.all(projectId), "branches"] as const,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/branches", {
					params: { path: { id: projectId } },
				}),
			),
		staleTime: 30_000,
		retry: repoRetry,
	});
}

const cleanupKey = (projectId: string) =>
	[...repoKeys.all(projectId), "cleanup"] as const;
const cleanupLogKey = (projectId: string) =>
	[...repoKeys.all(projectId), "cleanupLog"] as const;

/** 能清理的分支；每次都现问 GitHub，所以只在分支页用。 */
export function useRepoCleanup(projectId: string, enabled: boolean) {
	const qc = useQueryClient();
	return useQuery({
		queryKey: cleanupKey(projectId),
		enabled,
		queryFn: async () => {
			const list = await unwrap(
				api.GET("/api/v1/projects/{id}/repo/cleanup", {
					params: { path: { id: projectId } },
				}),
			);
			// 查名单时会抹掉已经过时的「有同名的分支」；刚打开页面时推送可能还没连上，记录自己再取一次。
			// 第一次取还没回来时，只标过期会沿用那次旧的，所以先取消它
			const queryKey = cleanupLogKey(projectId);
			void qc
				.cancelQueries({ queryKey })
				.then(() => qc.invalidateQueries({ queryKey }));
			return list;
		},
		staleTime: 60_000,
		retry: repoRetry,
	});
}

/** 清理过的分支；正在删时一直取进度。 */
export function useRepoCleanupLog(projectId: string) {
	return useQuery({
		queryKey: cleanupLogKey(projectId),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/cleanup/log", {
					params: { path: { id: projectId } },
				}),
			),
		staleTime: 0,
		retry: repoRetry,
		refetchInterval: (q) => (q.state.data?.running ? 500 : false),
	});
}

export function useStartRepoCleanup(projectId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (body: Schemas["ProjectRepoCleanupInput"]) =>
			unwrap(
				api.POST("/api/v1/projects/{id}/repo/cleanup", {
					params: { path: { id: projectId } },
					body,
				}),
			),
		onSuccess: (log) => qc.setQueryData(cleanupLogKey(projectId), log),
		// 没开始的多半是名单旧了
		onError: () =>
			void qc.invalidateQueries({ queryKey: cleanupKey(projectId) }),
	});
}

/** 用原来的提交号重建一个删掉的分支；没恢复成时原因在返回的记录里。 */
export function useRestoreRepoBranch(projectId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (itemId: number) =>
			unwrap(
				api.POST("/api/v1/projects/{id}/repo/cleanup/log/{itemId}/restore", {
					params: { path: { id: projectId, itemId } },
				}),
			),
		onSuccess: (item) => {
			qc.setQueryData<RepoCleanupLog>(
				cleanupLogKey(projectId),
				(log) =>
					log && {
						...log,
						items: log.items.map((x) => (x.id === item.id ? item : x)),
					},
			);
			if (item.restored)
				void qc.invalidateQueries({ queryKey: repoKeys.all(projectId) });
		},
	});
}

/** 版本（标签）、各属哪个系列、比上一版多多少提交。 */
export function useRepoTags(projectId: string) {
	return useQuery({
		queryKey: [...repoKeys.all(projectId), "tags"] as const,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/tags", {
					params: { path: { id: projectId } },
				}),
			),
		staleTime: 30_000,
		retry: repoRetry,
	});
}

/** 两个提交之间合入了什么、改了哪里；`from` 缺省时从头算起。 */
export function useRepoCompare(
	projectId: string,
	from: string | undefined,
	to: string,
) {
	return useQuery({
		queryKey: [...repoKeys.all(projectId), "compare", from ?? "", to] as const,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/compare", {
					params: {
						path: { id: projectId },
						query: { to, ...(from ? { from } : {}) },
					},
				}),
			),
		staleTime: 60_000,
		retry: repoRetry,
	});
}

/** 标签的发布说明；`tag` 缺省时不请求。 */
export function useRepoReleaseNotes(projectId: string, tag?: string) {
	return useQuery({
		queryKey: [...repoKeys.all(projectId), "notes", tag ?? ""] as const,
		enabled: !!tag,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/release-notes", {
					params: { path: { id: projectId }, query: { tag: tag ?? "" } },
				}),
			),
		staleTime: 5 * 60_000,
		retry: repoRetry,
	});
}

/** 上次没问到 GitHub 时马上再问一次，结果直接换进这一版的发布说明。 */
export function useRetryRepoReleaseNotes(projectId: string, tag: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/release-notes", {
					params: { path: { id: projectId }, query: { tag, retry: true } },
				}),
			),
		onSuccess: (data) =>
			qc.setQueryData([...repoKeys.all(projectId), "notes", tag], data),
	});
}

/** 上次没问到 GitHub 时马上再问一次，结果直接换进分支列表。 */
export function useRetryRepoBranches(projectId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/branches", {
					params: { path: { id: projectId }, query: { retry: true } },
				}),
			),
		onSuccess: (data) =>
			qc.setQueryData([...repoKeys.all(projectId), "branches"], data),
	});
}

const deliveryKey = (projectId: string) =>
	[...repoKeys.all(projectId), "delivery"] as const;

const getDelivery = (projectId: string, retry: boolean) =>
	unwrap(
		api.GET("/api/v1/projects/{id}/repo/delivery", {
			params: { path: { id: projectId }, query: retry ? { retry } : {} },
		}),
	);

/** 合入的 PR 各花了多久、检查常不常失败；后台在取的时候每两秒问一次（失败得快时，推送会比第一次应答先到）。 */
export function useRepoDelivery(projectId: string) {
	return useQuery({
		queryKey: deliveryKey(projectId),
		queryFn: () => getDelivery(projectId, false),
		staleTime: 60_000,
		retry: repoRetry,
		refetchInterval: (q) => (q.state.data?.updating ? 2000 : false),
	});
}

/** 上次没取到时马上再取一次。 */
export function useRetryRepoDelivery(projectId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () => getDelivery(projectId, true),
		onSuccess: (data) => qc.setQueryData(deliveryKey(projectId), data),
	});
}

/** 主线上每次合入改了哪些文件；第一次在后台算，其间每秒问一次进度。 */
export function useRepoAnalysis(projectId: string) {
	return useQuery({
		queryKey: [...repoKeys.all(projectId), "analysis"] as const,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/analysis", {
					params: { path: { id: projectId } },
				}),
			),
		staleTime: 60_000,
		retry: repoRetry,
		refetchInterval: (q) =>
			q.state.data?.pending && q.state.status !== "error" ? 1000 : false,
	});
}

/** 基线分支的提交数、主线合入数，以及分支与标签数。 */
export function useRepoCounts(projectId: string) {
	return useQuery({
		queryKey: [...repoKeys.all(projectId), "counts"] as const,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/counts", {
					params: { path: { id: projectId } },
				}),
			),
		staleTime: 60_000,
		retry: repoRetry,
	});
}

/** 某个 ref 下全部文件的路径，供按文件名找；`enabled` 为假时不请求。 */
export function useRepoPaths(projectId: string, ref: string, enabled: boolean) {
	return useQuery({
		queryKey: [...repoKeys.all(projectId), "paths", ref] as const,
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/paths", {
					params: { path: { id: projectId }, query: ref ? { ref } : {} },
				}),
			),
		staleTime: 30_000,
		retry: repoRetry,
	});
}

/** 某个 ref 下的目录或文件（ref 缺省 = 基线分支；path "" = 根）；lastCommits 给目录子项找最后提交。 */
export function useRepoTree(
	projectId: string,
	ref: string | undefined,
	path: string,
	lastCommits = true,
) {
	return useQuery(repoTreeQuery(projectId, ref, path, lastCommits));
}

/** {@link useRepoTree} 的查询参数；文件树一次查多个目录时直接用。 */
export function repoTreeQuery(
	projectId: string,
	ref: string | undefined,
	path: string,
	lastCommits: boolean,
) {
	return queryOptions({
		queryKey: repoKeys.tree(projectId, ref, path, lastCommits),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/repo/tree", {
					params: {
						path: { id: projectId },
						query: { ...(ref ? { ref } : {}), path, lastCommits },
					},
				}),
			),
		staleTime: 30_000,
		retry: repoRetry,
	});
}

/** 能在浏览器里预览的 Git LFS 对象上限：与服务端 lfsInlineMax 一致，超过它只能 `download=1` 下载。 */
export const LFS_PREVIEW_MAX_BYTES = 100 * 1024 * 1024;

/**
 * 文件内容地址（`<img src>`、下载、`FileSource` 读取）；ref 为空时由服务端取基线分支。
 * `download` 时一律作附件下载，超过 {@link LFS_PREVIEW_MAX_BYTES} 的 Git LFS 对象也只能这样取。
 */
export function repoBlobUrl(
	projectId: string,
	ref: string | undefined,
	path: string,
	opts?: { download?: boolean },
): string {
	const q = new URLSearchParams();
	if (ref) q.set("ref", ref);
	q.set("path", path);
	if (opts?.download) q.set("download", "1");
	return `/api/v1/projects/${encodePathParam(projectId)}/repo/blob?${q}`;
}
