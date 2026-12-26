/** TanStack Query 封装的 REST 读写（键统一在 `qk` 下，便于失效）。 */
import {
	type QueryClient,
	useInfiniteQuery,
	useMutation,
	useMutationState,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { fetchHealth } from "../health";
import { MAIN_SCREEN, screenQuery } from "../lib/desktop-screens";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { bindAskSession } from "../state/ask-session";
import {
	acceptOrbReply,
	indexStore,
	orbPushMark,
	orbPushMarks,
	useIndex,
} from "../state/stores";
import { api, type Orb, rawFetch, type Schemas, unwrap } from "./client";

export const qk = {
	health: ["healthz"] as const,
	me: ["me"] as const,
	devices: ["devices"] as const,
	/** 访问令牌（M38）；审计以它开头，失效 `qk.accessTokens` 时连带失效 */
	accessTokens: ["access-tokens"] as const,
	accessTokenAudit: (token: string) =>
		["access-tokens", "audit", token] as const,
	projects: ["projects"] as const,
	/** 单个项目（按 id 取，含已归档）；以 `projects` 开头，失效 `qk.projects` 时连带失效 */
	project: (id: string) => ["projects", id] as const,
	archivedProjects: ["projects", { archived: true }] as const,
	projectSnapshots: (id: string) => ["projects", id, "snapshots"] as const,
	providers: ["providers"] as const,
	providersOverview: ["providers", "overview"] as const,
	secrets: ["secrets"] as const,
	gitIdentity: ["settings", "git-identity"] as const,
	agentIdentity: ["settings", "agent-identity"] as const,
	userIdentity: ["settings", "user-identity"] as const,
	orbs: ["orbs"] as const,
	orb: (id: string) => ["orbs", id] as const,
	orbMetrics: (id: string) => ["orbs", id, "metrics"] as const,
	setupRunLog: (orbId: string, runId: string) =>
		["orbs", orbId, "setup-runs", runId, "log"] as const,
	serviceLog: (orbId: string, name: string) =>
		["orbs", orbId, "services", name, "log"] as const,
	threads: (archived: boolean) => ["threads", { archived }] as const,
	threadUsage: (id: string) => ["stats", "usage", "thread", id] as const,
	/** orb 上一块屏（M45）的桌面变更键前缀；main 屏也带屏幕 id，切屏后的在途变更互不混淆 */
	orbDesktop: (orbId: string, screen: string) =>
		["orbs", orbId, "desktop", screen] as const,
	browserProfiles: ["browser-profiles"] as const,
	browserProxies: ["browser-proxies"] as const,
	/** 测试连通的 mutation 键（变量是代理 id）：行内按 id 读最近一次结果，见 `useBrowserProxyTestState` */
	browserProxyTest: ["browser-proxies", "test"] as const,
	runners: ["runners"] as const,
	/** 新建线程输入框的命令补全（`listSlashCommands`）；无项目时 `projectId` 为 null */
	slashCommands: (projectId: string | null) =>
		["slash-commands", projectId] as const,
};

export function useHealth() {
	return useQuery({
		queryKey: qk.health,
		queryFn: ({ signal }) => fetchHealth(signal),
		staleTime: 60_000,
	});
}

/** `initial`：启动页脚本抢先发出的那次请求。 */
export async function fetchMe(initial?: Promise<Response>) {
	const me = await unwrap(
		api.GET("/api/v1/me", initial ? { fetch: () => initial } : {}),
	);
	// 页面用新身份渲染之前，先丢掉上一个会话留下的草稿
	bindAskSession(me.auth.sessionTag);
	return me;
}

export function useMe() {
	return useQuery({
		queryKey: qk.me,
		queryFn: () => fetchMe(),
		staleTime: 60_000,
		retry: false,
	});
}

export function useDevices() {
	return useQuery({
		queryKey: qk.devices,
		queryFn: () => unwrap(api.GET("/api/v1/devices")),
	});
}

/** 访问令牌列表（含已吊销与已过期，按创建时间倒序）；只接受完整网页会话。 */
export function useAccessTokens(enabled = true) {
	return useQuery({
		queryKey: qk.accessTokens,
		enabled,
		queryFn: () => unwrap(api.GET("/api/v1/access-tokens")),
	});
}

/** 每页的访问令牌审计条数（服务端上限 200）。 */
export const ACCESS_TOKEN_AUDIT_PAGE = 50;

/** 访问令牌审计（按时间倒序，可按令牌筛选）；下一页用上一页的 `nextBefore` 作 `before`。 */
export function useAccessTokenAudit(
	params: { token?: string },
	enabled = true,
) {
	return useInfiniteQuery({
		queryKey: qk.accessTokenAudit(params.token ?? ""),
		enabled,
		initialPageParam: undefined as number | undefined,
		queryFn: ({ pageParam }) =>
			unwrap(
				api.GET("/api/v1/access-tokens/audit", {
					params: {
						query: {
							limit: ACCESS_TOKEN_AUDIT_PAGE,
							...(params.token ? { token: params.token } : {}),
							...(pageParam !== undefined ? { before: pageParam } : {}),
						},
					},
				}),
			),
		getNextPageParam: (last) => last.nextBefore,
		staleTime: 30_000,
	});
}

/** 未归档的项目；`enabled` 为假时不请求（只读的分享页）。 */
export function useProjects(enabled = true) {
	return useQuery({
		queryKey: qk.projects,
		enabled,
		queryFn: () => unwrap(api.GET("/api/v1/projects")),
		staleTime: 30_000,
	});
}

/** 已归档的项目（`useProjects` 只含未归档的）；`enabled` 为假时不请求。 */
export function useArchivedProjects(enabled: boolean) {
	return useQuery({
		queryKey: qk.archivedProjects,
		enabled,
		staleTime: 30_000,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects", { params: { query: { archived: true } } }),
			),
	});
}

/**
 * 兜底刷新间隔：有快照在建、池 orb 在预热或预构建在等 / 在建时才启用。正常进展靠 orb 推送触发的失效，
 * 这里只补推送漏掉的情况（WS 重连期间的推送不会重放；回收器删掉残留的 building 行时也不推送；预构建从
 * waiting 到期开建前没有任何推送）。
 */
export const SNAPSHOT_POLL_MS = 30_000;

/**
 * 项目快照（M11a；含 building / ready / retired）与各键的预构建状态（M35）。`poll` 为真，或列表里有 building
 * 快照、预构建处于 waiting / building 时按 {@link SNAPSHOT_POLL_MS} 刷新；轮询挂在观察者上，卸载即停。
 */
export function useProjectSnapshots(projectId: string, poll = false) {
	return useQuery({
		queryKey: qk.projectSnapshots(projectId),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/snapshots", {
					params: { path: { id: projectId } },
				}),
			),
		staleTime: 10_000,
		refetchInterval: (q) =>
			poll ||
			q.state.data?.snapshots.some((s) => s.state === "building") ||
			q.state.data?.prebuilds.some(
				(p) => p.state === "waiting" || p.state === "building",
			)
				? SNAPSHOT_POLL_MS
				: false,
	});
}

/**
 * 单用户设置（git 身份、头像）的新鲜期：转录里每条消息都挂头像，虚拟列表滚动时反复挂载，
 * 默认的 0 会让每次挂载都重新请求。写入方（设置页）成功后直接写回缓存，不靠重新拉取。
 * queryFn 故意不接 `signal`：接了之后最后一个观察者卸载（滚出视口）就会中止在途请求，下次挂载又重发。
 */
const SETTINGS_STALE_MS = 5 * 60_000;

export function useGitIdentity() {
	return useQuery({
		queryKey: qk.gitIdentity,
		queryFn: () => unwrap(api.GET("/api/v1/settings/git-identity")),
		staleTime: SETTINGS_STALE_MS,
	});
}

/** 头像归属：agent 头像（助手回合）与用户头像（用户回合、侧栏页脚）同一套契约。 */
export type AvatarOwner = "agent" | "user";

const avatarIdentityKey = (who: AvatarOwner) =>
	who === "agent" ? qk.agentIdentity : qk.userIdentity;

/** 读取某个身份的头像（单用户设置）。 */
export function useAvatarIdentity(who: AvatarOwner) {
	return useQuery({
		queryKey: avatarIdentityKey(who),
		queryFn: () =>
			unwrap(
				who === "agent"
					? api.GET("/api/v1/settings/agent-identity")
					: api.GET("/api/v1/settings/user-identity"),
			),
		staleTime: SETTINGS_STALE_MS,
	});
}

/**
 * 整体替换某个身份的头像（`{}` = 恢复默认）并写回缓存。所有头像写入都走这里：
 * 写入前后都取消在途的读取，否则 PUT 之前发出的旧 GET 后到会把缓存还原成旧头像。
 */
export async function saveAvatarIdentity(
	qc: QueryClient,
	who: AvatarOwner,
	body: Schemas["AvatarIdentity"],
): Promise<void> {
	const queryKey = avatarIdentityKey(who);
	await qc.cancelQueries({ queryKey });
	const saved = await unwrap(
		who === "agent"
			? api.PUT("/api/v1/settings/agent-identity", { body })
			: api.PUT("/api/v1/settings/user-identity", { body }),
	);
	await qc.cancelQueries({ queryKey });
	qc.setQueryData(queryKey, saved);
}

/** agent 头像；助手回合头像与外观设置用。 */
export const useAgentIdentity = () => useAvatarIdentity("agent");

/** 用户头像；用户回合头像、侧栏页脚与外观设置用。 */
export const useUserIdentity = () => useAvatarIdentity("user");

export function useProviders() {
	return useQuery({
		queryKey: qk.providers,
		queryFn: () => unwrap(api.GET("/api/v1/providers")),
		staleTime: 15_000,
	});
}

/** Provider 算力与资源总览（每 15 秒自动刷新，与 provider 心跳周期对齐）。 */
export function useProvidersOverview() {
	return useQuery({
		queryKey: qk.providersOverview,
		queryFn: () => unwrap(api.GET("/api/v1/providers/overview")),
		staleTime: 5_000,
		refetchInterval: 15_000,
	});
}

export function useSecrets() {
	return useQuery({
		queryKey: qk.secrets,
		queryFn: () => unwrap(api.GET("/api/v1/secrets")),
	});
}

export function useOrbs() {
	return useQuery({
		queryKey: qk.orbs,
		queryFn: () => unwrap(api.GET("/api/v1/orbs")),
		staleTime: 10_000,
	});
}

/**
 * 实时 orb 列表：REST 列表叠加 WS `orb` 推送维护的索引。推送是实时源（含新出现的 orb）；同一台 orb 两边都有时
 * 取索引，除非 REST 的 `stateChangedAt` 更新（池认领等旁注不改 `stateChangedAt`，同值时以推送为准）。
 */
export function useLiveOrbs(): Orb[] {
	const rest = useOrbs().data?.orbs;
	const pushed = useIndex((s) => s.orbs);
	return useMemo(() => {
		const merged = new Map<string, Orb>();
		for (const o of rest ?? []) merged.set(o.id, o);
		for (const o of Object.values(pushed)) {
			const r = merged.get(o.id);
			if (!r || o.stateChangedAt >= r.stateChangedAt) merged.set(o.id, o);
		}
		return [...merged.values()];
	}, [rest, pushed]);
}

/** 最近 30 分钟的 orb 采样（30s 步长），信息面板迷你曲线用。 */
export function useOrbMetrics(orbId: string | undefined) {
	return useQuery({
		queryKey: qk.orbMetrics(orbId ?? ""),
		enabled: Boolean(orbId),
		staleTime: 15_000,
		refetchInterval: 30_000,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/orbs/{id}/metrics", {
					params: {
						path: { id: orbId ?? "" },
						query: { from: Date.now() - 30 * 60_000, step: 30 },
					},
				}),
			),
	});
}

/** 已归档线程；给了 `projectId` 时只拉该项目的（服务端按项目过滤）。 */
export function useArchivedThreads(enabled: boolean, projectId?: string) {
	return useQuery({
		queryKey:
			projectId === undefined
				? qk.threads(true)
				: (["threads", { archived: true, project: projectId }] as const),
		enabled,
		staleTime: 30_000,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/threads", {
					params: { query: { archived: true, project: projectId } },
				}),
			),
	});
}

/** 新建线程输入框的命令补全：同项目最近线程上报的非内置命令 + 控制面 omp 配置里的技能与文件命令。 */
export function useSlashCommands(projectId: string | null, enabled: boolean) {
	return useQuery({
		queryKey: qk.slashCommands(projectId),
		enabled,
		staleTime: 60_000,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/slash-commands", {
					params: { query: projectId ? { projectId } : {} },
				}),
			),
	});
}

/** 本线程的用量聚合（`costUsd` 已含子 agent 成本），状态栏用。按线程筛选，只拉这一组。 */
export function useThreadUsage(threadId: string, since: number | undefined) {
	return useQuery({
		queryKey: qk.threadUsage(threadId),
		enabled: since !== undefined,
		staleTime: 30_000,
		refetchInterval: 60_000,
		queryFn: async () => {
			const stats = await unwrap(
				api.GET("/api/v1/stats/usage", {
					params: {
						query: { groupBy: "thread", thread: threadId, from: since },
					},
				}),
			);
			// format 缺省为 json；text/csv 只在显式请求 format=csv 时出现。
			if (typeof stats === "string") return null;
			return stats.groups[0] ?? null;
		},
	});
}

export function usePatchThread() {
	return useMutation({
		mutationFn: ({
			id,
			patch,
		}: {
			id: string;
			patch: Schemas["ThreadPatch"];
		}) =>
			unwrap(
				api.PATCH("/api/v1/threads/{id}", {
					params: { path: { id } },
					body: patch,
				}),
			),
	});
}

export function useInvalidate() {
	const qc = useQueryClient();
	return (key: readonly unknown[]) => qc.invalidateQueries({ queryKey: key });
}

// ---------------------------------------------------------------- 受管服务与 portal（M4）
// 列表不另行请求：`orb.services` / `orb.portals` 随 WS `orb` 消息到达；以下变更成功后控制面同样经 `orb` 消息推送新状态。

export type ServiceAction = "start" | "stop" | "restart";

/** 启动 / 停止 / 重启受管服务（orb 不可用时控制面会唤醒并等待）。 */
export function useServiceAction(orbId: string) {
	return useMutation({
		mutationFn: ({ name, action }: { name: string; action: ServiceAction }) => {
			const params = { params: { path: { id: orbId, name } } };
			return unwrap(
				action === "start"
					? api.POST("/api/v1/orbs/{id}/services/{name}/start", params)
					: action === "stop"
						? api.POST("/api/v1/orbs/{id}/services/{name}/stop", params)
						: api.POST("/api/v1/orbs/{id}/services/{name}/restart", params),
			);
		},
	});
}

/** 限时公开某个端口的 portal；已公开时即续期（到期时间从现在重新算）。 */
export function useSetPortalShare(orbId: string) {
	return useMutation({
		mutationFn: ({
			port,
			duration,
		}: {
			port: number;
			duration: Schemas["PortalShareDuration"];
		}) =>
			unwrap(
				api.PUT("/api/v1/orbs/{id}/portals/{port}/share", {
					params: { path: { id: orbId, port } },
					body: { duration },
				}),
			),
	});
}

/** 终止公开（立即断开匿名访客）。 */
export function useEndPortalShare(orbId: string) {
	return useMutation({
		mutationFn: async ({ port }: { port: number }) => {
			await unwrap(
				api.DELETE("/api/v1/orbs/{id}/portals/{port}/share", {
					params: { path: { id: orbId, port } },
				}),
			);
		},
	});
}

/** 服务日志末尾（纯文本）；`bg` = 后台轮询：orb 不可用时直接失败，不唤醒、不计用户交互。 */
export async function fetchServiceLog(
	orbId: string,
	name: string,
	{ bg = false, signal }: { bg?: boolean; signal?: AbortSignal } = {},
): Promise<string> {
	const res = await rawFetch(
		`/api/v1/orbs/${encodeURIComponent(orbId)}/services/${encodeURIComponent(name)}/log${bg ? "?bg=1" : ""}`,
		{ signal },
	);
	return res.text();
}

// ---------------------------------------------------------------- runner（M11b）

export type Runner = Schemas["Runner"];

/** `enabled=false` 时不请求（线程页只在所在 orb 是 runner 时才要这份列表）。 */
export function useRunners(enabled = true) {
	return useQuery({
		queryKey: qk.runners,
		queryFn: () => unwrap(api.GET("/api/v1/runners")),
		staleTime: 10_000,
		enabled,
	});
}

/**
 * runner 是否在线：其 orb 有 WS 推送时以推送的状态为准（`ready` = link 在线），否则取列表里的 `online`。
 * 列表只在打开时拉一次，上下线靠 orb 推送实时反映。
 */
export function useRunnerOnline(runner: Runner | undefined): boolean {
	const pushed = useIndex((s) => (runner ? s.orbs[runner.orbId] : undefined));
	if (!runner) return false;
	return pushed ? pushed.state === "ready" : runner.online;
}

/** 线程所在 orb 是 runner 时给出那台 runner（按 `orbId` 匹配）；否则 undefined。 */
export function useRunnerOfOrb(orb: Orb | undefined): Runner | undefined {
	const isRunner = orb?.kind === "runner";
	const runners = useRunners(isRunner);
	return isRunner
		? runners.data?.runners.find((r) => r.orbId === orb.id)
		: undefined;
}

export function useCreateRunner() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (name: string) =>
			unwrap(api.POST("/api/v1/runners", { body: { name } })),
		onSuccess: () => qc.invalidateQueries({ queryKey: qk.runners }),
	});
}

export function useDeleteRunner() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (id: string) => {
			await unwrap(
				api.DELETE("/api/v1/runners/{id}", { params: { path: { id } } }),
			);
		},
		onSuccess: () => qc.invalidateQueries({ queryKey: qk.runners }),
	});
}

// ---------------------------------------------------------------- 浏览器 Profile 与 Desktop（M8）
// 桌面状态不另行请求：`orb.desktop` 随 WS `orb` 消息到达；下面的 orb 变更成功后把返回的 orb 写进索引（不等推送），
// 并使 Profile 列表失效（持有者 / 修订可能变了）。

export function useBrowserProfiles() {
	return useQuery({
		queryKey: qk.browserProfiles,
		queryFn: () => unwrap(api.GET("/api/v1/browser-profiles")),
		staleTime: 10_000,
	});
}

function useProfilesInvalidate() {
	const qc = useQueryClient();
	return () => qc.invalidateQueries({ queryKey: qk.browserProfiles });
}

export function useCreateBrowserProfile() {
	const invalidate = useProfilesInvalidate();
	return useMutation({
		mutationFn: (body: Schemas["BrowserProfileCreate"]) =>
			unwrap(api.POST("/api/v1/browser-profiles", { body })),
		onSuccess: invalidate,
	});
}

/** 修改 Profile：只发出现的字段（名字、头像色（空串 = 自动）、是否允许 Agent 选用）。 */
export function useUpdateBrowserProfile() {
	const invalidate = useProfilesInvalidate();
	return useMutation({
		mutationFn: ({
			id,
			patch,
		}: {
			id: string;
			patch: Schemas["BrowserProfilePatch"];
		}) =>
			unwrap(
				api.PATCH("/api/v1/browser-profiles/{id}", {
					params: { path: { id } },
					body: patch,
				}),
			),
		onSuccess: invalidate,
	});
}

export function useDeleteBrowserProfile() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (id: string) => {
			await unwrap(
				api.DELETE("/api/v1/browser-profiles/{id}", {
					params: { path: { id } },
				}),
			);
		},
		// 删除会清掉引用它的项目默认值
		onSuccess: () =>
			Promise.all([
				qc.invalidateQueries({ queryKey: qk.browserProfiles }),
				qc.invalidateQueries({ queryKey: qk.projects }),
			]),
	});
}

// ---------------------------------------------------------------- 浏览器出口代理（M36）
// 响应里从不带凭据：`url` 已去掉 userinfo，另给 `hasCredentials`。

export function useBrowserProxies() {
	return useQuery({
		queryKey: qk.browserProxies,
		queryFn: () => unwrap(api.GET("/api/v1/browser-proxies")),
		staleTime: 10_000,
	});
}

function useProxiesInvalidate() {
	const qc = useQueryClient();
	return () => qc.invalidateQueries({ queryKey: qk.browserProxies });
}

export function useCreateBrowserProxy() {
	const invalidate = useProxiesInvalidate();
	return useMutation({
		mutationFn: (body: Schemas["BrowserProxyCreate"]) =>
			unwrap(api.POST("/api/v1/browser-proxies", { body })),
		onSuccess: invalidate,
	});
}

/** 修改代理：`url` 不带 userinfo 时服务端保留原凭据，`clearCredentials` 才清除。 */
export function useUpdateBrowserProxy() {
	const invalidate = useProxiesInvalidate();
	return useMutation({
		mutationFn: ({
			id,
			patch,
		}: {
			id: string;
			patch: Schemas["BrowserProxyPatch"];
		}) =>
			unwrap(
				api.PATCH("/api/v1/browser-proxies/{id}", {
					params: { path: { id } },
					body: patch,
				}),
			),
		onSuccess: invalidate,
	});
}

/** 删除代理；仍被引用时抛 409 `proxy_in_use`（错误体是 `ProxyInUseConflict`）。 */
export function useDeleteBrowserProxy() {
	const invalidate = useProxiesInvalidate();
	return useMutation({
		mutationFn: async (id: string) => {
			await unwrap(
				api.DELETE("/api/v1/browser-proxies/{id}", {
					params: { path: { id } },
				}),
			);
		},
		onSuccess: invalidate,
	});
}

/** 测试连通（变量是代理 id）；连不通也是 200，结果在 `ok` / `error`。服务端同时记下 `lastTest`，所以结束后刷新列表。 */
export function useTestBrowserProxy() {
	const invalidate = useProxiesInvalidate();
	return useMutation({
		mutationKey: qk.browserProxyTest,
		mutationFn: (id: string) =>
			unwrap(
				api.POST("/api/v1/browser-proxies/{id}/test", {
					params: { path: { id } },
				}),
			),
		onSettled: invalidate,
	});
}

/** 某个代理最近一次测试连通的 mutation 状态（不论从哪里发起：行内「测试」或保存后的自动测试）；没有时返回 undefined。 */
export function useBrowserProxyTestState(id: string) {
	const states = useMutationState({
		filters: {
			mutationKey: qk.browserProxyTest,
			predicate: (m) => m.state.variables === id,
		},
		select: (m) => m.state,
	});
	return states.at(-1) as
		| {
				status: "idle" | "pending" | "success" | "error";
				data: Schemas["BrowserProxyTestResult"] | undefined;
				error: unknown;
		  }
		| undefined;
}

/** 发 orb 变更：应答里的 orb 只在请求在途期间没有新的 WS 推送时写入索引（见 `acceptOrbReply`）。 */
async function mutateOrb(
	orbId: string,
	send: () => Promise<Orb>,
): Promise<Orb> {
	const mark = orbPushMark(orbId);
	const orb = await send();
	acceptOrbReply(orb, mark);
	return orb;
}

/** 重新读一台 orb 并写入索引（在途期间有新推送时以推送为准）。 */
export function refreshOrb(orbId: string): Promise<Orb> {
	return mutateOrb(orbId, () =>
		unwrap(api.GET("/api/v1/orbs/{id}", { params: { path: { id: orbId } } })),
	);
}

/**
 * 发应答不是整台 orb 的变更（M37 搬迁的 `OrbSwap`、换配置的 `OrbResize`）：按 `patch` 并进索引里的 orb
 * （同 `mutateOrb`，在途期间有新推送时以推送为准），信息面板与菜单不必等推送就能显示进度。
 */
async function mutateOrbPart<T>(
	orb: Orb,
	send: () => Promise<T>,
	patch: (orb: Orb, part: T) => Orb,
): Promise<T> {
	const mark = orbPushMark(orb.id);
	const part = await send();
	acceptOrbReply(patch(indexStore.getState().orbs[orb.id] ?? orb, part), mark);
	return part;
}

type OrbResize = Schemas["OrbResize"];

/**
 * 在应用壳里调用一次：建连只推线程索引，不推 orb，所以连上与重连后读一次列表，把申请换配置的状态补进索引。
 * 页面没开时提交的申请因此也进收件箱，断线期间别处处理掉的也会收走。
 */
export function useRealtimeOrbResizeSync(
	client: Pick<RealtimeClient, "onReconnected"> = realtime,
): void {
	const loaded = useIndex((s) => s.loaded);
	useEffect(() => {
		if (!loaded) return;
		const sync = async () => {
			const marks = orbPushMarks();
			const { orbs } = await unwrap(api.GET("/api/v1/orbs"));
			const known = indexStore.getState().orbs;
			for (const o of orbs)
				if (o.resize || known[o.id]?.resize)
					acceptOrbReply(o, marks.get(o.id) ?? 0);
		};
		// 取不到时等下一次重连
		const run = () => void sync().catch(() => undefined);
		run();
		return client.onReconnected(run);
	}, [client, loaded]);
}

/** `Orb.resize` 只放未了结的申请，其余状态随应答去掉。 */
function withResize({ resize: _, ...orb }: Orb, resize: OrbResize): Orb {
	return resize.state === "pending" ||
		resize.state === "applying" ||
		resize.state === "applied"
		? { ...orb, resize }
		: orb;
}

/** 批准或拒绝 agent 换配置的申请；已被处理过时 409 `resize_not_pending`。 */
export function useDecideOrbResize() {
	return useMutation({
		mutationFn: ({
			orb,
			resize,
			decision,
		}: {
			orb: Orb;
			resize: OrbResize;
			decision: Schemas["OrbResizeDecisionRequest"]["decision"];
		}) =>
			mutateOrbPart(
				orb,
				() =>
					unwrap(
						api.POST("/api/v1/orbs/{id}/resize/{resizeId}/decision", {
							params: { path: { id: orb.id, resizeId: resize.id } },
							body: { decision },
						}),
					),
				withResize,
			),
	});
}

/** 现在就恢复临时扩容前的配置；占用放不下时 409 `resize_busy`，配置不变。 */
export function useRestoreOrbResize() {
	return useMutation({
		mutationFn: ({ orb, resize }: { orb: Orb; resize: OrbResize }) =>
			mutateOrbPart(
				orb,
				() =>
					unwrap(
						api.POST("/api/v1/orbs/{id}/resize/{resizeId}/restore", {
							params: { path: { id: orb.id, resizeId: resize.id } },
						}),
					),
				withResize,
			),
	});
}

/**
 * 把 orb 换成另一种类型（202，进度见 `Orb.swap`）。`provider` 省略 = 来源的 provider（M37 快照热换）；
 * 给出且与来源不同 = 跨 provider 热换（M39 `transfer`：导出工作区、在目标 provider 建 orb 后导入）。
 */
export function useSwapOrb() {
	return useMutation({
		mutationFn: ({
			orb,
			type,
			provider,
		}: {
			orb: Orb;
			type: string;
			provider?: string;
		}) =>
			mutateOrbPart(
				orb,
				() =>
					unwrap(
						api.POST("/api/v1/orbs/{id}/swap", {
							params: { path: { id: orb.id } },
							body: provider ? { type, provider } : { type },
						}),
					),
				(o, swap) => ({ ...o, swap }),
			),
	});
}

/** 取消搬迁：只在等待回合结束（`cancellable`）时接受，否则 409 `swap_not_cancellable`。 */
export function useCancelOrbSwap() {
	return useMutation({
		mutationFn: (orb: Orb) =>
			mutateOrbPart(
				orb,
				() =>
					unwrap(
						api.DELETE("/api/v1/orbs/{id}/swap", {
							params: { path: { id: orb.id } },
						}),
					),
				(o, swap) => ({ ...o, swap }),
			),
	});
}

/** 回滚到保留的旧 orb（`Orb.rollback` 存在时）；没有可回滚的热换时 409 `swap_no_rollback`。 */
export function useRollbackOrbSwap() {
	return useMutation({
		mutationFn: (orb: Orb) =>
			mutateOrbPart(
				orb,
				() =>
					unwrap(
						api.POST("/api/v1/orbs/{id}/swap/rollback", {
							params: { path: { id: orb.id } },
						}),
					),
				({ rollback: _, ...o }, swap) => ({ ...o, swap }),
			),
	});
}

/**
 * 为 orb 的一块屏选用 / 切换 / 解除 Profile（`profileId` 空串 = 解除；`screen` 缺省 main，main 时请求不带 `screen`）；
 * 被占用时抛 409 `profile_in_use`（见 `profileConflictOf`）。
 */
export function useSetOrbDesktopProfile(
	orbId: string,
	screen: string = MAIN_SCREEN,
) {
	const invalidate = useProfilesInvalidate();
	return useMutation({
		mutationKey: [...qk.orbDesktop(orbId, screen), "profile"],
		mutationFn: (body: Schemas["OrbDesktopProfilePut"]) =>
			mutateOrb(orbId, () =>
				unwrap(
					api.PUT("/api/v1/orbs/{id}/desktop/profile", {
						params: { path: { id: orbId }, ...screenQuery(screen) },
						body,
					}),
				),
			),
		onSettled: invalidate,
	});
}

/**
 * 设置 orb 桌面 Chromium 的出口（M36）：`follow` 跟随所绑 Profile、`direct` 临时直连、`proxy` 临时指定代理。
 * 等 orbd 确认后才返回，进行中的连接随之断开；不支持出口代理的 orb 回 409 `orbd_outdated`，下发失败回 502 `orbd_unreachable`（已入库）。
 * 只作用于 main 屏（M45 的非 main 屏不上报出口，面板也不显示出口一项）。
 */
export function useSetOrbDesktopProxy(orbId: string) {
	return useMutation({
		mutationFn: (body: Schemas["OrbDesktopProxyPut"]) =>
			mutateOrb(orbId, () =>
				unwrap(
					api.PUT("/api/v1/orbs/{id}/desktop/proxy", {
						params: { path: { id: orbId } },
						body,
					}),
				),
			),
	});
}

/** 立即保存这块屏借用的 Profile（活体保存，浏览器不关闭）。 */
export function useSaveOrbDesktopProfile(
	orbId: string,
	screen: string = MAIN_SCREEN,
) {
	const invalidate = useProfilesInvalidate();
	return useMutation({
		mutationKey: [...qk.orbDesktop(orbId, screen), "save"],
		mutationFn: () =>
			unwrap(
				api.POST("/api/v1/orbs/{id}/desktop/profile/save", {
					params: { path: { id: orbId }, ...screenQuery(screen) },
				}),
			),
		onSettled: invalidate,
	});
}

/** 启动（`true`）/ 关闭（`false`）这块屏上的浏览器。 */
export function useOrbBrowser(orbId: string, screen: string = MAIN_SCREEN) {
	return useMutation({
		mutationKey: [...qk.orbDesktop(orbId, screen), "browser"],
		mutationFn: (run: boolean) => {
			const params = {
				params: { path: { id: orbId }, ...screenQuery(screen) },
			};
			return mutateOrb(orbId, () =>
				unwrap(
					run
						? api.POST("/api/v1/orbs/{id}/desktop/browser/start", params)
						: api.POST("/api/v1/orbs/{id}/desktop/browser/stop", params),
				),
			);
		},
	});
}

/** 在这块屏上启动桌面应用（M25；每次起一个新实例，`chromium` 走浏览器启动）。 */
export function useOrbDesktopApp(orbId: string, screen: string = MAIN_SCREEN) {
	return useMutation({
		mutationKey: [...qk.orbDesktop(orbId, screen), "app"],
		mutationFn: (appId: string) =>
			mutateOrb(orbId, () =>
				unwrap(
					api.POST("/api/v1/orbs/{id}/desktop/apps/{app}/launch", {
						params: {
							path: { id: orbId, app: appId },
							...screenQuery(screen),
						},
					}),
				),
			),
	});
}

/** 操作这块屏上的窗口（M25）：切到前台、最小化、关闭。 */
export function useOrbDesktopWindow(
	orbId: string,
	screen: string = MAIN_SCREEN,
) {
	return useMutation({
		mutationKey: [...qk.orbDesktop(orbId, screen), "window"],
		mutationFn: ({
			windowId,
			action,
		}: {
			windowId: string;
			action: Schemas["OrbDesktopWindowAction"];
		}) =>
			mutateOrb(orbId, () =>
				unwrap(
					api.POST("/api/v1/orbs/{id}/desktop/windows/{window}/{action}", {
						params: {
							path: { id: orbId, window: windowId, action },
							...screenQuery(screen),
						},
					}),
				),
			),
	});
}

/** 接管（`take`，已接管时续期）/ 交还（`release`）这块屏的桌面控制（M45 起控制状态按屏）。 */
export function useOrbDesktopControl(
	orbId: string,
	screen: string = MAIN_SCREEN,
) {
	return useMutation({
		mutationKey: [...qk.orbDesktop(orbId, screen), "control"],
		mutationFn: (action: Schemas["OrbDesktopControlRequest"]["action"]) =>
			mutateOrb(orbId, () =>
				unwrap(
					api.POST("/api/v1/orbs/{id}/desktop/control", {
						params: { path: { id: orbId }, ...screenQuery(screen) },
						body: { action },
					}),
				),
			),
	});
}
